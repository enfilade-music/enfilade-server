package contract

import (
	"bytes"
	"context"
	"errors"
	"io"
	"testing"

	"github.com/enfilade-music/enfilade-server/internal/domain"
	"github.com/enfilade-music/enfilade-server/internal/port"
)

// Fixture holds the known objects seeded before running the contract suite.
type Fixture struct {
	Provider port.StorageProvider
	KeyA     string
	DataA    []byte
	KeyB     string
	DataB    []byte
}

// Run executes the shared StorageProvider contract test suite against a fixture.
func Run(t *testing.T, fx Fixture) {
	t.Helper()
	ctx := context.Background()

	t.Run("HealthCheck", func(t *testing.T) {
		if err := fx.Provider.HealthCheck(ctx); err != nil {
			t.Fatalf("HealthCheck failed: %v", err)
		}
	})

	t.Run("ListAndPagination", func(t *testing.T) {
		var collected []string
		cursor := ""
		pages := 0
		for {
			res, err := fx.Provider.List(ctx, port.ListOptions{Recursive: true, Limit: 1, Cursor: cursor})
			if err != nil {
				t.Fatalf("List failed: %v", err)
			}
			for _, obj := range res.Objects {
				if !obj.IsDir {
					collected = append(collected, obj.Key)
				}
			}
			pages++
			if res.Complete {
				break
			}
			if res.NextCursor == "" || pages > 20 {
				t.Fatalf("pagination did not advance cleanly (pages=%d, cursor=%q)", pages, res.NextCursor)
			}
			cursor = res.NextCursor
		}
		if len(collected) < 2 {
			t.Fatalf("expected at least 2 files, got %v", collected)
		}
	})

	t.Run("StatExistingAndMissing", func(t *testing.T) {
		meta, err := fx.Provider.Stat(ctx, fx.KeyA)
		if err != nil {
			t.Fatalf("Stat(%q) failed: %v", fx.KeyA, err)
		}
		if meta.Size != int64(len(fx.DataA)) {
			t.Fatalf("Stat size mismatch: got %d, want %d", meta.Size, len(fx.DataA))
		}
		_, err = fx.Provider.Stat(ctx, "does-not-exist-anywhere.flac")
		if !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("expected ErrNotFound, got %v", err)
		}
	})

	t.Run("OpenFullStream", func(t *testing.T) {
		h, err := fx.Provider.Open(ctx, fx.KeyA, nil)
		if err != nil {
			t.Fatalf("Open full failed: %v", err)
		}
		defer func() { _ = h.Body.Close() }()
		got, err := io.ReadAll(h.Body)
		if err != nil {
			t.Fatalf("ReadAll failed: %v", err)
		}
		if !bytes.Equal(got, fx.DataA) {
			t.Fatalf("stream bytes mismatch: got %q, want %q", got, fx.DataA)
		}
	})

	t.Run("OpenByteRange", func(t *testing.T) {
		if !fx.Provider.Capabilities().RangeReads {
			t.Skip("provider does not advertise RangeReads")
		}
		if len(fx.DataA) < 6 {
			t.Fatalf("fixture DataA must be at least 6 bytes")
		}
		h, err := fx.Provider.Open(ctx, fx.KeyA, &port.ByteRange{Start: 2, End: 5})
		if err != nil {
			t.Fatalf("Open range failed: %v", err)
		}
		defer func() { _ = h.Body.Close() }()
		if !h.Partial {
			t.Fatalf("expected Partial=true for byte range request")
		}
		got, err := io.ReadAll(h.Body)
		if err != nil {
			t.Fatalf("ReadAll range failed: %v", err)
		}
		want := fx.DataA[2:6]
		if !bytes.Equal(got, want) {
			t.Fatalf("range bytes mismatch: got %q, want %q", got, want)
		}

		// Out-of-bounds range must return ErrInvalidRange.
		_, err = fx.Provider.Open(ctx, fx.KeyA, &port.ByteRange{Start: int64(len(fx.DataA) + 10), End: -1})
		if !errors.Is(err, domain.ErrInvalidRange) {
			t.Fatalf("expected ErrInvalidRange, got %v", err)
		}
	})

	t.Run("Cancellation", func(t *testing.T) {
		cctx, cancel := context.WithCancel(context.Background())
		cancel()
		if err := fx.Provider.HealthCheck(cctx); !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled from HealthCheck, got %v", err)
		}
		if _, err := fx.Provider.Stat(cctx, fx.KeyA); !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled from Stat, got %v", err)
		}
	})
}
