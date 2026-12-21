package sunapi

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/registry"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/runtime/executor"
	_ "github.com/router-for-me/CLIProxyAPI/v8/internal/translator"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	"github.com/tidwall/gjson"
)

type codexTestTransport func(*http.Request) (*http.Response, error)

func (transport codexTestTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return transport(req)
}

func (transport codexTestTransport) RoundTripperFor(*coreauth.Auth) http.RoundTripper {
	return transport
}

func TestCodexChannelUsesCPARuntimeAndDefaultEndpoint(t *testing.T) {
	store, err := OpenStore(filepath.Join(t.TempDir(), "sunapi.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	channel, err := store.CreateChannel(t.Context(), ChannelPayload{
		Type: codexChannelType, Name: "Codex", Enabled: true,
		APIKey: `{"type":"codex","access_token":"saved","account_id":"test-account"}`,
		Models: "gpt-6.1-sol,gpt-5.4-mini,interrupted",
	})
	if err != nil {
		t.Fatal(err)
	}
	manager := coreauth.NewManager(nil, nil, nil)
	cfg, err := NewConfigWriter(store, "", "").Build(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	manager.RegisterExecutor(executor.NewCodexAutoExecutor(cfg))
	reg := registry.GetGlobalRegistry()
	register := func(id, token string) {
		t.Helper()
		reg.RegisterClient(id, "codex", []*registry.ModelInfo{{ID: "gpt-6.1-sol"}, {ID: "gpt-5.4-mini"}, {ID: "interrupted"}})
		t.Cleanup(func() { reg.UnregisterClient(id) })
		_, err := manager.Register(t.Context(), &coreauth.Auth{
			ID: id, Provider: "codex", Status: coreauth.StatusActive,
			Metadata: map[string]any{"account_id": "test-account", "access_token": token},
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	register("other-channel", "wrong-channel")
	if _, err := testLocalChannel(t.Context(), store, manager, channel.ID, channelTestOptions{}); err == nil || !strings.Contains(err.Error(), "has not been loaded") {
		t.Fatalf("absent account should fail locally, got %v", err)
	}
	channel, err = store.GetChannel(t.Context(), channel.ID, true)
	if err != nil {
		t.Fatal(err)
	}
	account, err := firstCodexChannelAccount(channel, "")
	if err != nil {
		t.Fatal(err)
	}
	register(codexChannelAuthID(channel.ID, account, 0), "live")
	var calls []string
	manager.SetRoundTripperProvider(codexTestTransport(func(req *http.Request) (*http.Response, error) {
		if req.URL.String() != "https://chatgpt.com/backend-api/codex/responses" || req.Method != http.MethodPost {
			t.Errorf("unexpected Codex request %s %s", req.Method, req.URL)
		}
		if req.UserAgent() != codexChannelUserAgent {
			t.Errorf("unexpected client version for channel test: %s", req.UserAgent())
		}
		if req.Header.Get("Authorization") != "Bearer live" || req.Header.Get("Chatgpt-Account-Id") != "test-account" {
			t.Error("expected fresh credentials for the selected channel")
		}
		raw, err := io.ReadAll(req.Body)
		if err != nil {
			return nil, err
		}
		body := gjson.ParseBytes(raw)
		if !body.Get("stream").Bool() || body.Get("store").Type != gjson.False || !body.Get("instructions").Exists() || !body.Get("input").IsArray() {
			t.Error("missing CPA Codex request translation")
		}
		model := body.Get("model").String()
		calls = append(calls, model)
		status := http.StatusOK
		result := "data: " + `{"type":"response.completed","response":{"id":"resp_test","status":"completed","output":[]}}` + "\n\n"
		switch model {
		case "gpt-6.1-sol":
			status = http.StatusBadRequest
			result = `{"detail":"not supported","error":{"code":"model_not_found","subreason":"model_not_in_accessible_catalog","type":"invalid_request_error","message":"unsupported"}}`
		case "interrupted":
			result = "data: " + `{"type":"response.failed","response":{"error":{"message":"failed"}}}` + "\n\n"
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(result)), Header: make(http.Header)}, nil
	}))
	engine := gin.New()
	RegisterRoutes(engine, store, nil, manager)
	setup := performJSON(engine, http.MethodPost, "/api/auth/setup", adminCredentialsPayload{Username: "admin", Password: "password12345"}, "")
	if setup.Code != http.StatusOK {
		t.Fatalf("setup status %d", setup.Code)
	}
	cookie := setup.Result().Cookies()[0].String()
	test := func(model string) gjson.Result {
		t.Helper()
		response := performJSON(engine, http.MethodGet, "/api/channel/test/"+strconv.FormatInt(channel.ID, 10)+"?model="+model, nil, cookie)
		if response.Code != http.StatusOK {
			t.Fatalf("test status %d", response.Code)
		}
		return gjson.ParseBytes(response.Body.Bytes())
	}
	if failure := test("gpt-6.1-sol"); failure.Get("success").Bool() || failure.Get("error_code").String() != "model_not_in_accessible_catalog" {
		t.Fatalf("expected model access error, got %s", failure.Raw)
	}
	if success := test("gpt-5.4-mini"); !success.Get("success").Bool() {
		t.Fatalf("expected successful account test, got %s", success.Raw)
	}
	if failure := test("interrupted"); failure.Get("success").Bool() {
		t.Fatal("a failed stream was accepted as successful")
	}
	if !slices.Equal(calls, []string{"gpt-6.1-sol", "gpt-5.4-mini", "interrupted"}) {
		t.Fatalf("unexpected model requests: %v", calls)
	}
}

func TestFetchCodexAccountModels(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/codex/models" || r.URL.Query().Get("client_version") != codexChannelClientVersion ||
			r.Header.Get("Originator") != "codex_cli_rs" || r.UserAgent() != codexChannelUserAgent || r.Method != http.MethodGet {
			t.Errorf("unexpected model lookup %s %s", r.Method, r.URL)
		}
		if r.Header.Get("Authorization") != "Bearer live" || r.Header.Get("Chatgpt-Account-Id") != "acct" {
			t.Error("expected only access token and account ID")
		}
		_, _ = io.WriteString(w, `{"models":[
			{"slug":"model-a","visibility":"list","available_in_plans":["free"]},
			{"slug":"internal","visibility":"hide"},
			{"slug":"chatgpt-only","visibility":"list","supported_in_api":false},
			{"slug":"other-plan","available_in_plans":["plus"]},
			{"slug":"model-a"},{"slug":"model-b","id":"ignored","display_name":"Display B"},
			{"id":"model-c","visibility":" LIST "},{"slug":"bad,id"},{"slug":"review","visibility":"none"}
		]}`)
	}))
	defer server.Close()
	idToken := "test." + base64.RawURLEncoding.EncodeToString([]byte(`{"https://api.openai.com/auth":{"chatgpt_plan_type":"free"}}`)) + ".test"
	creds, _ := json.Marshal([]map[string]string{{"account_id": "acct", "access_token": "live", "id_token": idToken, "refresh_token": "never-send"}})
	payload := ChannelMetadataPayload{Type: codexChannelType, BaseURL: server.URL + "/codex", APIKey: string(creds)}
	discovery, err := fetchChannelModels(t.Context(), payload)
	models := discovery.Models
	if err != nil || !slices.Equal(models, []string{"model-a", "chatgpt-only", "other-plan", "model-b", "model-c"}) {
		t.Fatalf("model catalog = %v, err = %v", models, err)
	}
	if len(discovery.Accounts) != 1 || discovery.Accounts[0].Plan != "free" || discovery.Accounts[0].Total != 9 ||
		discovery.Accounts[0].Hidden != 2 || discovery.Accounts[0].Invalid != 1 || discovery.Accounts[0].Selectable != 5 {
		t.Fatalf("unexpected catalog diagnostics: %+v", discovery.Accounts)
	}
	if meta := syncChannelMetadata(t.Context(), payload); meta.Source != "upstream" || !slices.Equal(meta.Models, models) {
		t.Fatalf("metadata: %+v", meta)
	}
	channel := Channel{ID: 8, Type: codexChannelType, Enabled: true,
		APIKey: `{"account_id":"acct","access_token":"saved"}`, Models: "unchanged"}
	account, err := firstCodexChannelAccount(channel, "")
	if err != nil {
		t.Fatal(err)
	}
	manager := coreauth.NewManager(nil, nil, nil)
	_, err = manager.Register(t.Context(), &coreauth.Auth{
		ID: codexChannelAuthID(channel.ID, account, 0), Provider: "codex",
		Attributes: map[string]string{"base_url": server.URL + "/codex"},
		Metadata:   map[string]any{"account_id": "acct", "access_token": "live", "id_token": idToken},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := fetchSavedChannelModels(t.Context(), manager, channel); err != nil || !slices.Equal(got.Models, models) {
		t.Fatalf("saved account catalog = %v, err = %v", got, err)
	}
	payload.APIKey = "bad input"
	if meta := syncChannelMetadata(t.Context(), payload); meta.Source != "unavailable" || len(meta.Models) > 0 {
		t.Fatalf("unexpected presets: %+v", meta)
	}
}

func TestCodexModelDiscoveryResponses(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/chatgpt/models":
			_, _ = io.WriteString(w, `{"models":[{"slug":"account-model","visibility":"list","supported_in_api":false,"available_in_plans":["business"]}]}`)
		case "/empty/models":
			_, _ = io.WriteString(w, `{"models":[]}`)
		case "/filtered/models":
			_, _ = io.WriteString(w, `{"models":[{"slug":"private","visibility":"hide"},{"display_name":"private"},{"slug":"bad,id"}]}`)
		case "/invalid/models":
			_, _ = io.WriteString(w, `{"models":null}`)
		case "/unauthorized/models":
			http.Error(w, "private", http.StatusUnauthorized)
		default:
			http.Error(w, "private", http.StatusForbidden)
		}
	}))
	defer server.Close()
	store, err := OpenStore(filepath.Join(t.TempDir(), "sunapi.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	engine := gin.New()
	RegisterRoutes(engine, store, nil, nil)
	setup := performJSON(engine, http.MethodPost, "/api/auth/setup", adminCredentialsPayload{Username: "admin", Password: "password12345"}, "")
	if setup.Code != http.StatusOK {
		t.Fatalf("setup status %d", setup.Code)
	}
	cookie := setup.Result().Cookies()[0].String()
	fetch := func(path string, wantStatus int) gjson.Result {
		t.Helper()
		resp := performJSON(engine, http.MethodPost, "/api/channel/fetch_models", gin.H{
			"type": codexChannelType, "base_url": server.URL + "/" + path,
			"key": `{"type":"codex","account_id":"acct","access_token":"private"}`,
		}, cookie)
		result := gjson.ParseBytes(resp.Body.Bytes())
		if resp.Code != wantStatus || result.Get("success").Bool() != (wantStatus == http.StatusOK) || strings.Contains(result.Raw, "private") {
			t.Fatalf("%s: unexpected response %d %s", path, resp.Code, result.Raw)
		}
		return result
	}
	if got := fetch("chatgpt", http.StatusOK); got.Get("data").Raw != `["account-model"]` || got.Get("local_models").Exists() {
		t.Fatalf("ChatGPT-only model was filtered: %s", got.Raw)
	}
	empty := fetch("empty", http.StatusBadRequest)
	if empty.Get("error_code").String() != "codex_catalog_empty" || empty.Get("data").Type != gjson.Null ||
		empty.Get("local_models").Exists() || empty.Get("catalog.0.total").Int() != 0 {
		t.Fatalf("unexpected empty catalog response: %s", empty.Raw)
	}
	filtered := fetch("filtered", http.StatusBadRequest)
	if filtered.Get("error_code").String() != "codex_catalog_filtered" || filtered.Get("total").Int() != 3 ||
		filtered.Get("hidden").Int() != 1 || filtered.Get("invalid").Int() != 2 || filtered.Get("local_models").Exists() {
		t.Fatalf("unexpected filtered catalog response: %s", filtered.Raw)
	}
	for path, want := range map[string]string{"unauthorized": "401", "forbidden": "403", "invalid": "invalid Codex model catalog"} {
		got := fetch(path, http.StatusBadRequest)
		if !strings.Contains(got.Get("message").String(), want) || got.Get("local_models").Exists() {
			t.Fatalf("%s should preserve the failure: %s", path, got.Raw)
		}
	}
}
