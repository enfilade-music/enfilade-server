-- Milestone 1 initial schema (SQLite).
-- Primary keys are opaque UUIDv7 strings; filesystem paths are never primary keys.

CREATE TABLE IF NOT EXISTS users (
    id            TEXT PRIMARY KEY,
    username      TEXT NOT NULL UNIQUE,
    display_name  TEXT NOT NULL,
    password_hash TEXT NOT NULL,
    role          TEXT NOT NULL CHECK (role IN ('admin', 'member')),
    created_at    TEXT NOT NULL,
    updated_at    TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS devices (
    id             TEXT PRIMARY KEY,
    user_id        TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    name           TEXT NOT NULL,
    platform       TEXT NOT NULL,
    client_name    TEXT NOT NULL,
    client_version TEXT NOT NULL DEFAULT '',
    last_seen_at   TEXT NOT NULL,
    revoked_at     TEXT
);

CREATE TABLE IF NOT EXISTS storage_locations (
    id            TEXT PRIMARY KEY,
    name          TEXT NOT NULL,
    provider_type TEXT NOT NULL,
    config_json   TEXT NOT NULL,
    secret_ref    TEXT,
    read_only     INTEGER NOT NULL DEFAULT 1,
    health_status TEXT NOT NULL DEFAULT 'unknown',
    last_scan_at  TEXT,
    last_error    TEXT,
    created_at    TEXT NOT NULL,
    updated_at    TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS artists (
    id                     TEXT PRIMARY KEY,
    name                   TEXT NOT NULL,
    sort_name              TEXT NOT NULL,
    musicbrainz_artist_id  TEXT,
    bio                    TEXT,
    created_at             TEXT NOT NULL,
    updated_at             TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS albums (
    id                           TEXT PRIMARY KEY,
    title                        TEXT NOT NULL,
    sort_title                   TEXT NOT NULL,
    album_artist_id              TEXT REFERENCES artists(id) ON DELETE SET NULL,
    original_year                INTEGER,
    album_type                   TEXT NOT NULL DEFAULT 'album',
    musicbrainz_release_group_id TEXT,
    created_at                   TEXT NOT NULL,
    updated_at                   TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS releases (
    id                     TEXT PRIMARY KEY,
    album_id               TEXT NOT NULL REFERENCES albums(id) ON DELETE CASCADE,
    edition_label          TEXT,
    release_date           TEXT,
    catalog_number         TEXT,
    country                TEXT,
    musicbrainz_release_id TEXT,
    total_discs            INTEGER NOT NULL DEFAULT 1,
    total_tracks           INTEGER NOT NULL DEFAULT 0,
    created_at             TEXT NOT NULL,
    updated_at             TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS tracks (
    id                       TEXT PRIMARY KEY,
    title                    TEXT NOT NULL,
    sort_title               TEXT NOT NULL,
    release_id               TEXT REFERENCES releases(id) ON DELETE SET NULL,
    disc_number              INTEGER NOT NULL DEFAULT 1,
    track_number             INTEGER NOT NULL DEFAULT 0,
    duration_ms              INTEGER NOT NULL DEFAULT 0,
    year                     INTEGER,
    isrc                     TEXT,
    musicbrainz_recording_id TEXT,
    override_json            TEXT,
    created_at               TEXT NOT NULL,
    updated_at               TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS music_files (
    id                  TEXT PRIMARY KEY,
    track_id            TEXT NOT NULL REFERENCES tracks(id) ON DELETE CASCADE,
    storage_location_id TEXT NOT NULL REFERENCES storage_locations(id) ON DELETE CASCADE,
    object_key          TEXT NOT NULL,
    size_bytes          INTEGER NOT NULL DEFAULT 0,
    etag                TEXT,
    content_hash        TEXT,
    mtime               TEXT,
    codec               TEXT NOT NULL DEFAULT '',
    container           TEXT NOT NULL DEFAULT '',
    bitrate_kbps        INTEGER NOT NULL DEFAULT 0,
    sample_rate_hz      INTEGER NOT NULL DEFAULT 0,
    bit_depth           INTEGER,
    channels            INTEGER NOT NULL DEFAULT 0,
    raw_tags_json       TEXT NOT NULL DEFAULT '{}',
    status              TEXT NOT NULL CHECK (status IN ('active', 'missing', 'unavailable', 'unreadable')),
    last_seen_at        TEXT NOT NULL,
    UNIQUE (storage_location_id, object_key)
);

CREATE TABLE IF NOT EXISTS genres (
    id              TEXT PRIMARY KEY,
    name            TEXT NOT NULL UNIQUE,
    normalized_name TEXT NOT NULL UNIQUE
);

CREATE TABLE IF NOT EXISTS composers (
    id                    TEXT PRIMARY KEY,
    name                  TEXT NOT NULL,
    sort_name             TEXT NOT NULL,
    musicbrainz_artist_id TEXT
);

CREATE TABLE IF NOT EXISTS track_artists (
    track_id  TEXT NOT NULL REFERENCES tracks(id) ON DELETE CASCADE,
    artist_id TEXT NOT NULL REFERENCES artists(id) ON DELETE CASCADE,
    position  INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (track_id, artist_id)
);

CREATE TABLE IF NOT EXISTS track_genres (
    track_id TEXT NOT NULL REFERENCES tracks(id) ON DELETE CASCADE,
    genre_id TEXT NOT NULL REFERENCES genres(id) ON DELETE CASCADE,
    PRIMARY KEY (track_id, genre_id)
);

CREATE TABLE IF NOT EXISTS track_composers (
    track_id    TEXT NOT NULL REFERENCES tracks(id) ON DELETE CASCADE,
    composer_id TEXT NOT NULL REFERENCES composers(id) ON DELETE CASCADE,
    PRIMARY KEY (track_id, composer_id)
);

CREATE TABLE IF NOT EXISTS artworks (
    id           TEXT PRIMARY KEY,
    owner_type   TEXT NOT NULL CHECK (owner_type IN ('album', 'release', 'artist', 'track')),
    owner_id     TEXT NOT NULL,
    source       TEXT NOT NULL CHECK (source IN ('embedded', 'sidecar', 'external', 'manual')),
    content_hash TEXT NOT NULL,
    mime_type    TEXT NOT NULL,
    width        INTEGER NOT NULL DEFAULT 0,
    height       INTEGER NOT NULL DEFAULT 0,
    storage_ref  TEXT,
    created_at   TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS user_libraries (
    id         TEXT PRIMARY KEY,
    user_id    TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    name       TEXT NOT NULL,
    is_default INTEGER NOT NULL DEFAULT 0,
    created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS user_library_locations (
    user_library_id     TEXT NOT NULL REFERENCES user_libraries(id) ON DELETE CASCADE,
    storage_location_id TEXT NOT NULL REFERENCES storage_locations(id) ON DELETE CASCADE,
    PRIMARY KEY (user_library_id, storage_location_id)
);

CREATE TABLE IF NOT EXISTS playlists (
    id          TEXT PRIMARY KEY,
    user_id     TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    name        TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    visibility  TEXT NOT NULL DEFAULT 'private' CHECK (visibility IN ('private', 'shared', 'public')),
    created_at  TEXT NOT NULL,
    updated_at  TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS playlist_items (
    id          TEXT PRIMARY KEY,
    playlist_id TEXT NOT NULL REFERENCES playlists(id) ON DELETE CASCADE,
    track_id    TEXT NOT NULL REFERENCES tracks(id) ON DELETE CASCADE,
    position    INTEGER NOT NULL,
    added_at    TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS playback_events (
    id            TEXT PRIMARY KEY,
    user_id       TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    device_id     TEXT NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
    track_id      TEXT NOT NULL REFERENCES tracks(id) ON DELETE CASCADE,
    music_file_id TEXT REFERENCES music_files(id) ON DELETE SET NULL,
    started_at    TEXT NOT NULL,
    played_ms     INTEGER NOT NULL DEFAULT 0,
    completed     INTEGER NOT NULL DEFAULT 0,
    position_ms   INTEGER NOT NULL DEFAULT 0
);

CREATE INDEX IF NOT EXISTS idx_music_files_track_id ON music_files(track_id);
CREATE INDEX IF NOT EXISTS idx_music_files_status ON music_files(status);
CREATE INDEX IF NOT EXISTS idx_tracks_release_id ON tracks(release_id);
CREATE INDEX IF NOT EXISTS idx_playlist_items_playlist_pos ON playlist_items(playlist_id, position);
CREATE INDEX IF NOT EXISTS idx_playback_events_user_started ON playback_events(user_id, started_at DESC);
