ALTER TABLE playback_events ADD COLUMN lastfm_scrobbled_at TEXT;
CREATE INDEX IF NOT EXISTS idx_playback_events_unscrobbled
    ON playback_events(user_id, lastfm_scrobbled_at, started_at);
