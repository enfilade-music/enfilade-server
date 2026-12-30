package domain

import "time"

// StorageLocation represents a configured root inside a storage provider.
type StorageLocation struct {
	ID           string     `json:"id"`
	Name         string     `json:"name"`
	ProviderType string     `json:"provider_type"`
	ConfigJSON   string     `json:"config_json"`
	SecretRef    string     `json:"-"` // AEAD-encrypted credential blob; never returned to clients
	ReadOnly     bool       `json:"read_only"`
	HealthStatus string     `json:"health_status"`
	LastScanAt   *time.Time `json:"last_scan_at,omitempty"`
	LastError    string     `json:"last_error,omitempty"`
	CreatedAt    time.Time  `json:"created_at"`
	UpdatedAt    time.Time  `json:"updated_at"`
}

// LocalStorageConfig is stored in StorageLocation.ConfigJSON for provider_type="local".
type LocalStorageConfig struct {
	Path string `json:"path"`
}

// WebDAVStorageConfig holds non-secret settings for provider_type="webdav".
// Password is stored encrypted in StorageLocation.SecretRef.
type WebDAVStorageConfig struct {
	BaseURL  string `json:"base_url"`
	Username string `json:"username,omitempty"`
}

// S3StorageConfig holds non-secret settings for provider_type="s3".
// SecretKey is stored encrypted in StorageLocation.SecretRef.
type S3StorageConfig struct {
	Endpoint  string `json:"endpoint"`
	Bucket    string `json:"bucket"`
	Region    string `json:"region,omitempty"`
	AccessKey string `json:"access_key,omitempty"`
	PathStyle bool   `json:"path_style,omitempty"`
}

// Artist is a musical performer or album artist.
type Artist struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	SortName  string    `json:"sort_name"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// Album is a logical album grouping.
type Album struct {
	ID            string    `json:"id"`
	Title         string    `json:"title"`
	SortTitle     string    `json:"sort_title"`
	AlbumArtistID string    `json:"album_artist_id,omitempty"`
	ArtistName    string    `json:"artist_name,omitempty"`
	OriginalYear  int       `json:"original_year,omitempty"`
	AlbumType     string    `json:"album_type"`
	ArtworkID     string    `json:"artwork_id,omitempty"`
	TrackCount    int       `json:"track_count,omitempty"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

// Track is a canonical logical recording (may have multiple physical MusicFile copies).
type Track struct {
	ID          string          `json:"id"`
	Title       string          `json:"title"`
	SortTitle   string          `json:"sort_title"`
	AlbumID     string          `json:"album_id,omitempty"`
	AlbumTitle  string          `json:"album_title,omitempty"`
	ReleaseID   string          `json:"release_id,omitempty"`
	ArtistNames []string        `json:"artists,omitempty"`
	Composers   []string        `json:"composers,omitempty"`
	Genres      []string        `json:"genres,omitempty"`
	ArtworkID   string          `json:"artwork_id,omitempty"`
	DiscNumber  int             `json:"disc_number"`
	TrackNumber int             `json:"track_number"`
	DurationMS  int64           `json:"duration_ms"`
	Year        int             `json:"year,omitempty"`
	Overrides   *TrackOverrides `json:"overrides,omitempty"`
	Files       []MusicFile     `json:"files,omitempty"`
	CreatedAt   time.Time       `json:"created_at"`
	UpdatedAt   time.Time       `json:"updated_at"`
}

// TrackOverrides holds user-supplied manual corrections that survive rescans.
type TrackOverrides struct {
	Title       string `json:"title,omitempty"`
	DiscNumber  *int   `json:"disc_number,omitempty"`
	TrackNumber *int   `json:"track_number,omitempty"`
	Year        *int   `json:"year,omitempty"`
}

// MusicFile represents a physical audio object stored in a StorageLocation.
type MusicFile struct {
	ID                string    `json:"id"`
	TrackID           string    `json:"track_id"`
	StorageLocationID string    `json:"storage_location_id"`
	ObjectKey         string    `json:"object_key"`
	SizeBytes         int64     `json:"size_bytes"`
	ETag              string    `json:"etag,omitempty"`
	ContentHash       string    `json:"content_hash,omitempty"`
	ModTime           time.Time `json:"mtime,omitempty"`
	Codec             string    `json:"codec"`
	Container         string    `json:"container"`
	BitrateKBPS       int       `json:"bitrate_kbps"`
	SampleRateHZ      int       `json:"sample_rate_hz"`
	BitDepth          *int      `json:"bit_depth,omitempty"`
	Channels          int       `json:"channels"`
	RawTagsJSON       string    `json:"-"`
	Status            string    `json:"status"` // active | missing | unavailable | unreadable
	LastSeenAt        time.Time `json:"last_seen_at"`
}

// Artwork stores image metadata (raw bytes live in cache/blob store or DB fallback).
type Artwork struct {
	ID          string
	OwnerType   string // album | release | artist | track
	OwnerID     string
	Source      string // embedded | sidecar | external | manual
	ContentHash string
	MimeType    string
	Width       int
	Height      int
	StorageRef  string
	CreatedAt   time.Time
}

// ExtractedMetadata is the normalized output from a MetadataExtractor.
type ExtractedMetadata struct {
	Title       string
	Artist      string
	AlbumArtist string
	Album       string
	Genre       string
	Composer    string
	Year        int
	DiscNumber  int
	TrackNumber int
	DurationMS  int64
	Codec       string
	Container   string
	BitrateKBPS int
	SampleRate  int
	BitDepth    *int
	Channels    int
	HasCoverArt bool
	RawTagsJSON string
}

// UnsupportedFile records a skipped/unsupported file encountered during scanning.
type UnsupportedFile struct {
	ObjectKey string `json:"object_key"`
	Reason    string `json:"reason"`
}

// ScanJob captures the lifecycle and diagnostics of a library scan.
type ScanJob struct {
	ID                string            `json:"id"`
	StorageLocationID string            `json:"storage_location_id"`
	Status            string            `json:"status"` // running | completed | failed
	FilesScanned      int               `json:"files_scanned"`
	FilesAdded        int               `json:"files_added"`
	FilesUpdated      int               `json:"files_updated"`
	FilesSkipped      int               `json:"files_skipped"`
	FilesMissing      int               `json:"files_missing"`
	UnsupportedFiles  []UnsupportedFile `json:"unsupported_files,omitempty"`
	Error             string            `json:"error,omitempty"`
	StartedAt         time.Time         `json:"started_at"`
	FinishedAt        *time.Time        `json:"finished_at,omitempty"`
}

// SearchResult aggregates FTS matches across catalog entity types.
type SearchResult struct {
	Query   string   `json:"query"`
	Artists []Artist `json:"artists"`
	Albums  []Album  `json:"albums"`
	Tracks  []Track  `json:"tracks"`
}
