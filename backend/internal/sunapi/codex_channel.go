package sunapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	codexauth "github.com/router-for-me/CLIProxyAPI/v8/internal/auth/codex"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/translator"
	"github.com/tidwall/gjson"
)

const codexChannelClientVersion = codexauth.CatalogClientVersion
const codexChannelUserAgent = "SunAPI (Codex/" + codexChannelClientVersion + ")"

var errCodexModelUnavailable = errors.New("This model is unavailable for the current ChatGPT account. Fetch models for this channel and select a listed model.")

// Channel tests pin the first enabled member configured for the chosen model.
func firstCodexChannelAccount(channel Channel, model string) (*codexEntry, error) {
	entries, err := channelCodexEntries(channel)
	if err != nil {
		return nil, err
	}
	enabled := false
	for _, entry := range entries {
		if entry.Disabled {
			continue
		}
		enabled = true
		if model == "" || slices.Contains(memberModels(channel, entry), model) {
			return entry, nil
		}
	}
	if enabled {
		return nil, errCodexModelUnavailable
	}
	return nil, errors.New("no enabled Codex accounts")
}

func runtimeMember(manager *coreauth.Manager, channel Channel, account *codexEntry) (*coreauth.Auth, error) {
	if manager == nil {
		return nil, errors.New("Codex runtime is not initialized")
	}
	auth, found := manager.GetByID(codexChannelAuthID(channel.ID, account, 0))
	if !found || auth.Provider != "codex" || auth.Metadata["account_id"] != account.AccountID {
		return nil, errors.New("this channel's Codex account has not been loaded yet")
	}
	if !channel.Enabled || account.Disabled || auth.Disabled || auth.Status == coreauth.StatusDisabled {
		return nil, errors.New("this Codex channel or account is disabled")
	}
	return auth, nil
}

// Run a small chat request through the same scheduler, translator and executor
// as the playground. Pin the account so another channel cannot mask a failure.
func testCodexChannel(ctx context.Context, manager *coreauth.Manager, channel Channel, model string) error {
	entry, err := firstCodexChannelAccount(channel, model)
	if err != nil {
		return err
	}
	auth, err := runtimeMember(manager, channel, entry)
	if err != nil {
		return err
	}
	return testCodexMember(ctx, manager, auth, model)
}

func testCodexMember(ctx context.Context, manager *coreauth.Manager, auth *coreauth.Auth, model string) error {
	payload, err := json.Marshal(map[string]any{
		"model":    model,
		"messages": []map[string]string{{"role": "user", "content": "Reply with OK."}},
	})
	if err != nil {
		return err
	}
	_, err = manager.Execute(ctx, []string{"codex"}, executor.Request{Model: model, Payload: payload}, executor.Options{
		SourceFormat:    translator.FormatOpenAI,
		OriginalRequest: payload,
		Metadata:        map[string]any{executor.PinnedAuthMetadataKey: auth.ID, executor.RequestedModelMetadataKey: model},
	})
	if err == nil {
		return nil
	}
	if isCodexCatalogError(err.Error()) {
		return fmt.Errorf("%s: %w", model, errCodexModelUnavailable)
	}
	return err
}

func isCodexCatalogError(raw string) bool {
	response := gjson.Parse(raw)
	upstream := response.Get("error")
	if !upstream.IsObject() {
		upstream = response
	}
	return upstream.Get("subreason").String() == "model_not_in_accessible_catalog" ||
		upstream.Get("code").String() == "model_not_found"
}

// Keep the existing data array on the wire. Diagnostics contain counts and
// workspace hints only, never raw credentials, claims or upstream bodies.
type modelDiscovery struct {
	Models   []string
	Accounts []catalogInfo
}

type catalogInfo struct {
	Position          int    `json:"position"`
	Status            int    `json:"status"`
	Total             int    `json:"total"`
	Selectable        int    `json:"selectable"`
	Hidden            int    `json:"hidden"`
	Invalid           int    `json:"invalid"`
	Plan              string `json:"plan,omitempty"`
	WorkspaceSuffix   string `json:"workspace_suffix,omitempty"`
	WorkspaceMismatch bool   `json:"workspace_mismatch,omitempty"`
}

var (
	errEmptyCodexCatalog   = errors.New("Codex returned no selectable models for this account")
	errNoSharedCodexModels = errors.New("No common models across enabled accounts. Inspect each account in account management.")
	errCatalogRefresh      = errors.New("Codex credential refresh failed. Reauthorize the account in the intended workspace.")
)

// JWT claims are unverified hints, never an authorization or filtering rule.
// GetPlanType defaults to free even when no plan was supplied.
func (info *catalogInfo) describe(account *codexauth.CodexTokenStorage) {
	id := strings.TrimSpace(account.AccountID)
	if len(id) >= 8 {
		info.WorkspaceSuffix = id[len(id)-4:]
	}
	for _, token := range []string{account.AccessToken, account.IDToken} {
		claims, err := codexauth.ParseJWTToken(token)
		if err != nil || claims == nil {
			continue
		}
		if workspace := strings.TrimSpace(claims.GetAccountID()); workspace != "" && workspace != id {
			info.WorkspaceMismatch = true
		}
		if info.Plan == "" {
			info.Plan = strings.TrimSpace(claims.CodexAuthInfo.ChatgptPlanType)
		}
	}
	// CPA writes "free" as a default when a token has no plan claim.
	if info.Plan == "" && !strings.EqualFold(strings.TrimSpace(account.PlanType), codexauth.DefaultPlanType) {
		info.Plan = strings.TrimSpace(account.PlanType)
	}
	if len(info.Plan) > 48 || strings.Trim(info.Plan, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_-") != "" {
		info.Plan = ""
	}
}

func fetchRuntimeCodexModels(ctx context.Context, manager *coreauth.Manager, channel Channel, e *codexEntry, info *catalogInfo) ([]string, error) {
	auth, err := runtimeMember(manager, channel, e)
	if err != nil {
		return nil, err
	}
	// Match CPA's catalog utility for expiring saved credentials. Refresh
	// through the manager so CPA retains ownership of token rotation.
	refresh, _ := auth.Metadata["refresh_token"].(string)
	if exp, known := auth.OuterExpirationTime(); known && time.Until(exp) <= 30*time.Second && refresh != "" {
		auth, err = manager.ForceRefreshAuth(ctx, auth.ID)
		if err != nil || auth == nil || auth.Disabled || auth.Status == coreauth.StatusDisabled || auth.Metadata["account_id"] != e.AccountID {
			return nil, errCatalogRefresh
		}
	}
	accessToken, _ := auth.Metadata["access_token"].(string)
	idToken, _ := auth.Metadata["id_token"].(string)
	plan, _ := auth.Metadata["plan_type"].(string)
	baseURL := channelBaseURL(codexChannelType, auth.Attributes["base_url"])
	return fetchCodexCatalog(ctx, baseURL, &codexauth.CodexTokenStorage{
		AccessToken: accessToken, AccountID: e.AccountID, IDToken: idToken, PlanType: plan,
	}, info)
}

// Follow CPA's cmd/fetch_codex_models utility. The management registry alone
// only describes locally registered routes, not the upstream account catalog.
func fetchCodexCatalog(ctx context.Context, baseURL string, account *codexauth.CodexTokenStorage, info *catalogInfo) ([]string, error) {
	if strings.TrimSpace(account.AccessToken) == "" || strings.TrimSpace(account.AccountID) == "" {
		return nil, errors.New("Codex account is missing access credentials")
	}
	if err := validateCodexURL(baseURL); err != nil {
		return nil, err
	}
	info.describe(account)
	endpoint, err := url.JoinPath(baseURL, "models")
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	query := req.URL.Query()
	query.Set("client_version", codexChannelClientVersion)
	req.URL.RawQuery = query.Encode()
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(account.AccessToken))
	req.Header.Set("Chatgpt-Account-Id", strings.TrimSpace(account.AccountID))
	req.Header.Set("Originator", codexauth.CatalogOriginator)
	req.Header.Set("User-Agent", codexChannelUserAgent)
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	info.Status = resp.StatusCode
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("Codex model catalog returned HTTP %d", resp.StatusCode)
	}
	return decodeCodexCatalog(resp.Body, info)
}

func decodeCodexCatalog(body io.Reader, stats *catalogInfo) ([]string, error) {
	var catalog struct {
		Models []struct {
			Slug       string `json:"slug"`
			ID         string `json:"id"`
			Visibility string `json:"visibility"`
		} `json:"models"`
	}
	if err := json.NewDecoder(io.LimitReader(body, 8<<20)).Decode(&catalog); err != nil || catalog.Models == nil {
		return nil, errors.New("invalid Codex model catalog")
	}
	// Match the Codex ChatGPT picker. supported_in_api applies to API keys.
	// A cached ID token's plan is not authoritative for the live catalog.
	stats.Total = len(catalog.Models)
	models := make([]string, 0, len(catalog.Models))
	seen := make(map[string]bool, len(catalog.Models))
	for _, model := range catalog.Models {
		visibility := strings.TrimSpace(model.Visibility)
		if visibility != "" && !strings.EqualFold(visibility, "list") {
			stats.Hidden++
			continue
		}
		slug := strings.TrimSpace(model.Slug)
		if slug == "" {
			slug = strings.TrimSpace(model.ID)
		}
		if slug == "" || strings.ContainsAny(slug, ", \r\n\t") {
			stats.Invalid++
			continue
		}
		if !seen[slug] {
			seen[slug] = true
			models = append(models, slug)
		}
	}
	stats.Selectable = len(models)
	if len(models) == 0 {
		return nil, errEmptyCodexCatalog
	}
	return models, nil
}

// The channel picker offers only shared models. A partial failure must not
// silently publish a model that the missing member cannot serve.
func commonCodexCatalog(entries []*codexEntry, fetch func(*codexEntry, *catalogInfo) ([]string, error)) (modelDiscovery, error) {
	var discovery modelDiscovery
	var common []string
	for i, e := range entries {
		if e.Disabled {
			continue
		}
		info := catalogInfo{Position: i + 1}
		models, err := fetch(e, &info)
		discovery.Accounts = append(discovery.Accounts, info)
		if err != nil {
			if len(entries) == 1 {
				return discovery, err
			}
			return discovery, fmt.Errorf("Codex account %d: %w", i+1, err)
		}
		if common == nil {
			common = models
			continue
		}
		ids := make(map[string]bool, len(models))
		for _, id := range models {
			ids[id] = true
		}
		common = filterModelIDs(common, ids)
	}
	if common == nil {
		return discovery, errors.New("no enabled Codex accounts")
	}
	if len(common) == 0 {
		return discovery, errNoSharedCodexModels
	}
	discovery.Models = common
	return discovery, nil
}
