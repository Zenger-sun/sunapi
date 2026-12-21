package sunapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	codexauth "github.com/router-for-me/CLIProxyAPI/v8/internal/auth/codex"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/translator"
	"github.com/tidwall/gjson"
)

const codexChannelClientVersion = codexauth.CatalogClientVersion
const codexChannelUserAgent = "SunAPI (Codex/" + codexChannelClientVersion + ")"

var errCodexModelUnavailable = errors.New("This model is unavailable for the current ChatGPT account. Fetch models for this channel and select a listed model.")

// Keep discovery and the channel probe on the same account. Neither operation
// makes a claim about other members of a multi-account channel.
func firstCodexChannelAccount(raw string) (*codexauth.CodexTokenStorage, error) {
	entries, err := parseCodexCredentialEntries(raw)
	if err != nil || len(entries) == 0 {
		return nil, errors.New("invalid Codex account JSON")
	}
	account := entries[0]
	if strings.TrimSpace(account.AccessToken) == "" || strings.TrimSpace(account.AccountID) == "" {
		return nil, errors.New("Codex credential must include an access token and account ID")
	}
	return account, nil
}

func codexRuntimeAccount(manager *coreauth.Manager, channel Channel) (*coreauth.Auth, error) {
	account, err := firstCodexChannelAccount(channel.APIKey)
	if err != nil {
		return nil, err
	}
	if manager == nil {
		return nil, errors.New("Codex runtime is not initialized")
	}
	auth, found := manager.GetByID(codexChannelAuthID(channel.ID, account, 0))
	if !found || auth.Provider != "codex" || auth.Metadata["account_id"] != account.AccountID {
		return nil, errors.New("this channel's Codex account has not been loaded by CPA")
	}
	if !channel.Enabled || auth.Disabled || auth.Status == coreauth.StatusDisabled {
		return nil, errors.New("this Codex channel is disabled")
	}
	return auth, nil
}

// Run a small chat request through the same scheduler, translator and executor
// as the playground. Pin the account so another channel cannot mask a failure.
func testCodexChannel(ctx context.Context, manager *coreauth.Manager, channel Channel, model string) error {
	auth, err := codexRuntimeAccount(manager, channel)
	if err != nil {
		return err
	}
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

func fetchRuntimeCodexModels(ctx context.Context, auth *coreauth.Auth) ([]string, error) {
	accessToken, _ := auth.Metadata["access_token"].(string)
	accountID, _ := auth.Metadata["account_id"].(string)
	baseURL := strings.TrimRight(strings.TrimSpace(auth.Attributes["base_url"]), "/")
	if baseURL == "" {
		baseURL = defaultBaseURLForType(codexChannelType)
	}
	return fetchCodexCatalog(ctx, baseURL, &codexauth.CodexTokenStorage{
		AccessToken: accessToken, AccountID: accountID,
	})
}

func fetchCodexChannelModels(ctx context.Context, baseURL, raw string) ([]string, error) {
	account, err := firstCodexChannelAccount(raw)
	if err != nil {
		return nil, err
	}
	return fetchCodexCatalog(ctx, baseURL, account)
}

// Follow CPA's cmd/fetch_codex_models utility. The management registry alone
// only describes locally registered routes, not the upstream account catalog.
func fetchCodexCatalog(ctx context.Context, baseURL string, account *codexauth.CodexTokenStorage) ([]string, error) {
	if strings.TrimSpace(account.AccessToken) == "" || strings.TrimSpace(account.AccountID) == "" {
		return nil, errors.New("Codex account is missing access credentials")
	}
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
	req.Header.Set("Originator", "codex-tui")
	req.Header.Set("User-Agent", codexChannelUserAgent)
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("Codex model catalog returned %s", resp.Status)
	}
	return decodeCodexCatalog(resp.Body)
}

type codexCatalogError struct {
	total, hidden, invalid int
}

func (e *codexCatalogError) Error() string {
	if e.total == 0 {
		return "Codex returned an empty model catalog for this account."
	}
	return fmt.Sprintf("No selectable Codex models. Received %d entries, %d not listed, %d without a valid model ID.", e.total, e.hidden, e.invalid)
}

func decodeCodexCatalog(body io.Reader) ([]string, error) {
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
	stats := &codexCatalogError{total: len(catalog.Models)}
	models := make([]string, 0, len(catalog.Models))
	seen := make(map[string]bool, len(catalog.Models))
	for _, model := range catalog.Models {
		visibility := strings.TrimSpace(model.Visibility)
		if visibility != "" && !strings.EqualFold(visibility, "list") {
			stats.hidden++
			continue
		}
		slug := strings.TrimSpace(model.Slug)
		if slug == "" {
			slug = strings.TrimSpace(model.ID)
		}
		if slug == "" || strings.ContainsAny(slug, ", \r\n\t") {
			stats.invalid++
			continue
		}
		if !seen[slug] {
			seen[slug] = true
			models = append(models, slug)
		}
	}
	if len(models) == 0 {
		return nil, stats
	}
	return models, nil
}
