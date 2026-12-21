package sunapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

func TestAdminAuthProtectsManagementRoutes(t *testing.T) {
	gin.SetMode(gin.TestMode)

	store, err := OpenStore(filepath.Join(t.TempDir(), "sunapi.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	engine := gin.New()
	RegisterRoutes(engine, store, nil, nil)

	response := performJSON(engine, http.MethodGet, "/api/dashboard", nil, "")
	if response.Code != http.StatusPreconditionRequired {
		t.Fatalf("dashboard before setup status = %d, want %d", response.Code, http.StatusPreconditionRequired)
	}

	setup := performJSON(engine, http.MethodPost, "/api/auth/setup", adminCredentialsPayload{
		Username: "admin",
		Password: "password12345",
	}, "")
	if setup.Code != http.StatusOK {
		t.Fatalf("setup status = %d, body = %s", setup.Code, setup.Body.String())
	}
	sessionCookie := setup.Result().Cookies()[0]

	response = performJSON(engine, http.MethodGet, "/api/dashboard", nil, sessionCookie.String())
	if response.Code != http.StatusOK {
		t.Fatalf("dashboard after setup status = %d, body = %s", response.Code, response.Body.String())
	}

	logout := performJSON(engine, http.MethodPost, "/api/auth/logout", nil, sessionCookie.String())
	if logout.Code != http.StatusOK {
		t.Fatalf("logout status = %d, body = %s", logout.Code, logout.Body.String())
	}

	response = performJSON(engine, http.MethodGet, "/api/dashboard", nil, sessionCookie.String())
	if response.Code != http.StatusUnauthorized {
		t.Fatalf("dashboard after logout status = %d, want %d", response.Code, http.StatusUnauthorized)
	}
}

func TestAdminPasswordCanBeChanged(t *testing.T) {
	gin.SetMode(gin.TestMode)

	store, err := OpenStore(filepath.Join(t.TempDir(), "sunapi.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	engine := gin.New()
	RegisterRoutes(engine, store, nil, nil)

	setup := performJSON(engine, http.MethodPost, "/api/auth/setup", adminCredentialsPayload{
		Username: "admin",
		Password: "password12345",
	}, "")
	if setup.Code != http.StatusOK {
		t.Fatalf("setup status = %d, body = %s", setup.Code, setup.Body.String())
	}
	sessionCookie := setup.Result().Cookies()[0]

	change := performJSON(engine, http.MethodPost, "/api/auth/password", adminPasswordUpdatePayload{
		CurrentPassword: "password12345",
		NewPassword:     "password45678",
	}, sessionCookie.String())
	if change.Code != http.StatusOK {
		t.Fatalf("change password status = %d, body = %s", change.Code, change.Body.String())
	}

	oldLogin := performJSON(engine, http.MethodPost, "/api/auth/login", adminCredentialsPayload{
		Username: "admin",
		Password: "password12345",
	}, "")
	if oldLogin.Code != http.StatusUnauthorized {
		t.Fatalf("old password login status = %d, want %d", oldLogin.Code, http.StatusUnauthorized)
	}

	newLogin := performJSON(engine, http.MethodPost, "/api/auth/login", adminCredentialsPayload{
		Username: "admin",
		Password: "password45678",
	}, "")
	if newLogin.Code != http.StatusOK {
		t.Fatalf("new password login status = %d, body = %s", newLogin.Code, newLogin.Body.String())
	}
}

func performJSON(engine http.Handler, method, target string, body any, cookie string) *httptest.ResponseRecorder {
	var reader *bytes.Reader
	if body == nil {
		reader = bytes.NewReader(nil)
	} else {
		data, _ := json.Marshal(body)
		reader = bytes.NewReader(data)
	}
	request := httptest.NewRequest(method, target, reader)
	request.RemoteAddr = "127.0.0.1:12345"
	request.Header.Set("Content-Type", "application/json")
	if cookie != "" {
		request.Header.Set("Cookie", cookie)
	}
	response := httptest.NewRecorder()
	engine.ServeHTTP(response, request)
	return response
}

func TestAdminSetupRequiresLoopbackOrConfiguredToken(t *testing.T) {
	gin.SetMode(gin.TestMode)
	store, err := OpenStore(filepath.Join(t.TempDir(), "sunapi.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	engine := gin.New()
	RegisterRoutes(engine, store, nil, nil)

	request := httptest.NewRequest(http.MethodPost, "/api/auth/setup", bytes.NewBufferString(`{"username":"admin","password":"password12345"}`))
	request.RemoteAddr = "198.51.100.20:32100"
	request.Header.Set("X-Forwarded-For", "127.0.0.1")
	response := httptest.NewRecorder()
	engine.ServeHTTP(response, request)
	if response.Code != http.StatusForbidden {
		t.Fatalf("remote setup without token status = %d, want %d", response.Code, http.StatusForbidden)
	}

	t.Setenv("SUNAPI_SETUP_TOKEN", "local-test-secret")
	request = httptest.NewRequest(http.MethodPost, "/api/auth/setup", bytes.NewBufferString(`{"username":"admin","password":"password12345","setup_token":"local-test-secret"}`))
	request.RemoteAddr = "198.51.100.20:32100"
	response = httptest.NewRecorder()
	engine.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("remote setup with token status = %d, body = %s", response.Code, response.Body.String())
	}
}

func TestAdminSetupRejectsOversizedBody(t *testing.T) {
	gin.SetMode(gin.TestMode)
	store, err := OpenStore(filepath.Join(t.TempDir(), "sunapi.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	engine := gin.New()
	RegisterRoutes(engine, store, nil, nil)

	body := `{"password":"` + strings.Repeat("a", (64<<10)+1) + `"}`
	request := httptest.NewRequest(http.MethodPost, "/api/auth/setup", strings.NewReader(body))
	request.RemoteAddr = "127.0.0.1:12345"
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	engine.ServeHTTP(response, request)
	if response.Code != http.StatusBadRequest {
		t.Fatalf("oversized setup body status = %d, want %d", response.Code, http.StatusBadRequest)
	}
}

func TestAdminLoginRateLimit(t *testing.T) {
	gin.SetMode(gin.TestMode)
	store, err := OpenStore(filepath.Join(t.TempDir(), "sunapi.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	engine := gin.New()
	RegisterRoutes(engine, store, nil, nil)
	setup := performJSON(engine, http.MethodPost, "/api/auth/setup", adminCredentialsPayload{Username: "admin", Password: "password12345"}, "")
	if setup.Code != http.StatusOK {
		t.Fatalf("setup status = %d, body = %s", setup.Code, setup.Body.String())
	}
	clearLoginFailures("127.0.0.1")
	for attempt := 0; attempt < loginFailureLimit; attempt++ {
		response := performJSON(engine, http.MethodPost, "/api/auth/login", adminCredentialsPayload{Username: "admin", Password: "wrong-password"}, "")
		if response.Code != http.StatusUnauthorized {
			t.Fatalf("failed login %d status = %d, want %d", attempt+1, response.Code, http.StatusUnauthorized)
		}
	}
	response := performJSON(engine, http.MethodPost, "/api/auth/login", adminCredentialsPayload{Username: "admin", Password: "wrong-password"}, "")
	if response.Code != http.StatusTooManyRequests {
		t.Fatalf("blocked login status = %d, want %d", response.Code, http.StatusTooManyRequests)
	}
	clearLoginFailures("127.0.0.1")
}

func TestLoginFailureTrackerBoundsPeerEntries(t *testing.T) {
	loginFailures.Lock()
	loginFailures.byPeer = make(map[string][]time.Time)
	loginFailures.Unlock()
	t.Cleanup(func() {
		loginFailures.Lock()
		loginFailures.byPeer = make(map[string][]time.Time)
		loginFailures.Unlock()
	})

	now := time.Now()
	for i := 0; i < loginFailurePeerLimit+100; i++ {
		recordLoginFailure("test-peer-"+strconv.Itoa(i), now)
	}
	loginFailures.Lock()
	defer loginFailures.Unlock()
	if len(loginFailures.byPeer) > loginFailurePeerLimit {
		t.Fatalf("tracked login peers = %d, want at most %d", len(loginFailures.byPeer), loginFailurePeerLimit)
	}
}

func TestCodexOAuthRoutesRequireAdminAndStartPKCEFlow(t *testing.T) {
	gin.SetMode(gin.TestMode)
	store, err := OpenStore(filepath.Join(t.TempDir(), "sunapi.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	engine := gin.New()
	RegisterRoutes(engine, store, nil, nil)

	response := performJSON(engine, http.MethodPost, "/api/channel/codex/oauth/start", map[string]string{}, "")
	if response.Code != http.StatusPreconditionRequired {
		t.Fatalf("OAuth start before admin setup status = %d", response.Code)
	}
	setup := performJSON(engine, http.MethodPost, "/api/auth/setup", adminCredentialsPayload{Username: "admin", Password: "password12345"}, "")
	if setup.Code != http.StatusOK {
		t.Fatalf("setup status = %d, body = %s", setup.Code, setup.Body.String())
	}
	cookie := setup.Result().Cookies()[0].String()
	response = performJSON(engine, http.MethodPost, "/api/channel/codex/oauth/start", map[string]string{}, cookie)
	if response.Code != http.StatusOK {
		t.Fatalf("OAuth start status = %d, body = %s", response.Code, response.Body.String())
	}
	var result struct {
		Data struct {
			AuthorizeURL string `json:"authorize_url"`
		} `json:"data"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	authorizeURL, err := url.Parse(result.Data.AuthorizeURL)
	if err != nil {
		t.Fatal(err)
	}
	if authorizeURL.Host != "auth.openai.com" || authorizeURL.Query().Get("code_challenge_method") != "S256" {
		t.Fatalf("authorization URL does not contain the expected OAuth host and PKCE method: %s", result.Data.AuthorizeURL)
	}
}
