package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/enfilade-music/enfilade-server/internal/domain"
	"github.com/enfilade-music/enfilade-server/internal/infra/cache"
	"github.com/enfilade-music/enfilade-server/internal/port"
)

// AttachArtworkCache configures the disposable disk cache used for storing extracted artwork bytes.
func (d *DB) AttachArtworkCache(c *cache.ArtworkCache) {
	d.artworkCache = c
}

func (d *DB) CreateStorageLocation(ctx context.Context, loc domain.StorageLocation) error {
	ro := 0
	if loc.ReadOnly {
		ro = 1
	}
	var secretVal any
	if loc.SecretRef != "" {
		secretVal = loc.SecretRef
	}
	_, err := d.SQL.ExecContext(ctx,
		`INSERT INTO storage_locations
		 (id, name, provider_type, config_json, secret_ref, read_only, health_status, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		loc.ID, loc.Name, loc.ProviderType, loc.ConfigJSON, secretVal, ro, loc.HealthStatus,
		loc.CreatedAt.UTC().Format(time.RFC3339Nano),
		loc.UpdatedAt.UTC().Format(time.RFC3339Nano),
	)
	return err
}

func (d *DB) GetStorageLocation(ctx context.Context, id string) (domain.StorageLocation, error) {
	row := d.SQL.QueryRowContext(ctx,
		`SELECT id, name, provider_type, config_json, COALESCE(secret_ref,''), read_only, health_status, last_scan_at, last_error, created_at, updated_at
		 FROM storage_locations WHERE id = ?`, id)
	return scanStorageLocation(row)
}

func (d *DB) ListStorageLocations(ctx context.Context) ([]domain.StorageLocation, error) {
	rows, err := d.SQL.QueryContext(ctx,
		`SELECT id, name, provider_type, config_json, COALESCE(secret_ref,''), read_only, health_status, last_scan_at, last_error, created_at, updated_at
		 FROM storage_locations ORDER BY created_at ASC`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []domain.StorageLocation
	for rows.Next() {
		loc, err := scanStorageLocation(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, loc)
	}
	return out, rows.Err()
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanStorageLocation(s rowScanner) (domain.StorageLocation, error) {
	var loc domain.StorageLocation
	var ro int
	var lastScan, lastErr sql.NullString
	var created, updated string
	if err := s.Scan(&loc.ID, &loc.Name, &loc.ProviderType, &loc.ConfigJSON, &loc.SecretRef, &ro, &loc.HealthStatus, &lastScan, &lastErr, &created, &updated); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return domain.StorageLocation{}, domain.ErrNotFound
		}
		return domain.StorageLocation{}, err
	}
	loc.ReadOnly = ro != 0
	if lastScan.Valid {
		t, _ := time.Parse(time.RFC3339Nano, lastScan.String)
		loc.LastScanAt = &t
	}
	if lastErr.Valid {
		loc.LastError = lastErr.String
	}
	loc.CreatedAt, _ = time.Parse(time.RFC3339Nano, created)
	loc.UpdatedAt, _ = time.Parse(time.RFC3339Nano, updated)
	return loc, nil
}

func (d *DB) UpdateStorageHealth(ctx context.Context, id, status, lastErr string, scanAt *time.Time) error {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	var scanVal any
	if scanAt != nil {
		scanVal = scanAt.UTC().Format(time.RFC3339Nano)
	} else {
		_, err := d.SQL.ExecContext(ctx,
			`UPDATE storage_locations SET health_status = ?, last_error = ?, updated_at = ? WHERE id = ?`,
			status, lastErr, now, id)
		return err
	}
	_, err := d.SQL.ExecContext(ctx,
		`UPDATE storage_locations SET health_status = ?, last_error = ?, last_scan_at = ?, updated_at = ? WHERE id = ?`,
		status, lastErr, scanVal, now, id)
	return err
}

func (d *DB) GetMusicFileByKey(ctx context.Context, storageLocationID, objectKey string) (domain.MusicFile, error) {
	var mf domain.MusicFile
	var mtime, lastSeen sql.NullString
	var bitDepth sql.NullInt64
	err := d.SQL.QueryRowContext(ctx,
		`SELECT id, track_id, storage_location_id, object_key, size_bytes, mtime, codec, container, bitrate_kbps, sample_rate_hz, bit_depth, channels, status, last_seen_at
		 FROM music_files WHERE storage_location_id = ? AND object_key = ?`,
		storageLocationID, objectKey,
	).Scan(&mf.ID, &mf.TrackID, &mf.StorageLocationID, &mf.ObjectKey, &mf.SizeBytes, &mtime, &mf.Codec, &mf.Container, &mf.BitrateKBPS, &mf.SampleRateHZ, &bitDepth, &mf.Channels, &mf.Status, &lastSeen)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return domain.MusicFile{}, domain.ErrNotFound
		}
		return domain.MusicFile{}, err
	}
	if mtime.Valid {
		mf.ModTime, _ = time.Parse(time.RFC3339Nano, mtime.String)
	}
	if lastSeen.Valid {
		mf.LastSeenAt, _ = time.Parse(time.RFC3339Nano, lastSeen.String)
	}
	if bitDepth.Valid {
		bd := int(bitDepth.Int64)
		mf.BitDepth = &bd
	}
	return mf, nil
}

func (d *DB) UpsertIndexedFile(ctx context.Context, in port.IndexedFileInput) (bool, error) {
	tx, err := d.SQL.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()

	nowStr := in.Now.UTC().Format(time.RFC3339Nano)
	mtimeStr := ""
	if !in.ModTime.IsZero() {
		mtimeStr = in.ModTime.UTC().Format(time.RFC3339Nano)
	}

	var albumArtistID string
	if strings.TrimSpace(in.Meta.AlbumArtist) != "" {
		albumArtistID, err = upsertArtistTx(ctx, tx, in.Meta.AlbumArtist, nowStr)
		if err != nil {
			return false, err
		}
	}

	var artistID string
	if strings.TrimSpace(in.Meta.Artist) != "" {
		artistID, err = upsertArtistTx(ctx, tx, in.Meta.Artist, nowStr)
		if err != nil {
			return false, err
		}
	}

	var albumID, releaseID string
	albumTitle := strings.TrimSpace(in.Meta.Album)
	if albumTitle != "" {
		albumID, releaseID, err = upsertAlbumReleaseTx(ctx, tx, albumTitle, albumArtistID, in.Meta.Year, nowStr)
		if err != nil {
			return false, err
		}
	}

	// Check if this physical file already exists in this storage location.
	var existingFileID, trackID string
	var overrideRaw sql.NullString
	err = tx.QueryRowContext(ctx,
		`SELECT mf.id, mf.track_id, t.override_json
		 FROM music_files mf
		 JOIN tracks t ON t.id = mf.track_id
		 WHERE mf.storage_location_id = ? AND mf.object_key = ?`,
		in.StorageLocationID, in.ObjectKey,
	).Scan(&existingFileID, &trackID, &overrideRaw)

	added := false
	if errors.Is(err, sql.ErrNoRows) {
		added = true
		trackID, err = domain.NewID()
		if err != nil {
			return false, err
		}
		var relVal, yearVal any
		if releaseID != "" {
			relVal = releaseID
		}
		if in.Meta.Year > 0 {
			yearVal = in.Meta.Year
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO tracks (id, title, sort_title, release_id, disc_number, track_number, duration_ms, year, created_at, updated_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			trackID, in.Meta.Title, sortKey(in.Meta.Title), relVal, in.Meta.DiscNumber, in.Meta.TrackNumber, in.Meta.DurationMS, yearVal, nowStr, nowStr,
		); err != nil {
			return false, fmt.Errorf("insert track: %w", err)
		}

		mfID, err := domain.NewID()
		if err != nil {
			return false, err
		}
		var bdVal any
		if in.Meta.BitDepth != nil {
			bdVal = *in.Meta.BitDepth
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO music_files
			 (id, track_id, storage_location_id, object_key, size_bytes, mtime, codec, container, bitrate_kbps, sample_rate_hz, bit_depth, channels, raw_tags_json, status, last_seen_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'active', ?)`,
			mfID, trackID, in.StorageLocationID, in.ObjectKey, in.SizeBytes, mtimeStr,
			in.Meta.Codec, in.Meta.Container, in.Meta.BitrateKBPS, in.Meta.SampleRate, bdVal, in.Meta.Channels, in.Meta.RawTagsJSON, nowStr,
		); err != nil {
			return false, fmt.Errorf("insert music_file: %w", err)
		}
	} else if err != nil {
		return false, err
	} else {
		// Existing physical file: update technical metadata, preserving manual overrides on Track.
		var ov domain.TrackOverrides
		if overrideRaw.Valid && overrideRaw.String != "" {
			_ = json.Unmarshal([]byte(overrideRaw.String), &ov)
		}
		title := in.Meta.Title
		if ov.Title != "" {
			title = ov.Title
		}
		disc := in.Meta.DiscNumber
		if ov.DiscNumber != nil {
			disc = *ov.DiscNumber
		}
		trackNo := in.Meta.TrackNumber
		if ov.TrackNumber != nil {
			trackNo = *ov.TrackNumber
		}
		year := in.Meta.Year
		if ov.Year != nil {
			year = *ov.Year
		}
		var relVal, yearVal any
		if releaseID != "" {
			relVal = releaseID
		}
		if year > 0 {
			yearVal = year
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE tracks SET title = ?, sort_title = ?, release_id = ?, disc_number = ?, track_number = ?, duration_ms = ?, year = ?, updated_at = ?
			 WHERE id = ?`,
			title, sortKey(title), relVal, disc, trackNo, in.Meta.DurationMS, yearVal, nowStr, trackID,
		); err != nil {
			return false, fmt.Errorf("update track: %w", err)
		}
		var bdVal any
		if in.Meta.BitDepth != nil {
			bdVal = *in.Meta.BitDepth
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE music_files
			 SET size_bytes = ?, mtime = ?, codec = ?, container = ?, bitrate_kbps = ?, sample_rate_hz = ?, bit_depth = ?, channels = ?, raw_tags_json = ?, status = 'active', last_seen_at = ?
			 WHERE id = ?`,
			in.SizeBytes, mtimeStr, in.Meta.Codec, in.Meta.Container, in.Meta.BitrateKBPS, in.Meta.SampleRate, bdVal, in.Meta.Channels, in.Meta.RawTagsJSON, nowStr, existingFileID,
		); err != nil {
			return false, fmt.Errorf("update music_file: %w", err)
		}
	}

	// Link artist, genre, composer.
	if artistID != "" {
		_, _ = tx.ExecContext(ctx, `DELETE FROM track_artists WHERE track_id = ?`, trackID)
		_, _ = tx.ExecContext(ctx, `INSERT OR IGNORE INTO track_artists (track_id, artist_id, position) VALUES (?, ?, 0)`, trackID, artistID)
	}
	if g := strings.TrimSpace(in.Meta.Genre); g != "" {
		gid, gerr := upsertGenreTx(ctx, tx, g)
		if gerr == nil {
			_, _ = tx.ExecContext(ctx, `DELETE FROM track_genres WHERE track_id = ?`, trackID)
			_, _ = tx.ExecContext(ctx, `INSERT OR IGNORE INTO track_genres (track_id, genre_id) VALUES (?, ?)`, trackID, gid)
		}
	}
	if c := strings.TrimSpace(in.Meta.Composer); c != "" {
		cid, cerr := upsertComposerTx(ctx, tx, c)
		if cerr == nil {
			_, _ = tx.ExecContext(ctx, `DELETE FROM track_composers WHERE track_id = ?`, trackID)
			_, _ = tx.ExecContext(ctx, `INSERT OR IGNORE INTO track_composers (track_id, composer_id) VALUES (?, ?)`, trackID, cid)
		}
	}

	// Store artwork on album (or track when no album) if cache is attached.
	if len(in.CoverData) > 0 && d.artworkCache != nil {
		ext := mimeToExt(in.CoverMime)
		hash, ref, cerr := d.artworkCache.Put(in.CoverData, ext)
		if cerr == nil {
			ownerType, ownerID := "track", trackID
			if albumID != "" {
				ownerType, ownerID = "album", albumID
			}
			var existingArt int
			_ = tx.QueryRowContext(ctx, `SELECT COUNT(1) FROM artworks WHERE owner_type = ? AND owner_id = ? AND content_hash = ?`, ownerType, ownerID, hash).Scan(&existingArt)
			if existingArt == 0 {
				artID, _ := domain.NewID()
				_, _ = tx.ExecContext(ctx,
					`INSERT INTO artworks (id, owner_type, owner_id, source, content_hash, mime_type, storage_ref, created_at)
					 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
					artID, ownerType, ownerID, in.CoverSource, hash, in.CoverMime, ref, nowStr,
				)
			}
		}
	}

	// Refresh FTS5 row for this track.
	if err := refreshTrackFTSTx(ctx, tx, trackID); err != nil {
		return false, err
	}

	return added, tx.Commit()
}

func (d *DB) MarkUnseenFilesMissing(ctx context.Context, storageLocationID string, seenKeys map[string]struct{}, now time.Time) (int, error) {
	rows, err := d.SQL.QueryContext(ctx,
		`SELECT id, object_key FROM music_files WHERE storage_location_id = ? AND status = 'active'`,
		storageLocationID)
	if err != nil {
		return 0, err
	}
	var toMark []string
	for rows.Next() {
		var id, key string
		if err := rows.Scan(&id, &key); err != nil {
			_ = rows.Close()
			return 0, err
		}
		if _, ok := seenKeys[key]; !ok {
			toMark = append(toMark, id)
		}
	}
	_ = rows.Close()

	if len(toMark) == 0 {
		return 0, nil
	}
	tx, err := d.SQL.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	for _, id := range toMark {
		if _, err := tx.ExecContext(ctx, `UPDATE music_files SET status = 'missing' WHERE id = ?`, id); err != nil {
			_ = tx.Rollback()
			return 0, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return len(toMark), nil
}

func (d *DB) ListArtists(ctx context.Context, cursor string, limit int) (port.Page[domain.Artist], error) {
	limit = clampLimit(limit)
	rows, err := d.SQL.QueryContext(ctx,
		`SELECT a.id, a.name, a.sort_name, a.created_at, a.updated_at
		 FROM artists a
		 WHERE (? = '' OR a.id > ?)
		   AND EXISTS (
		       SELECT 1 FROM track_artists ta
		       JOIN music_files mf ON mf.track_id = ta.track_id
		       WHERE ta.artist_id = a.id AND mf.status = 'active'
		   )
		 ORDER BY a.id ASC LIMIT ?`,
		cursor, cursor, limit+1)
	if err != nil {
		return port.Page[domain.Artist]{}, err
	}
	defer func() { _ = rows.Close() }()

	items := make([]domain.Artist, 0)
	for rows.Next() {
		var a domain.Artist
		var c, u string
		if err := rows.Scan(&a.ID, &a.Name, &a.SortName, &c, &u); err != nil {
			return port.Page[domain.Artist]{}, err
		}
		a.CreatedAt, _ = time.Parse(time.RFC3339Nano, c)
		a.UpdatedAt, _ = time.Parse(time.RFC3339Nano, u)
		items = append(items, a)
	}
	return buildPage(items, limit, func(a domain.Artist) string { return a.ID }), rows.Err()
}

func (d *DB) ListAlbums(ctx context.Context, cursor string, limit int) (port.Page[domain.Album], error) {
	limit = clampLimit(limit)
	rows, err := d.SQL.QueryContext(ctx,
		`SELECT al.id, al.title, al.sort_title, COALESCE(al.album_artist_id,''), COALESCE(ar.name,''), COALESCE(al.original_year,0), al.album_type,
		        COALESCE((SELECT id FROM artworks aw WHERE aw.owner_type='album' AND aw.owner_id=al.id ORDER BY aw.created_at DESC LIMIT 1), ''),
		        (SELECT COUNT(1) FROM tracks t JOIN releases r ON t.release_id=r.id WHERE r.album_id=al.id AND EXISTS (SELECT 1 FROM music_files mf WHERE mf.track_id=t.id AND mf.status='active')),
		        al.created_at, al.updated_at
		 FROM albums al
		 LEFT JOIN artists ar ON ar.id = al.album_artist_id
		 WHERE (? = '' OR al.id > ?)
		   AND EXISTS (
		       SELECT 1 FROM releases r
		       JOIN tracks t ON t.release_id = r.id
		       JOIN music_files mf ON mf.track_id = t.id
		       WHERE r.album_id = al.id AND mf.status = 'active'
		   )
		 ORDER BY al.id ASC LIMIT ?`,
		cursor, cursor, limit+1)
	if err != nil {
		return port.Page[domain.Album]{}, err
	}
	defer func() { _ = rows.Close() }()

	items := make([]domain.Album, 0)
	for rows.Next() {
		var al domain.Album
		var c, u string
		if err := rows.Scan(&al.ID, &al.Title, &al.SortTitle, &al.AlbumArtistID, &al.ArtistName, &al.OriginalYear, &al.AlbumType, &al.ArtworkID, &al.TrackCount, &c, &u); err != nil {
			return port.Page[domain.Album]{}, err
		}
		al.CreatedAt, _ = time.Parse(time.RFC3339Nano, c)
		al.UpdatedAt, _ = time.Parse(time.RFC3339Nano, u)
		items = append(items, al)
	}
	return buildPage(items, limit, func(al domain.Album) string { return al.ID }), rows.Err()
}

func (d *DB) GetAlbumDetail(ctx context.Context, albumID string) (domain.Album, []domain.Track, error) {
	var al domain.Album
	var c, u string
	err := d.SQL.QueryRowContext(ctx,
		`SELECT al.id, al.title, al.sort_title, COALESCE(al.album_artist_id,''), COALESCE(ar.name,''), COALESCE(al.original_year,0), al.album_type,
		        COALESCE((SELECT id FROM artworks aw WHERE aw.owner_type='album' AND aw.owner_id=al.id ORDER BY aw.created_at DESC LIMIT 1), ''),
		        al.created_at, al.updated_at
		 FROM albums al
		 LEFT JOIN artists ar ON ar.id = al.album_artist_id
		 WHERE al.id = ?`, albumID,
	).Scan(&al.ID, &al.Title, &al.SortTitle, &al.AlbumArtistID, &al.ArtistName, &al.OriginalYear, &al.AlbumType, &al.ArtworkID, &c, &u)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return domain.Album{}, nil, domain.ErrNotFound
		}
		return domain.Album{}, nil, err
	}
	al.CreatedAt, _ = time.Parse(time.RFC3339Nano, c)
	al.UpdatedAt, _ = time.Parse(time.RFC3339Nano, u)

	rows, err := d.SQL.QueryContext(ctx,
		`SELECT t.id FROM tracks t
		 JOIN releases r ON r.id = t.release_id
		 WHERE r.album_id = ?
		   AND EXISTS (SELECT 1 FROM music_files mf WHERE mf.track_id = t.id AND mf.status = 'active')
		 ORDER BY t.disc_number ASC, t.track_number ASC, t.sort_title ASC`,
		albumID)
	if err != nil {
		return domain.Album{}, nil, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return domain.Album{}, nil, err
		}
		ids = append(ids, id)
	}
	_ = rows.Close()

	tracks := make([]domain.Track, 0, len(ids))
	for _, id := range ids {
		tr, err := d.GetTrackDetail(ctx, id)
		if err == nil {
			tracks = append(tracks, tr)
		}
	}
	al.TrackCount = len(tracks)
	return al, tracks, nil
}

func (d *DB) ListTracks(ctx context.Context, cursor string, limit int) (port.Page[domain.Track], error) {
	limit = clampLimit(limit)
	rows, err := d.SQL.QueryContext(ctx,
		`SELECT t.id FROM tracks t
		 WHERE (? = '' OR t.id > ?)
		   AND EXISTS (SELECT 1 FROM music_files mf WHERE mf.track_id = t.id AND mf.status = 'active')
		 ORDER BY t.id ASC LIMIT ?`,
		cursor, cursor, limit+1)
	if err != nil {
		return port.Page[domain.Track]{}, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return port.Page[domain.Track]{}, err
		}
		ids = append(ids, id)
	}
	_ = rows.Close()

	items := make([]domain.Track, 0, len(ids))
	for _, id := range ids {
		tr, err := d.GetTrackDetail(ctx, id)
		if err == nil {
			items = append(items, tr)
		}
	}
	return buildPage(items, limit, func(t domain.Track) string { return t.ID }), nil
}

func (d *DB) GetTrackDetail(ctx context.Context, trackID string) (domain.Track, error) {
	var tr domain.Track
	var relID, albumID, albumTitle, artID, ovRaw sql.NullString
	var year sql.NullInt64
	var c, u string
	err := d.SQL.QueryRowContext(ctx,
		`SELECT t.id, t.title, t.sort_title, t.release_id, r.album_id, al.title, t.disc_number, t.track_number, t.duration_ms, t.year, t.override_json,
		        COALESCE((SELECT id FROM artworks aw WHERE (aw.owner_type='album' AND aw.owner_id=al.id) OR (aw.owner_type='track' AND aw.owner_id=t.id) ORDER BY aw.created_at DESC LIMIT 1), ''),
		        t.created_at, t.updated_at
		 FROM tracks t
		 LEFT JOIN releases r ON r.id = t.release_id
		 LEFT JOIN albums al ON al.id = r.album_id
		 WHERE t.id = ?`, trackID,
	).Scan(&tr.ID, &tr.Title, &tr.SortTitle, &relID, &albumID, &albumTitle, &tr.DiscNumber, &tr.TrackNumber, &tr.DurationMS, &year, &ovRaw, &artID, &c, &u)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return domain.Track{}, domain.ErrNotFound
		}
		return domain.Track{}, err
	}
	tr.ReleaseID = relID.String
	tr.AlbumID = albumID.String
	tr.AlbumTitle = albumTitle.String
	tr.ArtworkID = artID.String
	if year.Valid {
		tr.Year = int(year.Int64)
	}
	if ovRaw.Valid && ovRaw.String != "" {
		var ov domain.TrackOverrides
		if json.Unmarshal([]byte(ovRaw.String), &ov) == nil {
			tr.Overrides = &ov
		}
	}
	tr.CreatedAt, _ = time.Parse(time.RFC3339Nano, c)
	tr.UpdatedAt, _ = time.Parse(time.RFC3339Nano, u)

	tr.ArtistNames = d.queryNames(ctx, `SELECT ar.name FROM track_artists ta JOIN artists ar ON ar.id = ta.artist_id WHERE ta.track_id = ? ORDER BY ta.position ASC`, trackID)
	tr.Composers = d.queryNames(ctx, `SELECT cp.name FROM track_composers tc JOIN composers cp ON cp.id = tc.composer_id WHERE tc.track_id = ?`, trackID)
	tr.Genres = d.queryNames(ctx, `SELECT g.name FROM track_genres tg JOIN genres g ON g.id = tg.genre_id WHERE tg.track_id = ?`, trackID)

	frows, err := d.SQL.QueryContext(ctx,
		`SELECT id, track_id, storage_location_id, object_key, size_bytes, codec, container, bitrate_kbps, sample_rate_hz, bit_depth, channels, status, last_seen_at
		 FROM music_files WHERE track_id = ?`, trackID)
	if err == nil {
		for frows.Next() {
			var mf domain.MusicFile
			var bd sql.NullInt64
			var ls string
			if err := frows.Scan(&mf.ID, &mf.TrackID, &mf.StorageLocationID, &mf.ObjectKey, &mf.SizeBytes, &mf.Codec, &mf.Container, &mf.BitrateKBPS, &mf.SampleRateHZ, &bd, &mf.Channels, &mf.Status, &ls); err == nil {
				if bd.Valid {
					v := int(bd.Int64)
					mf.BitDepth = &v
				}
				mf.LastSeenAt, _ = time.Parse(time.RFC3339Nano, ls)
				tr.Files = append(tr.Files, mf)
			}
		}
		_ = frows.Close()
	}
	return tr, nil
}

func (d *DB) UpdateTrackOverrides(ctx context.Context, trackID string, overrides domain.TrackOverrides, now time.Time) (domain.Track, error) {
	tx, err := d.SQL.BeginTx(ctx, nil)
	if err != nil {
		return domain.Track{}, err
	}
	defer func() { _ = tx.Rollback() }()

	var curTitle string
	var curDisc, curTrack int
	var curYear sql.NullInt64
	if err := tx.QueryRowContext(ctx, `SELECT title, disc_number, track_number, year FROM tracks WHERE id = ?`, trackID).
		Scan(&curTitle, &curDisc, &curTrack, &curYear); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return domain.Track{}, domain.ErrNotFound
		}
		return domain.Track{}, err
	}

	if overrides.Title != "" {
		curTitle = overrides.Title
	}
	if overrides.DiscNumber != nil {
		curDisc = *overrides.DiscNumber
	}
	if overrides.TrackNumber != nil {
		curTrack = *overrides.TrackNumber
	}
	var yearVal any
	if overrides.Year != nil {
		yearVal = *overrides.Year
	} else if curYear.Valid {
		yearVal = curYear.Int64
	}

	ovJSON, _ := json.Marshal(overrides)
	if _, err := tx.ExecContext(ctx,
		`UPDATE tracks SET title = ?, sort_title = ?, disc_number = ?, track_number = ?, year = ?, override_json = ?, updated_at = ? WHERE id = ?`,
		curTitle, sortKey(curTitle), curDisc, curTrack, yearVal, string(ovJSON), now.UTC().Format(time.RFC3339Nano), trackID,
	); err != nil {
		return domain.Track{}, err
	}
	if err := refreshTrackFTSTx(ctx, tx, trackID); err != nil {
		return domain.Track{}, err
	}
	if err := tx.Commit(); err != nil {
		return domain.Track{}, err
	}
	return d.GetTrackDetail(ctx, trackID)
}

func (d *DB) GetArtwork(ctx context.Context, artworkID string) (domain.Artwork, error) {
	var aw domain.Artwork
	var ref sql.NullString
	var created string
	err := d.SQL.QueryRowContext(ctx,
		`SELECT id, owner_type, owner_id, source, content_hash, mime_type, width, height, storage_ref, created_at
		 FROM artworks WHERE id = ?`, artworkID,
	).Scan(&aw.ID, &aw.OwnerType, &aw.OwnerID, &aw.Source, &aw.ContentHash, &aw.MimeType, &aw.Width, &aw.Height, &ref, &created)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return domain.Artwork{}, domain.ErrNotFound
		}
		return domain.Artwork{}, err
	}
	aw.StorageRef = ref.String
	aw.CreatedAt, _ = time.Parse(time.RFC3339Nano, created)
	return aw, nil
}

// SaveAlbumArtwork inserts (or reuses) an artwork record for an album and returns its artwork ID.
func (d *DB) SaveAlbumArtwork(ctx context.Context, albumID, contentHash, mimeType, storageRef, source string, now time.Time) (string, error) {
	var existingID string
	err := d.SQL.QueryRowContext(ctx,
		`SELECT id FROM artworks WHERE owner_type = 'album' AND owner_id = ? AND content_hash = ? LIMIT 1`,
		albumID, contentHash,
	).Scan(&existingID)
	if err == nil && existingID != "" {
		return existingID, nil
	}
	artID, err := domain.NewID()
	if err != nil {
		return "", err
	}
	if _, err := d.SQL.ExecContext(ctx,
		`INSERT INTO artworks (id, owner_type, owner_id, source, content_hash, mime_type, storage_ref, created_at)
		 VALUES (?, 'album', ?, ?, ?, ?, ?, ?)`,
		artID, albumID, source, contentHash, mimeType, storageRef, now.UTC().Format(time.RFC3339Nano),
	); err != nil {
		return "", err
	}
	return artID, nil
}

func (d *DB) Search(ctx context.Context, query string, limit int) (domain.SearchResult, error) {
	limit = clampLimit(limit)
	res := domain.SearchResult{
		Query:   query,
		Artists: []domain.Artist{},
		Albums:  []domain.Album{},
		Tracks:  []domain.Track{},
	}
	q := ftsPrefixQuery(query)
	if q == "" {
		return res, nil
	}

	rows, err := d.SQL.QueryContext(ctx,
		`SELECT track_id FROM tracks_fts WHERE tracks_fts MATCH ? LIMIT ?`, q, limit)
	if err != nil {
		return res, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err == nil {
			ids = append(ids, id)
		}
	}
	_ = rows.Close()

	seenAlbums := make(map[string]struct{})
	for _, id := range ids {
		tr, err := d.GetTrackDetail(ctx, id)
		if err != nil {
			continue
		}
		res.Tracks = append(res.Tracks, tr)
		if tr.AlbumID != "" {
			if _, ok := seenAlbums[tr.AlbumID]; !ok {
				seenAlbums[tr.AlbumID] = struct{}{}
				if al, _, aerr := d.GetAlbumDetail(ctx, tr.AlbumID); aerr == nil {
					res.Albums = append(res.Albums, al)
				}
			}
		}
	}

	likeQ := "%" + strings.ToLower(strings.TrimSpace(query)) + "%"
	arows, err := d.SQL.QueryContext(ctx,
		`SELECT id, name, sort_name, created_at, updated_at FROM artists WHERE LOWER(name) LIKE ? ORDER BY sort_name ASC LIMIT ?`, likeQ, limit)
	if err == nil {
		for arows.Next() {
			var a domain.Artist
			var c, u string
			if err := arows.Scan(&a.ID, &a.Name, &a.SortName, &c, &u); err == nil {
				a.CreatedAt, _ = time.Parse(time.RFC3339Nano, c)
				a.UpdatedAt, _ = time.Parse(time.RFC3339Nano, u)
				res.Artists = append(res.Artists, a)
			}
		}
		_ = arows.Close()
	}
	return res, nil
}

func (d *DB) CreateScanJob(ctx context.Context, job domain.ScanJob) error {
	unsup, _ := json.Marshal(job.UnsupportedFiles)
	if len(job.UnsupportedFiles) == 0 {
		unsup = []byte("[]")
	}
	_, err := d.SQL.ExecContext(ctx,
		`INSERT INTO scan_jobs (id, storage_location_id, status, unsupported_json, started_at)
		 VALUES (?, ?, ?, ?, ?)`,
		job.ID, job.StorageLocationID, job.Status, string(unsup), job.StartedAt.UTC().Format(time.RFC3339Nano),
	)
	return err
}

func (d *DB) UpdateScanJob(ctx context.Context, job domain.ScanJob) error {
	unsup, _ := json.Marshal(job.UnsupportedFiles)
	if len(job.UnsupportedFiles) == 0 {
		unsup = []byte("[]")
	}
	var fin any
	if job.FinishedAt != nil {
		fin = job.FinishedAt.UTC().Format(time.RFC3339Nano)
	}
	_, err := d.SQL.ExecContext(ctx,
		`UPDATE scan_jobs
		 SET status = ?, files_scanned = ?, files_added = ?, files_updated = ?, files_skipped = ?, files_missing = ?, unsupported_json = ?, error_message = ?, finished_at = ?
		 WHERE id = ?`,
		job.Status, job.FilesScanned, job.FilesAdded, job.FilesUpdated, job.FilesSkipped, job.FilesMissing, string(unsup), job.Error, fin, job.ID,
	)
	return err
}

func (d *DB) GetScanJob(ctx context.Context, id string) (domain.ScanJob, error) {
	row := d.SQL.QueryRowContext(ctx,
		`SELECT id, storage_location_id, status, files_scanned, files_added, files_updated, files_skipped, files_missing, unsupported_json, error_message, started_at, finished_at
		 FROM scan_jobs WHERE id = ?`, id)
	return scanJobRow(row)
}

func (d *DB) ListScanJobs(ctx context.Context, limit int) ([]domain.ScanJob, error) {
	limit = clampLimit(limit)
	rows, err := d.SQL.QueryContext(ctx,
		`SELECT id, storage_location_id, status, files_scanned, files_added, files_updated, files_skipped, files_missing, unsupported_json, error_message, started_at, finished_at
		 FROM scan_jobs ORDER BY started_at DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := make([]domain.ScanJob, 0)
	for rows.Next() {
		j, err := scanJobRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

func scanJobRow(s rowScanner) (domain.ScanJob, error) {
	var j domain.ScanJob
	var unsup, started string
	var fin sql.NullString
	if err := s.Scan(&j.ID, &j.StorageLocationID, &j.Status, &j.FilesScanned, &j.FilesAdded, &j.FilesUpdated, &j.FilesSkipped, &j.FilesMissing, &unsup, &j.Error, &started, &fin); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return domain.ScanJob{}, domain.ErrNotFound
		}
		return domain.ScanJob{}, err
	}
	_ = json.Unmarshal([]byte(unsup), &j.UnsupportedFiles)
	j.StartedAt, _ = time.Parse(time.RFC3339Nano, started)
	if fin.Valid {
		t, _ := time.Parse(time.RFC3339Nano, fin.String)
		j.FinishedAt = &t
	}
	return j, nil
}

func upsertArtistTx(ctx context.Context, tx *sql.Tx, name, now string) (string, error) {
	name = strings.TrimSpace(name)
	var id string
	err := tx.QueryRowContext(ctx, `SELECT id FROM artists WHERE LOWER(name) = LOWER(?) LIMIT 1`, name).Scan(&id)
	if err == nil {
		return id, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	id, err = domain.NewID()
	if err != nil {
		return "", err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO artists (id, name, sort_name, created_at, updated_at) VALUES (?, ?, ?, ?, ?)`, id, name, sortKey(name), now, now)
	return id, err
}

func upsertAlbumReleaseTx(ctx context.Context, tx *sql.Tx, title, albumArtistID string, year int, now string) (string, string, error) {
	var albumID string
	var err error
	if albumArtistID != "" {
		err = tx.QueryRowContext(ctx, `SELECT id FROM albums WHERE LOWER(title) = LOWER(?) AND album_artist_id = ? LIMIT 1`, title, albumArtistID).Scan(&albumID)
	} else {
		err = tx.QueryRowContext(ctx, `SELECT id FROM albums WHERE LOWER(title) = LOWER(?) AND album_artist_id IS NULL LIMIT 1`, title).Scan(&albumID)
	}
	if errors.Is(err, sql.ErrNoRows) {
		albumID, err = domain.NewID()
		if err != nil {
			return "", "", err
		}
		var aaVal, yVal any
		if albumArtistID != "" {
			aaVal = albumArtistID
		}
		if year > 0 {
			yVal = year
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO albums (id, title, sort_title, album_artist_id, original_year, album_type, created_at, updated_at) VALUES (?, ?, ?, ?, ?, 'album', ?, ?)`,
			albumID, title, sortKey(title), aaVal, yVal, now, now,
		); err != nil {
			return "", "", err
		}
	} else if err != nil {
		return "", "", err
	}

	var releaseID string
	err = tx.QueryRowContext(ctx, `SELECT id FROM releases WHERE album_id = ? LIMIT 1`, albumID).Scan(&releaseID)
	if errors.Is(err, sql.ErrNoRows) {
		releaseID, err = domain.NewID()
		if err != nil {
			return "", "", err
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO releases (id, album_id, total_discs, total_tracks, created_at, updated_at) VALUES (?, ?, 1, 0, ?, ?)`,
			releaseID, albumID, now, now,
		); err != nil {
			return "", "", err
		}
	} else if err != nil {
		return "", "", err
	}
	return albumID, releaseID, nil
}

func upsertGenreTx(ctx context.Context, tx *sql.Tx, name string) (string, error) {
	norm := strings.ToLower(strings.TrimSpace(name))
	var id string
	if err := tx.QueryRowContext(ctx, `SELECT id FROM genres WHERE normalized_name = ? LIMIT 1`, norm).Scan(&id); err == nil {
		return id, nil
	}
	id, err := domain.NewID()
	if err != nil {
		return "", err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO genres (id, name, normalized_name) VALUES (?, ?, ?)`, id, strings.TrimSpace(name), norm)
	return id, err
}

func upsertComposerTx(ctx context.Context, tx *sql.Tx, name string) (string, error) {
	name = strings.TrimSpace(name)
	var id string
	if err := tx.QueryRowContext(ctx, `SELECT id FROM composers WHERE LOWER(name) = LOWER(?) LIMIT 1`, name).Scan(&id); err == nil {
		return id, nil
	}
	id, err := domain.NewID()
	if err != nil {
		return "", err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO composers (id, name, sort_name) VALUES (?, ?, ?)`, id, name, sortKey(name))
	return id, err
}

func refreshTrackFTSTx(ctx context.Context, tx *sql.Tx, trackID string) error {
	var title string
	var albumTitle sql.NullString
	if err := tx.QueryRowContext(ctx,
		`SELECT t.title, al.title FROM tracks t LEFT JOIN releases r ON r.id=t.release_id LEFT JOIN albums al ON al.id=r.album_id WHERE t.id = ?`,
		trackID).Scan(&title, &albumTitle); err != nil {
		return err
	}
	artists := queryNamesTx(ctx, tx, `SELECT ar.name FROM track_artists ta JOIN artists ar ON ar.id=ta.artist_id WHERE ta.track_id=?`, trackID)
	composers := queryNamesTx(ctx, tx, `SELECT cp.name FROM track_composers tc JOIN composers cp ON cp.id=tc.composer_id WHERE tc.track_id=?`, trackID)
	genres := queryNamesTx(ctx, tx, `SELECT g.name FROM track_genres tg JOIN genres g ON g.id=tg.genre_id WHERE tg.track_id=?`, trackID)

	if _, err := tx.ExecContext(ctx, `DELETE FROM tracks_fts WHERE track_id = ?`, trackID); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx,
		`INSERT INTO tracks_fts (track_id, title, album_title, artist_names, composer_names, genre_names) VALUES (?, ?, ?, ?, ?, ?)`,
		trackID, title, albumTitle.String, strings.Join(artists, " "), strings.Join(composers, " "), strings.Join(genres, " "))
	return err
}

func (d *DB) queryNames(ctx context.Context, q, id string) []string {
	rows, err := d.SQL.QueryContext(ctx, q, id)
	if err != nil {
		return nil
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err == nil {
			out = append(out, s)
		}
	}
	return out
}

func queryNamesTx(ctx context.Context, tx *sql.Tx, q, id string) []string {
	rows, err := tx.QueryContext(ctx, q, id)
	if err != nil {
		return nil
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err == nil {
			out = append(out, s)
		}
	}
	return out
}

func sortKey(s string) string {
	l := strings.ToLower(strings.TrimSpace(s))
	for _, prefix := range []string{"the ", "a ", "an "} {
		if strings.HasPrefix(l, prefix) {
			return strings.TrimSpace(l[len(prefix):])
		}
	}
	return l
}

func ftsPrefixQuery(raw string) string {
	fields := strings.Fields(raw)
	var terms []string
	for _, f := range fields {
		cleaned := strings.Map(func(r rune) rune {
			if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r >= 128 {
				return r
			}
			return -1
		}, f)
		if cleaned != "" {
			terms = append(terms, `"`+cleaned+`"*`)
		}
	}
	return strings.Join(terms, " ")
}

func mimeToExt(mime string) string {
	switch strings.ToLower(mime) {
	case "image/png":
		return ".png"
	case "image/webp":
		return ".webp"
	default:
		return ".jpg"
	}
}

func clampLimit(limit int) int {
	if limit <= 0 {
		return 50
	}
	if limit > 200 {
		return 200
	}
	return limit
}

func buildPage[T any](items []T, limit int, key func(T) string) port.Page[T] {
	if len(items) > limit {
		pageItems := items[:limit]
		return port.Page[T]{
			Items:      pageItems,
			NextCursor: key(pageItems[len(pageItems)-1]),
			HasMore:    true,
		}
	}
	return port.Page[T]{Items: items, HasMore: false}
}
