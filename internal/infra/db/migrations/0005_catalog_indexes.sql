CREATE INDEX IF NOT EXISTS idx_releases_album_id ON releases(album_id);
CREATE INDEX IF NOT EXISTS idx_music_files_track_status ON music_files(track_id, status);
CREATE INDEX IF NOT EXISTS idx_track_artists_artist_id ON track_artists(artist_id);
CREATE INDEX IF NOT EXISTS idx_artworks_owner ON artworks(owner_type, owner_id, created_at DESC);
