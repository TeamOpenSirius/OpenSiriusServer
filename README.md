# OpenSirius Server

[![CI](https://github.com/TeamOpenSirius/OpenSiriusServer/actions/workflows/ci.yml/badge.svg)](https://github.com/TeamOpenSirius/OpenSiriusServer/actions/workflows/ci.yml)
[![License: GPL v3](https://img.shields.io/badge/License-GPLv3-blue.svg)](LICENSE)

[中文说明](README.zh-CN.md)

An unofficial open-source Go core server implementation for *World Dai Star: Yume no Stellarium* (*ワールドダイスター 夢のステラリウム* / Yumeste).

OpenSirius Server is a Go-based game server research project intended for protocol analysis, data structure research, backend implementation, and archival compatibility study. It can run standalone (`cmd/server`) or be imported as a Go library (`pkg/...`) by downstream deployments that add proprietary administration, account-migration gates, or platform integrations.

> [!IMPORTANT]
> This project is not an official server and does not claim to fully reproduce the official online service. The Go server is actively verified via live differential testing against the reference C# implementation: currently **450 / 454 (99.1%)** automated HTTP differential cases pass across Batches 1–7 (including **100%** on Batch 1 [5/5], Batch 3 [24/24], Batch 4 [93/93], Batch 5 [77/77], and Batch 7 [118/118], **30 / 30** `/api/data/user` union tags, and all **229 / 229** `mastermemory.db` tables), plus **13 / 13** live MagicOnion StreamingHub methods across `ICommonHub`, `ICircleHub`, and `IMultiLiveHub`.

## Features

- **HTTP API**: Go 1.25+ with [Gin](https://github.com/gin-gonic/gin) (`397` mapped HTTP route bindings across `41` game controllers)
- **Persistence**: PostgreSQL via [GORM](https://gorm.io) + `pgx/v5`, reusing 79 embedded SQL migrations (`pkg/db/migrations/`)
- **Logging**: Structured logging with [Zap](https://github.com/uber-go/zap)
- **Wire Protocol**: `application/vnd.msgpack` 5-segment stream (`faults`, `payload`, `updates`, `deletes`, `effects`) with MessagePack-CSharp 3.x `Lz4Block` / `Lz4BlockArray` compression (`pkg/apiwire`)
- **Generated Protocol & MasterMemory Types**: Strongly typed enums, models, `[Union]` polymorphism (`IDataObject`, `INotificationObject`), and `MasterDatabase` (`pkg/protocol`)
- **MasterData**: Powered by [`github.com/TeamOpenSirius/MasterGory`](https://github.com/TeamOpenSirius/MasterGory) with lock-free atomic snapshot hot reload (`pkg/masterdata`)
- **Realtime Hubs**: Powered by [`github.com/TeamOpenSirius/MagicGonion`](https://github.com/TeamOpenSirius/MagicGonion) (gRPC + MessagePack StreamingHub for `ICommonHub`, `ICircleHub`, `IMultiLiveHub`)
- **Composable Architecture**: Exported `pkg/server.App` exposes `UseHTTPMiddleware`, `MountHTTPRoutes`, `UseHubFilters`, `RegisterHub`, and `RegisterWorker` hooks so proprietary layers stay out of the core repository

## Implementation Status

Status legend:
- `✅` Core business logic ported and verified via live C# vs Go differential testing
- `🟡` Core business logic ported and compiling; edge-case validation or deeper parity hardening in progress

| Area | Main Endpoints / Hubs | Status | Notes |
| --- | --- | --- | --- |
| Environment & Maintenance | `/api/Environment*`, `/api/Maintenance`, `/api/payments/*` | `✅` | 8 route bindings; 5/5 unauthenticated diffcheck passing |
| Account & Login | `/api/Account/*`, `/api/Login` | `✅` | 15 route bindings; registration, auth, session revocation, takeover, confirmation codes |
| Data & Home | `/api/data/master`, `/api/data/user`, `/api/Home/*` | `✅` | 43 route bindings; `/api/data/user` matches 30/30 union tags (641/641 objects) |
| Player & Profile | `/api/Player/*`, `/api/Profiles/Edit` | `✅` | 10 route bindings; tutorial state machine, home preferences, profile validation |
| Characters & Missions | `/api/Characters/*`, `/api/CharacterBases/*`, `/api/CharacterMissions/*` | `✅` | 19 route bindings; full upgrade/blossom/board/rank/mission logic |
| Posters & Accessories | `/api/Posters/*`, `/api/Accessories/*` | `✅` | 11 route bindings; poster limit-break, ability unlock, accessory crafting/selling |
| Parties & Lessons | `/api/Parties/*`, `/api/Lessons/*` | `✅` | 16 route bindings; party slots/copy/auto-fill, lesson finish & party assignment |
| Items, Possessions & Inboxes | `/api/Items/*`, `/api/Possessions/*`, `/api/Inboxes/*` | `✅` | 10 route bindings; item consumption, inbox claiming & expiration |
| Lives | `/api/Lives/*` | `✅` | 26 route bindings; live start/finish, scoring, stamina, rewards, replays, course rankings |
| Auditions & Leagues | `/api/Auditions/*`, `/api/Leagues/*` | `✅` | 9 route bindings; audition stages, league seasons & rankings |
| TripleCast & MultiRooms | `/api/TripleCast/*`, `/api/MultiRooms/*` | `✅` | 23 route bindings; TripleCast schedule/live & MultiRoom lifecycle |
| Gacha, Shops, FlashSale & Roulette | `/api/Gachas/*`, `/api/Shops/*`, `/api/FlashSale/*`, `/api/Roulettes/*` | `✅` | 28 route bindings; weighted draw/pity/reroll, serializable market refresh, view states |
| Events & Missions | `/api/Events/*`, `/api/NoneStoryEvents/*`, `/api/Missions/*` | `✅` | 81 route bindings; story/non-story events, rankings, mission reconciliation & reward claiming |
| Episodes & Comics | `/api/Episodes/*`, `/api/Comics/*` | `✅` | 5 route bindings; episode details/read/read-all & comic read |
| Circles & Friends | `/api/Circles/*`, `/api/Friends/*`, `/api/FriendInvitation/*`, `/api/ReceivedRequest/*`, `/api/SendingRequest/*` | `✅` | 65 route bindings; circle CRUD/chat/invitations, friend requests & favorites |
| Photos | `/api/Photo/*`, `/api/Photos/*`, `/photo/*` | `✅` | 28 route bindings; photo generation, album, favorites, frames & asset serving |
| Realtime Hubs (MagicGonion) | `ICommonHub` (2), `ICircleHub` (7), `IMultiLiveHub` (22) | `✅` | 31 hub methods backed by `MagicGonion` (1:1 C# parity audit completed; verified against C# `MagicOnion.Client 7.0.6`) |

## Project Structure

```text
.
├── cmd/server/           # Standalone OpenSiriusServer entry point
├── pkg/                  # Exported reusable core packages
│   ├── apiwire/          # 5-segment MessagePack wire format, request decoding, LZ4
│   ├── auth/             # Session authentication middleware & principal helpers
│   ├── config/           # Core YAML configuration (server, DB, MasterData, episodes)
│   ├── core/             # Zap logger, JST game clock & wire-time helpers
│   ├── db/               # PostgreSQL GORM connection, tx/ID helpers & 79 embedded SQL migrations
│   ├── masterdata/       # Lock-free MasterDatabase store backed by MasterGory
│   ├── model/            # Shared GORM persistence models
│   ├── protocol/         # Generated MessagePack models, enums, unions, MasterDatabase, Hub constants
│   └── server/           # Composable App runtime (HTTP + MagicGonion + vertical route wiring)
└── internal/             # Idiomatic vertical-slice domain packages (all files <= 650 LOC)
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

- Go **1.25+**
- **PostgreSQL** (required for running migrations and persistent game state)
- Optional: a `mastermemory.db` artifact loaded via `MasterGory`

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
  mode: "debug"

database:
  dsn: "postgres://user:password@127.0.0.1:5432/sirius?sslmode=disable"

masterdata:
  file_path: "data/mastermemory.db"

log:
  level: "info"
  format: "console"
```

Verify compilation:

```bash
go vet ./...
go build ./...
```

## Contributing

Issues, protocol structure improvements, compatibility fixes, differential test fixtures, and refactoring are welcome. Before submitting packet captures or protocol samples, make sure to:

- Remove account credentials, session tokens, JWTs, cookies, and other authentication data.
- Remove information that can identify real users.
- Do not submit private keys, certificate private keys, unreleased secrets, or other sensitive material.
- Do not submit complete game clients or official resources that you are not authorized to redistribute.

## Disclaimer

This project is intended for software development, protocol research, compatibility testing, and technical study. This project is not affiliated with, endorsed by, authorized by, or otherwise associated with the game's developers, publishers, or other rights holders. Game names, trademarks, artwork, and related materials remain the property of their respective owners. The repository should not contain official game clients, commercial assets, private keys, tokens, or other material that cannot legally be redistributed. Users are responsible for ensuring that their use complies with applicable laws and service terms.

## License

This project is licensed under the **GNU General Public License v3.0 (GPLv3)**.
See [LICENSE](LICENSE) for the full text.
