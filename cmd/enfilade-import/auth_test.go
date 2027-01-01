package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestLoginForToken(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/v1/auth/login" {
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		var body map[string]string
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatalf("decode body: %v", err)
		}
		if body["username"] != "admin" || body["password"] != "secret" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"tok-123"}`))
	}))
	defer srv.Close()

	tok, err := loginForToken(context.Background(), srv.URL, "admin", "secret")
	if err != nil {
		t.Fatalf("login failed: %v", err)
	}
	if tok != "tok-123" {
		t.Fatalf("got token %q, want tok-123", tok)
	}
	if _, err := loginForToken(context.Background(), srv.URL, "admin", "wrong"); err == nil {
		t.Fatalf("expected error on wrong password")
	}
}
