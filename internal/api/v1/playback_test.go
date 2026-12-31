package v1_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	v1 "github.com/enfilade-music/enfilade-server/internal/api/v1"
	"github.com/enfilade-music/enfilade-server/internal/app"
	"github.com/enfilade-music/enfilade-server/internal/domain"
	"github.com/enfilade-music/enfilade-server/internal/infra/auth"
	"github.com/enfilade-music/enfilade-server/internal/infra/db/sqlite"
	"github.com/enfilade-music/enfilade-server/internal/metadata/ffprobe"
	"github.com/enfilade-music/enfilade-server/internal/playback"
	"github.com/enfilade-music/enfilade-server/internal/port"
	"github.com/enfilade-music/enfilade-server/internal/storage/local"
)

func TestStreamingPlaylistsAndHistoryEndToEnd(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("ffprobe not installed")
	}

	musicDir := t.TempDir()
	trackPath := filepath.Join(musicDir, "song.m4a")
	runFFmpeg(t,
		"-f", "lavfi", "-i", "sine=frequency=440:duration=0.4",
		"-c:a", "aac", "-b:a", "128k",
		"-metadata", "title=Stream Test Track",
		"-metadata", "artist=Tester",
		trackPath,
	)
	rawFileBytes, err := os.ReadFile(trackPath)
	if err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	db, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "play.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.Migrate(ctx); err != nil {
		t.Fatal(err)
	}

	hasher := auth.NewArgon2idHasher()
	pwHash, _ := hasher.Hash("play-pass-1")
	now := time.Now().UTC()
	_ = db.CreateUser(ctx, domain.User{
		ID: "01945f2c-0000-7000-8000-0000000000bb", Username: "listener", DisplayName: "Listener",
		PasswordHash: pwHash, Role: "admin", CreatedAt: now, UpdatedAt: now,
	})

	openLocal := func(root string) (port.StorageProvider, error) { return local.New(root) }
	scanner := &app.Scanner{Store: db, Extractor: ffprobe.New(), OpenLocal: openLocal}
	signer, _ := playback.NewStreamTokenSigner(nil)

	h := v1.NewHandler(v1.ServerOptions{
		Version:       "0.3.0-test",
		Readiness:     db,
		AuthStore:     db,
		Hasher:        hasher,
		CatalogStore:  db,
		Scanner:       scanner,
		PlaybackStore: db,
		StreamSigner:  signer,
		Transcoder:    playback.NewFFmpegTranscoder(2),
		OpenLocal:     openLocal,
		Limiter:       auth.NewRateLimiter(100, time.Minute),
	})

	// Login.
	loginBody, _ := json.Marshal(map[string]string{"username": "listener", "password": "play-pass-1"})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", bytes.NewReader(loginBody)))
	var tok struct {
		AccessToken string `json:"access_token"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &tok)
	authReq := func(method, target string, body []byte) *http.Request {
		r := httptest.NewRequest(method, target, bytes.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+tok.AccessToken)
		return r
	}

	// Register & scan storage.
	locBody, _ := json.Marshal(map[string]string{"name": "Lib", "provider_type": "local", "path": musicDir})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, authReq(http.MethodPost, "/api/v1/storage-locations", locBody))
	var loc domain.StorageLocation
	_ = json.Unmarshal(rec.Body.Bytes(), &loc)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, authReq(http.MethodPost, "/api/v1/storage-locations/"+loc.ID+"/scan", nil))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("scan failed: %d %s", rec.Code, rec.Body.String())
	}
	var accepted domain.ScanJob
	_ = json.Unmarshal(rec.Body.Bytes(), &accepted)
	_ = waitForScanJob(t, h, authReq, accepted.ID)

	// Get track ID.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, authReq(http.MethodGet, "/api/v1/tracks", nil))
	var page port.Page[domain.Track]
	_ = json.Unmarshal(rec.Body.Bytes(), &page)
	if len(page.Items) != 1 {
		t.Fatalf("expected 1 track, got %d", len(page.Items))
	}
	trackID := page.Items[0].ID

	// 1. Stream info.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, authReq(http.MethodGet, "/api/v1/tracks/"+trackID+"/stream-info", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("stream-info failed: %d", rec.Code)
	}
	var info domain.StreamInfo
	_ = json.Unmarshal(rec.Body.Bytes(), &info)
	if !info.DirectPlayable || len(info.Copies) != 1 || info.Copies[0].Codec != "aac" {
		t.Fatalf("unexpected stream-info: %+v", info)
	}

	// 2. Direct full stream.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, authReq(http.MethodGet, "/api/v1/tracks/"+trackID+"/stream", nil))
	if rec.Code != http.StatusOK || rec.Header().Get("Accept-Ranges") != "bytes" || rec.Header().Get("X-Enfilade-Stream-Mode") != "direct" {
		t.Fatalf("unexpected full stream headers: code=%d headers=%v", rec.Code, rec.Header())
	}
	if !bytes.Equal(rec.Body.Bytes(), rawFileBytes) {
		t.Fatalf("direct stream body mismatch (got %d, want %d bytes)", rec.Body.Len(), len(rawFileBytes))
	}

	// 3. Partial Range stream (206).
	rReq := authReq(http.MethodGet, "/api/v1/tracks/"+trackID+"/stream", nil)
	rReq.Header.Set("Range", "bytes=10-39")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, rReq)
	if rec.Code != http.StatusPartialContent || rec.Header().Get("Content-Range") == "" {
		t.Fatalf("expected 206 Partial Content, got %d (%s)", rec.Code, rec.Header().Get("Content-Range"))
	}
	if !bytes.Equal(rec.Body.Bytes(), rawFileBytes[10:40]) {
		t.Fatalf("partial range bytes mismatch")
	}

	// 4. Unsatisfiable Range (416).
	badRange := authReq(http.MethodGet, "/api/v1/tracks/"+trackID+"/stream", nil)
	badRange.Header.Set("Range", "bytes=99999999-")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, badRange)
	if rec.Code != http.StatusRequestedRangeNotSatisfiable {
		t.Fatalf("expected 416, got %d", rec.Code)
	}

	// 5. Short-lived signed stream token for <audio src=...?st=...>.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, authReq(http.MethodPost, "/api/v1/tracks/"+trackID+"/stream-token", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("stream-token failed: %d", rec.Code)
	}
	var st struct {
		StreamToken string `json:"stream_token"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &st)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/tracks/"+trackID+"/stream?st="+st.StreamToken, nil))
	if rec.Code != http.StatusOK || !bytes.Equal(rec.Body.Bytes(), rawFileBytes) {
		t.Fatalf("signed stream token playback failed: %d", rec.Code)
	}

	// 6. On-the-fly FFmpeg transcode to MP3.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, authReq(http.MethodGet, "/api/v1/tracks/"+trackID+"/stream?mode=transcode&codec=mp3&max_bitrate_kbps=128", nil))
	if rec.Code != http.StatusOK || rec.Header().Get("X-Enfilade-Stream-Mode") != "transcode" || rec.Header().Get("Content-Type") != "audio/mpeg" || rec.Body.Len() == 0 {
		t.Fatalf("transcode failed: code=%d mode=%q ct=%q len=%d",
			rec.Code, rec.Header().Get("X-Enfilade-Stream-Mode"), rec.Header().Get("Content-Type"), rec.Body.Len())
	}

	// 7. Playlists CRUD + item replace.
	plBody, _ := json.Marshal(map[string]string{"name": "Favorites", "visibility": "private"})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, authReq(http.MethodPost, "/api/v1/playlists", plBody))
	if rec.Code != http.StatusCreated {
		t.Fatalf("create playlist failed: %d", rec.Code)
	}
	var pl domain.Playlist
	_ = json.Unmarshal(rec.Body.Bytes(), &pl)

	itemsBody, _ := json.Marshal(map[string][]string{"track_ids": {trackID}})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, authReq(http.MethodPut, "/api/v1/playlists/"+pl.ID+"/items", itemsBody))
	if rec.Code != http.StatusOK {
		t.Fatalf("replace items failed: %d", rec.Code)
	}
	var updated domain.Playlist
	_ = json.Unmarshal(rec.Body.Bytes(), &updated)
	if updated.ItemCount != 1 || updated.Items[0].TrackID != trackID {
		t.Fatalf("unexpected playlist items: %+v", updated)
	}

	// 8. Playback history event recording & listing.
	evBody, _ := json.Marshal(map[string]any{"track_id": trackID, "played_ms": 400, "completed": true, "position_ms": 400})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, authReq(http.MethodPost, "/api/v1/playback/events", evBody))
	if rec.Code != http.StatusCreated {
		t.Fatalf("record playback event failed: %d %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, authReq(http.MethodGet, "/api/v1/playback/history", nil))
	var hist port.Page[domain.PlaybackEvent]
	_ = json.Unmarshal(rec.Body.Bytes(), &hist)
	if len(hist.Items) != 1 || !hist.Items[0].Completed {
		t.Fatalf("unexpected history: %+v", hist)
	}
}
