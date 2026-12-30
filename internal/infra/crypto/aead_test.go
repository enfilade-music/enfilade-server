package crypto_test

import (
	"bytes"
	"encoding/hex"
	"testing"

	"github.com/enfilade-music/enfilade-server/internal/infra/crypto"
)

func TestAEADBoxRoundTripAndTamperDetection(t *testing.T) {
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i + 1)
	}
	box, err := crypto.NewBox("k1", key)
	if err != nil {
		t.Fatal(err)
	}

	secret := []byte("s3-secret-access-key-example")
	ct1, err := box.Encrypt(secret)
	if err != nil {
		t.Fatal(err)
	}
	ct2, err := box.Encrypt(secret)
	if err != nil {
		t.Fatal(err)
	}
	if ct1 == ct2 {
		t.Fatal("expected distinct nonces for repeated encryptions")
	}

	got, err := box.Decrypt(ct1)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, secret) {
		t.Fatalf("got %q, want %q", got, secret)
	}

	// Tampered ciphertext must fail.
	tampered := ct1[:len(ct1)-2] + "AA"
	if _, err := box.Decrypt(tampered); err == nil {
		t.Fatal("expected error decrypting tampered ciphertext")
	}

	// Wrong key must fail.
	otherKey := make([]byte, 32)
	otherBox, _ := crypto.NewBox("k1", otherKey)
	if _, err := otherBox.Decrypt(ct1); err == nil {
		t.Fatal("expected error decrypting with wrong key")
	}

	// Hex loader roundtrip.
	loaded, err := crypto.LoadMasterKey(hex.EncodeToString(key), "")
	if err != nil || !bytes.Equal(loaded, key) {
		t.Fatalf("LoadMasterKey hex failed: %v", err)
	}
}
