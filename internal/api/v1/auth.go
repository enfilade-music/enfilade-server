package v1

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/enfilade-music/enfilade-server/internal/domain"
	"github.com/enfilade-music/enfilade-server/internal/infra/auth"
	"github.com/enfilade-music/enfilade-server/internal/port"
)

const (
	authIdentityKey ctxKey = "auth_identity"
	accessTokenTTL         = 15 * time.Minute
	refreshTokenTTL        = 30 * 24 * time.Hour
)

type loginRequest struct {
	Username      string `json:"username"`
	Password      string `json:"password"`
	DeviceName    string `json:"device_name"`
	Platform      string `json:"platform"`
	ClientName    string `json:"client_name"`
	ClientVersion string `json:"client_version"`
}

type refreshRequest struct {
	RefreshToken string `json:"refresh_token"`
}

type tokenResponse struct {
	AccessToken      string `json:"access_token"`
	RefreshToken     string `json:"refresh_token"`
	TokenType        string `json:"token_type"`
	ExpiresInSeconds int64  `json:"expires_in_seconds"`
	DeviceID         string `json:"device_id"`
}

type authHandler struct {
	store   port.AuthStore
	hasher  port.PasswordHasher
	limiter *auth.RateLimiter
}

func (a *authHandler) register(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v1/auth/login", a.handleLogin)
	mux.HandleFunc("POST /api/v1/auth/refresh", a.handleRefresh)
	mux.Handle("POST /api/v1/auth/logout", a.requireAuth(http.HandlerFunc(a.handleLogout)))
	mux.Handle("GET /api/v1/devices", a.requireAuth(http.HandlerFunc(a.handleListDevices)))
	mux.Handle("DELETE /api/v1/devices/{id}", a.requireAuth(http.HandlerFunc(a.handleRevokeDevice)))
	mux.Handle("GET /api/v1/users/me", a.requireAuth(http.HandlerFunc(a.handleMe)))
	mux.Handle("POST /api/v1/users", a.requireAuth(http.HandlerFunc(a.handleCreateUser)))
}

func requireAdmin(w http.ResponseWriter, r *http.Request) bool {
	ident, ok := authIdentityFromContext(r.Context())
	if !ok {
		writeUnauthorized(w, r, "Authentication required.")
		return false
	}
	if ident.Role != "admin" {
		writeProblem(w, r, ProblemDetails{
			Type:   "https://enfilade.org/errors/forbidden",
			Title:  "Forbidden",
			Status: http.StatusForbidden,
			Detail: "Admin role required.",
			Code:   "FORBIDDEN",
		})
		return false
	}
	return true
}

func (a *authHandler) handleMe(w http.ResponseWriter, r *http.Request) {
	ident, ok := authIdentityFromContext(r.Context())
	if !ok {
		writeUnauthorized(w, r, "Authentication required.")
		return
	}
	user, err := a.store.GetUserByID(r.Context(), ident.UserID)
	if err != nil {
		writeUnauthorized(w, r, "User not found.")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id":       user.ID,
		"username": user.Username,
		"role":     user.Role,
	})
}

func (a *authHandler) handleCreateUser(w http.ResponseWriter, r *http.Request) {
	if !requireAdmin(w, r) {
		return
	}
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
		Role     string `json:"role"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<14)).Decode(&req); err != nil {
		writeValidation(w, r, "Invalid user payload.")
		return
	}
	req.Username = strings.TrimSpace(req.Username)
	if req.Username == "" || len(req.Password) < 8 {
		writeValidation(w, r, "username is required and password must be at least 8 characters.")
		return
	}
	role := strings.ToLower(strings.TrimSpace(req.Role))
	if role == "" {
		role = "member"
	}
	if role != "admin" && role != "member" {
		writeValidation(w, r, "role must be 'admin' or 'member'.")
		return
	}
	hash, err := a.hasher.Hash(req.Password)
	if err != nil {
		writeInternal(w, r)
		return
	}
	uid, err := domain.NewID()
	if err != nil {
		writeInternal(w, r)
		return
	}
	now := time.Now().UTC()
	u := domain.User{
		ID:           uid,
		Username:     req.Username,
		PasswordHash: hash,
		Role:         role,
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	if err := a.store.CreateUser(r.Context(), u); err != nil {
		writeProblem(w, r, ProblemDetails{
			Type:   "https://enfilade.org/errors/conflict",
			Title:  "User creation failed",
			Status: http.StatusConflict,
			Detail: "Username may already exist.",
			Code:   "CONFLICT",
		})
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"id":       u.ID,
		"username": u.Username,
		"role":     u.Role,
	})
}

func (a *authHandler) allow(r *http.Request, key string) bool {
	if a.limiter == nil {
		return true
	}
	return a.limiter.Allow(clientIP(r)+"|"+key, time.Now())
}

func (a *authHandler) handleLogin(w http.ResponseWriter, r *http.Request) {
	var req loginRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
		writeProblem(w, r, ProblemDetails{
			Type:   "https://enfilade.org/errors/validation",
			Title:  "Invalid request body",
			Status: http.StatusBadRequest,
			Code:   "VALIDATION_ERROR",
		})
		return
	}
	req.Username = strings.TrimSpace(req.Username)
	if req.Username == "" || req.Password == "" {
		writeProblem(w, r, ProblemDetails{
			Type:   "https://enfilade.org/errors/validation",
			Title:  "Username and password are required",
			Status: http.StatusBadRequest,
			Code:   "VALIDATION_ERROR",
		})
		return
	}
	if !a.allow(r, "login:"+req.Username) {
		writeProblem(w, r, ProblemDetails{
			Type:      "https://enfilade.org/errors/rate-limited",
			Title:     "Too many login attempts",
			Status:    http.StatusTooManyRequests,
			Code:      "RATE_LIMITED",
			Retryable: true,
		})
		return
	}

	ctx := r.Context()
	user, err := a.store.GetUserByUsername(ctx, req.Username)
	if err != nil {
		writeUnauthorized(w, r, "Invalid credentials.")
		return
	}
	ok, err := a.hasher.Verify(req.Password, user.PasswordHash)
	if err != nil || !ok {
		writeUnauthorized(w, r, "Invalid credentials.")
		return
	}

	now := time.Now().UTC()
	devID, err := domain.NewID()
	if err != nil {
		writeInternal(w, r)
		return
	}
	devName := strings.TrimSpace(req.DeviceName)
	if devName == "" {
		devName = "Unknown device"
	}
	platform := strings.TrimSpace(req.Platform)
	if platform == "" {
		platform = "unknown"
	}
	clientName := strings.TrimSpace(req.ClientName)
	if clientName == "" {
		clientName = "api-client"
	}
	if err := a.store.CreateDevice(ctx, domain.Device{
		ID:            devID,
		UserID:        user.ID,
		Name:          devName,
		Platform:      platform,
		ClientName:    clientName,
		ClientVersion: strings.TrimSpace(req.ClientVersion),
		LastSeenAt:    now,
	}); err != nil {
		writeInternal(w, r)
		return
	}

	accessPlain, accessHash, err := auth.GenerateToken()
	if err != nil {
		writeInternal(w, r)
		return
	}
	refreshPlain, refreshHash, err := auth.GenerateToken()
	if err != nil {
		writeInternal(w, r)
		return
	}
	sessionID, err := domain.NewID()
	if err != nil {
		writeInternal(w, r)
		return
	}
	if err := a.store.CreateSession(ctx, domain.AuthSession{
		ID:               sessionID,
		UserID:           user.ID,
		DeviceID:         devID,
		AccessTokenHash:  accessHash,
		AccessExpiresAt:  now.Add(accessTokenTTL),
		RefreshTokenHash: refreshHash,
		RefreshExpiresAt: now.Add(refreshTokenTTL),
		CreatedAt:        now,
	}); err != nil {
		writeInternal(w, r)
		return
	}

	writeJSON(w, http.StatusOK, tokenResponse{
		AccessToken:      accessPlain,
		RefreshToken:     refreshPlain,
		TokenType:        "Bearer",
		ExpiresInSeconds: int64(accessTokenTTL.Seconds()),
		DeviceID:         devID,
	})
}

func (a *authHandler) handleRefresh(w http.ResponseWriter, r *http.Request) {
	if !a.allow(r, "refresh") {
		writeProblem(w, r, ProblemDetails{
			Type:      "https://enfilade.org/errors/rate-limited",
			Title:     "Too many refresh attempts",
			Status:    http.StatusTooManyRequests,
			Code:      "RATE_LIMITED",
			Retryable: true,
		})
		return
	}
	var req refreshRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<14)).Decode(&req); err != nil || strings.TrimSpace(req.RefreshToken) == "" {
		writeProblem(w, r, ProblemDetails{
			Type:   "https://enfilade.org/errors/validation",
			Title:  "Refresh token is required",
			Status: http.StatusBadRequest,
			Code:   "VALIDATION_ERROR",
		})
		return
	}

	ctx := r.Context()
	now := time.Now().UTC()
	sess, err := a.store.GetSessionByRefreshHash(ctx, auth.HashToken(req.RefreshToken))
	if err != nil || sess.RevokedAt != nil || now.After(sess.RefreshExpiresAt) {
		writeUnauthorized(w, r, "Refresh token is invalid or expired.")
		return
	}

	newAccess, newAccessHash, err := auth.GenerateToken()
	if err != nil {
		writeInternal(w, r)
		return
	}
	newRefresh, newRefreshHash, err := auth.GenerateToken()
	if err != nil {
		writeInternal(w, r)
		return
	}
	if err := a.store.RotateSession(ctx, sess.ID, newAccessHash, now.Add(accessTokenTTL), newRefreshHash, now.Add(refreshTokenTTL)); err != nil {
		writeUnauthorized(w, r, "Session could not be refreshed.")
		return
	}
	_ = a.store.TouchDevice(ctx, sess.DeviceID, now)

	writeJSON(w, http.StatusOK, tokenResponse{
		AccessToken:      newAccess,
		RefreshToken:     newRefresh,
		TokenType:        "Bearer",
		ExpiresInSeconds: int64(accessTokenTTL.Seconds()),
		DeviceID:         sess.DeviceID,
	})
}

func (a *authHandler) handleLogout(w http.ResponseWriter, r *http.Request) {
	id, ok := authIdentityFromContext(r.Context())
	if !ok {
		writeUnauthorized(w, r, "Authentication required.")
		return
	}
	if err := a.store.RevokeSession(r.Context(), id.SessionID, time.Now().UTC()); err != nil {
		writeInternal(w, r)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *authHandler) handleListDevices(w http.ResponseWriter, r *http.Request) {
	id, ok := authIdentityFromContext(r.Context())
	if !ok {
		writeUnauthorized(w, r, "Authentication required.")
		return
	}
	devices, err := a.store.ListDevicesByUser(r.Context(), id.UserID)
	if err != nil {
		writeInternal(w, r)
		return
	}
	if devices == nil {
		devices = []domain.Device{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": devices})
}

func (a *authHandler) handleRevokeDevice(w http.ResponseWriter, r *http.Request) {
	id, ok := authIdentityFromContext(r.Context())
	if !ok {
		writeUnauthorized(w, r, "Authentication required.")
		return
	}
	deviceID := r.PathValue("id")
	if deviceID == "" {
		writeProblem(w, r, ProblemDetails{
			Type:   "https://enfilade.org/errors/validation",
			Title:  "Device ID is required",
			Status: http.StatusBadRequest,
			Code:   "VALIDATION_ERROR",
		})
		return
	}
	if err := a.store.RevokeDevice(r.Context(), id.UserID, deviceID, time.Now().UTC()); err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			writeProblem(w, r, ProblemDetails{
				Type:   "https://enfilade.org/errors/not-found",
				Title:  "Device not found",
				Status: http.StatusNotFound,
				Code:   "NOT_FOUND",
			})
			return
		}
		writeInternal(w, r)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *authHandler) requireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token, ok := bearerToken(r.Header.Get("Authorization"))
		if !ok {
			writeUnauthorized(w, r, "Missing or invalid Authorization header.")
			return
		}
		ctx := r.Context()
		now := time.Now().UTC()
		sess, err := a.store.GetSessionByAccessHash(ctx, auth.HashToken(token))
		if err != nil || sess.RevokedAt != nil || now.After(sess.AccessExpiresAt) {
			writeUnauthorized(w, r, "Access token is invalid or expired.")
			return
		}
		user, err := a.store.GetUserByID(ctx, sess.UserID)
		if err != nil {
			writeUnauthorized(w, r, "Account not found.")
			return
		}
		ident := domain.AuthIdentity{
			UserID:    user.ID,
			Username:  user.Username,
			Role:      user.Role,
			DeviceID:  sess.DeviceID,
			SessionID: sess.ID,
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(ctx, authIdentityKey, ident)))
	})
}

func authIdentityFromContext(ctx context.Context) (domain.AuthIdentity, bool) {
	v, ok := ctx.Value(authIdentityKey).(domain.AuthIdentity)
	return v, ok
}

func bearerToken(header string) (string, bool) {
	parts := strings.SplitN(header, " ", 2)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") || strings.TrimSpace(parts[1]) == "" {
		return "", false
	}
	return strings.TrimSpace(parts[1]), true
}

func hashBearer(plaintext string) string {
	return auth.HashToken(plaintext)
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func writeUnauthorized(w http.ResponseWriter, r *http.Request, detail string) {
	writeProblem(w, r, ProblemDetails{
		Type:   "https://enfilade.org/errors/unauthorized",
		Title:  "Unauthorized",
		Status: http.StatusUnauthorized,
		Detail: detail,
		Code:   "UNAUTHORIZED",
	})
}

func writeInternal(w http.ResponseWriter, r *http.Request) {
	writeProblem(w, r, ProblemDetails{
		Type:   "https://enfilade.org/errors/internal",
		Title:  "Internal server error",
		Status: http.StatusInternalServerError,
		Code:   "INTERNAL_ERROR",
	})
}
