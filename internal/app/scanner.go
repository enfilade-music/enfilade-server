package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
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

// Scanner coordinates storage listing, metadata extraction, and catalog persistence
// across local, WebDAV, and S3-compatible providers.
type Scanner struct {
	Store        port.CatalogStore
	Extractor    port.MetadataExtractor
	OpenLocal    func(root string) (port.StorageProvider, error)
	OpenProvider func(loc domain.StorageLocation) (port.StorageProvider, error)
}

// ScanLocalStorage delegates to ScanStorage for backward compatibility.
func (s *Scanner) ScanLocalStorage(ctx context.Context, loc domain.StorageLocation) (domain.ScanJob, error) {
	return s.ScanStorage(ctx, loc)
}

// ScanStorage runs an incremental scan for any supported StorageLocation.
func (s *Scanner) ScanStorage(ctx context.Context, loc domain.StorageLocation) (domain.ScanJob, error) {
	job, err := s.PrepareScanJob(ctx, loc)
	if err != nil {
		return domain.ScanJob{}, err
	}
	return s.RunScanJob(ctx, job, loc)
}

// PrepareScanJob creates and persists a new running ScanJob record so HTTP
// callers can return 202 Accepted immediately while RunScanJob executes.
func (s *Scanner) PrepareScanJob(ctx context.Context, loc domain.StorageLocation) (domain.ScanJob, error) {
	jobID, err := domain.NewID()
	if err != nil {
		return domain.ScanJob{}, err
	}
	job := domain.ScanJob{
		ID:                jobID,
		StorageLocationID: loc.ID,
		Status:            "running",
		StartedAt:         time.Now().UTC(),
	}
	if err := s.Store.CreateScanJob(ctx, job); err != nil {
		return domain.ScanJob{}, err
	}
	return job, nil
}

// RunScanJob executes a previously created ScanJob and periodically flushes
// progress counters so polling clients see live status updates.
func (s *Scanner) RunScanJob(ctx context.Context, job domain.ScanJob, loc domain.StorageLocation) (domain.ScanJob, error) {
	var err error
	fail := func(scanErr error) (domain.ScanJob, error) {
		fin := time.Now().UTC()
		job.Status = "failed"
		job.Error = scanErr.Error()
		job.FinishedAt = &fin
		_ = s.Store.UpdateScanJob(ctx, job)
		_ = s.Store.UpdateStorageHealth(ctx, loc.ID, "degraded", scanErr.Error(), nil)
		return job, scanErr
	}

	var localRoot string
	if loc.ProviderType == "local" {
		var cfg domain.LocalStorageConfig
		if err := json.Unmarshal([]byte(loc.ConfigJSON), &cfg); err != nil || strings.TrimSpace(cfg.Path) == "" {
			return fail(fmt.Errorf("%w: invalid local storage config", domain.ErrValidation))
		}
		localRoot = cfg.Path
	}

	var provider port.StorageProvider
	switch {
	case s.OpenProvider != nil:
		provider, err = s.OpenProvider(loc)
	case loc.ProviderType == "local" && s.OpenLocal != nil:
		provider, err = s.OpenLocal(localRoot)
	default:
		err = fmt.Errorf("%w: no provider opener configured for %q", domain.ErrValidation, loc.ProviderType)
	}
	if err != nil {
		return fail(err)
	}
	defer func() { _ = provider.Close() }()

	if err := provider.HealthCheck(ctx); err != nil {
		return fail(err)
	}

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

	const progressFlushEvery = 25
	const progressFlushInterval = 2 * time.Second
	lastFlush := time.Now()
	seenKeys := make(map[string]struct{})
	flushProgress := func(force bool) {
		if force || (job.FilesScanned > 0 && job.FilesScanned%progressFlushEvery == 0) || time.Since(lastFlush) >= progressFlushInterval {
			_ = s.Store.UpdateScanJob(ctx, job)
			lastFlush = time.Now()
		}
	}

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
			flushProgress(false)
			continue
		}
		if _, ok := supportedAudioExts[ext]; !ok {
			continue
		}

		seenKeys[obj.Key] = struct{}{}
		job.FilesScanned++

		existing, err := s.Store.GetMusicFileByKey(ctx, loc.ID, obj.Key)
		if err == nil && existing.Status == "active" && existing.SizeBytes == obj.Size && !obj.ModTime.IsZero() && existing.ModTime.Equal(obj.ModTime) {
			job.FilesSkipped++
			flushProgress(false)
			continue
		}

		probePath := ""
		cleanup := func() {}
		if localRoot != "" {
			probePath = filepath.Join(localRoot, filepath.FromSlash(obj.Key))
		} else {
			tmpPath, tmpCleanup, terr := downloadToTemp(ctx, provider, obj.Key, ext)
			if terr != nil {
				job.UnsupportedFiles = append(job.UnsupportedFiles, domain.UnsupportedFile{
					ObjectKey: obj.Key,
					Reason:    fmt.Sprintf("remote read failed: %v", terr),
				})
				continue
			}
			probePath = tmpPath
			cleanup = tmpCleanup
		}

		meta, err := s.Extractor.Extract(ctx, probePath)
		if err != nil {
			cleanup()
			job.UnsupportedFiles = append(job.UnsupportedFiles, domain.UnsupportedFile{
				ObjectKey: obj.Key,
				Reason:    fmt.Sprintf("metadata extraction failed: %v", err),
			})
			continue
		}

		var coverData []byte
		var coverMime, coverSource string
		if meta.HasCoverArt {
			if data, mime, cerr := s.Extractor.ExtractCoverArt(ctx, probePath); cerr == nil && len(data) > 0 {
				coverData = data
				coverMime = mime
				coverSource = "embedded"
			}
		}
		cleanup()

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
		flushProgress(false)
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

func downloadToTemp(ctx context.Context, provider port.StorageProvider, key, ext string) (string, func(), error) {
	h, err := provider.Open(ctx, key, nil)
	if err != nil {
		return "", nil, err
	}
	defer func() { _ = h.Body.Close() }()

	tmp, err := os.CreateTemp("", "enfilade-probe-*"+ext)
	if err != nil {
		return "", nil, err
	}
	name := tmp.Name()
	cleanup := func() { _ = os.Remove(name) }

	// Cap temporary probe file at 512 MiB to protect disk on huge unexpected blobs.
	if _, err := io.Copy(tmp, io.LimitReader(h.Body, 512<<20)); err != nil {
		_ = tmp.Close()
		cleanup()
		return "", nil, err
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		return "", nil, err
	}
	return name, cleanup, nil
}
