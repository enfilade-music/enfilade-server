package port

import (
	"context"
	"io"
	"time"

	"github.com/enfilade-music/enfilade-server/internal/domain"
)

// PlaybackStore persists playlists and playback history events.
type PlaybackStore interface {
	CreatePlaylist(ctx context.Context, p domain.Playlist) error
	GetPlaylist(ctx context.Context, userID, playlistID string) (domain.Playlist, error)
	ListPlaylists(ctx context.Context, userID string) ([]domain.Playlist, error)
	UpdatePlaylist(ctx context.Context, userID, playlistID, name, description, visibility string, now time.Time) (domain.Playlist, error)
	DeletePlaylist(ctx context.Context, userID, playlistID string) error
	ReplacePlaylistItems(ctx context.Context, userID, playlistID string, trackIDs []string, now time.Time) (domain.Playlist, error)

	RecordPlaybackEvent(ctx context.Context, ev domain.PlaybackEvent) error
	ListPlaybackHistory(ctx context.Context, userID string, cursor string, limit int) (Page[domain.PlaybackEvent], error)
}

// TranscodeRequest defines parameters for on-the-fly FFmpeg transcoding.
type TranscodeRequest struct {
	InputPath   string
	Codec       string // opus | aac | mp3 | flac
	BitrateKBPS int
	StartMS     int64
}

// TranscodeStream represents an active transcoded audio output stream.
type TranscodeStream struct {
	Body        io.ReadCloser
	ContentType string
}

// Transcoder spawns cancellable audio transcodes.
type Transcoder interface {
	Start(ctx context.Context, req TranscodeRequest) (TranscodeStream, error)
}
