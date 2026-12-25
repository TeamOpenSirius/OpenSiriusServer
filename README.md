# OpenSiriusServer

English | [简体中文](README.zh-CN.md)

Open-source Go core server for *World Dai Star: Yume no Stellarium* compatibility and archival research.

Designed both to run standalone (`cmd/server`) and to be imported as a Go library (`pkg/...`) by downstream deployments that add custom administration, account-migration gates, or platform integrations.

## Disclaimer & Usage Restrictions

> **IMPORTANT — PLEASE READ BEFORE USING THIS REPOSITORY**
>
> This project is provided **strictly for educational, archival research, and technical exchange purposes only**.

By accessing, downloading, building, or using any part of this codebase, you agree to the following restrictions:

1. **No Commercial Use**: You may NOT use this project, in whole or in part, for any commercial purpose, monetization, paid services, or profit-generating activities.
2. **No Public Server Hosting**: You may NOT deploy or operate publicly accessible servers, unofficial live services, or private servers open to third-party players using this codebase.
3. **No Infringement of Rights Holders**: Any use that harms or infringes upon the legitimate rights, intellectual property, or business interests of the original game publisher, developers, or copyright holders is strictly prohibited.
4. **No Affiliation / No Proprietary Assets**: This is an independent, unofficial research project and is not affiliated with, endorsed by, or connected to the original game's rights holders. This repository does not distribute copyrighted game clients, artwork, audio, or proprietary official assets.
5. **User Responsibility**: Users are solely responsible for ensuring that their use of this software complies with all applicable local laws and regulations. The authors and contributors assume no liability for any misuse or legal consequences resulting from violations of these terms.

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