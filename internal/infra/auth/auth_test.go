package auth_test

import (
	"testing"
	"time"

	"github.com/enfilade-music/enfilade-server/internal/infra/auth"
)

func TestArgon2idHashAndVerify(t *testing.T) {
	h := auth.NewArgon2idHasher()
	encoded, err := h.Hash("correct-horse-battery-staple")
	if err != nil {
		t.Fatalf("Hash failed: %v", err)
	}
	ok, err := h.Verify("correct-horse-battery-staple", encoded)
	if err != nil || !ok {
		t.Fatalf("expected valid password verify, ok=%v err=%v", ok, err)
	}
	ok, err = h.Verify("wrong-password", encoded)
	if err != nil || ok {
		t.Fatalf("expected wrong password rejection, ok=%v err=%v", ok, err)
	}
}

func TestGenerateTokenUniqueAndHashed(t *testing.T) {
	p1, h1, err := auth.GenerateToken()
	if err != nil {
		t.Fatal(err)
	}
	p2, h2, err := auth.GenerateToken()
	if err != nil {
		t.Fatal(err)
	}
	if p1 == p2 || h1 == h2 || p1 == h1 {
		t.Fatalf("tokens and hashes must be distinct")
	}
	if auth.HashToken(p1) != h1 {
		t.Fatalf("HashToken mismatch")
	}
}

func TestRateLimiter(t *testing.T) {
	rl := auth.NewRateLimiter(2, time.Minute)
	now := time.Now()
	if !rl.Allow("k", now) || !rl.Allow("k", now) {
		t.Fatal("first two requests should be allowed")
	}
	if rl.Allow("k", now) {
		t.Fatal("third request should be rate limited")
	}
	if !rl.Allow("k", now.Add(2*time.Minute)) {
		t.Fatal("request after window reset should be allowed")
	}
}
