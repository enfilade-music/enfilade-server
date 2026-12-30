# enfilade-server

The self-hosted backend server for **enfilade**, built as a modular monolith in Go with SQLite (WAL).

## License

Apache-2.0 — see [LICENSE](LICENSE).

## Milestone 1 Scope (Implemented)
- Configuration loading & validation (environment variables)
- Structured logging (`log/slog`) with secret/token redaction
- SQLite database (WAL mode, foreign keys, busy timeout) via pure-Go `modernc.org/sqlite`
- Embedded, forward-only versioned SQL migrations (`0001_initial.sql`)
- HTTP server with graceful shutdown, `X-Request-Id`, and RFC 9457 Problem Details
- Endpoints: `GET /health/live`, `GET /health/ready`, `GET /api/v1/server/info`, `POST /api/v1/auth/login`, `POST /api/v1/auth/refresh`, `POST /api/v1/auth/logout`, `GET /api/v1/devices`, `DELETE /api/v1/devices/{id}`
- Auth: Argon2id password hashing, CSPRNG opaque access/refresh tokens stored SHA-256 hashed, refresh rotation, device revocation, auth rate limiting
- `StorageProvider` port interface + `local` filesystem adapter + shared contract test suite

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
