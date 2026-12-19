package sunapi

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"golang.org/x/crypto/bcrypt"
)

const (
	adminSessionCookieName = "sunapi_admin_session"
	adminSessionTTL        = 7 * 24 * time.Hour
	adminPasswordMinBytes  = 12
	adminPasswordMaxBytes  = 72
	loginFailureWindow     = 15 * time.Minute
	loginFailureLimit      = 5
	loginFailurePeerLimit  = 2048
)

var loginFailures = struct {
	sync.Mutex
	byPeer map[string][]time.Time
}{byPeer: make(map[string][]time.Time)}

type adminCredentialsPayload struct {
	Username   string `json:"username"`
	Password   string `json:"password"`
	SetupToken string `json:"setup_token"`
}

type adminPasswordUpdatePayload struct {
	CurrentPassword string `json:"current_password"`
	NewPassword     string `json:"new_password"`
}

func RegisterAuthRoutes(api *gin.RouterGroup, store *Store) {
	api.GET("/auth/status", func(c *gin.Context) {
		initialized, err := store.AdminInitialized(c.Request.Context())
		if err != nil {
			fail(c, http.StatusInternalServerError, err)
			return
		}
		user, authenticated, err := adminFromSession(c, store)
		if err != nil {
			fail(c, http.StatusInternalServerError, err)
			return
		}
		ok(c, gin.H{
			"initialized":          initialized,
			"authenticated":        initialized && authenticated,
			"setup_token_required": strings.TrimSpace(os.Getenv("SUNAPI_SETUP_TOKEN")) != "",
			"user":                 adminUserResponse(user, initialized && authenticated),
		})
	})

	api.GET("/auth/me", func(c *gin.Context) {
		initialized, err := store.AdminInitialized(c.Request.Context())
		if err != nil {
			fail(c, http.StatusInternalServerError, err)
			return
		}
		if !initialized {
			fail(c, http.StatusPreconditionRequired, errors.New("admin setup required"))
			return
		}
		user, authenticated, err := adminFromSession(c, store)
		if err != nil {
			fail(c, http.StatusInternalServerError, err)
			return
		}
		if !authenticated {
			fail(c, http.StatusUnauthorized, errors.New("admin login required"))
			return
		}
		ok(c, adminUserResponse(user, true))
	})

	api.POST("/auth/setup", func(c *gin.Context) {
		var payload adminCredentialsPayload
		if !bindJSONLimit(c, &payload, 64<<10) {
			return
		}
		if !setupRequestAllowed(c, payload.SetupToken) {
			fail(c, http.StatusForbidden, errors.New("first-time setup requires a local request or a valid SUNAPI_SETUP_TOKEN"))
			return
		}
		username, password, okPayload := validateAdminCredentials(payload, true)
		if !okPayload {
			fail(c, http.StatusBadRequest, errors.New("username and password are required; password must be 12 to 72 bytes"))
			return
		}
		passwordHash, err := hashAdminPassword(password)
		if err != nil {
			fail(c, http.StatusInternalServerError, err)
			return
		}
		user, err := store.CreateAdminUser(c.Request.Context(), username, passwordHash)
		if errors.Is(err, ErrAdminAlreadyInitialized) {
			fail(c, http.StatusConflict, err)
			return
		}
		if err != nil {
			fail(c, http.StatusInternalServerError, err)
			return
		}
		token, err := startAdminSession(c, store, user)
		if err != nil {
			fail(c, http.StatusInternalServerError, err)
			return
		}
		ok(c, adminLoginResponse(user, token))
	})

	api.POST("/auth/login", func(c *gin.Context) {
		peer := requestPeer(c.Request)
		if loginPeerBlocked(peer, time.Now()) {
			c.Header("Retry-After", "900")
			fail(c, http.StatusTooManyRequests, errors.New("too many login attempts; try again later"))
			return
		}
		initialized, err := store.AdminInitialized(c.Request.Context())
		if err != nil {
			fail(c, http.StatusInternalServerError, err)
			return
		}
		if !initialized {
			fail(c, http.StatusPreconditionRequired, errors.New("admin setup required"))
			return
		}

		var payload adminCredentialsPayload
		if !bindJSONLimit(c, &payload, 64<<10) {
			return
		}
		username, password, okPayload := validateAdminCredentials(payload, false)
		if !okPayload {
			fail(c, http.StatusBadRequest, errors.New("username and password are required"))
			return
		}

		user, err := store.AdminUserByUsername(c.Request.Context(), username)
		if errors.Is(err, sql.ErrNoRows) {
			recordLoginFailure(peer, time.Now())
			fail(c, http.StatusUnauthorized, errors.New("invalid username or password"))
			return
		}
		if err != nil {
			fail(c, http.StatusInternalServerError, err)
			return
		}
		if compareAdminPassword(user.PasswordHash, password) != nil {
			recordLoginFailure(peer, time.Now())
			fail(c, http.StatusUnauthorized, errors.New("invalid username or password"))
			return
		}
		token, err := startAdminSession(c, store, user)
		if err != nil {
			fail(c, http.StatusInternalServerError, err)
			return
		}
		clearLoginFailures(peer)
		ok(c, adminLoginResponse(user, token))
	})

	api.POST("/auth/logout", func(c *gin.Context) {
		deleted := map[string]struct{}{}
		if token, ok := adminSessionCookie(c); ok {
			_ = store.DeleteAdminSession(c.Request.Context(), token)
			deleted[token] = struct{}{}
		}
		if token, ok := adminBearerToken(c); ok {
			if _, exists := deleted[token]; !exists {
				_ = store.DeleteAdminSession(c.Request.Context(), token)
			}
		}
		clearAdminSessionCookie(c)
		ok(c, gin.H{})
	})

	api.POST("/auth/password", RequireAdmin(store), func(c *gin.Context) {
		var payload adminPasswordUpdatePayload
		if !bindJSONLimit(c, &payload, 64<<10) {
			return
		}
		currentPassword := payload.CurrentPassword
		newPassword := payload.NewPassword
		if strings.TrimSpace(currentPassword) == "" || len(newPassword) < adminPasswordMinBytes || len(newPassword) > adminPasswordMaxBytes {
			fail(c, http.StatusBadRequest, errors.New("current password is required; new password must be 12 to 72 bytes"))
			return
		}
		userValue, exists := c.Get("sunapi_admin_user")
		if !exists {
			fail(c, http.StatusUnauthorized, errors.New("admin login required"))
			return
		}
		user, okUser := userValue.(AdminUser)
		if !okUser {
			fail(c, http.StatusUnauthorized, errors.New("admin login required"))
			return
		}
		if compareAdminPassword(user.PasswordHash, currentPassword) != nil {
			fail(c, http.StatusUnauthorized, errors.New("invalid current password"))
			return
		}
		passwordHash, err := hashAdminPassword(newPassword)
		if err != nil {
			fail(c, http.StatusInternalServerError, err)
			return
		}
		updated, err := store.UpdateAdminPassword(c.Request.Context(), user.ID, passwordHash)
		if err != nil {
			fail(c, http.StatusInternalServerError, err)
			return
		}
		ok(c, adminUserResponse(updated, true))
	})
}

func RequireAdmin(store *Store) gin.HandlerFunc {
	return func(c *gin.Context) {
		initialized, err := store.AdminInitialized(c.Request.Context())
		if err != nil {
			fail(c, http.StatusInternalServerError, err)
			c.Abort()
			return
		}
		if !initialized {
			fail(c, http.StatusPreconditionRequired, errors.New("admin setup required"))
			c.Abort()
			return
		}

		user, authenticated, err := adminFromSession(c, store)
		if err != nil {
			fail(c, http.StatusInternalServerError, err)
			c.Abort()
			return
		}
		if !authenticated {
			fail(c, http.StatusUnauthorized, errors.New("admin login required"))
			c.Abort()
			return
		}
		c.Set("sunapi_admin_user", user)
		c.Next()
	}
}

func adminFromSession(c *gin.Context, store *Store) (AdminUser, bool, error) {
	if token, ok := adminSessionCookie(c); ok {
		user, authenticated, err := store.AdminUserBySession(c.Request.Context(), token)
		if err != nil || authenticated {
			return user, authenticated, err
		}
	}
	if token, ok := adminBearerToken(c); ok {
		return store.AdminUserBySession(c.Request.Context(), token)
	}
	return AdminUser{}, false, nil
}

func adminSessionCookie(c *gin.Context) (string, bool) {
	token, err := c.Cookie(adminSessionCookieName)
	if err != nil {
		return "", false
	}
	token = strings.TrimSpace(token)
	return token, token != ""
}

func adminBearerToken(c *gin.Context) (string, bool) {
	header := strings.TrimSpace(c.GetHeader("Authorization"))
	if header == "" {
		return "", false
	}
	prefix := "bearer "
	if !strings.HasPrefix(strings.ToLower(header), prefix) {
		return "", false
	}
	token := strings.TrimSpace(header[len(prefix):])
	return token, token != ""
}

func validateAdminCredentials(payload adminCredentialsPayload, setup bool) (string, string, bool) {
	password := payload.Password
	if len(password) == 0 || len(password) > adminPasswordMaxBytes {
		return "", "", false
	}
	if setup && len(password) < adminPasswordMinBytes {
		return "", "", false
	}
	return "admin", password, true
}

func setupRequestAllowed(c *gin.Context, suppliedToken string) bool {
	configuredToken := strings.TrimSpace(os.Getenv("SUNAPI_SETUP_TOKEN"))
	if configuredToken != "" {
		want := sha256.Sum256([]byte(configuredToken))
		got := sha256.Sum256([]byte(strings.TrimSpace(suppliedToken)))
		return subtle.ConstantTimeCompare(want[:], got[:]) == 1
	}
	return requestPeerIsLoopback(c.Request)
}

func requestPeer(request *http.Request) string {
	if request == nil {
		return "unknown"
	}
	host, _, err := net.SplitHostPort(strings.TrimSpace(request.RemoteAddr))
	if err != nil {
		host = strings.TrimSpace(request.RemoteAddr)
	}
	if ip := net.ParseIP(strings.Trim(host, "[]")); ip != nil {
		return ip.String()
	}
	return "unknown"
}

func requestPeerIsLoopback(request *http.Request) bool {
	ip := net.ParseIP(requestPeer(request))
	return ip != nil && ip.IsLoopback()
}

func loginPeerBlocked(peer string, now time.Time) bool {
	loginFailures.Lock()
	defer loginFailures.Unlock()
	valid := retainRecentFailures(loginFailures.byPeer[peer], now)
	loginFailures.byPeer[peer] = valid
	return len(valid) >= loginFailureLimit
}

func recordLoginFailure(peer string, now time.Time) {
	loginFailures.Lock()
	defer loginFailures.Unlock()
	valid := retainRecentFailures(loginFailures.byPeer[peer], now)
	loginFailures.byPeer[peer] = append(valid, now)
	for candidate, failures := range loginFailures.byPeer {
		if len(retainRecentFailures(failures, now)) == 0 {
			delete(loginFailures.byPeer, candidate)
		}
	}
	for len(loginFailures.byPeer) > loginFailurePeerLimit {
		oldestPeer := ""
		var oldestFailure time.Time
		for candidate, failures := range loginFailures.byPeer {
			if len(failures) == 0 {
				delete(loginFailures.byPeer, candidate)
				continue
			}
			if oldestPeer == "" || failures[0].Before(oldestFailure) {
				oldestPeer = candidate
				oldestFailure = failures[0]
			}
		}
		if oldestPeer == "" {
			break
		}
		delete(loginFailures.byPeer, oldestPeer)
	}
}

func clearLoginFailures(peer string) {
	loginFailures.Lock()
	delete(loginFailures.byPeer, peer)
	loginFailures.Unlock()
}

func retainRecentFailures(failures []time.Time, now time.Time) []time.Time {
	cutoff := now.Add(-loginFailureWindow)
	valid := failures[:0]
	for _, failedAt := range failures {
		if failedAt.After(cutoff) {
			valid = append(valid, failedAt)
		}
	}
	return valid
}

func hashAdminPassword(password string) (string, error) {
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return "", err
	}
	return string(hash), nil
}

func compareAdminPassword(passwordHash string, password string) error {
	return bcrypt.CompareHashAndPassword([]byte(passwordHash), []byte(password))
}

func startAdminSession(c *gin.Context, store *Store, user AdminUser) (string, error) {
	if err := store.DeleteExpiredAdminSessions(c.Request.Context()); err != nil {
		return "", err
	}
	token, err := randomSessionToken(32)
	if err != nil {
		return "", err
	}
	expires := time.Now().Add(adminSessionTTL)
	if err := store.CreateAdminSession(c.Request.Context(), token, user.ID, expires.Unix()); err != nil {
		return "", err
	}
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     adminSessionCookieName,
		Value:    token,
		Path:     "/",
		Expires:  expires,
		MaxAge:   int(adminSessionTTL.Seconds()),
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		Secure:   requestIsHTTPS(c),
	})
	return token, nil
}

func clearAdminSessionCookie(c *gin.Context) {
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     adminSessionCookieName,
		Value:    "",
		Path:     "/",
		Expires:  time.Unix(0, 0),
		MaxAge:   -1,
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		Secure:   requestIsHTTPS(c),
	})
}

func requestIsHTTPS(c *gin.Context) bool {
	if c.Request != nil && c.Request.TLS != nil {
		return true
	}
	return strings.EqualFold(c.GetHeader("X-Forwarded-Proto"), "https")
}

func randomSessionToken(size int) (string, error) {
	if size <= 0 {
		return "", fmt.Errorf("invalid token size")
	}
	buf := make([]byte, size)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

func adminUserResponse(user AdminUser, authenticated bool) any {
	if !authenticated {
		return nil
	}
	return gin.H{
		"id":           user.ID,
		"username":     user.Username,
		"display_name": "SunAPI Admin",
		"role":         100,
		"status":       1,
		"group":        "default",
		"permissions":  gin.H{"sidebar_settings": true},
	}
}

func adminLoginResponse(user AdminUser, token string) any {
	return gin.H{
		"user":  adminUserResponse(user, true),
		"token": token,
	}
}
