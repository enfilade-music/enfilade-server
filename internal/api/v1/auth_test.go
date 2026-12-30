package v1_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	v1 "github.com/enfilade-music/enfilade-server/internal/api/v1"
	"github.com/enfilade-music/enfilade-server/internal/domain"
	"github.com/enfilade-music/enfilade-server/internal/infra/auth"
	"github.com/enfilade-music/enfilade-server/internal/infra/db/sqlite"
)

func TestAuthLifecycleEndToEnd(t *testing.T) {
	ctx := context.Background()
	db, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "auth.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.Migrate(ctx); err != nil {
		t.Fatal(err)
	}

	hasher := auth.NewArgon2idHasher()
	pwHash, err := hasher.Hash("s3cr3t-pass!")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if err := db.CreateUser(ctx, domain.User{
		ID:           "01945f2c-0000-7000-8000-000000000001",
		Username:     "admin",
		DisplayName:  "Admin",
		PasswordHash: pwHash,
		Role:         "admin",
		CreatedAt:    now,
		UpdatedAt:    now,
	}); err != nil {
		t.Fatal(err)
	}

	h := v1.NewHandler(v1.ServerOptions{
		Version:   "0.1.0-test",
		Readiness: db,
		AuthStore: db,
		Hasher:    hasher,
		Limiter:   auth.NewRateLimiter(10, time.Minute),
	})

	// 1. Login succeeds and returns token pair + device ID.
	loginBody, _ := json.Marshal(map[string]string{
		"username":    "admin",
		"password":    "s3cr3t-pass!",
		"device_name": "MacBook",
		"platform":    "macos",
		"client_name": "enfilade-test",
	})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", bytes.NewReader(loginBody)))
	if rec.Code != http.StatusOK {
		t.Fatalf("login failed: %d %s", rec.Code, rec.Body.String())
	}
	var tok struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		DeviceID     string `json:"device_id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &tok); err != nil {
		t.Fatal(err)
	}
	if tok.AccessToken == "" || tok.RefreshToken == "" || tok.DeviceID == "" {
		t.Fatalf("incomplete token response: %+v", tok)
	}

	// 2. List devices works with access token and rejects missing token.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/devices", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without token, got %d", rec.Code)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/v1/devices", nil)
	req.Header.Set("Authorization", "Bearer "+tok.AccessToken)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("list devices failed: %d %s", rec.Code, rec.Body.String())
	}

	// 3. Refresh rotates both tokens; old access & refresh tokens stop working.
	refBody, _ := json.Marshal(map[string]string{"refresh_token": tok.RefreshToken})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/auth/refresh", bytes.NewReader(refBody)))
	if rec.Code != http.StatusOK {
		t.Fatalf("refresh failed: %d %s", rec.Code, rec.Body.String())
	}
	var tok2 struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &tok2); err != nil {
		t.Fatal(err)
	}
	if tok2.AccessToken == tok.AccessToken || tok2.RefreshToken == tok.RefreshToken {
		t.Fatal("expected rotated tokens to differ from originals")
	}

	req = httptest.NewRequest(http.MethodGet, "/api/v1/devices", nil)
	req.Header.Set("Authorization", "Bearer "+tok.AccessToken)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("old access token should be invalid after rotation, got %d", rec.Code)
	}

	// 4. Revoking the device invalidates the new access token immediately.
	req = httptest.NewRequest(http.MethodDelete, "/api/v1/devices/"+tok.DeviceID, nil)
	req.Header.Set("Authorization", "Bearer "+tok2.AccessToken)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("revoke device failed: %d %s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodGet, "/api/v1/devices", nil)
	req.Header.Set("Authorization", "Bearer "+tok2.AccessToken)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 after device revoke, got %d", rec.Code)
	}
}
