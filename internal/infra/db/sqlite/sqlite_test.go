package sqlite_test

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/enfilade-music/enfilade-server/internal/infra/db/sqlite"
)

func TestOpenMigrateIdempotentAndReady(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "enfilade.db")

	db, err := sqlite.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	if err := db.Migrate(ctx); err != nil {
		t.Fatalf("first Migrate failed: %v", err)
	}
	if err := db.Migrate(ctx); err != nil {
		t.Fatalf("second Migrate (idempotent) failed: %v", err)
	}
	if err := db.Ready(ctx); err != nil {
		t.Fatalf("Ready failed: %v", err)
	}

	var count int
	if err := db.SQL.QueryRowContext(ctx, "SELECT COUNT(1) FROM sqlite_master WHERE type='table' AND name='tracks'").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("expected tracks table to exist, got count=%d", count)
	}
}
