package v1

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/enfilade-music/enfilade-server/internal/domain"
	"github.com/enfilade-music/enfilade-server/internal/infra/db/sqlite"
	"github.com/enfilade-music/enfilade-server/internal/playback"
	"github.com/enfilade-music/enfilade-server/internal/port"
)

const streamTokenTTL = 15 * time.Minute

type playbackHandler struct {
	catalog      port.CatalogStore
	store        port.PlaybackStore
	authStore    port.AuthStore
	lastFM       *playback.LastFMClient
	signer       *playback.StreamTokenSigner
	transcoder   port.Transcoder
	openLocal    func(root string) (port.StorageProvider, error)
	openProvider func(loc domain.StorageLocation) (port.StorageProvider, error)
}

func (p *playbackHandler) register(mux *http.ServeMux, wrap func(http.Handler) http.Handler) {
	mux.Handle("GET /api/v1/tracks/{id}/stream-info", wrap(http.HandlerFunc(p.streamInfo)))
	mux.Handle("POST /api/v1/tracks/{id}/stream-token", wrap(http.HandlerFunc(p.issueStreamToken)))
	// Stream accepts either Bearer Authorization header or short-lived ?st= token.
	mux.HandleFunc("GET /api/v1/tracks/{id}/stream", p.stream)

	mux.Handle("GET /api/v1/playlists", wrap(http.HandlerFunc(p.listPlaylists)))
	mux.Handle("POST /api/v1/playlists", wrap(http.HandlerFunc(p.createPlaylist)))
	mux.Handle("GET /api/v1/playlists/{id}", wrap(http.HandlerFunc(p.getPlaylist)))
	mux.Handle("PATCH /api/v1/playlists/{id}", wrap(http.HandlerFunc(p.updatePlaylist)))
	mux.Handle("DELETE /api/v1/playlists/{id}", wrap(http.HandlerFunc(p.deletePlaylist)))
	mux.Handle("PUT /api/v1/playlists/{id}/items", wrap(http.HandlerFunc(p.replacePlaylistItems)))

	mux.Handle("POST /api/v1/playback/events", wrap(http.HandlerFunc(p.recordEvent)))
	mux.Handle("POST /api/v1/playback/scrobbles/flush", wrap(http.HandlerFunc(p.flushScrobbles)))
	mux.Handle("GET /api/v1/playback/history", wrap(http.HandlerFunc(p.listHistory)))
	mux.Handle("GET /api/v1/playlists/smart/recently-played", wrap(http.HandlerFunc(p.recentlyPlayed)))
	mux.Handle("GET /api/v1/playlists/smart/most-played", wrap(http.HandlerFunc(p.mostPlayed)))
}

type smartPlaylistStore interface {
	ListRecentlyPlayed(ctx context.Context, userID string, limit int) ([]sqlite.SmartPlaylistEntry, error)
	ListMostPlayed(ctx context.Context, userID string, limit int) ([]sqlite.SmartPlaylistEntry, error)
}

func (p *playbackHandler) flushScrobbles(w http.ResponseWriter, r *http.Request) {
	if !requireAdmin(w, r) {
		return
	}
	if p.lastFM == nil {
		writeProblem(w, r, ProblemDetails{
			Type:   "https://enfilade.org/errors/disabled",
			Title:  "Last.fm scrobbling is disabled",
			Status: http.StatusServiceUnavailable,
			Detail: "Configure Last.fm API credentials to enable scrobble flushing.",
			Code:   "FEATURE_DISABLED",
		})
		return
	}
	qStore, ok := p.store.(playback.ScrobbleQueueStore)
	if !ok {
		writeInternal(w, r)
		return
	}
	id, _ := authIdentityFromContext(r.Context())
	lookup := func(ctx context.Context, trackID string) (playback.TrackMetadata, bool, error) {
		tr, err := p.catalog.GetTrackDetail(ctx, trackID)
		if err != nil {
			return playback.TrackMetadata{}, false, nil
		}
		artist := ""
		if len(tr.ArtistNames) > 0 {
			artist = tr.ArtistNames[0]
		}
		return playback.TrackMetadata{
			Artist:     artist,
			Title:      tr.Title,
			Album:      tr.AlbumTitle,
			DurationMS: tr.DurationMS,
		}, true, nil
	}
	res, err := playback.FlushPendingScrobbles(r.Context(), qStore, p.lastFM, lookup, id.UserID, time.Now().UTC())
	if err != nil {
		writeProblem(w, r, ProblemDetails{
			Type:   "https://enfilade.org/errors/upstream",
			Title:  "Last.fm scrobble flush failed",
			Status: http.StatusBadGateway,
			Detail: err.Error(),
			Code:   "LASTFM_ERROR",
		})
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (p *playbackHandler) recentlyPlayed(w http.ResponseWriter, r *http.Request) {
	id, _ := authIdentityFromContext(r.Context())
	sp, ok := p.store.(smartPlaylistStore)
	if !ok {
		writeJSON(w, http.StatusOK, map[string]any{"items": []any{}})
		return
	}
	items, err := sp.ListRecentlyPlayed(r.Context(), id.UserID, queryLimit(r))
	if err != nil {
		writeInternal(w, r)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (p *playbackHandler) mostPlayed(w http.ResponseWriter, r *http.Request) {
	id, _ := authIdentityFromContext(r.Context())
	sp, ok := p.store.(smartPlaylistStore)
	if !ok {
		writeJSON(w, http.StatusOK, map[string]any{"items": []any{}})
		return
	}
	items, err := sp.ListMostPlayed(r.Context(), id.UserID, queryLimit(r))
	if err != nil {
		writeInternal(w, r)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (p *playbackHandler) streamInfo(w http.ResponseWriter, r *http.Request) {
	tr, err := p.catalog.GetTrackDetail(r.Context(), r.PathValue("id"))
	if err != nil {
		handleCatalogErr(w, r, err)
		return
	}
	copies := make([]domain.StreamCopyInfo, 0, len(tr.Files))
	recID := ""
	for _, f := range tr.Files {
		copies = append(copies, domain.StreamCopyInfo{
			FileID:            f.ID,
			StorageLocationID: f.StorageLocationID,
			Codec:             f.Codec,
			Container:         f.Container,
			BitrateKBPS:       f.BitrateKBPS,
			SampleRateHZ:      f.SampleRateHZ,
			BitDepth:          f.BitDepth,
			Channels:          f.Channels,
			SizeBytes:         f.SizeBytes,
			Status:            f.Status,
		})
		if recID == "" && f.Status == "active" {
			recID = f.ID
		}
	}
	writeJSON(w, http.StatusOK, domain.StreamInfo{
		TrackID:        tr.ID,
		RecommendedID:  recID,
		DirectPlayable: recID != "",
		Copies:         copies,
	})
}

func (p *playbackHandler) issueStreamToken(w http.ResponseWriter, r *http.Request) {
	id, ok := authIdentityFromContext(r.Context())
	if !ok {
		writeUnauthorized(w, r, "Authentication required.")
		return
	}
	trackID := r.PathValue("id")
	if _, err := p.catalog.GetTrackDetail(r.Context(), trackID); err != nil {
		handleCatalogErr(w, r, err)
		return
	}
	if p.signer == nil {
		writeInternal(w, r)
		return
	}
	tok, exp, err := p.signer.Issue(id.UserID, id.DeviceID, trackID, streamTokenTTL, time.Now())
	if err != nil {
		writeInternal(w, r)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"stream_token": tok,
		"expires_at":   exp.Format(time.RFC3339),
	})
}

func (p *playbackHandler) authenticateStream(r *http.Request, trackID string) bool {
	if st := strings.TrimSpace(r.URL.Query().Get("st")); st != "" && p.signer != nil {
		_, _, err := p.signer.Verify(st, trackID, time.Now())
		return err == nil
	}
	if tok, ok := bearerToken(r.Header.Get("Authorization")); ok && p.authStore != nil {
		// Use same hashed session lookup via auth helper.
		sess, err := p.authStore.GetSessionByAccessHash(r.Context(), hashBearer(tok))
		if err != nil || sess.RevokedAt != nil || time.Now().UTC().After(sess.AccessExpiresAt) {
			return false
		}
		return true
	}
	return false
}

func (p *playbackHandler) stream(w http.ResponseWriter, r *http.Request) {
	trackID := r.PathValue("id")
	if !p.authenticateStream(r, trackID) {
		writeUnauthorized(w, r, "Valid bearer token or stream token (?st=) required.")
		return
	}

	ctx := r.Context()
	tr, err := p.catalog.GetTrackDetail(ctx, trackID)
	if err != nil {
		handleCatalogErr(w, r, err)
		return
	}

	fileID := r.URL.Query().Get("file_id")
	var chosen *domain.MusicFile
	for i := range tr.Files {
		f := &tr.Files[i]
		if f.Status != "active" {
			continue
		}
		if fileID != "" && f.ID == fileID {
			chosen = f
			break
		}
		if fileID == "" && chosen == nil {
			chosen = f
		}
	}
	if chosen == nil {
		writeProblem(w, r, ProblemDetails{
			Type:      "https://enfilade.org/errors/storage-unavailable",
			Title:     "No active audio file available",
			Status:    http.StatusServiceUnavailable,
			Code:      "STORAGE_UNAVAILABLE",
			Retryable: true,
		})
		return
	}

	loc, err := p.catalog.GetStorageLocation(ctx, chosen.StorageLocationID)
	if err != nil {
		writeProblem(w, r, ProblemDetails{
			Type:      "https://enfilade.org/errors/storage-unavailable",
			Title:     "Storage provider unavailable",
			Status:    http.StatusServiceUnavailable,
			Code:      "STORAGE_UNAVAILABLE",
			Retryable: true,
		})
		return
	}

	mode := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("mode")))
	if mode == "" {
		mode = "direct"
	}

	// Optional transcoding path (currently local files only).
	if mode == "transcode" {
		if loc.ProviderType != "local" {
			writeProblem(w, r, ProblemDetails{
				Type:   "https://enfilade.org/errors/transcode-failed",
				Title:  "Transcoding not yet supported for remote providers",
				Status: http.StatusBadRequest,
				Code:   "TRANSCODE_FAILED",
			})
			return
		}
		var cfg domain.LocalStorageConfig
		if err := json.Unmarshal([]byte(loc.ConfigJSON), &cfg); err != nil || cfg.Path == "" {
			writeInternal(w, r)
			return
		}
		if p.transcoder == nil {
			writeProblem(w, r, ProblemDetails{
				Type:   "https://enfilade.org/errors/transcode-failed",
				Title:  "Transcoding unavailable",
				Status: http.StatusServiceUnavailable,
				Code:   "TRANSCODE_FAILED",
			})
			return
		}
		bitrate, _ := strconv.Atoi(r.URL.Query().Get("max_bitrate_kbps"))
		startMS, _ := strconv.ParseInt(r.URL.Query().Get("start_ms"), 10, 64)
		fullPath := filepath.Join(cfg.Path, filepath.FromSlash(chosen.ObjectKey))
		ts, err := p.transcoder.Start(ctx, port.TranscodeRequest{
			InputPath:   fullPath,
			Codec:       r.URL.Query().Get("codec"),
			BitrateKBPS: bitrate,
			StartMS:     startMS,
		})
		if err != nil {
			writeProblem(w, r, ProblemDetails{
				Type:   "https://enfilade.org/errors/transcode-failed",
				Title:  "Transcoding failed",
				Status: http.StatusBadRequest,
				Detail: err.Error(),
				Code:   "TRANSCODE_FAILED",
			})
			return
		}
		defer func() { _ = ts.Body.Close() }()
		w.Header().Set("Content-Type", ts.ContentType)
		w.Header().Set("X-Enfilade-Stream-Mode", "transcode")
		w.Header().Set("X-Enfilade-Source-Codec", chosen.Codec)
		w.WriteHeader(http.StatusOK)
		_, _ = io.Copy(w, ts.Body)
		return
	}

	// Direct streaming path (default) across local, WebDAV, and S3 with RFC 9110 Range support.
	var provider port.StorageProvider
	switch {
	case p.openProvider != nil:
		provider, err = p.openProvider(loc)
	case loc.ProviderType == "local" && p.openLocal != nil:
		var cfg domain.LocalStorageConfig
		if err = json.Unmarshal([]byte(loc.ConfigJSON), &cfg); err == nil && cfg.Path != "" {
			provider, err = p.openLocal(cfg.Path)
		}
	default:
		err = domain.ErrUnavailable
	}
	if err != nil {
		writeProblem(w, r, ProblemDetails{
			Type:      "https://enfilade.org/errors/storage-unavailable",
			Title:     "Storage provider unavailable",
			Status:    http.StatusServiceUnavailable,
			Code:      "STORAGE_UNAVAILABLE",
			Retryable: true,
		})
		return
	}
	defer func() { _ = provider.Close() }()

	meta, err := provider.Stat(ctx, chosen.ObjectKey)
	if err != nil {
		writeProblem(w, r, ProblemDetails{
			Type:      "https://enfilade.org/errors/storage-unavailable",
			Title:     "Audio file unavailable",
			Status:    http.StatusServiceUnavailable,
			Code:      "STORAGE_UNAVAILABLE",
			Retryable: true,
		})
		return
	}

	rng, err := playback.ParseSingleRange(r.Header.Get("Range"), meta.Size)
	if err != nil {
		w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", meta.Size))
		writeProblem(w, r, ProblemDetails{
			Type:   "https://enfilade.org/errors/range-not-satisfiable",
			Title:  "Range not satisfiable",
			Status: http.StatusRequestedRangeNotSatisfiable,
			Code:   "RANGE_NOT_SATISFIABLE",
		})
		return
	}

	h, err := provider.Open(ctx, chosen.ObjectKey, rng)
	if err != nil {
		if errors.Is(err, domain.ErrInvalidRange) {
			w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", meta.Size))
			writeProblem(w, r, ProblemDetails{
				Type:   "https://enfilade.org/errors/range-not-satisfiable",
				Title:  "Range not satisfiable",
				Status: http.StatusRequestedRangeNotSatisfiable,
				Code:   "RANGE_NOT_SATISFIABLE",
			})
			return
		}
		writeProblem(w, r, ProblemDetails{
			Type:      "https://enfilade.org/errors/storage-unavailable",
			Title:     "Audio file unavailable",
			Status:    http.StatusServiceUnavailable,
			Code:      "STORAGE_UNAVAILABLE",
			Retryable: true,
		})
		return
	}
	defer func() { _ = h.Body.Close() }()

	w.Header().Set("Content-Type", h.ContentType)
	w.Header().Set("Accept-Ranges", "bytes")
	w.Header().Set("X-Enfilade-Stream-Mode", "direct")
	if h.Partial {
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", h.RangeStart, h.RangeEnd, h.Size))
		w.Header().Set("Content-Length", strconv.FormatInt(h.RangeEnd-h.RangeStart+1, 10))
		w.WriteHeader(http.StatusPartialContent)
	} else {
		w.Header().Set("Content-Length", strconv.FormatInt(h.Size, 10))
		w.WriteHeader(http.StatusOK)
	}
	_, _ = io.Copy(w, h.Body)
}

func (p *playbackHandler) listPlaylists(w http.ResponseWriter, r *http.Request) {
	id, _ := authIdentityFromContext(r.Context())
	items, err := p.store.ListPlaylists(r.Context(), id.UserID)
	if err != nil {
		writeInternal(w, r)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

type playlistReq struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Visibility  string `json:"visibility"`
}

func (p *playbackHandler) createPlaylist(w http.ResponseWriter, r *http.Request) {
	id, _ := authIdentityFromContext(r.Context())
	var req playlistReq
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<14)).Decode(&req); err != nil {
		writeValidation(w, r, "Invalid playlist body.")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" {
		writeValidation(w, r, "Playlist name is required.")
		return
	}
	vis := normalizeVisibility(req.Visibility)
	pid, err := domain.NewID()
	if err != nil {
		writeInternal(w, r)
		return
	}
	now := time.Now().UTC()
	pl := domain.Playlist{
		ID:          pid,
		UserID:      id.UserID,
		Name:        req.Name,
		Description: strings.TrimSpace(req.Description),
		Visibility:  vis,
		Items:       []domain.PlaylistItem{},
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	if err := p.store.CreatePlaylist(r.Context(), pl); err != nil {
		writeInternal(w, r)
		return
	}
	writeJSON(w, http.StatusCreated, pl)
}

func (p *playbackHandler) getPlaylist(w http.ResponseWriter, r *http.Request) {
	id, _ := authIdentityFromContext(r.Context())
	pl, err := p.store.GetPlaylist(r.Context(), id.UserID, r.PathValue("id"))
	if err != nil {
		handleCatalogErr(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, pl)
}

func (p *playbackHandler) updatePlaylist(w http.ResponseWriter, r *http.Request) {
	id, _ := authIdentityFromContext(r.Context())
	var req playlistReq
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<14)).Decode(&req); err != nil {
		writeValidation(w, r, "Invalid playlist body.")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" {
		writeValidation(w, r, "Playlist name is required.")
		return
	}
	pl, err := p.store.UpdatePlaylist(r.Context(), id.UserID, r.PathValue("id"), req.Name, strings.TrimSpace(req.Description), normalizeVisibility(req.Visibility), time.Now().UTC())
	if err != nil {
		handleCatalogErr(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, pl)
}

func (p *playbackHandler) deletePlaylist(w http.ResponseWriter, r *http.Request) {
	id, _ := authIdentityFromContext(r.Context())
	if err := p.store.DeletePlaylist(r.Context(), id.UserID, r.PathValue("id")); err != nil {
		handleCatalogErr(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (p *playbackHandler) replacePlaylistItems(w http.ResponseWriter, r *http.Request) {
	id, _ := authIdentityFromContext(r.Context())
	var body struct {
		TrackIDs []string `json:"track_ids"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<18)).Decode(&body); err != nil {
		writeValidation(w, r, "Invalid playlist items body.")
		return
	}
	pl, err := p.store.ReplacePlaylistItems(r.Context(), id.UserID, r.PathValue("id"), body.TrackIDs, time.Now().UTC())
	if err != nil {
		handleCatalogErr(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, pl)
}

func (p *playbackHandler) recordEvent(w http.ResponseWriter, r *http.Request) {
	id, _ := authIdentityFromContext(r.Context())
	var req struct {
		TrackID     string `json:"track_id"`
		MusicFileID string `json:"music_file_id"`
		StartedAt   string `json:"started_at"`
		PlayedMS    int64  `json:"played_ms"`
		Completed   bool   `json:"completed"`
		PositionMS  int64  `json:"position_ms"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<14)).Decode(&req); err != nil || strings.TrimSpace(req.TrackID) == "" {
		writeValidation(w, r, "track_id is required.")
		return
	}
	evID, err := domain.NewID()
	if err != nil {
		writeInternal(w, r)
		return
	}
	startedAt := time.Now().UTC()
	if strings.TrimSpace(req.StartedAt) != "" {
		if parsed, parseErr := time.Parse(time.RFC3339Nano, req.StartedAt); parseErr == nil {
			startedAt = parsed.UTC()
		} else if parsed, parseErr := time.Parse(time.RFC3339, req.StartedAt); parseErr == nil {
			startedAt = parsed.UTC()
		}
	}
	ev := domain.PlaybackEvent{
		ID:          evID,
		UserID:      id.UserID,
		DeviceID:    id.DeviceID,
		TrackID:     req.TrackID,
		MusicFileID: req.MusicFileID,
		StartedAt:   startedAt,
		PlayedMS:    req.PlayedMS,
		Completed:   req.Completed,
		PositionMS:  req.PositionMS,
	}
	if err := p.store.RecordPlaybackEvent(r.Context(), ev); err != nil {
		writeInternal(w, r)
		return
	}
	writeJSON(w, http.StatusCreated, ev)
}

func (p *playbackHandler) listHistory(w http.ResponseWriter, r *http.Request) {
	id, _ := authIdentityFromContext(r.Context())
	page, err := p.store.ListPlaybackHistory(r.Context(), id.UserID, r.URL.Query().Get("cursor"), queryLimit(r))
	if err != nil {
		writeInternal(w, r)
		return
	}
	writeJSON(w, http.StatusOK, page)
}

func normalizeVisibility(v string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "shared", "public":
		return strings.ToLower(strings.TrimSpace(v))
	default:
		return "private"
	}
}
