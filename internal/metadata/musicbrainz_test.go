package metadata

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestMusicBrainzLookupAndCoverArt(t *testing.T) {
	var gotUA string
	var gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotUA = r.Header.Get("User-Agent")
		switch {
		case strings.HasPrefix(r.URL.Path, "/ws/2/release/"):
			gotQuery = r.URL.Query().Get("query")
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"releases":[{"id":"mbid-123","title":"The Suburbs","date":"2010-08-02","country":"CA","score":100,"artist-credit":[{"name":"Arcade Fire"}]}]}`))
		case r.URL.Path == "/release/mbid-123/front-500":
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write([]byte{0xFF, 0xD8, 0xFF, 0xE0})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client := &MusicBrainzClient{
		BaseURL:         srv.URL + "/ws/2",
		CoverArtBaseURL: srv.URL,
	}

	matches, err := client.LookupRelease(context.Background(), "Arcade Fire", "The Suburbs", 5)
	if err != nil {
		t.Fatalf("LookupRelease failed: %v", err)
	}
	if len(matches) != 1 || matches[0].MBID != "mbid-123" || matches[0].Artist != "Arcade Fire" || matches[0].Score != 100 {
		t.Fatalf("unexpected matches: %+v", matches)
	}
	if !strings.Contains(gotQuery, `release:"The Suburbs"`) || !strings.Contains(gotQuery, `artist:"Arcade Fire"`) {
		t.Fatalf("unexpected query: %q", gotQuery)
	}
	if !strings.HasPrefix(gotUA, "enfilade-server/") {
		t.Fatalf("expected enfilade-server User-Agent, got %q", gotUA)
	}

	data, ct, err := client.FetchCoverArt(context.Background(), "mbid-123")
	if err != nil {
		t.Fatalf("FetchCoverArt failed: %v", err)
	}
	if ct != "image/jpeg" || len(data) != 4 {
		t.Fatalf("unexpected cover art response: ct=%q len=%d", ct, len(data))
	}
}

func TestMusicBrainzRateLimiterSpacesRequests(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"releases":[]}`))
	}))
	defer srv.Close()

	client := &MusicBrainzClient{
		BaseURL:     srv.URL,
		MinInterval: 60 * time.Millisecond,
	}
	start := time.Now()
	if _, err := client.LookupRelease(context.Background(), "Artist", "Album", 1); err != nil {
		t.Fatalf("first lookup: %v", err)
	}
	if _, err := client.LookupRelease(context.Background(), "Artist", "Album", 1); err != nil {
		t.Fatalf("second lookup: %v", err)
	}
	if elapsed := time.Since(start); elapsed < 50*time.Millisecond {
		t.Fatalf("expected rate limiter to delay second request, elapsed=%v", elapsed)
	}
}
