package sunapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	codexauth "github.com/router-for-me/CLIProxyAPI/v8/internal/auth/codex"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

const codexChannelType = 57

const codexOAuthStateTTL = 10 * time.Minute

type codexOAuthTarget struct {
	ChannelID int64  `json:"channel_id"`
	Ref       string `json:"account_ref"`
}

type codexOAuthAttempt struct {
	Target  codexOAuthTarget
	Pending *codexauth.CodexTokenStorage
	cleanup *time.Timer
	PKCE    *codexauth.PKCECodes
	Expires time.Time
}

type codexOAuthStartPayload struct {
	codexOAuthTarget
	Proxy string `json:"proxy"`
}

type codexOAuthCompletePayload struct {
	codexOAuthTarget
	Input string `json:"input"`
	Proxy string `json:"proxy"`
}

type codexRefreshTokenPayload struct {
	RefreshToken string `json:"refresh_token"`
	Proxy        string `json:"proxy"`
}

type codexCredentialResponse struct {
	Key         string `json:"key"`
	AccountID   string `json:"account_id"`
	Email       string `json:"email"`
	ExpiresAt   string `json:"expires_at"`
	LastRefresh string `json:"last_refresh"`
}

func RegisterCodexAccountRoutes(api *gin.RouterGroup, store *Store, writer *ConfigWriter, manager *coreauth.Manager) {
	api.POST("/channel/codex/oauth/start", func(c *gin.Context) {
		var payload codexOAuthStartPayload
		if !bindJSONLimit(c, &payload, 32<<10) {
			return
		}
		if _, err := codexProxyURL(payload.Proxy); err != nil {
			fail(c, http.StatusBadRequest, err)
			return
		}
		if payload.ChannelID < 0 || (payload.ChannelID == 0) != (payload.Ref == "") {
			fail(c, http.StatusBadRequest, errors.New("invalid Codex authorization target"))
			return
		}
		pkce, err := codexauth.GeneratePKCECodes()
		if err != nil {
			fail(c, http.StatusInternalServerError, errors.New("could not start Codex authorization"))
			return
		}
		state, err := randomSessionToken(32)
		if err != nil {
			fail(c, http.StatusInternalServerError, errors.New("could not start Codex authorization"))
			return
		}
		authorizeURL, err := codexauth.NewCodexAuthWithProxyURL(nil, "").GenerateAuthURL(state, pkce)
		if err != nil {
			fail(c, http.StatusInternalServerError, errors.New("could not start Codex authorization"))
			return
		}
		if !store.rememberCodexAttempt(state, codexOAuthAttempt{Target: payload.codexOAuthTarget, PKCE: pkce}) {
			fail(c, http.StatusTooManyRequests, errors.New("too many active Codex authorization attempts"))
			return
		}
		ok(c, gin.H{"authorize_url": authorizeURL})
	})

	api.POST("/channel/codex/oauth/complete", func(c *gin.Context) {
		var payload codexOAuthCompletePayload
		if !bindJSONLimit(c, &payload, 32<<10) {
			return
		}
		code, state, err := parseCodexCallback(payload.Input)
		if err != nil {
			fail(c, http.StatusBadRequest, err)
			return
		}
		attempt, okAttempt := takeCodexOAuthAttempt(store, state, time.Now())
		if !okAttempt || attempt.PKCE == nil || attempt.Target != payload.codexOAuthTarget {
			fail(c, http.StatusBadRequest, errors.New("Codex authorization state is invalid or expired. Start authorization again."))
			return
		}
		proxyURL, err := codexProxyURL(payload.Proxy)
		if err != nil {
			fail(c, http.StatusBadRequest, err)
			return
		}
		bundle, err := codexauth.NewCodexAuthWithProxyURL(nil, proxyURL).ExchangeCodeForTokens(c.Request.Context(), code, attempt.PKCE)
		if err != nil || bundle == nil || strings.TrimSpace(bundle.TokenData.AccessToken) == "" || strings.TrimSpace(bundle.TokenData.RefreshToken) == "" || strings.TrimSpace(bundle.TokenData.AccountID) == "" {
			fail(c, http.StatusBadGateway, errors.New("Codex authorization exchange failed"))
			return
		}
		if attempt.Target.ChannelID != 0 {
			// Keep credentials on the server until the operator confirms the workspace.
			pending := codexauth.NewCodexAuthWithProxyURL(nil, "").CreateTokenStorage(bundle)
			var info catalogInfo
			info.describe(pending)
			if info.WorkspaceMismatch {
				fail(c, http.StatusBadRequest, errors.New("Codex workspace mismatch. Sign in again."))
				return
			}
			ticket, err := randomSessionToken(32)
			if err != nil || !store.rememberCodexAttempt(ticket, codexOAuthAttempt{Target: attempt.Target, Pending: pending}) {
				fail(c, http.StatusServiceUnavailable, errors.New("could not prepare Codex authorization"))
				return
			}
			ok(c, gin.H{"ticket": ticket, "account_id": pending.AccountID, "email": pending.Email, "plan": info.Plan})
			return
		}
		ok(c, credentialResponseFromBundle(bundle))
	})

	api.POST("/channel/codex/oauth/refresh-token", func(c *gin.Context) {
		var payload codexRefreshTokenPayload
		if !bindJSONLimit(c, &payload, 32<<10) {
			return
		}
		if strings.TrimSpace(payload.RefreshToken) == "" || len(payload.RefreshToken) > 16384 {
			fail(c, http.StatusBadRequest, errors.New("a valid refresh token is required"))
			return
		}
		proxyURL, err := codexProxyURL(payload.Proxy)
		if err != nil {
			fail(c, http.StatusBadRequest, err)
			return
		}
		auth := codexauth.NewCodexAuthWithProxyURL(nil, proxyURL)
		tokenData, err := auth.RefreshTokens(c.Request.Context(), strings.TrimSpace(payload.RefreshToken))
		if err != nil || tokenData == nil || strings.TrimSpace(tokenData.AccessToken) == "" || strings.TrimSpace(tokenData.AccountID) == "" {
			fail(c, http.StatusBadGateway, errors.New("Codex refresh token verification failed"))
			return
		}
		bundle := &codexauth.CodexAuthBundle{TokenData: *tokenData, LastRefresh: time.Now().Format(time.RFC3339)}
		ok(c, credentialResponseFromBundle(bundle))
	})

	registerCodexPoolRoutes(api, store, writer, manager)
}

func codexProxyURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Hostname() == "" {
		return "", errors.New("proxy URL must be a valid http, https, or socks5 URL")
	}
	switch strings.ToLower(parsed.Scheme) {
	case "http", "https", "socks5", "socks5h":
		return parsed.String(), nil
	default:
		return "", errors.New("proxy URL must use http, https, or socks5")
	}
}

func parseCodexCallback(input string) (string, string, error) {
	input = strings.TrimSpace(input)
	if input == "" || len(input) > 8192 {
		return "", "", errors.New("callback URL is empty or too long")
	}
	query := input
	if parsed, err := url.Parse(input); err == nil && parsed.RawQuery != "" {
		query = parsed.RawQuery
	}
	values, err := url.ParseQuery(query)
	if err != nil {
		return "", "", errors.New("callback URL is invalid")
	}
	code := strings.TrimSpace(values.Get("code"))
	state := strings.TrimSpace(values.Get("state"))
	if values.Get("error") != "" {
		return "", "", errors.New("Codex authorization was declined")
	}
	if code == "" || state == "" || len(code) > 8192 || len(state) > 256 {
		return "", "", errors.New("callback URL must include code and state")
	}
	return code, state, nil
}

func (s *Store) rememberCodexAttempt(id string, attempt codexOAuthAttempt) bool {
	s.codexOAuthMu.Lock()
	defer s.codexOAuthMu.Unlock()
	if len(s.codexOAuthStates) >= 200 {
		return false
	}
	attempt.Expires = time.Now().Add(codexOAuthStateTTL)
	attempt.cleanup = time.AfterFunc(codexOAuthStateTTL, func() {
		s.codexOAuthMu.Lock()
		delete(s.codexOAuthStates, id)
		s.codexOAuthMu.Unlock()
	})
	s.codexOAuthStates[id] = attempt
	return true
}

func takeCodexOAuthAttempt(store *Store, state string, now time.Time) (codexOAuthAttempt, bool) {
	store.codexOAuthMu.Lock()
	defer store.codexOAuthMu.Unlock()
	attempt, exists := store.codexOAuthStates[state]
	delete(store.codexOAuthStates, state)
	if attempt.cleanup != nil {
		attempt.cleanup.Stop()
	}
	if !exists || !attempt.Expires.After(now) {
		return codexOAuthAttempt{}, false
	}
	return attempt, true
}

func credentialResponseFromBundle(bundle *codexauth.CodexAuthBundle) codexCredentialResponse {
	storage := codexauth.NewCodexAuthWithProxyURL(nil, "").CreateTokenStorage(bundle)
	data, _ := json.Marshal(storage)
	return codexCredentialResponse{
		Key: string(data), AccountID: bundle.TokenData.AccountID, Email: bundle.TokenData.Email,
		ExpiresAt: bundle.TokenData.Expire, LastRefresh: bundle.LastRefresh,
	}
}
