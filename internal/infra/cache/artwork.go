package cache

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
)

// ArtworkCache stores disposable artwork blobs addressed by SHA-256 content hash.
type ArtworkCache struct {
	dir string
}

// NewArtworkCache ensures the artwork cache subdirectory exists.
func NewArtworkCache(baseCacheDir string) (*ArtworkCache, error) {
	dir := filepath.Join(baseCacheDir, "artwork")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("create artwork cache dir: %w", err)
	}
	return &ArtworkCache{dir: dir}, nil
}

// Put writes data keyed by its SHA-256 hash and returns (hash, relRef).
func (c *ArtworkCache) Put(data []byte, ext string) (string, string, error) {
	sum := sha256.Sum256(data)
	hash := hex.EncodeToString(sum[:])
	name := hash + ext
	full := filepath.Join(c.dir, name)
	if _, err := os.Stat(full); err == nil {
		return hash, name, nil
	}
	if err := os.WriteFile(full, data, 0o644); err != nil {
		return "", "", fmt.Errorf("write artwork cache: %w", err)
	}
	return hash, name, nil
}

// Get reads artwork bytes for a previously stored storageRef.
func (c *ArtworkCache) Get(storageRef string) ([]byte, error) {
	clean := filepath.Base(storageRef)
	return os.ReadFile(filepath.Join(c.dir, clean))
}
