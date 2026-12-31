package v1_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	v1 "github.com/enfilade-music/enfilade-server/internal/api/v1"
)

type stubReady struct{ err error }

func (s stubReady) Ready(_ context.Context) error { return s.err }

func TestHealthAndServerInfo(t *testing.T) {
	h := v1.NewHandler(v1.ServerOptions{Version: "0.1.0-test", Readiness: stubReady{}})

	for _, tc := range []struct {
		path string
		want int
	}{
		{"/health/live", http.StatusOK},
		{"/health/ready", http.StatusOK},
		{"/api/v1/server/info", http.StatusOK},
	} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, tc.path, nil)
		h.ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Fatalf("%s: got status %d, want %d", tc.path, rec.Code, tc.want)
		}
		if rec.Header().Get("X-Request-Id") == "" {
			t.Fatalf("%s: expected X-Request-Id header", tc.path)
		}
	}
}

func TestHealthReadyFailureReturnsProblemJSON(t *testing.T) {
	h := v1.NewHandler(v1.ServerOptions{Version: "0.1.0-test", Readiness: stubReady{err: errors.New("db down")}})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/health/ready", nil)
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("got status %d, want 503", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/problem+json" {
		t.Fatalf("got Content-Type %q, want application/problem+json", ct)
	}
	var p v1.ProblemDetails
	if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil {
		t.Fatalf("decode problem json: %v", err)
	}
	if p.Code != "STORAGE_UNAVAILABLE" || p.RequestID == "" {
		t.Fatalf("unexpected problem details: %+v", p)
	}
}

func TestCORSMiddleware(t *testing.T) {
	h := v1.NewHandler(v1.ServerOptions{
		Version:     "0.1.0-test",
		CORSOrigins: []string{"https://player.example.com"},
		Readiness:   stubReady{},
	})

	// Allowed preflight.
	req := httptest.NewRequest(http.MethodOptions, "/api/v1/server/info", nil)
	req.Header.Set("Origin", "https://player.example.com")
	req.Header.Set("Access-Control-Request-Method", "GET")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("allowed preflight: got %d, want 204", rec.Code)
	}
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "https://player.example.com" {
		t.Fatalf("got Allow-Origin %q", got)
	}

	// Disallowed preflight.
	req = httptest.NewRequest(http.MethodOptions, "/api/v1/server/info", nil)
	req.Header.Set("Origin", "https://evil.example.com")
	req.Header.Set("Access-Control-Request-Method", "GET")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("disallowed preflight: got %d, want 403", rec.Code)
	}
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "" {
		t.Fatalf("unexpected Allow-Origin %q", got)
	}

	// Allowed actual request exposes Range headers.
	req = httptest.NewRequest(http.MethodGet, "/api/v1/server/info", nil)
	req.Header.Set("Origin", "https://player.example.com")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Header().Get("Access-Control-Allow-Origin") != "https://player.example.com" {
		t.Fatalf("actual request failed: code=%d allow-origin=%q", rec.Code, rec.Header().Get("Access-Control-Allow-Origin"))
	}
}
