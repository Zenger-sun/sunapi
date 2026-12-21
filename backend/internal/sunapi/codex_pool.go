package sunapi

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

type poolRequest struct {
	ChannelID int64  `json:"channel_id"`
	Action    string `json:"action"`
	Index     *int   `json:"key_index"`
	Ref       string `json:"account_ref"`
	Ticket    string `json:"ticket"`
	Key       string `json:"key"`
	Model     string `json:"model"`
	Page      int    `json:"page"`
	Size      int    `json:"page_size"`
	Status    int    `json:"status"`
}

func validateChannelConfig(p ChannelPayload) error {
	if p.Type != codexChannelType {
		return nil
	}
	if _, err := channelCodexEntries(Channel{APIKey: p.APIKey}); err != nil {
		return err
	}
	if len(modelList(p.Models)) == 0 {
		return errors.New("select a Codex model before saving")
	}
	return validateCodexURL(channelBaseURL(p.Type, p.BaseURL))
}

func validateCodexURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" ||
		(u.Scheme != "https" && !(u.Scheme == "http" && (u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1" || u.Hostname() == "::1"))) {
		return errors.New("Codex base URL must use HTTPS or local loopback HTTP")
	}
	return nil
}

func registerCodexPoolRoutes(api *gin.RouterGroup, store *Store, writer *ConfigWriter, manager *coreauth.Manager) {
	api.GET("/channel/:id/codex/usage", func(c *gin.Context) {
		id, valid := routeID(c)
		if !valid {
			return
		}
		ctx := c.Request.Context()
		channel, err := store.GetChannel(ctx, id, false)
		if err != nil {
			failCRUD(c, err)
			return
		}
		if channel.Type != codexChannelType {
			fail(c, 400, errors.New("not a Codex channel"))
			return
		}
		rows, err := store.accountUsage(ctx, id)
		if err != nil {
			fail(c, 500, err)
			return
		}
		ok(c, rows)
	})
	api.POST("/channel/:id/codex/refresh", func(c *gin.Context) {
		id, valid := routeID(c)
		if !valid {
			return
		}
		handlePool(c, store, writer, manager, poolRequest{ChannelID: id, Action: "refresh_all"})
	})
	api.POST("/channel/multi_key/manage", func(c *gin.Context) {
		var req poolRequest
		if bindJSONLimit(c, &req, 1<<20) {
			handlePool(c, store, writer, manager, req)
		}
	})
}

func handlePool(c *gin.Context, store *Store, writer *ConfigWriter, manager *coreauth.Manager, req poolRequest) {
	ctx := c.Request.Context()
	ch, err := store.GetChannel(ctx, req.ChannelID, true)
	if err != nil {
		failCRUD(c, err)
		return
	}
	if ch.Type != codexChannelType {
		fail(c, 400, errors.New("only Codex account pools are supported"))
		return
	}
	entries, err := channelCodexEntries(ch)
	if err != nil {
		fail(c, 400, err)
		return
	}
	if req.Action == "get_key_status" {
		ok(c, poolStatus(ch, entries, req))
		return
	}
	var entry *codexEntry
	var index int
	switch req.Action {
	case "add_key", "refresh_all":
	default:
		if req.Index == nil || *req.Index < 0 || *req.Index >= len(entries) {
			fail(c, 400, errors.New("invalid account index"))
			return
		}
		index = *req.Index
		entry = entries[index]
		if req.Ref == "" || req.Ref != entry.Ref {
			fail(c, 409, errors.New("account list changed, reload before making changes"))
			return
		}
	}
	var result any
	switch req.Action {
	case "test_key":
		auth, err := runtimeMember(manager, ch, entry)
		if err != nil {
			fail(c, 400, err)
			return
		}
		model := strings.TrimSpace(req.Model)
		if !slices.Contains(memberModels(ch, entry), model) {
			fail(c, 400, errCodexModelUnavailable)
			return
		}
		if err := testCodexMember(ctx, manager, auth, model); err != nil {
			fail(c, 502, err)
			return
		}
		ok(c, gin.H{"model": model})
		return
	case "sync_models":
		info := catalogInfo{Position: index + 1}
		models, err := fetchRuntimeCodexModels(ctx, manager, ch, entry, &info)
		if err != nil {
			writeModelDiscovery(c, modelDiscovery{Accounts: []catalogInfo{info}}, err)
			return
		}
		entry.Models = models
		result = models
	case "clear_models":
		entry.Models = nil
	case "refresh_all", "refresh_key":
		if manager == nil || !ch.Enabled {
			fail(c, 400, errors.New("enable this channel before refreshing"))
			return
		}
		refreshed := 0
		for i, e := range entries {
			if e.Disabled || (entry != nil && entry != e) {
				continue
			}
			a, err := manager.ForceRefreshAuth(ctx, codexChannelAuthID(ch.ID, e, i))
			if err != nil || a == nil {
				fail(c, 502, fmt.Errorf("account %d refresh failed, please reauthorize it", i+1))
				return
			}
			if refreshed == 0 {
				result = gin.H{
					"channel_id": ch.ID, "account_id": e.AccountID, "email": e.Email,
					"expires_at": a.Metadata["expired"], "last_refresh": a.Metadata["last_refresh"],
				}
			}
			refreshed++
		}
		if refreshed == 0 {
			fail(c, 400, errors.New("no enabled Codex accounts"))
			return
		}
		// CPA owns token rotation and persists the latest version to the managed file.
		ok(c, result)
		return
	case "enable_key", "disable_key":
		entry.Disabled = req.Action == "disable_key"
	case "delete_key":
		entries = slices.Delete(entries, index, index+1)
	case "add_key", "reauthorize_key", "add_workspace":
		var next *codexEntry
		if req.Ticket != "" || req.Action == "add_workspace" {
			attempt, found := takeCodexOAuthAttempt(store, req.Ticket, time.Now())
			if !found || attempt.Pending == nil || entry == nil || attempt.Target.ChannelID != ch.ID || attempt.Target.Ref != entry.Ref {
				fail(c, 400, errors.New("Codex authorization state is invalid or expired. Start authorization again."))
				return
			}
			next = &codexEntry{CodexTokenStorage: *attempt.Pending}
		} else {
			incoming, err := parseCodexCredentialEntries(req.Key)
			if err != nil || len(incoming) != 1 {
				fail(c, 400, errors.New("authorize exactly one Codex account"))
				return
			}
			next = incoming[0]
		}
		if entry != nil {
			sameWorkspace := next.AccountID == entry.AccountID
			if !strings.EqualFold(entry.Email, next.Email) || entry.Email == "" || sameWorkspace != (req.Action == "reauthorize_key") {
				fail(c, 400, errors.New("Check the account and workspace or add a new account."))
				return
			}
		}
		if req.Action == "reauthorize_key" {
			// Preserve the member reference, enabled state and model restrictions.
			entry.CodexTokenStorage = next.CodexTokenStorage
		} else {
			if err := appendMember(&entries, next); err != nil {
				fail(c, 409, err)
				return
			}
			entries[len(entries)-1].Disabled = req.Action == "add_workspace"
		}
	default:
		fail(c, 400, errors.New("unsupported account operation"))
		return
	}
	if len(entries) == 0 || len(entries) > 500 {
		fail(c, 400, errors.New("a channel must contain 1 to 500 accounts"))
		return
	}
	if err := store.savePool(ctx, ch, entries); err != nil {
		fail(c, http.StatusConflict, err)
		return
	}
	if err := refreshConfig(ctx, writer); err != nil {
		fail(c, 500, errors.New("account changes saved, runtime sync failed"))
		return
	}
	ok(c, result)
}

// Commit only the changed pool. A concurrent edit must not restore stale members.
func (s *Store) savePool(ctx context.Context, ch Channel, entries []*codexEntry) error {
	data, err := json.Marshal(entries)
	if err != nil {
		return err
	}
	res, err := s.db.ExecContext(ctx, `UPDATE channels SET api_key=?,updated_at=? WHERE id=? AND type=? AND api_key=?`, string(data), time.Now().Unix(), ch.ID, codexChannelType, ch.APIKey)
	if err != nil {
		return err
	}
	if count, err := res.RowsAffected(); err != nil || count != 1 {
		return errors.New("account list changed, reload and retry")
	}
	return nil
}

func poolStatus(channel Channel, entries []*codexEntry, req poolRequest) gin.H {
	size := req.Size
	if size < 1 || size > 500 {
		size = 50
	}
	keys := make([]gin.H, 0, len(entries))
	enabled := 0
	for i, e := range entries {
		status := 1
		if e.Disabled {
			status = 2
		} else {
			enabled++
		}
		if req.Status != 0 && req.Status != status {
			continue
		}
		label := e.Email
		if label == "" {
			label = e.AccountID
		}
		var info catalogInfo
		info.describe(&e.CodexTokenStorage)
		keys = append(keys, gin.H{
			"plan":  info.Plan,
			"index": i, "status": status, "key_preview": label,
			"account_id": e.AccountID, "account_ref": e.Ref, "email": e.Email,
			"models": e.Models, "active_models": memberModels(channel, e),
		})
	}
	pages := (len(keys) + size - 1) / size
	page := max(1, min(req.Page, pages))
	start := (page - 1) * size
	return gin.H{
		"keys": keys[start:min(start+size, len(keys))], "page": page, "page_size": size,
		"total": len(keys), "total_pages": pages, "enabled_count": enabled,
		"manual_disabled_count": len(entries) - enabled, "auto_disabled_count": 0,
	}
}

func appendMember(entries *[]*codexEntry, next *codexEntry) error {
	for _, e := range *entries {
		if e.AccountID == next.AccountID && strings.EqualFold(e.Email, next.Email) {
			return errors.New("account already present, use reauthorization")
		}
	}
	var id [8]byte
	rand.Read(id[:])
	*entries = append(*entries, &codexEntry{CodexTokenStorage: next.CodexTokenStorage, Ref: hex.EncodeToString(id[:])})
	return nil
}
