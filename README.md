# OpenSiriusServer

Open-source Go core server for *World Dai Star: Yume no Hoshizora* compatibility and archival research.

Designed both to run standalone (`cmd/server`) and to be imported as a Go library (`pkg/...`) by downstream deployments that add custom administration, account-migration gates, or platform integrations.

## Stack

- **HTTP API**: `gin`
- **Database**: `gorm` + `pgx/v5` (PostgreSQL)
- **Logging**: `zap`
- **MasterData**: [`github.com/TeamOpenSirius/MasterGory`](https://github.com/TeamOpenSirius/MasterGory)
- **Realtime Hubs**: [`github.com/TeamOpenSirius/MagicGonion`](https://github.com/TeamOpenSirius/MagicGonion)

## Layout

- `cmd/server/` — Standalone open-source server entry point
- `pkg/protocol/` — Generated game protocol types, unions, MasterMemory database, and StreamingHub constants (excluding proprietary internal APIs)
- `pkg/apiwire/` — 5-segment MessagePack response stream encoder (`faults`, `payload`, `updates`, `deletes`, `effects`)
- `pkg/config/` — Core server YAML/env configuration
- `pkg/core/` — Shared infrastructure (Zap logger, clock)
- `pkg/db/` — PostgreSQL / GORM connection setup
- `pkg/masterdata/` — Lock-free `MasterDatabase` store backed by `MasterGory`
- `pkg/server/` — Composable `App` runtime with HTTP middleware, route mounting, and MagicGonion hub filter extension hooks
- `internal/` — Internal core game domain handlers, services, realtime hubs, models, and background workers
