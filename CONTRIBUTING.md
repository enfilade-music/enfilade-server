# Contributing to enfilade-server

1. Respect layer boundaries:
   - `internal/domain` imports only the Go standard library.
   - `internal/port` imports only `internal/domain` and the standard library.
   - `internal/app` must not import HTTP or storage SDKs.
2. Every new storage adapter must pass `internal/storage/contract`.
3. Run `go test -race ./...` and `go vet ./...` before opening a PR.
4. Use Conventional Commits (`feat:`, `fix:`, `docs:`, `refactor:`, `test:`, `chore:`).
