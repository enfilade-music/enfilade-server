# enfilade-server

The self-hosted backend server for **enfilade**, built as a modular monolith in Go with SQLite (WAL).

## License

Apache-2.0 — see [LICENSE](LICENSE).

## Milestone 1 & 2 Scope (Implemented)
- Configuration loading & validation (environment variables)
- Structured logging (`log/slog`) with secret/token redaction
- SQLite database (WAL mode, foreign keys, busy timeout, FTS5) via pure-Go `modernc.org/sqlite`
- Embedded, forward-only versioned SQL migrations (`0001_initial.sql`, `0002_auth_sessions.sql`, `0003_catalog_fts.sql`)
- HTTP server with graceful shutdown, `X-Request-Id`, and RFC 9457 Problem Details
- Auth: Argon2id password hashing, CSPRNG opaque access/refresh tokens stored SHA-256 hashed, refresh rotation, device revocation, auth rate limiting
- Storage: `StorageProvider` port interface + `local` filesystem adapter + shared contract test suite
- Library indexing (Milestone 2): `ffprobe`/`ffmpeg` metadata & cover art extraction (`.flac`, `.mp3`, `.m4a` AAC-LC & ALAC incl. iTunes tags, raw `.aac`, `.ogg`, `.opus`, `.wav`), explicit `.m4p` DRM reporting, sidecar artwork caching, manual track overrides surviving rescans, FTS5 search, paginated catalog API
- Playback & Playlists (Milestone 3): direct streaming with RFC 9110 HTTP `Range` (`206`/`416`), short-lived signed single-track stream tokens (`?st=`), optional cancellable `ffmpeg` transcoding (`opus`/`aac`/`mp3`/`flac`), playlists CRUD & reorder, playback history events
- Endpoints:
  - `GET /health/live`, `GET /health/ready`, `GET /api/v1/server/info`
  - `POST /api/v1/auth/login`, `POST /api/v1/auth/refresh`, `POST /api/v1/auth/logout`
  - `GET /api/v1/devices`, `DELETE /api/v1/devices/{id}`
  - `GET/POST /api/v1/storage-locations`, `GET /api/v1/storage-locations/{id}`, `POST /api/v1/storage-locations/{id}/scan`
  - `GET /api/v1/artists`, `GET /api/v1/albums`, `GET /api/v1/albums/{id}`, `GET /api/v1/tracks`, `GET /api/v1/tracks/{id}`, `PATCH /api/v1/tracks/{id}/overrides`
  - `GET /api/v1/search?q=...`, `GET /api/v1/artwork/{id}`, `GET /api/v1/jobs`, `GET /api/v1/jobs/{id}`
  - `GET /api/v1/tracks/{id}/stream-info`, `POST /api/v1/tracks/{id}/stream-token`, `GET /api/v1/tracks/{id}/stream`
  - `GET/POST /api/v1/playlists`, `GET/PATCH/DELETE /api/v1/playlists/{id}`, `PUT /api/v1/playlists/{id}/items`
  - `POST /api/v1/playback/events`, `GET /api/v1/playback/history`

## Development

```bash
make test     # Run unit, migration, contract, and API tests with -race
make build    # Build binary into ./bin/enfilade
make run      # Run locally with defaults (:8080, ./data/enfilade.db)
```

## Configuration

| Variable | Default | Description |
| --- | --- | --- |
| `ENFILADE_LISTEN_ADDR` | `:8080` | HTTP listen address |
| `ENFILADE_LOG_LEVEL` | `info` | `debug`, `info`, `warn`, `error` |
| `ENFILADE_LOG_FORMAT` | `text` | `text` or `json` |
| `ENFILADE_DB_PATH` | `./data/enfilade.db` | SQLite database file path |
| `ENFILADE_CACHE_DIR` | `./cache` | Disposable cache directory |
| `ENFILADE_ADMIN_USERNAME` | *(empty)* | Optional bootstrap admin username (used only when no users exist) |
| `ENFILADE_ADMIN_PASSWORD` | *(empty)* | Optional bootstrap admin password (never logged) |
| `ENFILADE_SHUTDOWN_TIMEOUT` | `10s` | Graceful HTTP shutdown timeout |
