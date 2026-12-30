package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/enfilade-music/enfilade-server/internal/domain"
	"github.com/enfilade-music/enfilade-server/internal/port"
)

var supportedAudioExts = map[string]struct{}{
	".flac": {},
	".mp3":  {},
	".m4a":  {}, // iTunes AAC-LC & ALAC
	".aac":  {}, // Raw ADTS AAC
	".ogg":  {},
	".opus": {},
	".wav":  {},
}

var unsupportedAudioReasons = map[string]string{
	".m4p": "DRM-protected legacy iTunes format (.m4p) cannot be indexed",
	".wma": "unsupported audio format (.wma)",
	".ape": "unsupported audio format (.ape)",
	".wv":  "unsupported audio format (.wv)",
	".dsf": "unsupported DSD audio format (.dsf)",
	".dff": "unsupported DSD audio format (.dff)",
}

var sidecarArtworkNames = map[string]struct{}{
	"cover.jpg":  {},
	"cover.jpeg": {},
	"cover.png":  {},
	"folder.jpg": {},
	"folder.png": {},
}

// LocalPathResolver resolves a storage object key to a local filesystem path
// when scanning a local storage location directly.
type LocalPathResolver func(root, key string) string

// Scanner coordinates storage listing, metadata extraction, and catalog persistence.
type Scanner struct {
	Store     port.CatalogStore
	Extractor port.MetadataExtractor
	OpenLocal func(root string) (port.StorageProvider, error)
}

// ScanLocalStorage runs a full incremental scan for a configured storage location.
func (s *Scanner) ScanLocalStorage(ctx context.Context, loc domain.StorageLocation) (domain.ScanJob, error) {
	now := time.Now().UTC()
	jobID, err := domain.NewID()
	if err != nil {
		return domain.ScanJob{}, err
	}
	job := domain.ScanJob{
		ID:                jobID,
		StorageLocationID: loc.ID,
		Status:            "running",
		StartedAt:         now,
	}
	if err := s.Store.CreateScanJob(ctx, job); err != nil {
		return domain.ScanJob{}, err
	}

	fail := func(scanErr error) (domain.ScanJob, error) {
		fin := time.Now().UTC()
		job.Status = "failed"
		job.Error = scanErr.Error()
		job.FinishedAt = &fin
		_ = s.Store.UpdateScanJob(ctx, job)
		_ = s.Store.UpdateStorageHealth(ctx, loc.ID, "degraded", scanErr.Error(), nil)
		return job, scanErr
	}

	if loc.ProviderType != "local" {
		return fail(fmt.Errorf("%w: unsupported provider type %q in M2", domain.ErrValidation, loc.ProviderType))
	}
	var cfg domain.LocalStorageConfig
	if err := json.Unmarshal([]byte(loc.ConfigJSON), &cfg); err != nil || strings.TrimSpace(cfg.Path) == "" {
		return fail(fmt.Errorf("%w: invalid local storage config", domain.ErrValidation))
	}

	provider, err := s.OpenLocal(cfg.Path)
	if err != nil {
		return fail(err)
	}
	defer func() { _ = provider.Close() }()

	if err := provider.HealthCheck(ctx); err != nil {
		return fail(err)
	}

	// Collect all objects via paginated listing.
	var objects []port.ObjectMeta
	cursor := ""
	for {
		res, err := provider.List(ctx, port.ListOptions{Recursive: true, Limit: 200, Cursor: cursor})
		if err != nil {
			return fail(err)
		}
		objects = append(objects, res.Objects...)
		if res.Complete {
			break
		}
		cursor = res.NextCursor
	}

	// Track sidecar artwork files per directory.
	sidecars := make(map[string]string)
	for _, obj := range objects {
		if obj.IsDir {
			continue
		}
		base := strings.ToLower(filepath.Base(obj.Key))
		if _, ok := sidecarArtworkNames[base]; ok {
			dir := filepath.ToSlash(filepath.Dir(obj.Key))
			if _, exists := sidecars[dir]; !exists {
				sidecars[dir] = obj.Key
			}
		}
	}

	seenKeys := make(map[string]struct{})
	for _, obj := range objects {
		if err := ctx.Err(); err != nil {
			return fail(err)
		}
		if obj.IsDir {
			continue
		}
		ext := strings.ToLower(filepath.Ext(obj.Key))
		if reason, unsupported := unsupportedAudioReasons[ext]; unsupported {
			job.UnsupportedFiles = append(job.UnsupportedFiles, domain.UnsupportedFile{
				ObjectKey: obj.Key,
				Reason:    reason,
			})
			continue
		}
		if _, ok := supportedAudioExts[ext]; !ok {
			continue
		}

		seenKeys[obj.Key] = struct{}{}
		job.FilesScanned++

		// Incremental skip if unchanged size and mtime.
		existing, err := s.Store.GetMusicFileByKey(ctx, loc.ID, obj.Key)
		if err == nil && existing.Status == "active" && existing.SizeBytes == obj.Size && !obj.ModTime.IsZero() && existing.ModTime.Equal(obj.ModTime) {
			job.FilesSkipped++
			continue
		}

		fullPath := filepath.Join(cfg.Path, filepath.FromSlash(obj.Key))
		meta, err := s.Extractor.Extract(ctx, fullPath)
		if err != nil {
			job.UnsupportedFiles = append(job.UnsupportedFiles, domain.UnsupportedFile{
				ObjectKey: obj.Key,
				Reason:    fmt.Sprintf("metadata extraction failed: %v", err),
			})
			continue
		}

		var coverData []byte
		var coverMime, coverSource string
		if meta.HasCoverArt {
			if data, mime, cerr := s.Extractor.ExtractCoverArt(ctx, fullPath); cerr == nil && len(data) > 0 {
				coverData = data
				coverMime = mime
				coverSource = "embedded"
			}
		}
		if len(coverData) == 0 {
			dir := filepath.ToSlash(filepath.Dir(obj.Key))
			if artKey, ok := sidecars[dir]; ok {
				if h, oerr := provider.Open(ctx, artKey, nil); oerr == nil {
					data, rerr := io.ReadAll(io.LimitReader(h.Body, 10<<20))
					_ = h.Body.Close()
					if rerr == nil && len(data) > 0 {
						coverData = data
						coverMime = http.DetectContentType(data)
						coverSource = "sidecar"
					}
				}
			}
		}

		added, err := s.Store.UpsertIndexedFile(ctx, port.IndexedFileInput{
			StorageLocationID: loc.ID,
			ObjectKey:         obj.Key,
			SizeBytes:         obj.Size,
			ModTime:           obj.ModTime,
			Meta:              meta,
			CoverData:         coverData,
			CoverMime:         coverMime,
			CoverSource:       coverSource,
			Now:               time.Now().UTC(),
		})
		if err != nil && !errors.Is(err, domain.ErrNotFound) {
			job.UnsupportedFiles = append(job.UnsupportedFiles, domain.UnsupportedFile{
				ObjectKey: obj.Key,
				Reason:    fmt.Sprintf("catalog write failed: %v", err),
			})
			continue
		}
		if added {
			job.FilesAdded++
		} else {
			job.FilesUpdated++
		}
	}

	missing, err := s.Store.MarkUnseenFilesMissing(ctx, loc.ID, seenKeys, time.Now().UTC())
	if err != nil {
		return fail(err)
	}
	job.FilesMissing = missing

	fin := time.Now().UTC()
	job.Status = "completed"
	job.FinishedAt = &fin
	_ = s.Store.UpdateScanJob(ctx, job)
	_ = s.Store.UpdateStorageHealth(ctx, loc.ID, "healthy", "", &fin)
	return job, nil
}
