package v1_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	v1 "github.com/enfilade-music/enfilade-server/internal/api/v1"
	"github.com/enfilade-music/enfilade-server/internal/app"
	"github.com/enfilade-music/enfilade-server/internal/domain"
	"github.com/enfilade-music/enfilade-server/internal/infra/auth"
	"github.com/enfilade-music/enfilade-server/internal/infra/crypto"
	"github.com/enfilade-music/enfilade-server/internal/infra/db/sqlite"
	"github.com/enfilade-music/enfilade-server/internal/metadata/ffprobe"
	"github.com/enfilade-music/enfilade-server/internal/playback"
	"github.com/enfilade-music/enfilade-server/internal/port"
	"github.com/enfilade-music/enfilade-server/internal/storage/factory"
)

func TestRemoteWebDAVCreateProbeScanAndStreamEndToEnd(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("ffprobe not installed")
	}

	// Generate a real iTunes-style .m4a (AAC-LC).
	m4aPath := filepath.Join(t.TempDir(), "remote-track.m4a")
	runFFmpeg(t,
		"-f", "lavfi", "-i", "sine=frequency=440:duration=0.35",
		"-c:a", "aac", "-b:a", "128k",
		"-metadata", "title=Remote WebDAV Track",
		"-metadata", "artist=Cloud Artist",
		"-metadata", "album=Cloud Album",
		m4aPath,
	)
	m4aBytes, err := os.ReadFile(m4aPath)
	if err != nil {
		t.Fatal(err)
	}

	// In-process authenticated WebDAV server.
	davSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, p, ok := r.BasicAuth()
		if !ok || u != "davuser" || p != "dav-secret-pass" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.Method == "PROPFIND" {
			w.Header().Set("Content-Type", "application/xml")
			w.WriteHeader(207)
			if r.Header.Get("Depth") == "0" {
				_, _ = fmt.Fprint(w, `<multistatus xmlns="DAV:"><response><href>/dav/</href><propstat><status>HTTP/1.1 200 OK</status><prop><resourcetype><collection/></resourcetype></prop></propstat></response></multistatus>`)
				return
			}
			_, _ = fmt.Fprintf(w, `<multistatus xmlns="DAV:"><response><href>/dav/remote-track.m4a</href><propstat><status>HTTP/1.1 200 OK</status><prop><getcontentlength>%d</getcontentlength><getcontenttype>audio/mp4</getcontenttype></prop></propstat></response></multistatus>`, len(m4aBytes))
			return
		}
		if !strings.HasSuffix(r.URL.Path, "/remote-track.m4a") {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if r.Method == http.MethodHead {
			w.Header().Set("Content-Length", strconv.Itoa(len(m4aBytes)))
			w.Header().Set("Content-Type", "audio/mp4")
			w.WriteHeader(http.StatusOK)
			return
		}
		if rng := r.Header.Get("Range"); rng != "" {
			spec := strings.TrimPrefix(rng, "bytes=")
			parts := strings.SplitN(spec, "-", 2)
			start, _ := strconv.Atoi(parts[0])
			end := len(m4aBytes) - 1
			if parts[1] != "" {
				end, _ = strconv.Atoi(parts[1])
			}
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(m4aBytes)))
			w.Header().Set("Content-Type", "audio/mp4")
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(m4aBytes[start : end+1])
			return
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(m4aBytes)))
		w.Header().Set("Content-Type", "audio/mp4")
		_, _ = w.Write(m4aBytes)
	}))
	defer davSrv.Close()

	// Setup server with AES-256-GCM master key.
	masterKey := make([]byte, 32)
	for i := range masterKey {
		masterKey[i] = byte(i + 7)
	}
	box, err := crypto.NewBox("k1", masterKey)
	if err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	db, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "remote.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.Migrate(ctx); err != nil {
		t.Fatal(err)
	}

	hasher := auth.NewArgon2idHasher()
	pwHash, _ := hasher.Hash("admin-pass-1")
	now := time.Now().UTC()
	_ = db.CreateUser(ctx, domain.User{
		ID: "01945f2c-0000-7000-8000-0000000000cc", Username: "admin", DisplayName: "Admin",
		PasswordHash: pwHash, Role: "admin", CreatedAt: now, UpdatedAt: now,
	})

	openProvider := func(loc domain.StorageLocation) (port.StorageProvider, error) {
		return factory.Open(loc, box)
	}
	scanner := &app.Scanner{Store: db, Extractor: ffprobe.New(), OpenProvider: openProvider}
	signer, _ := playback.NewStreamTokenSigner(nil)

	h := v1.NewHandler(v1.ServerOptions{
		Version: "0.5.0-test", Readiness: db, AuthStore: db, Hasher: hasher,
		CatalogStore: db, Scanner: scanner, SecretBox: box,
		PlaybackStore: db, StreamSigner: signer, OpenProvider: openProvider,
		Limiter: auth.NewRateLimiter(100, time.Minute),
	})

	// Login.
	loginBody, _ := json.Marshal(map[string]string{"username": "admin", "password": "admin-pass-1"})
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

	// 1. Create WebDAV storage location; verify secret password is NEVER returned.
	createBody, _ := json.Marshal(map[string]any{
		"name":          "Nextcloud",
		"provider_type": "webdav",
		"base_url":      davSrv.URL + "/dav",
		"username":      "davuser",
		"password":      "dav-secret-pass",
	})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, authReq(http.MethodPost, "/api/v1/storage-locations", createBody))
	if rec.Code != http.StatusCreated {
		t.Fatalf("create webdav location failed: %d %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "dav-secret-pass") || strings.Contains(rec.Body.String(), "k1:") {
		t.Fatalf("secret leaked in API response: %s", rec.Body.String())
	}
	var loc domain.StorageLocation
	_ = json.Unmarshal(rec.Body.Bytes(), &loc)

	// Verify secret is stored encrypted with k1: prefix in SQLite.
	stored, err := db.GetStorageLocation(ctx, loc.ID)
	if err != nil || !strings.HasPrefix(stored.SecretRef, "k1:") {
		t.Fatalf("expected encrypted k1: secret_ref in DB, got %q err=%v", stored.SecretRef, err)
	}

	// 2. Test connectivity probe.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, authReq(http.MethodPost, "/api/v1/storage-locations/"+loc.ID+"/test", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"provider":"webdav"`) {
		t.Fatalf("probe failed: %d %s", rec.Code, rec.Body.String())
	}

	// 3. Remote scan extracts real tags from .m4a stream (async 202 Accepted).
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, authReq(http.MethodPost, "/api/v1/storage-locations/"+loc.ID+"/scan", nil))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("remote scan failed: %d %s", rec.Code, rec.Body.String())
	}
	var accepted domain.ScanJob
	_ = json.Unmarshal(rec.Body.Bytes(), &accepted)
	job := waitForScanJob(t, h, authReq, accepted.ID)
	if job.Status != "completed" || job.FilesAdded != 1 {
		t.Fatalf("unexpected remote scan job: %+v", job)
	}

	// 4. Verify indexed track + direct Range streaming from WebDAV.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, authReq(http.MethodGet, "/api/v1/search?q=Remote", nil))
	var sres domain.SearchResult
	_ = json.Unmarshal(rec.Body.Bytes(), &sres)
	if len(sres.Tracks) != 1 || sres.Tracks[0].Title != "Remote WebDAV Track" {
		t.Fatalf("unexpected search result: %+v", sres.Tracks)
	}
	trackID := sres.Tracks[0].ID

	rReq := authReq(http.MethodGet, "/api/v1/tracks/"+trackID+"/stream", nil)
	rReq.Header.Set("Range", "bytes=4-23")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, rReq)
	if rec.Code != http.StatusPartialContent || !bytes.Equal(rec.Body.Bytes(), m4aBytes[4:24]) {
		t.Fatalf("remote range stream failed: code=%d len=%d", rec.Code, rec.Body.Len())
	}
}
