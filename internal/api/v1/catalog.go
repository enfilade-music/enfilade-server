package v1

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/enfilade-music/enfilade-server/internal/app"
	"github.com/enfilade-music/enfilade-server/internal/domain"
	"github.com/enfilade-music/enfilade-server/internal/infra/cache"
	"github.com/enfilade-music/enfilade-server/internal/infra/crypto"
	"github.com/enfilade-music/enfilade-server/internal/metadata"
	"github.com/enfilade-music/enfilade-server/internal/port"
)

type catalogHandler struct {
	store        port.CatalogStore
	scanner      *app.Scanner
	artworkCache *cache.ArtworkCache
	secretBox    *crypto.Box
	musicBrainz  *metadata.MusicBrainzClient
	openProvider func(loc domain.StorageLocation) (port.StorageProvider, error)
}

func (c *catalogHandler) register(mux *http.ServeMux, wrap func(http.Handler) http.Handler) {
	mux.Handle("GET /api/v1/storage-locations", wrap(http.HandlerFunc(c.listStorageLocations)))
	mux.Handle("POST /api/v1/storage-locations", wrap(http.HandlerFunc(c.createStorageLocation)))
	mux.Handle("GET /api/v1/storage-locations/{id}", wrap(http.HandlerFunc(c.getStorageLocation)))
	mux.Handle("POST /api/v1/storage-locations/{id}/test", wrap(http.HandlerFunc(c.testStorageLocation)))
	mux.Handle("POST /api/v1/storage-locations/{id}/scan", wrap(http.HandlerFunc(c.scanStorageLocation)))

	mux.Handle("GET /api/v1/artists", wrap(http.HandlerFunc(c.listArtists)))
	mux.Handle("GET /api/v1/albums", wrap(http.HandlerFunc(c.listAlbums)))
	mux.Handle("GET /api/v1/albums/{id}", wrap(http.HandlerFunc(c.getAlbum)))
	mux.Handle("POST /api/v1/albums/{id}/fetch-artwork", wrap(http.HandlerFunc(c.fetchAlbumArtwork)))
	mux.Handle("POST /api/v1/albums/{id}/artwork", wrap(http.HandlerFunc(c.uploadAlbumArtwork)))
	mux.Handle("GET /api/v1/tracks", wrap(http.HandlerFunc(c.listTracks)))
	mux.Handle("GET /api/v1/tracks/{id}", wrap(http.HandlerFunc(c.getTrack)))
	mux.Handle("PATCH /api/v1/tracks/{id}/overrides", wrap(http.HandlerFunc(c.updateTrackOverrides)))

	mux.Handle("GET /api/v1/search", wrap(http.HandlerFunc(c.search)))
	mux.Handle("GET /api/v1/artwork/{id}", wrap(http.HandlerFunc(c.getArtwork)))
	mux.Handle("GET /api/v1/jobs", wrap(http.HandlerFunc(c.listJobs)))
	mux.Handle("GET /api/v1/jobs/{id}", wrap(http.HandlerFunc(c.getJob)))
	mux.Handle("GET /api/v1/metadata/musicbrainz/releases", wrap(http.HandlerFunc(c.lookupMusicBrainzReleases)))
}

func (c *catalogHandler) lookupMusicBrainzReleases(w http.ResponseWriter, r *http.Request) {
	if c.musicBrainz == nil {
		writeProblem(w, r, ProblemDetails{
			Type:   "https://enfilade.org/errors/disabled",
			Title:  "MusicBrainz enrichment is disabled",
			Status: http.StatusServiceUnavailable,
			Detail: "Set ENFILADE_MUSICBRAINZ_ENABLED=true to enable opt-in release lookup.",
			Code:   "FEATURE_DISABLED",
		})
		return
	}
	album := strings.TrimSpace(r.URL.Query().Get("album"))
	if album == "" {
		writeValidation(w, r, "album query parameter is required.")
		return
	}
	artist := strings.TrimSpace(r.URL.Query().Get("artist"))
	matches, err := c.musicBrainz.LookupRelease(r.Context(), artist, album, queryLimit(r))
	if err != nil {
		writeProblem(w, r, ProblemDetails{
			Type:      "https://enfilade.org/errors/upstream",
			Title:     "MusicBrainz lookup failed",
			Status:    http.StatusBadGateway,
			Detail:    err.Error(),
			Code:      "UPSTREAM_ERROR",
			Retryable: true,
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": matches})
}

type artworkSaver interface {
	SaveAlbumArtwork(ctx context.Context, albumID, contentHash, mimeType, storageRef, source string, now time.Time) (string, error)
}

func extForArtworkMime(mime string) string {
	switch strings.ToLower(strings.TrimSpace(mime)) {
	case "image/png":
		return ".png"
	case "image/webp":
		return ".webp"
	default:
		return ".jpg"
	}
}

func (c *catalogHandler) fetchAlbumArtwork(w http.ResponseWriter, r *http.Request) {
	if !requireAdmin(w, r) {
		return
	}
	if c.musicBrainz == nil {
		writeProblem(w, r, ProblemDetails{
			Type:   "https://enfilade.org/errors/disabled",
			Title:  "MusicBrainz enrichment is disabled",
			Status: http.StatusServiceUnavailable,
			Detail: "Set ENFILADE_MUSICBRAINZ_ENABLED=true to fetch album artwork.",
			Code:   "FEATURE_DISABLED",
		})
		return
	}
	if c.artworkCache == nil {
		writeInternal(w, r)
		return
	}
	saver, ok := c.store.(artworkSaver)
	if !ok {
		writeInternal(w, r)
		return
	}
	albumID := r.PathValue("id")
	al, _, err := c.store.GetAlbumDetail(r.Context(), albumID)
	if err != nil {
		handleCatalogErr(w, r, err)
		return
	}
	matches, err := c.musicBrainz.LookupRelease(r.Context(), al.ArtistName, al.Title, 5)
	if err != nil {
		writeProblem(w, r, ProblemDetails{
			Type:      "https://enfilade.org/errors/upstream",
			Title:     "MusicBrainz lookup failed",
			Status:    http.StatusBadGateway,
			Detail:    err.Error(),
			Code:      "UPSTREAM_ERROR",
			Retryable: true,
		})
		return
	}
	var imgData []byte
	var imgMime string
	var matchedMBID string
	var lastFetchErr string
	for _, m := range matches {
		data, ct, fetchErr := c.musicBrainz.FetchCoverArt(r.Context(), m.MBID)
		if fetchErr == nil && len(data) > 0 {
			imgData = data
			imgMime = ct
			matchedMBID = m.MBID
			break
		}
		if fetchErr != nil {
			lastFetchErr = fetchErr.Error()
		}
		if m.ReleaseGroupMBID != "" {
			data, ct, fetchErr = c.musicBrainz.FetchReleaseGroupCoverArt(r.Context(), m.ReleaseGroupMBID)
			if fetchErr == nil && len(data) > 0 {
				imgData = data
				imgMime = ct
				matchedMBID = m.ReleaseGroupMBID
				break
			}
			if fetchErr != nil {
				lastFetchErr = fetchErr.Error()
			}
		}
	}
	if len(imgData) == 0 {
		detail := "No cover art found in Cover Art Archive for this album."
		if lastFetchErr != "" {
			detail += " Last error: " + lastFetchErr
		}
		writeProblem(w, r, ProblemDetails{
			Type:   "https://enfilade.org/errors/not-found",
			Title:  "No cover art found",
			Status: http.StatusNotFound,
			Detail: detail,
			Code:   "NOT_FOUND",
		})
		return
	}
	hash, ref, err := c.artworkCache.Put(imgData, extForArtworkMime(imgMime))
	if err != nil {
		writeInternal(w, r)
		return
	}
	artID, err := saver.SaveAlbumArtwork(r.Context(), albumID, hash, imgMime, ref, "external", time.Now().UTC())
	if err != nil {
		writeInternal(w, r)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"artwork_id": artID,
		"mbid":       matchedMBID,
		"source":     "coverartarchive",
	})
}

func (c *catalogHandler) uploadAlbumArtwork(w http.ResponseWriter, r *http.Request) {
	if !requireAdmin(w, r) {
		return
	}
	if c.artworkCache == nil {
		writeInternal(w, r)
		return
	}
	saver, ok := c.store.(artworkSaver)
	if !ok {
		writeInternal(w, r)
		return
	}
	albumID := r.PathValue("id")
	if _, _, err := c.store.GetAlbumDetail(r.Context(), albumID); err != nil {
		handleCatalogErr(w, r, err)
		return
	}
	const maxUpload = 15 << 20
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxUpload))
	if err != nil || len(data) == 0 {
		writeValidation(w, r, "Image body (max 15 MiB) is required.")
		return
	}
	ct := strings.ToLower(strings.TrimSpace(strings.Split(r.Header.Get("Content-Type"), ";")[0]))
	switch ct {
	case "image/jpeg", "image/png", "image/webp":
	default:
		ct = http.DetectContentType(data)
		switch ct {
		case "image/jpeg", "image/png", "image/webp":
		default:
			writeValidation(w, r, "Unsupported image type (expected image/jpeg, image/png, or image/webp).")
			return
		}
	}
	hash, ref, err := c.artworkCache.Put(data, extForArtworkMime(ct))
	if err != nil {
		writeInternal(w, r)
		return
	}
	artID, err := saver.SaveAlbumArtwork(r.Context(), albumID, hash, ct, ref, "manual", time.Now().UTC())
	if err != nil {
		writeInternal(w, r)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"artwork_id": artID,
		"source":     "manual",
	})
}

func (c *catalogHandler) listStorageLocations(w http.ResponseWriter, r *http.Request) {
	locs, err := c.store.ListStorageLocations(r.Context())
	if err != nil {
		writeInternal(w, r)
		return
	}
	if locs == nil {
		locs = []domain.StorageLocation{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": locs})
}

type createStorageRequest struct {
	Name         string `json:"name"`
	ProviderType string `json:"provider_type"`
	// local
	Path string `json:"path"`
	// webdav
	BaseURL  string `json:"base_url"`
	Username string `json:"username"`
	Password string `json:"password"`
	// s3
	Endpoint  string `json:"endpoint"`
	Bucket    string `json:"bucket"`
	Region    string `json:"region"`
	AccessKey string `json:"access_key"`
	SecretKey string `json:"secret_key"`
	PathStyle bool   `json:"path_style"`
}

func (c *catalogHandler) createStorageLocation(w http.ResponseWriter, r *http.Request) {
	if !requireAdmin(w, r) {
		return
	}
	var req createStorageRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
		writeValidation(w, r, "Invalid request body.")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	req.ProviderType = strings.ToLower(strings.TrimSpace(req.ProviderType))
	if req.ProviderType == "" {
		req.ProviderType = "local"
	}
	if req.Name == "" {
		writeValidation(w, r, "name is required.")
		return
	}

	var cfgBytes []byte
	var secretRef string
	var err error

	switch req.ProviderType {
	case "local":
		if strings.TrimSpace(req.Path) == "" {
			writeValidation(w, r, "path is required for local storage.")
			return
		}
		cfgBytes, _ = json.Marshal(domain.LocalStorageConfig{Path: req.Path})

	case "webdav":
		if strings.TrimSpace(req.BaseURL) == "" {
			writeValidation(w, r, "base_url is required for webdav storage.")
			return
		}
		cfgBytes, _ = json.Marshal(domain.WebDAVStorageConfig{
			BaseURL:  strings.TrimSpace(req.BaseURL),
			Username: strings.TrimSpace(req.Username),
		})
		if req.Password != "" {
			if c.secretBox == nil {
				writeValidation(w, r, "ENFILADE_MASTER_KEY must be configured to store remote credentials.")
				return
			}
			secretRef, err = c.secretBox.Encrypt([]byte(req.Password))
			if err != nil {
				writeInternal(w, r)
				return
			}
		}

	case "s3":
		if strings.TrimSpace(req.Endpoint) == "" || strings.TrimSpace(req.Bucket) == "" {
			writeValidation(w, r, "endpoint and bucket are required for s3 storage.")
			return
		}
		cfgBytes, _ = json.Marshal(domain.S3StorageConfig{
			Endpoint:  strings.TrimSpace(req.Endpoint),
			Bucket:    strings.TrimSpace(req.Bucket),
			Region:    strings.TrimSpace(req.Region),
			AccessKey: strings.TrimSpace(req.AccessKey),
			PathStyle: req.PathStyle,
		})
		if req.SecretKey != "" {
			if c.secretBox == nil {
				writeValidation(w, r, "ENFILADE_MASTER_KEY must be configured to store remote credentials.")
				return
			}
			secretRef, err = c.secretBox.Encrypt([]byte(req.SecretKey))
			if err != nil {
				writeInternal(w, r)
				return
			}
		}

	default:
		writeValidation(w, r, "provider_type must be one of: local, webdav, s3.")
		return
	}

	id, err := domain.NewID()
	if err != nil {
		writeInternal(w, r)
		return
	}
	now := time.Now().UTC()
	loc := domain.StorageLocation{
		ID:           id,
		Name:         req.Name,
		ProviderType: req.ProviderType,
		ConfigJSON:   string(cfgBytes),
		SecretRef:    secretRef,
		ReadOnly:     true,
		HealthStatus: "unknown",
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	if err := c.store.CreateStorageLocation(r.Context(), loc); err != nil {
		writeInternal(w, r)
		return
	}
	writeJSON(w, http.StatusCreated, loc)
}

func (c *catalogHandler) testStorageLocation(w http.ResponseWriter, r *http.Request) {
	if !requireAdmin(w, r) {
		return
	}
	loc, err := c.store.GetStorageLocation(r.Context(), r.PathValue("id"))
	if err != nil {
		handleCatalogErr(w, r, err)
		return
	}
	if c.openProvider == nil {
		writeInternal(w, r)
		return
	}
	provider, err := c.openProvider(loc)
	if err != nil {
		writeProblem(w, r, ProblemDetails{
			Type:   "https://enfilade.org/errors/storage-unavailable",
			Title:  "Provider initialization failed",
			Status: http.StatusServiceUnavailable,
			Detail: err.Error(),
			Code:   "STORAGE_UNAVAILABLE",
		})
		return
	}
	defer func() { _ = provider.Close() }()

	if err := provider.HealthCheck(r.Context()); err != nil {
		_ = c.store.UpdateStorageHealth(r.Context(), loc.ID, "offline", err.Error(), nil)
		code := "STORAGE_UNAVAILABLE"
		if errors.Is(err, domain.ErrAuthExpired) {
			code = "STORAGE_AUTH_EXPIRED"
		}
		writeProblem(w, r, ProblemDetails{
			Type:      "https://enfilade.org/errors/storage-unavailable",
			Title:     "Storage health check failed",
			Status:    http.StatusServiceUnavailable,
			Detail:    err.Error(),
			Code:      code,
			Retryable: code == "STORAGE_UNAVAILABLE",
		})
		return
	}
	_ = c.store.UpdateStorageHealth(r.Context(), loc.ID, "healthy", "", nil)
	writeJSON(w, http.StatusOK, map[string]any{
		"status":       "healthy",
		"provider":     provider.Type(),
		"capabilities": provider.Capabilities(),
	})
}

func (c *catalogHandler) getStorageLocation(w http.ResponseWriter, r *http.Request) {
	loc, err := c.store.GetStorageLocation(r.Context(), r.PathValue("id"))
	if err != nil {
		handleCatalogErr(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, loc)
}

func (c *catalogHandler) scanStorageLocation(w http.ResponseWriter, r *http.Request) {
	if !requireAdmin(w, r) {
		return
	}
	loc, err := c.store.GetStorageLocation(r.Context(), r.PathValue("id"))
	if err != nil {
		handleCatalogErr(w, r, err)
		return
	}
	if c.scanner == nil {
		writeProblem(w, r, ProblemDetails{
			Type:   "https://enfilade.org/errors/internal",
			Title:  "Scanner not configured",
			Status: http.StatusServiceUnavailable,
			Code:   "INTERNAL_ERROR",
		})
		return
	}
	job, err := c.scanner.PrepareScanJob(r.Context(), loc)
	if err != nil {
		writeInternal(w, r)
		return
	}
	bgCtx := context.WithoutCancel(r.Context())
	go func() {
		_, _ = c.scanner.RunScanJob(bgCtx, job, loc)
	}()
	writeJSON(w, http.StatusAccepted, job)
}

func (c *catalogHandler) listArtists(w http.ResponseWriter, r *http.Request) {
	page, err := c.store.ListArtists(r.Context(), r.URL.Query().Get("cursor"), queryLimit(r))
	if err != nil {
		writeInternal(w, r)
		return
	}
	writeJSON(w, http.StatusOK, page)
}

func (c *catalogHandler) listAlbums(w http.ResponseWriter, r *http.Request) {
	page, err := c.store.ListAlbums(r.Context(), r.URL.Query().Get("cursor"), queryLimit(r))
	if err != nil {
		writeInternal(w, r)
		return
	}
	writeJSON(w, http.StatusOK, page)
}

func (c *catalogHandler) getAlbum(w http.ResponseWriter, r *http.Request) {
	al, tracks, err := c.store.GetAlbumDetail(r.Context(), r.PathValue("id"))
	if err != nil {
		handleCatalogErr(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"album": al, "tracks": tracks})
}

func (c *catalogHandler) listTracks(w http.ResponseWriter, r *http.Request) {
	page, err := c.store.ListTracks(r.Context(), r.URL.Query().Get("cursor"), queryLimit(r))
	if err != nil {
		writeInternal(w, r)
		return
	}
	writeJSON(w, http.StatusOK, page)
}

func (c *catalogHandler) getTrack(w http.ResponseWriter, r *http.Request) {
	tr, err := c.store.GetTrackDetail(r.Context(), r.PathValue("id"))
	if err != nil {
		handleCatalogErr(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, tr)
}

func (c *catalogHandler) updateTrackOverrides(w http.ResponseWriter, r *http.Request) {
	if !requireAdmin(w, r) {
		return
	}
	var ov domain.TrackOverrides
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<14)).Decode(&ov); err != nil {
		writeValidation(w, r, "Invalid overrides payload.")
		return
	}
	tr, err := c.store.UpdateTrackOverrides(r.Context(), r.PathValue("id"), ov, time.Now().UTC())
	if err != nil {
		handleCatalogErr(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, tr)
}

func (c *catalogHandler) search(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	res, err := c.store.Search(r.Context(), q, queryLimit(r))
	if err != nil {
		writeInternal(w, r)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (c *catalogHandler) getArtwork(w http.ResponseWriter, r *http.Request) {
	aw, err := c.store.GetArtwork(r.Context(), r.PathValue("id"))
	if err != nil {
		handleCatalogErr(w, r, err)
		return
	}
	if c.artworkCache == nil || aw.StorageRef == "" {
		handleCatalogErr(w, r, domain.ErrNotFound)
		return
	}
	data, err := c.artworkCache.Get(aw.StorageRef)
	if err != nil {
		handleCatalogErr(w, r, domain.ErrNotFound)
		return
	}
	w.Header().Set("Content-Type", aw.MimeType)
	w.Header().Set("ETag", `"`+aw.ContentHash+`"`)
	w.Header().Set("Cache-Control", "public, max-age=86400")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

func (c *catalogHandler) listJobs(w http.ResponseWriter, r *http.Request) {
	jobs, err := c.store.ListScanJobs(r.Context(), queryLimit(r))
	if err != nil {
		writeInternal(w, r)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": jobs})
}

func (c *catalogHandler) getJob(w http.ResponseWriter, r *http.Request) {
	job, err := c.store.GetScanJob(r.Context(), r.PathValue("id"))
	if err != nil {
		handleCatalogErr(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, job)
}

func queryLimit(r *http.Request) int {
	raw := r.URL.Query().Get("limit")
	if raw == "" {
		return 50
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return 50
	}
	if n > 500 {
		return 500
	}
	return n
}

func writeValidation(w http.ResponseWriter, r *http.Request, detail string) {
	writeProblem(w, r, ProblemDetails{
		Type:   "https://enfilade.org/errors/validation",
		Title:  "Validation error",
		Status: http.StatusBadRequest,
		Detail: detail,
		Code:   "VALIDATION_ERROR",
	})
}

func handleCatalogErr(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, domain.ErrNotFound) {
		writeProblem(w, r, ProblemDetails{
			Type:   "https://enfilade.org/errors/not-found",
			Title:  "Resource not found",
			Status: http.StatusNotFound,
			Code:   "NOT_FOUND",
		})
		return
	}
	writeInternal(w, r)
}
