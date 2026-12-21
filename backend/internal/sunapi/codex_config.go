package sunapi

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	codexauth "github.com/router-for-me/CLIProxyAPI/v8/internal/auth/codex"
)

// The local reference preserves CPA filenames when a preceding member is removed.
// It is deliberately excluded from the credential source digest.
type codexEntry struct {
	codexauth.CodexTokenStorage
	Ref      string   `json:"sunapi_ref,omitempty"`
	Disabled bool     `json:"sunapi_disabled,omitempty"`
	Models   []string `json:"sunapi_catalog,omitempty"`
}

func codexRef(channelID int64, credential *codexEntry, index int) string {
	if credential.Ref != "" {
		return credential.Ref
	}
	seed := strings.Join([]string{fmt.Sprint(channelID), credential.AccountID, credential.Email, fmt.Sprint(index)}, "\x00")
	digest := sha256.Sum256([]byte(seed))
	return hex.EncodeToString(digest[:8])
}

func codexChannelAuthID(channelID int64, credential *codexEntry, index int) string {
	return fmt.Sprintf("sunapi-channel-%d-%s.json", channelID, codexRef(channelID, credential, index))
}

func channelCodexEntries(channel Channel) ([]*codexEntry, error) {
	entries, err := parseCodexCredentialEntries(channel.APIKey)
	if err != nil {
		return nil, err
	}
	seen := make(map[string]bool, len(entries))
	for i, e := range entries {
		e.Ref = codexRef(channel.ID, e, i)
		if seen[e.Ref] {
			return nil, fmt.Errorf("duplicate Codex account reference")
		}
		seen[e.Ref] = true
	}
	return entries, nil
}

// CPA refreshes the runtime file independently of SQLite. Keep that refresh
// across model edits, but let an explicit credential replacement take effect.
func codexCredentialForSync(path string, channelID int64, saved *codexauth.CodexTokenStorage, source string) (*codexauth.CodexTokenStorage, error) {
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return saved, nil
	}
	if err != nil {
		return nil, err
	}
	var current struct {
		codexauth.CodexTokenStorage
		ChannelID int64  `json:"sunapi_channel_id"`
		Source    string `json:"sunapi_credential_source"`
	}
	if json.Unmarshal(data, &current) != nil || current.ChannelID != channelID ||
		current.Type != "codex" || current.AccountID != saved.AccountID || current.AccessToken == "" {
		return saved, nil
	}
	if current.Source == source {
		return &current.CodexTokenStorage, nil
	}
	// Legacy files lack a source marker. Keep a newer, dated CPA refresh.
	if current.Source == "" {
		refreshed, refreshErr := time.Parse(time.RFC3339, current.LastRefresh)
		original, originalErr := time.Parse(time.RFC3339, saved.LastRefresh)
		if refreshErr == nil && originalErr == nil && refreshed.After(original) {
			return &current.CodexTokenStorage, nil
		}
	}
	return saved, nil
}

// The playground lists a model when at least one enabled member can serve
// it. Channel discovery is more conservative and returns the common catalog.
func enabledCodexModels(channel Channel, entries []*codexEntry) []string {
	if validateCodexURL(channelBaseURL(channel.Type, channel.BaseURL)) != nil {
		return nil
	}
	allowed := make(map[string]bool)
	for _, e := range entries {
		if e.Disabled {
			continue
		}
		if e.Models == nil {
			return channel.enabledModels
		}
		for _, id := range e.Models {
			allowed[id] = true
		}
	}
	return filterModelIDs(channel.enabledModels, allowed)
}

func memberModels(channel Channel, entry *codexEntry) []string {
	models := modelList(channel.Models)
	if entry.Models == nil {
		return models
	}
	allowed := make(map[string]bool, len(entry.Models))
	for _, id := range entry.Models {
		allowed[id] = true
	}
	return filterModelIDs(models, allowed)
}

// Retain the channel's configured order.
func filterModelIDs(models []string, allowed map[string]bool) []string {
	selected := make([]string, 0, len(models))
	for _, id := range models {
		if allowed[id] {
			selected = append(selected, id)
		}
	}
	return selected
}

func (w *ConfigWriter) syncCodexCredentials(channels []Channel) error {
	if strings.TrimSpace(w.authDir) == "" {
		return nil
	}
	if err := os.MkdirAll(w.authDir, 0o700); err != nil {
		return err
	}
	if err := os.Chmod(w.authDir, 0o700); err != nil {
		return err
	}
	wanted := make(map[string]struct{})
	for _, channel := range channels {
		if channel.Type != codexChannelType {
			continue
		}
		credentials, err := channelCodexEntries(channel)
		if err != nil {
			return fmt.Errorf("channel %d has invalid Codex credentials: %w", channel.ID, err)
		}
		// Never send credentials to a legacy plaintext endpoint. Leave the
		// channel editable so an administrator can correct its URL.
		base := strings.TrimRight(strings.TrimSpace(channel.BaseURL), "/")
		invalidURL := base != "" && validateCodexURL(base) != nil
		for index, credential := range credentials {
			name := codexChannelAuthID(channel.ID, credential, index)
			wanted[name] = struct{}{}
			path := filepath.Join(w.authDir, name)
			original, err := json.Marshal(credential.CodexTokenStorage)
			if err != nil {
				return err
			}
			source := fmt.Sprintf("%x", sha256.Sum256(original))
			current, err := codexCredentialForSync(path, channel.ID, &credential.CodexTokenStorage, source)
			if err != nil {
				return err
			}
			models := memberModels(channel, credential)
			metadata := map[string]any{
				"sunapi_ref":               credential.Ref,
				"sunapi_channel_id":        channel.ID,
				"sunapi_credential_source": source,
				"sunapi_group":             normalizeGroupName(channel.Group),
				"sunapi_models":            strings.Join(models, ","),
				"priority":                 channel.Priority,
				"weight":                   max(1, channel.Weight),
				"disabled":                 !channel.Enabled || credential.Disabled || invalidURL,
			}
			if base != "" && !invalidURL {
				metadata["sunapi_base_url"] = base
			}
			if strings.TrimSpace(channel.Name) != "" {
				metadata["label"] = strings.TrimSpace(channel.Name)
			}
			raw, err := marshalCodexCredential(current, metadata)
			if err != nil {
				return fmt.Errorf("marshal channel %d Codex credential: %w", channel.ID, err)
			}
			if err := writePrivateFile(path, raw); err != nil {
				return err
			}
		}
	}
	entries, err := os.ReadDir(w.authDir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasPrefix(entry.Name(), "sunapi-channel-") || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		if _, exists := wanted[entry.Name()]; exists {
			continue
		}
		path := filepath.Join(w.authDir, entry.Name())
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		var marker struct {
			ChannelID int64 `json:"sunapi_channel_id"`
		}
		if err := json.Unmarshal(data, &marker); err != nil || marker.ChannelID <= 0 {
			continue
		}
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

func marshalCodexCredential(credential *codexauth.CodexTokenStorage, metadata map[string]any) ([]byte, error) {
	raw, err := json.Marshal(credential)
	if err != nil {
		return nil, err
	}
	var fields map[string]any
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, err
	}
	for key, value := range metadata {
		fields[key] = value
	}
	return json.Marshal(fields)
}

func parseCodexCredentialEntries(raw string) ([]*codexEntry, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, fmt.Errorf("credential is empty")
	}
	var list []json.RawMessage
	if json.Valid([]byte(raw)) {
		if strings.HasPrefix(raw, "[") {
			if err := json.Unmarshal([]byte(raw), &list); err != nil {
				return nil, err
			}
		} else {
			list = []json.RawMessage{json.RawMessage(raw)}
		}
	} else if strings.Contains(raw, "\n") {
		for _, line := range strings.Split(raw, "\n") {
			line = strings.TrimSpace(line)
			if line != "" {
				list = append(list, json.RawMessage(line))
			}
		}
	} else {
		list = []json.RawMessage{json.RawMessage(raw)}
	}
	if len(list) == 0 || len(list) > 500 {
		return nil, fmt.Errorf("credential list size is invalid")
	}
	credentials := make([]*codexEntry, 0, len(list))
	for _, item := range list {
		var credential codexEntry
		if err := json.Unmarshal(item, &credential); err != nil {
			return nil, err
		}
		if strings.TrimSpace(credential.Type) != "" && !strings.EqualFold(strings.TrimSpace(credential.Type), "codex") {
			return nil, fmt.Errorf("credential type must be codex")
		}
		if credential.Ref != "" {
			if raw, err := hex.DecodeString(credential.Ref); err != nil || len(raw) != 8 || credential.Ref != strings.ToLower(credential.Ref) {
				return nil, fmt.Errorf("invalid Codex account reference")
			}
		}
		if strings.TrimSpace(credential.AccessToken) == "" || strings.TrimSpace(credential.AccountID) == "" {
			return nil, fmt.Errorf("Codex credential %d must include access_token and account_id", len(credentials)+1)
		}
		credential.Type = "codex"
		credentials = append(credentials, &credential)
	}
	return credentials, nil
}

func writePrivateFile(path string, data []byte) error {
	if runtime.GOOS == "windows" {
		if err := os.WriteFile(path, data, 0o600); err != nil {
			return err
		}
		return os.Chmod(path, 0o600)
	}
	temporary, err := os.CreateTemp(filepath.Dir(path), ".sunapi-credential-*.tmp")
	if err != nil {
		return err
	}
	temporaryName := temporary.Name()
	defer func() { _ = os.Remove(temporaryName) }()
	if err := temporary.Chmod(0o600); err != nil {
		_ = temporary.Close()
		return err
	}
	if _, err := temporary.Write(data); err != nil {
		_ = temporary.Close()
		return err
	}
	if err := temporary.Sync(); err != nil {
		_ = temporary.Close()
		return err
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	if err := os.Rename(temporaryName, path); err != nil {
		return err
	}
	return os.Chmod(path, 0o600)
}
