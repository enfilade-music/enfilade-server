package playback

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestIsScrobbleEligible(t *testing.T) {
	if IsScrobbleEligible(29_000, 29_000, true) {
		t.Fatal("tracks under 30s must not be scrobble-eligible")
	}
	if !IsScrobbleEligible(90_000, 180_000, false) {
		t.Fatal("half of 3-minute track should be eligible")
	}
	if IsScrobbleEligible(89_999, 180_000, false) {
		t.Fatal("just under half should not be eligible")
	}
	if !IsScrobbleEligible(240_000, 900_000, false) {
		t.Fatal("4 minutes played of 15-minute track should be eligible")
	}
	if IsScrobbleEligible(239_000, 900_000, false) {
		t.Fatal("under 4 minutes of 15-minute track should not be eligible")
	}
	if !IsScrobbleEligible(10_000, 200_000, true) {
		t.Fatal("completed track >= 30s should be eligible")
	}
}

func TestSignLastFMParamsExcludesFormatAndSignsSortedKeys(t *testing.T) {
	params := map[string]string{
		"method":  "track.scrobble",
		"api_key": "key123",
		"sk":      "sess456",
		"format":  "json",
	}
	sig1 := SignLastFMParams(params, "secret789")
	delete(params, "format")
	sig2 := SignLastFMParams(params, "secret789")
	if sig1 != sig2 {
		t.Fatalf("expected format param to be excluded from signature: %q vs %q", sig1, sig2)
	}
	if len(sig1) != 32 {
		t.Fatalf("expected 32-char hex MD5 signature, got %q", sig1)
	}
}

func TestLastFMClientScrobble(t *testing.T) {
	var gotMethod, gotArtist, gotTrack, gotSig string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			t.Errorf("parse form: %v", err)
		}
		gotMethod = r.FormValue("method")
		gotArtist = r.FormValue("artist[0]")
		gotTrack = r.FormValue("track[0]")
		gotSig = r.FormValue("api_sig")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"scrobbles":{"@attr":{"accepted":1,"ignored":0}}}`))
	}))
	defer srv.Close()

	client := &LastFMClient{
		APIKey:     "test-key",
		APISecret:  "test-secret",
		SessionKey: "test-session",
		BaseURL:    srv.URL,
	}
	res, err := client.Scrobble(context.Background(), []ScrobbleTrack{
		{
			Artist:     "Arcade Fire",
			Track:      "The Suburbs",
			Album:      "The Suburbs",
			DurationMS: 315_000,
			Timestamp:  time.Unix(1700000000, 0),
		},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Accepted != 1 || res.Ignored != 0 {
		t.Fatalf("unexpected result: %+v", res)
	}
	if gotMethod != "track.scrobble" || gotArtist != "Arcade Fire" || gotTrack != "The Suburbs" || gotSig == "" {
		t.Fatalf("unexpected form payload: method=%q artist=%q track=%q sig=%q", gotMethod, gotArtist, gotTrack, gotSig)
	}
}
