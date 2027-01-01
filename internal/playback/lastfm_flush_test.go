package playback

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/enfilade-music/enfilade-server/internal/domain"
)

type fakeScrobbleStore struct {
	events []domain.PlaybackEvent
	marked []string
}

func (f *fakeScrobbleStore) ListPendingScrobbles(_ context.Context, _ string, limit int) ([]domain.PlaybackEvent, error) {
	if len(f.events) <= limit {
		return f.events, nil
	}
	return f.events[:limit], nil
}

func (f *fakeScrobbleStore) MarkScrobbled(_ context.Context, ids []string, _ time.Time) error {
	f.marked = append(f.marked, ids...)
	return nil
}

func TestFlushPendingScrobblesSubmitsEligibleAndSkipsShort(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			t.Fatalf("parse form: %v", err)
		}
		if got := r.Form.Get("method"); got != "track.scrobble" {
			t.Fatalf("unexpected method: %s", got)
		}
		if got := r.Form.Get("track[0]"); got != "So What" {
			t.Fatalf("unexpected track[0]: %s", got)
		}
		if r.Form.Get("track[1]") != "" {
			t.Fatalf("expected only 1 eligible track, got track[1]=%s", r.Form.Get("track[1]"))
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"scrobbles":{"@attr":{"accepted":1,"ignored":0}}}`))
	}))
	defer srv.Close()

	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	store := &fakeScrobbleStore{
		events: []domain.PlaybackEvent{
			{ID: "ev-1", UserID: "u1", TrackID: "t-ok", StartedAt: now.Add(-5 * time.Minute), PlayedMS: 180_000, Completed: false},
			{ID: "ev-2", UserID: "u1", TrackID: "t-short", StartedAt: now.Add(-4 * time.Minute), PlayedMS: 15_000, Completed: true},
			{ID: "ev-3", UserID: "u1", TrackID: "t-missing", StartedAt: now.Add(-3 * time.Minute), PlayedMS: 60_000, Completed: true},
		},
	}

	catalog := map[string]TrackMetadata{
		"t-ok":    {Artist: "Miles Davis", Title: "So What", Album: "Kind of Blue", DurationMS: 300_000},
		"t-short": {Artist: "Intro", Title: "Blip", DurationMS: 15_000},
	}
	lookup := func(_ context.Context, id string) (TrackMetadata, bool, error) {
		m, ok := catalog[id]
		return m, ok, nil
	}

	client := &LastFMClient{
		APIKey:     "k",
		APISecret:  "s",
		SessionKey: "sk",
		BaseURL:    srv.URL,
		HTTPClient: srv.Client(),
	}

	res, err := FlushPendingScrobbles(context.Background(), store, client, lookup, "u1", now)
	if err != nil {
		t.Fatalf("flush error: %v", err)
	}
	if res.Submitted != 1 || res.Accepted != 1 || res.Ignored != 0 || res.Skipped != 2 {
		t.Fatalf("unexpected flush result: %+v", res)
	}
	if len(store.marked) != 3 {
		t.Fatalf("expected all 3 events marked, got %v", store.marked)
	}
}
