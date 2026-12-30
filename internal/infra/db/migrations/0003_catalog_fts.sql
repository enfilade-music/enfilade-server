-- Milestone 2 catalog indexing, scan diagnostics, and FTS5 search.

CREATE TABLE IF NOT EXISTS scan_jobs (
    id                  TEXT PRIMARY KEY,
    storage_location_id TEXT NOT NULL REFERENCES storage_locations(id) ON DELETE CASCADE,
    status              TEXT NOT NULL CHECK (status IN ('running', 'completed', 'failed')),
    files_scanned       INTEGER NOT NULL DEFAULT 0,
    files_added         INTEGER NOT NULL DEFAULT 0,
    files_updated       INTEGER NOT NULL DEFAULT 0,
    files_skipped       INTEGER NOT NULL DEFAULT 0,
    files_missing       INTEGER NOT NULL DEFAULT 0,
    unsupported_json    TEXT NOT NULL DEFAULT '[]',
    error_message       TEXT NOT NULL DEFAULT '',
    started_at          TEXT NOT NULL,
    finished_at         TEXT
);

CREATE INDEX IF NOT EXISTS idx_scan_jobs_started_at ON scan_jobs(started_at DESC);

-- Full-text search index maintained explicitly on catalog writes/updates.
CREATE VIRTUAL TABLE IF NOT EXISTS tracks_fts USING fts5(
    track_id UNINDEXED,
    title,
    album_title,
    artist_names,
    composer_names,
    genre_names
);
