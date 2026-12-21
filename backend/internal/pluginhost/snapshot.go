package pluginhost

import (
	"reflect"
	"sort"
	"strings"
	"sync"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

type capabilityRecord struct {
	id               string
	path             string
	version          string
	priority         int
	configGeneration uint64
	meta             pluginapi.Metadata
	plugin           pluginapi.Plugin
	loaded           *loadedPlugin
}

type Snapshot struct {
	enabled                   bool
	records                   []capabilityRecord
	quotaSupportedProvidersMu sync.RWMutex
	quotaSupportedProviders   map[string][]string
}

// RegisteredPluginInfo describes a plugin that is active in the current runtime snapshot.
type RegisteredPluginInfo struct {
	ID                   string
	Priority             int
	Fused                bool
	ArtifactSHA256       string
	RuntimeGeneration    uint64
	Metadata             pluginapi.Metadata
	SupportsOAuth        bool
	OAuthProvider        string
	OAuthProviders       []string
	OAuthProviderEntries []pluginapi.AuthProviderEntry
	SupportsQuota        bool
	QuotaProvider        string
}

func emptySnapshot() *Snapshot {
	return &Snapshot{
		quotaSupportedProviders: make(map[string][]string),
	}
}

func (h *Host) activeRecords() []capabilityRecord {
	if h == nil {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.activeRecordsFromSnapshotLocked(h.Snapshot())
}

func (h *Host) activeRecordsFromSnapshot(snap *Snapshot) []capabilityRecord {
	if h == nil || snap == nil || len(snap.records) == 0 {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.activeRecordsFromSnapshotLocked(snap)
}

func (h *Host) activeRecordsFromSnapshotLocked(snap *Snapshot) []capabilityRecord {
	if snap == nil || len(snap.records) == 0 {
		return nil
	}
	out := make([]capabilityRecord, 0, len(snap.records))
	for _, record := range snap.records {
		if h.recordCurrentLocked(record) {
			out = append(out, record)
		}
	}
	return out
}

type registeredPluginRuntimeMeta struct {
	fused             bool
	artifactSHA256    string
	runtimeGeneration uint64
}

func (h *Host) registeredPluginSnapshotState() ([]capabilityRecord, map[string]registeredPluginRuntimeMeta) {
	if h == nil {
		return nil, nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	records := h.activeRecordsFromSnapshotLocked(h.Snapshot())
	if len(records) == 0 {
		return nil, nil
	}
	return records, h.registeredPluginRuntimeMetadataLocked(records)
}

func (h *Host) registeredPluginRuntimeMetadataLocked(records []capabilityRecord) map[string]registeredPluginRuntimeMeta {
	out := make(map[string]registeredPluginRuntimeMeta, len(records))
	for _, record := range records {
		fused := h.isPluginFusedLocked(record.id)
		lp := record.loaded
		if lp == nil {
			lp = h.loaded[record.id]
		}
		meta := registeredPluginRuntimeMeta{
			fused: fused,
		}
		if lp != nil {
			meta.artifactSHA256 = lp.artifactSHA256
			meta.runtimeGeneration = lp.runtimeGeneration
		}
		out[record.id] = meta
	}
	return out
}

// RegisteredPlugins returns a stable copy of plugin metadata in the current runtime snapshot.
func (h *Host) RegisteredPlugins() []RegisteredPluginInfo {
	records, runtimeMetaByPlugin := h.registeredPluginSnapshotState()
	if len(records) == 0 {
		return nil
	}
	out := make([]RegisteredPluginInfo, 0, len(records))
	for _, record := range records {
		runtimeMeta := runtimeMetaByPlugin[record.id]
		hasOAuth := hasRecordAuthProvider(record)
		oauthProvider := ""
		var oauthProviders []string
		var oauthProviderEntries []pluginapi.AuthProviderEntry
		if hasOAuth && !runtimeMeta.fused && !h.isPluginFused(record.id) {
			if identifiers, entries, okIdentifiers := h.callRecordAuthProviderMetadata(record); okIdentifiers && len(identifiers) > 0 {
				oauthProvider = identifiers[0]
				oauthProviders = identifiers
				oauthProviderEntries = entries
			}
		}
		quotaProvider := record.plugin.Capabilities.QuotaProvider
		quotaIdentifier := ""
		if quotaProvider != nil && !runtimeMeta.fused && !h.isPluginFused(record.id) {
			if identifier, okIdentifier := h.callQuotaIdentifier(record.id, quotaProvider); okIdentifier {
				quotaIdentifier = identifier
			}
		}
		// Refresh fused status in case an OAuth or quota metadata call panicked and fused the plugin.
		fused := runtimeMeta.fused || h.isPluginFused(record.id)
		out = append(out, RegisteredPluginInfo{
			ID:                   record.id,
			Priority:             record.priority,
			Fused:                fused,
			ArtifactSHA256:       runtimeMeta.artifactSHA256,
			RuntimeGeneration:    runtimeMeta.runtimeGeneration,
			Metadata:             clonePluginMetadata(record.meta),
			SupportsOAuth:        hasOAuth,
			OAuthProvider:        oauthProvider,
			OAuthProviders:       oauthProviders,
			OAuthProviderEntries: oauthProviderEntries,
			SupportsQuota:        quotaProvider != nil,
			QuotaProvider:        quotaIdentifier,
		})
	}
	return out
}

// PluginRegistered reports whether a plugin is active in the current runtime snapshot.
func (h *Host) PluginRegistered(id string) bool {
	if h == nil {
		return false
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return false
	}
	for _, record := range h.activeRecords() {
		if record.id == id {
			return true
		}
	}
	return false
}

func sortRecords(records []capabilityRecord) {
	sort.SliceStable(records, func(i, j int) bool {
		if records[i].priority == records[j].priority {
			return records[i].id < records[j].id
		}
		return records[i].priority > records[j].priority
	})
}

func clonePluginMetadata(meta pluginapi.Metadata) pluginapi.Metadata {
	if len(meta.ConfigFields) == 0 {
		return meta
	}
	meta.ConfigFields = cloneConfigFields(meta.ConfigFields)
	return meta
}

func cloneConfigFields(fields []pluginapi.ConfigField) []pluginapi.ConfigField {
	if len(fields) == 0 {
		return nil
	}
	out := make([]pluginapi.ConfigField, len(fields))
	copy(out, fields)
	for index := range out {
		out[index].EnumValues = append([]string(nil), fields[index].EnumValues...)
		out[index].Default = cloneConfigFieldValue(fields[index].Default)
	}
	return out
}

func cloneConfigFieldValue(value any) any {
	if value == nil {
		return nil
	}
	visited := make(map[metadataCloneVisit]reflect.Value)
	return cloneInterceptorMetadataAny(reflect.ValueOf(value), visited)
}
