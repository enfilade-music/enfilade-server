package crypto

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
)

const defaultKeyID = "k1"

// Box encrypts and decrypts storage credentials using AES-256-GCM with a
// versioned key_id prefix ("<key_id>:<base64(nonce||ciphertext)>").
type Box struct {
	keyID string
	aead  cipher.AEAD
}

// NewBox constructs a Box from a 32-byte AES-256 key.
func NewBox(keyID string, key []byte) (*Box, error) {
	if len(key) != 32 {
		return nil, fmt.Errorf("master key must be 32 bytes, got %d", len(key))
	}
	if strings.TrimSpace(keyID) == "" {
		keyID = defaultKeyID
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &Box{keyID: keyID, aead: aead}, nil
}

// LoadMasterKey reads a 32-byte key from hex or base64 raw string or file path.
func LoadMasterKey(raw, filePath string) ([]byte, error) {
	if strings.TrimSpace(raw) == "" && strings.TrimSpace(filePath) != "" {
		data, err := os.ReadFile(filePath)
		if err != nil {
			return nil, fmt.Errorf("read master key file: %w", err)
		}
		raw = strings.TrimSpace(string(data))
	}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, errors.New("master key not configured")
	}
	if b, err := hex.DecodeString(raw); err == nil && len(b) == 32 {
		return b, nil
	}
	if b, err := base64.StdEncoding.DecodeString(raw); err == nil && len(b) == 32 {
		return b, nil
	}
	return nil, errors.New("master key must be 32 bytes (64 hex chars or base64)")
}

// Encrypt seals plaintext with a fresh random nonce and prefixes the key ID.
func (b *Box) Encrypt(plaintext []byte) (string, error) {
	nonce := make([]byte, b.aead.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", fmt.Errorf("generate nonce: %w", err)
	}
	sealed := b.aead.Seal(nonce, nonce, plaintext, []byte(b.keyID))
	return b.keyID + ":" + base64.StdEncoding.EncodeToString(sealed), nil
}

// Decrypt opens a ciphertext produced by Encrypt and verifies key ID + tag.
func (b *Box) Decrypt(encoded string) ([]byte, error) {
	parts := strings.SplitN(encoded, ":", 2)
	if len(parts) != 2 {
		return nil, errors.New("malformed encrypted secret")
	}
	keyID, payloadB64 := parts[0], parts[1]
	if keyID != b.keyID {
		return nil, fmt.Errorf("unknown master key id %q", keyID)
	}
	raw, err := base64.StdEncoding.DecodeString(payloadB64)
	if err != nil {
		return nil, fmt.Errorf("decode encrypted secret: %w", err)
	}
	ns := b.aead.NonceSize()
	if len(raw) < ns {
		return nil, errors.New("encrypted secret too short")
	}
	nonce, ct := raw[:ns], raw[ns:]
	plaintext, err := b.aead.Open(nil, nonce, ct, []byte(keyID))
	if err != nil {
		return nil, fmt.Errorf("decrypt secret: %w", err)
	}
	return plaintext, nil
}
