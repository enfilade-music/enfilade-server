package local_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/enfilade-music/enfilade-server/internal/domain"
	"github.com/enfilade-music/enfilade-server/internal/storage/contract"
	"github.com/enfilade-music/enfilade-server/internal/storage/local"
)

func TestLocalProviderContract(t *testing.T) {
	root := t.TempDir()
	dataA := []byte("0123456789abcdef-audio-a")
	dataB := []byte("fedcba9876543210-audio-b")

	sub := filepath.Join(root, "Artist", "Album")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sub, "01.flac"), dataA, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "02.mp3"), dataB, 0o644); err != nil {
		t.Fatal(err)
	}

	p, err := local.New(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.Close() })

	contract.Run(t, contract.Fixture{
		Provider: p,
		KeyA:     "Artist/Album/01.flac",
		DataA:    dataA,
		KeyB:     "02.mp3",
		DataB:    dataB,
	})
}

func TestLocalProviderRejectsTraversalAndSymlinkEscape(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	secretFile := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(secretFile, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secretFile, filepath.Join(root, "escape.flac")); err != nil {
		t.Fatal(err)
	}

	p, err := local.New(root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = p.Close() }()

	ctx := context.Background()
	for _, bad := range []string{"../secret.txt", "/etc/passwd", "escape.flac"} {
		if _, err := p.Stat(ctx, bad); !errors.Is(err, domain.ErrPermissionDenied) {
			t.Errorf("Stat(%q): expected ErrPermissionDenied, got %v", bad, err)
		}
		if _, err := p.Open(ctx, bad, nil); !errors.Is(err, domain.ErrPermissionDenied) {
			t.Errorf("Open(%q): expected ErrPermissionDenied, got %v", bad, err)
		}
	}
}
