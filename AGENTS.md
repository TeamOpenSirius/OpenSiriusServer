# AGENTS.md

## Commit Discipline

- Commit immediately after completing each meaningful, compiling change (feature, fix, refactor, or documentation update). Do not accumulate large uncommitted working trees.
- Use clear Conventional Commits messages (`feat:`, `fix:`, `refactor:`, `docs:`, `chore:`).
- Verify `go vet ./... && go build ./...` before committing.

## Repository Boundaries

- `OpenSiriusServer` contains only the open-source core game server (`cmd/server`, `pkg/...`, `internal/...`). Licensed under **GPLv3**.
- Never commit code generators (`protogen`), differential-testing tools (`diffcheck`), or proprietary internal APIs (`internalapi`, `importuser`, `datafix`) here; those live in the private `SiriusServerNext` workspace.
