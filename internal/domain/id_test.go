package domain_test

import (
	"strings"
	"testing"

	"github.com/enfilade-music/enfilade-server/internal/domain"
)

func TestNewID(t *testing.T) {
	seen := make(map[string]struct{}, 64)
	for i := 0; i < 64; i++ {
		id, err := domain.NewID()
		if err != nil {
			t.Fatalf("NewID failed: %v", err)
		}
		if len(id) != 36 {
			t.Fatalf("expected 36-char UUID, got %q", id)
		}
		parts := strings.Split(id, "-")
		if len(parts) != 5 || !strings.HasPrefix(parts[2], "7") {
			t.Fatalf("expected UUIDv7 format, got %q", id)
		}
		if _, dup := seen[id]; dup {
			t.Fatalf("duplicate ID generated: %q", id)
		}
		seen[id] = struct{}{}
	}
}
