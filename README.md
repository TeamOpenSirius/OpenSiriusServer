# OpenSirius Server

[![CI](https://github.com/TeamOpenSirius/OpenSiriusServer/actions/workflows/ci.yml/badge.svg)](https://github.com/TeamOpenSirius/OpenSiriusServer/actions/workflows/ci.yml)
[![License: GPL v3](https://img.shields.io/badge/License-GPLv3-blue.svg)](LICENSE)

[中文说明](README.zh-CN.md)

An unofficial open-source Go core server implementation for *World Dai Star: Yume no Stellarium* (*ワールドダイスター 夢のステラリウム* / Yumeste).

OpenSirius Server is a Go-based game server research project intended for protocol analysis, data structure research, backend implementation, and archival compatibility study. It can run standalone (`cmd/server`) or be imported as a Go library (`pkg/...`) by downstream deployments that add proprietary administration, account-migration gates, or platform integrations.

> [!IMPORTANT]
> This project is not an official server and does not claim to fully reproduce the official online service. The v2 codebase is actively migrating from the earlier C# research server and currently targets route coverage, wire-protocol alignment, and clean compilation. Differential testing against the reference C# server and deeper domain parity are still in progress; some handlers currently contain simplified logic or baseline defaults.

## Features

- **HTTP API**: Go 1.25+ with [Gin](https://github.com/gin-gonic/gin) (`397` mapped HTTP route bindings across `41` game controllers)
- **Persistence**: PostgreSQL via [GORM](https://gorm.io) + `pgx/v5`, reusing 78 embedded SQL migrations (`pkg/db/migrations/`)
- **Logging**: Structured logging with [Zap](https://github.com/uber-go/zap)
- **Wire Protocol**: `application/vnd.msgpack` 5-segment stream (`faults`, `payload`, `updates`, `deletes`, `effects`) with MessagePack-CSharp 3.x `Lz4Block` / `Lz4BlockArray` compression (`pkg/apiwire`)
- **Generated Protocol & MasterMemory Types**: Strongly typed enums, models, `[Union]` polymorphism (`IDataObject`, `INotificationObject`), and `MasterDatabase` (`pkg/protocol`)
- **MasterData**: Powered by [`github.com/TeamOpenSirius/MasterGory`](https://github.com/TeamOpenSirius/MasterGory) with lock-free atomic snapshot hot reload (`pkg/masterdata`)
- **Realtime Hubs**: Powered by [`github.com/TeamOpenSirius/MagicGonion`](https://github.com/TeamOpenSirius/MagicGonion) (gRPC + MessagePack StreamingHub for `ICommonHub`, `ICircleHub`, `IMultiLiveHub`)
- **Composable Architecture**: Exported `pkg/server.App` exposes `UseHTTPMiddleware`, `MountHTTPRoutes`, `UseHubFilters`, `RegisterHub`, and `RegisterWorker` hooks so proprietary layers stay out of the core repository

## Implementation Status

Status legend:
- `🟡` Route & core wiring ported and compiling; awaiting differential parity testing and deeper edge-case hardening against the C# reference implementation

| Area | Main Endpoints / Hubs | Status | Notes |
| --- | --- | --- | --- |
| Environment & Maintenance | `/api/Environment*`, `/api/Maintenance`, `/api/payments/*` | `🟡` | 8 route bindings ported |
| Account & Login | `/api/Account/*`, `/api/Login` | `🟡` | 15 route bindings; registration, auth, takeover, confirmation codes |
| Data & Home | `/api/data/master`, `/api/data/user`, `/api/Home/*` | `🟡` | 43 route bindings; notifications, login bonus, restriction checks |
| Player & Profile | `/api/Player/*`, `/api/Profiles/Edit` | `🟡` | 10 route bindings |
| Characters & Missions | `/api/Characters/*`, `/api/CharacterBases/*`, `/api/CharacterMissions/*` | `🟡` | 19 route bindings |
| Posters & Accessories | `/api/Posters/*`, `/api/Accessories/*` | `🟡` | 11 route bindings |
| Parties & Lessons | `/api/Parties/*`, `/api/Lessons/*` | `🟡` | 16 route bindings |
| Items, Possessions & Inboxes | `/api/Items/*`, `/api/Possessions/*`, `/api/Inboxes/*` | `🟡` | 10 route bindings |
| Lives | `/api/Lives/*` | `🟡` | 26 route bindings; detailed scoring/skill/reward parity pending |
| Auditions & Leagues | `/api/Auditions/*`, `/api/Leagues/*` | `🟡` | 9 route bindings |
| TripleCast & MultiRooms | `/api/TripleCast/*`, `/api/MultiRooms/*` | `🟡` | 23 route bindings |
| Gacha, Shops, FlashSale & Roulette | `/api/Gachas/*`, `/api/Shops/*`, `/api/FlashSale/*`, `/api/Roulettes/*` | `🟡` | 28 route bindings; full drop/pity/exchange parity pending |
| Events & Missions | `/api/Events/*`, `/api/NoneStoryEvents/*`, `/api/Missions/*` | `🟡` | 81 route bindings |
| Episodes & Comics | `/api/Episodes/*`, `/api/Comics/*` | `🟡` | 5 route bindings |
| Circles & Friends | `/api/Circles/*`, `/api/Friends/*`, `/api/FriendInvitation/*`, `/api/ReceivedRequest/*`, `/api/SendingRequest/*` | `🟡` | 65 route bindings |
| Photos | `/api/Photo/*`, `/api/Photos/*`, `/photo/*` | `🟡` | 28 route bindings |
| Realtime Hubs (MagicGonion) | `ICommonHub` (2), `ICircleHub` (7), `IMultiLiveHub` (22) | `🟡` | 31 hub methods; full MultiLive matchmaking/persistence parity pending |

## Project Structure

```text
.
├── cmd/server/           # Standalone OpenSiriusServer entry point
├── pkg/                  # Exported reusable core packages
│   ├── apiwire/          # 5-segment MessagePack wire format, request decoding, LZ4
│   ├── auth/             # Session authentication middleware & principal helpers
│   ├── config/           # Core YAML configuration
│   ├── core/             # Zap logger & JST game clock
│   ├── db/               # PostgreSQL GORM connection & 78 embedded SQL migrations
│   ├── masterdata/       # Lock-free MasterDatabase store backed by MasterGory
│   ├── model/            # Shared GORM persistence models
│   ├── protocol/         # Generated MessagePack models, enums, unions, MasterDatabase, Hub constants
│   └── server/           # Composable App runtime (HTTP + MagicGonion + extension hooks)
└── internal/             # Core game domain implementation
    ├── handler/          # Gin HTTP route handlers (router.go wires all domains)
    ├── service/          # Domain services
    ├── realtime/         # MagicGonion StreamingHub implementations
    ├── model/            # Reserved internal models
    └── worker/           # Reserved background maintenance workers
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
