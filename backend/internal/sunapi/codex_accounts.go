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
)

const codexChannelType = 57

const codexOAuthStateTTL = 10 * time.Minute

type codexOAuthAttempt struct {
	PKCE    *codexauth.PKCECodes
	Expires time.Time
}

type codexOAuthStartPayload struct {
	Proxy string `json:"proxy"`
}

type codexOAuthCompletePayload struct {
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

func RegisterCodexAccountRoutes(api *gin.RouterGroup, store *Store, writer *ConfigWriter) {
	api.POST("/channel/codex/oauth/start", func(c *gin.Context) {
		var payload codexOAuthStartPayload
		if !bindJSONLimit(c, &payload, 32<<10) {
			return
		}
		if _, err := codexProxyURL(payload.Proxy); err != nil {
			fail(c, http.StatusBadRequest, err)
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
		store.codexOAuthMu.Lock()
		now := time.Now()
		for existing, attempt := range store.codexOAuthStates {
			if !attempt.Expires.After(now) {
				delete(store.codexOAuthStates, existing)
			}
		}
		if len(store.codexOAuthStates) >= 200 {
			store.codexOAuthMu.Unlock()
			fail(c, http.StatusTooManyRequests, errors.New("too many active Codex authorization attempts"))
			return
		}
		store.codexOAuthStates[state] = codexOAuthAttempt{PKCE: pkce, Expires: now.Add(codexOAuthStateTTL)}
		store.codexOAuthMu.Unlock()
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
		if !okAttempt {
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

	api.POST("/channel/:id/codex/refresh", func(c *gin.Context) {
		id, parsed := routeID(c)
		if !parsed {
			return
		}
		channel, err := store.GetChannel(c.Request.Context(), id, true)
		if err != nil {
			failCRUD(c, err)
			return
		}
		if channel.Type != codexChannelType {
			fail(c, http.StatusBadRequest, errors.New("channel is not a Codex OAuth account"))
			return
		}
		credentials, err := parseCodexCredentialEntries(channel.APIKey)
		if err != nil {
			fail(c, http.StatusBadRequest, errors.New("Codex channel credential is invalid"))
			return
		}
		var firstToken *codexauth.CodexTokenData
		refreshedCount := 0
		persistCredentials := func() error {
			var key []byte
			var marshalErr error
			if len(credentials) == 1 {
				key, marshalErr = json.Marshal(credentials[0])
			} else {
				key, marshalErr = json.Marshal(credentials)
			}
			if marshalErr != nil {
				return marshalErr
			}
			payload := channelPayloadFromChannel(channel)
			payload.APIKey = string(key)
			payload.Key = string(key)
			if _, updateErr := store.UpdateChannel(c.Request.Context(), id, payload); updateErr != nil {
				return updateErr
			}
			return refreshConfig(c.Request.Context(), writer)
		}
		for _, credential := range credentials {
			if strings.TrimSpace(credential.RefreshToken) == "" {
				fail(c, http.StatusBadRequest, errors.New("a Codex account is missing its refresh token"))
				return
			}
			tokenData, refreshErr := codexauth.NewCodexAuthWithProxyURL(nil, "").RefreshTokens(c.Request.Context(), credential.RefreshToken)
			if refreshErr != nil || tokenData == nil || strings.TrimSpace(tokenData.AccessToken) == "" || strings.TrimSpace(tokenData.AccountID) == "" {
				if refreshedCount > 0 {
					if persistErr := persistCredentials(); persistErr != nil {
						fail(c, http.StatusInternalServerError, errors.New("could not save partially refreshed Codex credentials"))
						return
					}
				}
				fail(c, http.StatusBadGateway, errors.New("Codex account refresh failed"))
				return
			}
			credential.IDToken = tokenData.IDToken
			credential.PlanType = tokenData.PlanType
			credential.AccessToken = tokenData.AccessToken
			credential.RefreshToken = tokenData.RefreshToken
			credential.AccountID = tokenData.AccountID
			credential.LastRefresh = time.Now().Format(time.RFC3339)
			credential.Email = tokenData.Email
			credential.Expire = tokenData.Expire
			credential.Type = "codex"
			refreshedCount++
			if firstToken == nil {
				firstToken = tokenData
			}
		}
		if err := persistCredentials(); err != nil {
			fail(c, http.StatusInternalServerError, errors.New("could not save refreshed Codex credential"))
			return
		}
		ok(c, gin.H{
			"expires_at": firstToken.Expire, "last_refresh": time.Now().Format(time.RFC3339),
			"account_id": firstToken.AccountID, "email": firstToken.Email,
			"channel_id": channel.ID, "channel_type": channel.Type, "channel_name": channel.Name,
		})
	})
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

func takeCodexOAuthAttempt(store *Store, state string, now time.Time) (codexOAuthAttempt, bool) {
	store.codexOAuthMu.Lock()
	defer store.codexOAuthMu.Unlock()
	attempt, exists := store.codexOAuthStates[state]
	delete(store.codexOAuthStates, state)
	if !exists || !attempt.Expires.After(now) || attempt.PKCE == nil {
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

func channelPayloadFromChannel(channel Channel) ChannelPayload {
	return ChannelPayload{
		Type: channel.Type, Name: channel.Name, Group: channel.Group, BaseURL: channel.BaseURL,
		APIKey: channel.APIKey, Key: channel.APIKey, Models: channel.Models, Enabled: channel.Enabled,
		InputPricePer1K: channel.InputPricePer1K, OutputPricePer1K: channel.OutputPricePer1K,
		Priority: channel.Priority, Weight: channel.Weight, TestModel: channel.TestModel,
		OpenAIOrganization: channel.OpenAIOrganization, ModelMapping: channel.ModelMapping,
		StatusCodeMapping: channel.StatusCodeMapping, AutoBan: channel.AutoBan, Tag: channel.Tag,
		Setting: channel.Setting, ParamOverride: channel.ParamOverride, HeaderOverride: channel.HeaderOverride,
		Other: channel.Other, OtherInfo: channel.OtherInfo, Settings: channel.Settings, Remark: channel.Remark,
	}
}
