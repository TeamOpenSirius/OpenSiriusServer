# OpenSirius Server

[![CI](https://github.com/TeamOpenSirius/OpenSiriusServer/actions/workflows/ci.yml/badge.svg)](https://github.com/TeamOpenSirius/OpenSiriusServer/actions/workflows/ci.yml)
[![License: GPL v3](https://img.shields.io/badge/License-GPLv3-blue.svg)](LICENSE)

[中文说明](README.zh-CN.md)

An unofficial open-source Go server implementation for *World Dai Star: Yume no Stellarium* (*ワールドダイスター 夢のステラリウム* / Yumeste), built for protocol analysis, data structure research, backend architecture study, and archival compatibility.

## Disclaimer, Copyright & Usage Requirements

> [!IMPORTANT]
> **Read before using or deploying this repository.**
>
> - **Pre-Release / Untested with Game Client**: This server has **not yet been tested end-to-end against a real game client**. Stability, edge-case compatibility, and completeness are not guaranteed at this stage; remaining issues are pending verification and fixes by the OpenSirius team.
> - **Unofficial Project**: This project is **not** affiliated with, endorsed by, authorized by, or associated with the game's developers, publishers, or any other rights holders. All game names, trademarks, artwork, audio, text, and related intellectual property belong exclusively to their respective owners.
> - **No Copyrighted Assets Included**: This repository contains **only** original Go server source code, schema definitions, and technical documentation. It does **not** distribute game clients, MasterData binaries (`mastermemory.db`), localization bundles, artwork, audio, private keys, or any commercial/copyrighted assets.
> - **User Responsibility & Compliance**: You must supply your own legally obtained game data files if you run this server in a local research or archival environment. You are solely responsible for ensuring your use complies with all applicable laws, copyright regulations, and terms of service.
> - **Research & Educational Purpose Only**: This software is provided as-is for technical study, protocol research, and preservation testing. The maintainers assume no liability for any account, data, legal, or service risks arising from its use.

## Features

- **HTTP API**: Go 1.25+ with [Gin](https://github.com/gin-gonic/gin), organized into 13 acyclic vertical-slice domain packages covering 397 HTTP route bindings
- **Persistence**: PostgreSQL via [GORM](https://gorm.io) + `pgx/v5`, with 79 embedded SQL migrations (`pkg/db/migrations/`) and serializable transaction retry helpers
- **Wire Protocol**: `application/vnd.msgpack` 5-segment response stream (`faults`, `payload`, `updates`, `deletes`, `effects`) with `Lz4Block` / `Lz4BlockArray` compression (`pkg/apiwire`)
- **Typed Protocol & MasterData**: Strongly typed enums, models, `[Union]` polymorphism (`IDataObject`, `INotificationObject`), and lock-free atomic `MasterDatabase` hot reload via [`github.com/TeamOpenSirius/MasterGory`](https://github.com/TeamOpenSirius/MasterGory)
- **Realtime StreamingHub**: Built-in gRPC + MessagePack StreamingHub server powered by [`github.com/TeamOpenSirius/MagicGonion`](https://github.com/TeamOpenSirius/MagicGonion) (`ICommonHub`, `ICircleHub`, `IMultiLiveHub`)
- **Structured Logging & Game Clock**: [Zap](https://github.com/uber-go/zap) structured logging and JST game-day clock utilities (`pkg/core`)
- **Composable Library API**: Exported `pkg/server.App` supports mounting custom middleware, routes, hub filters, and background workers cleanly

## Implementation Status

Status legend:
- `✅` Implemented with persistent PostgreSQL business logic
- `🟡` Implemented with baseline logic or ongoing edge-case refinement

| Feature Area | Main Endpoints / Hubs | Status | Summary |
| --- | --- | --- | --- |
| Environment & Maintenance | `/api/Environment*`, `/api/Maintenance`, `/api/payments/*` | `✅` | Client version, asset/master/realtime URLs, ping, maintenance & payment endpoints |
| Account & Authentication | `/api/Account/*`, `/api/Login` | `✅` | Registration, token auth, single-active-session rotation, takeover, confirmation codes, deletion |
| User Data & Home | `/api/data/master`, `/api/data/user`, `/api/Home/*` | `✅` | MasterData manifest, full 30-tag user-data snapshot, new-user seeding, login bonus & notifications |
| Player & Profile | `/api/Player/*`, `/api/Profiles/Edit` | `✅` | Tutorial state machine, stamina recovery, Home BGM/display preferences, game hints, profile editing |
| Characters & Missions | `/api/Characters/*`, `/api/CharacterBases/*`, `/api/CharacterMissions/*` | `✅` | Experience, bulk level-up, awakening, talent bloom, sense enhancement, costumes, star rank & missions |
| Posters & Accessories | `/api/Posters/*`, `/api/Accessories/*` | `✅` | Poster level-up, limit break, ability/story unlock, accessory crafting, leveling, locking & selling |
| Parties, Lessons & Inventory | `/api/Parties/*`, `/api/Lessons/*`, `/api/Items/*`, `/api/Possessions/*`, `/api/Inboxes/*` | `✅` | Party editing/copy/TripleCast parties, lesson settlement, buff items, favorite stamps, inbox claiming |
| Live Gameplay | `/api/Lives/*` | `✅` | Solo/Bonus/Concert/Ghost/Course live start, `FinishAndValidate` scoring, timing events, rewards & rankings |
| Competitive Modes | `/api/Auditions/*`, `/api/Leagues/*`, `/api/TripleCast/*`, `/api/MultiRooms/*` | `✅` | Auditions, League seasons & rankings, TripleCast schedules/lives, scheduled MultiRooms |
| Gacha & Roulette | `/api/Gachas/*`, `/api/Roulettes/*` | `✅` | Weighted draws, pity/ceilings, reroll gacha, pickup selection, lineups, histories & roulettes |
| Shops & FlashSale | `/api/Shops/*`, `/api/FlashSale/*` | `✅` | Market refresh/exchange, jewel shop purchases, music score exchange, permanent market & flash sales |
| Events & Missions | `/api/Events/*`, `/api/NoneStoryEvents/*`, `/api/Missions/*` | `✅` | Story & non-story events, rankings, Dugong Run, daily/weekly/beginner/aggregate mission engine |
| Episodes & Comics | `/api/Episodes/*`, `/api/Comics/*` | `✅` | Episode details with optional localized scene-asset index, read/read-all rewards & comics |
| Circles & Friends | `/api/Circles/*`, `/api/Friends/*`, `/api/FriendInvitation/*`, `/api/ReceivedRequest/*`, `/api/SendingRequest/*` | `✅` | Circle CRUD/search/membership/support/theater, friend requests, blocks, favorites & invitation missions |
| Photos & Albums | `/api/Photo/*`, `/api/Photos/*`, `/photo/*` | `✅` | Photo generation, album presets, slots/frames, favorites & static photo asset serving |
| Realtime Hubs | `ICommonHub` (2), `ICircleHub` (7), `IMultiLiveHub` (22) | `✅` | Authenticated StreamingHubs for presence, persisted circle chat/activity logs & MultiLive rooms |

## Project Structure

```text
.
├── cmd/server/           # Standalone server entry point
├── docs/                 # Technical documentation
├── pkg/                  # Exported reusable core packages
│   ├── apiwire/          # 5-segment MessagePack wire format, request decoding, LZ4
│   ├── auth/             # Session authentication middleware & principal helpers
│   ├── config/           # Core YAML configuration (server, DB, MasterData, episodes)
│   ├── core/             # Zap logger, JST game clock & wire-time helpers
│   ├── db/               # PostgreSQL GORM connection, tx/ID helpers & 79 embedded SQL migrations
│   ├── masterdata/       # Lock-free MasterDatabase store backed by MasterGory
│   ├── model/            # Shared GORM persistence models
│   ├── protocol/         # Protocol MessagePack models, enums, unions, MasterDatabase, Hub constants
│   └── server/           # Composable App runtime (HTTP + MagicGonion + vertical route wiring)
└── internal/             # Vertical-slice domain packages
    ├── deps/             # Shared runtime dependencies
    ├── xerr/             # Unified domain Result[T] & StatusError
    ├── httpwire/         # Shared Gin response & parameter helpers
    ├── account/          # Account, Login, Player, Profiles, Environment & Maintenance
    ├── userdata/         # /api/data/master, /api/data/user, Home & new-user initialization
    ├── character/        # Characters, CharacterBases & CharacterMissions
    ├── poster/           # Posters & Accessories
    ├── party/            # Parties, Lessons, Items, Possessions & Inboxes
    ├── live/             # Lives, scoring, rewards, timing & course rankings
    ├── gameplay/         # Auditions, Leagues, TripleCast & MultiRooms
    ├── gacha/            # Gachas & Roulettes
    ├── shop/             # Shops & FlashSale
    ├── event/            # Events, NoneStoryEvents, Missions, Episodes & Comics
    ├── circle/           # Circles, membership, support & theater
    ├── friend/           # Friends, requests, blocks & friend invitations
    ├── photo/            # Photo generation, album & static asset serving
    └── realtime/         # MagicGonion StreamingHub implementations (Common, Circle, MultiLive)
```

## Requirements

- **Go 1.25+**
- **PostgreSQL 14+** (embedded SQL migrations run automatically against your configured database)
- User-supplied `mastermemory.db` (and optional episode scene-asset index JSON) for full MasterData-driven gameplay

## Quick Start

```bash
git clone https://github.com/TeamOpenSirius/OpenSiriusServer.git
cd OpenSiriusServer
go mod download
go build -o opensirius-server ./cmd/server
./opensirius-server -config config.yaml
```

Example `config.yaml`:

```yaml
server:
  http_addr: ":8080"
  grpc_addr: ":5000"
  mode: "release"

database:
  dsn: "postgres://user:password@127.0.0.1:5432/sirius?sslmode=disable"

masterdata:
  file_path: "data/mastermemory.db"
  version: "1.0.0"
  uri: "mastermemory.db"

episodes:
  index_path: ""

log:
  level: "info"
  format: "console"
```

Verify compilation:

```bash
go vet ./...
go build ./...
```

## Documentation

See [`docs/README.md`](docs/README.md) for detailed technical guides:

- [Architecture Overview](docs/architecture.md)
- [Configuration & Deployment](docs/configuration-and-deployment.md)
- [Wire Protocol & State Synchronization](docs/wire-protocol-and-sync.md)
- [Database Schema & Migrations](docs/database-schema.md)
- [Live Gameplay & Competitive Modes](docs/gameplay-lives.md)
- [Progression, Economy, Events & Social Systems](docs/progression-and-economy.md)
- [Realtime StreamingHubs](docs/realtime-hubs.md)

## Contributing

Issues, protocol improvements, compatibility fixes, documentation improvements, and refactoring are welcome. Before submitting any pull request, issue, or protocol sample, make sure to:

- Remove all account credentials, session tokens, JWTs, cookies, and authentication headers.
- Remove any personally identifiable information (PII).
- Never commit private keys, TLS certificates, secrets, or proprietary assets.
- Never commit game clients, `mastermemory.db` files, artwork, audio, or other copyrighted materials.

## License

This project is licensed under the **GNU General Public License v3.0 (GPLv3)**.
See [LICENSE](LICENSE) for the full text.
