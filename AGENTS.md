# AGENTS.md — enfilade-server

Go modular-monolith backend for **enfilade** (`go 1.27`, SQLite WAL + FTS5 via `modernc.org/sqlite`, Argon2id via `golang.org/x/crypto/argon2`, `ffprobe`/`ffmpeg` metadata & media tools).

## Layer Boundaries (Strict)
- `internal/domain/` — Go stdlib only. Entities, UUIDv7 IDs, typed errors.
- `internal/port/` — `internal/domain` + stdlib only. Interfaces (`StorageProvider`, `AuthStore`, `CatalogStore`, `MetadataExtractor`, `ReadinessChecker`).
- `internal/app/` — `internal/domain`, `internal/port`, stdlib only. Use cases / orchestration (e.g., library scanner). No HTTP handlers or SQL/SDK imports.
- `internal/api/v1/` — HTTP handlers, middleware, auth guards, RFC 9457 problem responses.
- `internal/infra/`, `internal/storage/`, `internal/metadata/` — Concrete adapters implementing `internal/port`.

## Domain & Storage Invariants
- Never use filesystem paths or cloud object keys as primary keys — always use `domain.NewID()` (UUIDv7).
- Separate logical `Track` from physical `MusicFile`.
- Preserve `tracks.override_json` manual overrides across rescans.
- Mark files missing from a **healthy** completed scan as `missing` (soft tombstone); never delete catalog/history rows on provider outage.
- Every new storage provider must pass `internal/storage/contract` tests and protect against path traversal / symlink escapes.
- Supported audio includes `.flac`, `.mp3`, `.m4a` (iTunes AAC-LC & ALAC), raw `.aac`, `.ogg`, `.opus`, `.wav`. Report DRM-protected `.m4p` explicitly in `unsupported_files`.

## Security Rules
- Passwords hashed with Argon2id only.
- Access & refresh tokens are CSPRNG opaque tokens stored **SHA-256 hashed** at rest, never plaintext.
- Never log passwords, tokens, `Authorization` headers, or stream query tokens (`st`).

## Git Hygiene
- `.gitignore` anchors `/bin/`, `/data/`, `/cache/` at repo root so `internal/infra/cache/` stays tracked.

## Commands
```bash
gofmt -w .
go vet ./...
go test -race -count=1 ./...
go build -o bin/enfilade ./cmd/enfilade
```

## Commits
Use Conventional Commits (`feat:`, `fix:`, `docs:`, `refactor:`, `test:`, `chore:`).
