package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/enfilade-music/enfilade-server/internal/domain"
	"github.com/enfilade-music/enfilade-server/internal/port"
)

func (d *DB) CreatePlaylist(ctx context.Context, p domain.Playlist) error {
	now := p.CreatedAt.UTC().Format(time.RFC3339Nano)
	_, err := d.SQL.ExecContext(ctx,
		`INSERT INTO playlists (id, user_id, name, description, visibility, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)`,
		p.ID, p.UserID, p.Name, p.Description, p.Visibility, now, p.UpdatedAt.UTC().Format(time.RFC3339Nano),
	)
	return err
}

func (d *DB) GetPlaylist(ctx context.Context, userID, playlistID string) (domain.Playlist, error) {
	var p domain.Playlist
	var created, updated string
	err := d.SQL.QueryRowContext(ctx,
		`SELECT id, user_id, name, description, visibility, created_at, updated_at
		 FROM playlists WHERE id = ? AND user_id = ?`,
		playlistID, userID,
	).Scan(&p.ID, &p.UserID, &p.Name, &p.Description, &p.Visibility, &created, &updated)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return domain.Playlist{}, domain.ErrNotFound
		}
		return domain.Playlist{}, err
	}
	p.CreatedAt, _ = time.Parse(time.RFC3339Nano, created)
	p.UpdatedAt, _ = time.Parse(time.RFC3339Nano, updated)

	rows, err := d.SQL.QueryContext(ctx,
		`SELECT id, playlist_id, track_id, position, added_at
		 FROM playlist_items WHERE playlist_id = ? ORDER BY position ASC`, playlistID)
	if err != nil {
		return domain.Playlist{}, err
	}
	defer func() { _ = rows.Close() }()

	p.Items = make([]domain.PlaylistItem, 0)
	for rows.Next() {
		var it domain.PlaylistItem
		var added string
		if err := rows.Scan(&it.ID, &it.PlaylistID, &it.TrackID, &it.Position, &added); err != nil {
			return domain.Playlist{}, err
		}
		it.AddedAt, _ = time.Parse(time.RFC3339Nano, added)
		p.Items = append(p.Items, it)
	}
	p.ItemCount = len(p.Items)
	return p, rows.Err()
}

func (d *DB) ListPlaylists(ctx context.Context, userID string) ([]domain.Playlist, error) {
	rows, err := d.SQL.QueryContext(ctx,
		`SELECT p.id, p.user_id, p.name, p.description, p.visibility,
		        (SELECT COUNT(1) FROM playlist_items pi WHERE pi.playlist_id = p.id),
		        p.created_at, p.updated_at
		 FROM playlists p WHERE p.user_id = ? ORDER BY p.updated_at DESC`, userID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := make([]domain.Playlist, 0)
	for rows.Next() {
		var p domain.Playlist
		var created, updated string
		if err := rows.Scan(&p.ID, &p.UserID, &p.Name, &p.Description, &p.Visibility, &p.ItemCount, &created, &updated); err != nil {
			return nil, err
		}
		p.CreatedAt, _ = time.Parse(time.RFC3339Nano, created)
		p.UpdatedAt, _ = time.Parse(time.RFC3339Nano, updated)
		out = append(out, p)
	}
	return out, rows.Err()
}

func (d *DB) UpdatePlaylist(ctx context.Context, userID, playlistID, name, description, visibility string, now time.Time) (domain.Playlist, error) {
	res, err := d.SQL.ExecContext(ctx,
		`UPDATE playlists SET name = ?, description = ?, visibility = ?, updated_at = ? WHERE id = ? AND user_id = ?`,
		name, description, visibility, now.UTC().Format(time.RFC3339Nano), playlistID, userID,
	)
	if err != nil {
		return domain.Playlist{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return domain.Playlist{}, domain.ErrNotFound
	}
	return d.GetPlaylist(ctx, userID, playlistID)
}

func (d *DB) DeletePlaylist(ctx context.Context, userID, playlistID string) error {
	res, err := d.SQL.ExecContext(ctx, `DELETE FROM playlists WHERE id = ? AND user_id = ?`, playlistID, userID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return domain.ErrNotFound
	}
	return nil
}

func (d *DB) ReplacePlaylistItems(ctx context.Context, userID, playlistID string, trackIDs []string, now time.Time) (domain.Playlist, error) {
	tx, err := d.SQL.BeginTx(ctx, nil)
	if err != nil {
		return domain.Playlist{}, err
	}
	defer func() { _ = tx.Rollback() }()

	var exists int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(1) FROM playlists WHERE id = ? AND user_id = ?`, playlistID, userID).Scan(&exists); err != nil {
		return domain.Playlist{}, err
	}
	if exists == 0 {
		return domain.Playlist{}, domain.ErrNotFound
	}

	if _, err := tx.ExecContext(ctx, `DELETE FROM playlist_items WHERE playlist_id = ?`, playlistID); err != nil {
		return domain.Playlist{}, err
	}

	ts := now.UTC().Format(time.RFC3339Nano)
	for i, tid := range trackIDs {
		itID, err := domain.NewID()
		if err != nil {
			return domain.Playlist{}, err
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO playlist_items (id, playlist_id, track_id, position, added_at) VALUES (?, ?, ?, ?, ?)`,
			itID, playlistID, tid, i, ts,
		); err != nil {
			return domain.Playlist{}, fmt.Errorf("insert playlist item: %w", err)
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE playlists SET updated_at = ? WHERE id = ?`, ts, playlistID); err != nil {
		return domain.Playlist{}, err
	}
	if err := tx.Commit(); err != nil {
		return domain.Playlist{}, err
	}
	return d.GetPlaylist(ctx, userID, playlistID)
}

func (d *DB) RecordPlaybackEvent(ctx context.Context, ev domain.PlaybackEvent) error {
	comp := 0
	if ev.Completed {
		comp = 1
	}
	var mfVal any
	if ev.MusicFileID != "" {
		mfVal = ev.MusicFileID
	}
	_, err := d.SQL.ExecContext(ctx,
		`INSERT INTO playback_events (id, user_id, device_id, track_id, music_file_id, started_at, played_ms, completed, position_ms)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		ev.ID, ev.UserID, ev.DeviceID, ev.TrackID, mfVal,
		ev.StartedAt.UTC().Format(time.RFC3339Nano),
		ev.PlayedMS, comp, ev.PositionMS,
	)
	return err
}

func (d *DB) ListPlaybackHistory(ctx context.Context, userID, cursor string, limit int) (port.Page[domain.PlaybackEvent], error) {
	limit = clampLimit(limit)
	rows, err := d.SQL.QueryContext(ctx,
		`SELECT id, user_id, device_id, track_id, COALESCE(music_file_id,''), started_at, played_ms, completed, position_ms
		 FROM playback_events
		 WHERE user_id = ? AND (? = '' OR id < ?)
		 ORDER BY id DESC LIMIT ?`,
		userID, cursor, cursor, limit+1,
	)
	if err != nil {
		return port.Page[domain.PlaybackEvent]{}, err
	}
	defer func() { _ = rows.Close() }()

	items := make([]domain.PlaybackEvent, 0)
	for rows.Next() {
		var ev domain.PlaybackEvent
		var started string
		var comp int
		if err := rows.Scan(&ev.ID, &ev.UserID, &ev.DeviceID, &ev.TrackID, &ev.MusicFileID, &started, &ev.PlayedMS, &comp, &ev.PositionMS); err != nil {
			return port.Page[domain.PlaybackEvent]{}, err
		}
		ev.StartedAt, _ = time.Parse(time.RFC3339Nano, started)
		ev.Completed = comp != 0
		items = append(items, ev)
	}
	return buildPage(items, limit, func(e domain.PlaybackEvent) string { return e.ID }), rows.Err()
}

// ListPendingScrobbles returns oldest-first playback events not yet submitted to Last.fm.
func (d *DB) ListPendingScrobbles(ctx context.Context, userID string, limit int) ([]domain.PlaybackEvent, error) {
	if limit <= 0 || limit > 50 {
		limit = 50
	}
	rows, err := d.SQL.QueryContext(ctx,
		`SELECT id, user_id, device_id, track_id, COALESCE(music_file_id,''), started_at, played_ms, completed, position_ms
		 FROM playback_events
		 WHERE user_id = ? AND lastfm_scrobbled_at IS NULL
		 ORDER BY started_at ASC LIMIT ?`,
		userID, limit,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	items := make([]domain.PlaybackEvent, 0)
	for rows.Next() {
		var ev domain.PlaybackEvent
		var started string
		var comp int
		if err := rows.Scan(&ev.ID, &ev.UserID, &ev.DeviceID, &ev.TrackID, &ev.MusicFileID, &started, &ev.PlayedMS, &comp, &ev.PositionMS); err != nil {
			return nil, err
		}
		ev.StartedAt, _ = time.Parse(time.RFC3339Nano, started)
		ev.Completed = comp != 0
		items = append(items, ev)
	}
	return items, rows.Err()
}

// MarkScrobbled records the Last.fm submission timestamp for the given playback event IDs.
func (d *DB) MarkScrobbled(ctx context.Context, eventIDs []string, now time.Time) error {
	if len(eventIDs) == 0 {
		return nil
	}
	ts := now.UTC().Format(time.RFC3339Nano)
	tx, err := d.SQL.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	stmt, err := tx.PrepareContext(ctx, `UPDATE playback_events SET lastfm_scrobbled_at = ? WHERE id = ?`)
	if err != nil {
		return err
	}
	defer func() { _ = stmt.Close() }()

	for _, id := range eventIDs {
		if _, err := stmt.ExecContext(ctx, ts, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// SmartPlaylistEntry summarizes a track ranked by user playback history.
type SmartPlaylistEntry struct {
	TrackID      string    `json:"track_id"`
	Title        string    `json:"title"`
	PlayCount    int       `json:"play_count"`
	LastPlayedAt time.Time `json:"last_played_at"`
}

// ListRecentlyPlayed returns distinct tracks ordered by most recent play time for a user.
func (d *DB) ListRecentlyPlayed(ctx context.Context, userID string, limit int) ([]SmartPlaylistEntry, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := d.SQL.QueryContext(ctx,
		`SELECT pe.track_id, t.title, COUNT(1) AS play_count, MAX(pe.started_at) AS last_played
		 FROM playback_events pe
		 JOIN tracks t ON t.id = pe.track_id
		 WHERE pe.user_id = ?
		 GROUP BY pe.track_id, t.title
		 ORDER BY last_played DESC
		 LIMIT ?`,
		userID, limit,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := make([]SmartPlaylistEntry, 0)
	for rows.Next() {
		var e SmartPlaylistEntry
		var last string
		if err := rows.Scan(&e.TrackID, &e.Title, &e.PlayCount, &last); err != nil {
			return nil, err
		}
		e.LastPlayedAt, _ = time.Parse(time.RFC3339Nano, last)
		out = append(out, e)
	}
	return out, rows.Err()
}

// ListMostPlayed returns distinct tracks ordered by play count descending for a user.
func (d *DB) ListMostPlayed(ctx context.Context, userID string, limit int) ([]SmartPlaylistEntry, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := d.SQL.QueryContext(ctx,
		`SELECT pe.track_id, t.title, COUNT(1) AS play_count, MAX(pe.started_at) AS last_played
		 FROM playback_events pe
		 JOIN tracks t ON t.id = pe.track_id
		 WHERE pe.user_id = ?
		 GROUP BY pe.track_id, t.title
		 ORDER BY play_count DESC, last_played DESC
		 LIMIT ?`,
		userID, limit,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := make([]SmartPlaylistEntry, 0)
	for rows.Next() {
		var e SmartPlaylistEntry
		var last string
		if err := rows.Scan(&e.TrackID, &e.Title, &e.PlayCount, &last); err != nil {
			return nil, err
		}
		e.LastPlayedAt, _ = time.Parse(time.RFC3339Nano, last)
		out = append(out, e)
	}
	return out, rows.Err()
}
