package playback

import (
	"context"
	"fmt"
	"time"

	"github.com/enfilade-music/enfilade-server/internal/domain"
)

// ScrobbleQueueStore is the minimal persistence contract needed to flush pending Last.fm scrobbles.
type ScrobbleQueueStore interface {
	ListPendingScrobbles(ctx context.Context, userID string, limit int) ([]domain.PlaybackEvent, error)
	MarkScrobbled(ctx context.Context, eventIDs []string, now time.Time) error
}

// TrackMetadata holds the fields Last.fm needs for track.scrobble.
type TrackMetadata struct {
	Artist     string
	Title      string
	Album      string
	DurationMS int64
}

// TrackLookup resolves catalog metadata for a track ID.
type TrackLookup func(ctx context.Context, trackID string) (TrackMetadata, bool, error)

// FlushResult summarizes a single batch flush run.
type FlushResult struct {
	Submitted int
	Accepted  int
	Ignored   int
	Skipped   int
}

// FlushPendingScrobbles reads up to 50 pending playback events for a user, submits
// eligible plays to Last.fm in a single signed batch, and marks processed events
// so neither eligible nor ineligible events stall the queue.
func FlushPendingScrobbles(
	ctx context.Context,
	store ScrobbleQueueStore,
	client *LastFMClient,
	lookup TrackLookup,
	userID string,
	now time.Time,
) (FlushResult, error) {
	if store == nil {
		return FlushResult{}, fmt.Errorf("scrobble store is required")
	}
	if client == nil {
		return FlushResult{}, fmt.Errorf("last.fm client is required")
	}
	if lookup == nil {
		return FlushResult{}, fmt.Errorf("track lookup is required")
	}

	pending, err := store.ListPendingScrobbles(ctx, userID, MaxLastFMBatchSize)
	if err != nil {
		return FlushResult{}, fmt.Errorf("list pending scrobbles: %w", err)
	}
	if len(pending) == 0 {
		return FlushResult{}, nil
	}

	var (
		batch        = make([]ScrobbleTrack, 0, len(pending))
		submitIDs    = make([]string, 0, len(pending))
		skippedIDs   = make([]string, 0)
		result       FlushResult
	)

	for _, ev := range pending {
		meta, found, err := lookup(ctx, ev.TrackID)
		if err != nil {
			return result, fmt.Errorf("lookup track %s: %w", ev.TrackID, err)
		}
		if !found || !IsScrobbleEligible(ev.PlayedMS, meta.DurationMS, ev.Completed) {
			skippedIDs = append(skippedIDs, ev.ID)
			continue
		}
		ts := ev.StartedAt
		if ts.IsZero() {
			ts = now
		}
		batch = append(batch, ScrobbleTrack{
			Artist:     meta.Artist,
			Track:      meta.Title,
			Album:      meta.Album,
			DurationMS: meta.DurationMS,
			Timestamp:  ts,
		})
		submitIDs = append(submitIDs, ev.ID)
	}

	if len(skippedIDs) > 0 {
		if err := store.MarkScrobbled(ctx, skippedIDs, now); err != nil {
			return result, fmt.Errorf("mark skipped scrobbles: %w", err)
		}
		result.Skipped = len(skippedIDs)
	}

	if len(batch) == 0 {
		return result, nil
	}

	scrobbleRes, err := client.Scrobble(ctx, batch)
	if err != nil {
		return result, err
	}
	if err := store.MarkScrobbled(ctx, submitIDs, now); err != nil {
		return result, fmt.Errorf("mark submitted scrobbles: %w", err)
	}

	result.Submitted = len(submitIDs)
	result.Accepted = scrobbleRes.Accepted
	result.Ignored = scrobbleRes.Ignored
	return result, nil
}
