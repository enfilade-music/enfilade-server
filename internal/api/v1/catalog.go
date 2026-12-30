package v1

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/enfilade-music/enfilade-server/internal/app"
	"github.com/enfilade-music/enfilade-server/internal/domain"
	"github.com/enfilade-music/enfilade-server/internal/infra/cache"
	"github.com/enfilade-music/enfilade-server/internal/port"
)

type catalogHandler struct {
	store        port.CatalogStore
	scanner      *app.Scanner
	artworkCache *cache.ArtworkCache
}

func (c *catalogHandler) register(mux *http.ServeMux, wrap func(http.Handler) http.Handler) {
	mux.Handle("GET /api/v1/storage-locations", wrap(http.HandlerFunc(c.listStorageLocations)))
	mux.Handle("POST /api/v1/storage-locations", wrap(http.HandlerFunc(c.createStorageLocation)))
	mux.Handle("GET /api/v1/storage-locations/{id}", wrap(http.HandlerFunc(c.getStorageLocation)))
	mux.Handle("POST /api/v1/storage-locations/{id}/scan", wrap(http.HandlerFunc(c.scanStorageLocation)))

	mux.Handle("GET /api/v1/artists", wrap(http.HandlerFunc(c.listArtists)))
	mux.Handle("GET /api/v1/albums", wrap(http.HandlerFunc(c.listAlbums)))
	mux.Handle("GET /api/v1/albums/{id}", wrap(http.HandlerFunc(c.getAlbum)))
	mux.Handle("GET /api/v1/tracks", wrap(http.HandlerFunc(c.listTracks)))
	mux.Handle("GET /api/v1/tracks/{id}", wrap(http.HandlerFunc(c.getTrack)))
	mux.Handle("PATCH /api/v1/tracks/{id}/overrides", wrap(http.HandlerFunc(c.updateTrackOverrides)))

	mux.Handle("GET /api/v1/search", wrap(http.HandlerFunc(c.search)))
	mux.Handle("GET /api/v1/artwork/{id}", wrap(http.HandlerFunc(c.getArtwork)))
	mux.Handle("GET /api/v1/jobs", wrap(http.HandlerFunc(c.listJobs)))
	mux.Handle("GET /api/v1/jobs/{id}", wrap(http.HandlerFunc(c.getJob)))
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
	Path         string `json:"path"`
}

func (c *catalogHandler) createStorageLocation(w http.ResponseWriter, r *http.Request) {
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
	if req.Name == "" || req.ProviderType != "local" || strings.TrimSpace(req.Path) == "" {
		writeValidation(w, r, "name, provider_type='local', and path are required.")
		return
	}

	id, err := domain.NewID()
	if err != nil {
		writeInternal(w, r)
		return
	}
	cfgBytes, _ := json.Marshal(domain.LocalStorageConfig{Path: req.Path})
	now := time.Now().UTC()
	loc := domain.StorageLocation{
		ID:           id,
		Name:         req.Name,
		ProviderType: "local",
		ConfigJSON:   string(cfgBytes),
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

func (c *catalogHandler) getStorageLocation(w http.ResponseWriter, r *http.Request) {
	loc, err := c.store.GetStorageLocation(r.Context(), r.PathValue("id"))
	if err != nil {
		handleCatalogErr(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, loc)
}

func (c *catalogHandler) scanStorageLocation(w http.ResponseWriter, r *http.Request) {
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
	job, err := c.scanner.ScanLocalStorage(r.Context(), loc)
	if err != nil {
		writeJSON(w, http.StatusOK, job)
		return
	}
	writeJSON(w, http.StatusOK, job)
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
	if n > 200 {
		return 200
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
