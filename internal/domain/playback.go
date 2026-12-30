package domain

import "time"

// StreamCopyInfo describes one physical copy available for a logical Track.
type StreamCopyInfo struct {
	FileID            string `json:"file_id"`
	StorageLocationID string `json:"storage_location_id"`
	Codec             string `json:"codec"`
	Container         string `json:"container"`
	BitrateKBPS       int    `json:"bitrate_kbps"`
	SampleRateHZ      int    `json:"sample_rate_hz"`
	BitDepth          *int   `json:"bit_depth,omitempty"`
	Channels          int    `json:"channels"`
	SizeBytes         int64  `json:"size_bytes"`
	Status            string `json:"status"`
}

// StreamInfo summarizes playback options for a Track.
type StreamInfo struct {
	TrackID        string           `json:"track_id"`
	RecommendedID  string           `json:"recommended_file_id,omitempty"`
	DirectPlayable bool             `json:"direct_playable"`
	Copies         []StreamCopyInfo `json:"copies"`
}

// Playlist is an ordered user-curated collection of logical tracks.
type Playlist struct {
	ID          string         `json:"id"`
	UserID      string         `json:"user_id"`
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	Visibility  string         `json:"visibility"` // private | shared | public
	ItemCount   int            `json:"item_count"`
	Items       []PlaylistItem `json:"items,omitempty"`
	CreatedAt   time.Time      `json:"created_at"`
	UpdatedAt   time.Time      `json:"updated_at"`
}

// PlaylistItem is one ordered track reference inside a Playlist.
type PlaylistItem struct {
	ID         string    `json:"id"`
	PlaylistID string    `json:"playlist_id"`
	TrackID    string    `json:"track_id"`
	Position   int       `json:"position"`
	AddedAt    time.Time `json:"added_at"`
}

// PlaybackEvent records a playback start, progress update, or completion.
type PlaybackEvent struct {
	ID          string    `json:"id"`
	UserID      string    `json:"user_id"`
	DeviceID    string    `json:"device_id"`
	TrackID     string    `json:"track_id"`
	MusicFileID string    `json:"music_file_id,omitempty"`
	StartedAt   time.Time `json:"started_at"`
	PlayedMS    int64     `json:"played_ms"`
	Completed   bool      `json:"completed"`
	PositionMS  int64     `json:"position_ms"`
}
