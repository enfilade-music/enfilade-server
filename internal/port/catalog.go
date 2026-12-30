package port

import (
	"context"
	"time"

	"github.com/enfilade-music/enfilade-server/internal/domain"
)

// MetadataExtractor reads normalized audio tags, technical properties, and optional cover art.
type MetadataExtractor interface {
	Extract(ctx context.Context, path string) (domain.ExtractedMetadata, error)
	ExtractCoverArt(ctx context.Context, path string) (data []byte, mimeType string, err error)
}

// IndexedFileInput bundles a physical file and its extracted metadata for transactional upsert.
type IndexedFileInput struct {
	StorageLocationID string
	ObjectKey         string
	SizeBytes         int64
	ModTime           time.Time
	Meta              domain.ExtractedMetadata
	CoverData         []byte
	CoverMime         string
	CoverSource       string // embedded | sidecar
	Now               time.Time
}

// Page holds a cursor-paginated slice of results.
type Page[T any] struct {
	Items      []T    `json:"items"`
	NextCursor string `json:"next_cursor,omitempty"`
	HasMore    bool   `json:"has_more"`
}

// CatalogStore persists storage locations, indexed music catalog, search index, and scan jobs.
type CatalogStore interface {
	CreateStorageLocation(ctx context.Context, loc domain.StorageLocation) error
	GetStorageLocation(ctx context.Context, id string) (domain.StorageLocation, error)
	ListStorageLocations(ctx context.Context) ([]domain.StorageLocation, error)
	UpdateStorageHealth(ctx context.Context, id, status, lastErr string, scanAt *time.Time) error

	GetMusicFileByKey(ctx context.Context, storageLocationID, objectKey string) (domain.MusicFile, error)
	UpsertIndexedFile(ctx context.Context, in IndexedFileInput) (added bool, err error)
	MarkUnseenFilesMissing(ctx context.Context, storageLocationID string, seenKeys map[string]struct{}, now time.Time) (int, error)

	ListArtists(ctx context.Context, cursor string, limit int) (Page[domain.Artist], error)
	ListAlbums(ctx context.Context, cursor string, limit int) (Page[domain.Album], error)
	GetAlbumDetail(ctx context.Context, albumID string) (domain.Album, []domain.Track, error)
	ListTracks(ctx context.Context, cursor string, limit int) (Page[domain.Track], error)
	GetTrackDetail(ctx context.Context, trackID string) (domain.Track, error)
	UpdateTrackOverrides(ctx context.Context, trackID string, overrides domain.TrackOverrides, now time.Time) (domain.Track, error)

	GetArtwork(ctx context.Context, artworkID string) (domain.Artwork, error)
	Search(ctx context.Context, query string, limit int) (domain.SearchResult, error)

	CreateScanJob(ctx context.Context, job domain.ScanJob) error
	UpdateScanJob(ctx context.Context, job domain.ScanJob) error
	GetScanJob(ctx context.Context, id string) (domain.ScanJob, error)
	ListScanJobs(ctx context.Context, limit int) ([]domain.ScanJob, error)
}
