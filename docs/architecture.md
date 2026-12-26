# Architecture

`OpenSiriusServer` is a composable Go game server built around two network runtimes that share the same in-process services, PostgreSQL connection pool, and typed MasterData snapshot:

- **HTTP API**: a [Gin](https://github.com/gin-gonic/gin) engine serving MessagePack and JSON-compatible API endpoints.
- **Realtime StreamingHub**: a [MagicGonion](https://github.com/TeamOpenSirius/MagicGonion) gRPC server using MessagePack for stateful hubs (`ICommonHub`, `ICircleHub`, `IMultiLiveHub`).

The standalone binary entry point is `cmd/server/main.go`. It parses `-config`, loads `config.Config`, constructs `server.NewApp(cfg)`, and runs `App.Run(ctx)` until `SIGINT` or `SIGTERM` cancels the context.

## High-Level Runtime Topology

```text
cmd/server/main.go
    └── config.LoadFile(path) / config.Default()
        └── server.NewApp(cfg)  ───────────────────────────────┐
            ├── core.NewLogger(cfg.Log)       (Zap logger)     │
            ├── db.Open(cfg.Database.DSN)     (GORM / pgx pool)│
            ├── masterdata.NewStore()         (MasterGory)     │
            │     └── LoadFile(mastermemory.db)                │
            ├── deps.New(...)                 (*deps.Deps)     │
            └── realtime.RegisterAllHubs(...) (hub builders)   │
                                                               ▼
                                                    server.App.Run(ctx)
                                                    ├── Gin HTTP server
                                                    │     └── registerCoreRoutes (13 domains)
                                                    ├── MagicGonion gRPC server
                                                    │     └── RecoveryHubFilter + custom filters
                                                    └── background workers (optional)
```

`App.Run` always starts the HTTP listener. It starts the MagicGonion gRPC listener only when `server.grpc_addr` is non-empty **and** at least one hub has been registered. Both listeners run in goroutines alongside any registered background workers. Cancellation of `ctx` or a fatal error from either server or a worker triggers shutdown: worker contexts are cancelled, HTTP receives up to 5 seconds to drain, and the realtime server is gracefully stopped.

## `pkg/` vs `internal/` Boundary

The repository follows standard Go visibility rules to separate a stable, embeddable core from domain implementation details.

### `pkg/` — Exported, Reusable Core

External callers and downstream distributions can import these packages to build their own binary on top of the server:

| Package | Responsibility |
| --- | --- |
| `pkg/apiwire` | 5-segment MessagePack response envelope (`faults`, `payload`, `updates`, `deletes`, `effects`), request decoding, and LZ4 compression |
| `pkg/auth` | Session authentication middleware, token lookup, and `Principal` extraction from Gin contexts |
| `pkg/config` | YAML configuration model, `Default()`, and `LoadFile()` overlay loading |
| `pkg/core` | Zap logger construction, UTC/JST `Clock` abstraction, game-day boundary (`05:00 JST`), and MasterMemory wire-time helpers |
| `pkg/db` | PostgreSQL GORM/pgx pool opening, transaction helpers, and embedded SQL migrations in `migrations/` |
| `pkg/masterdata` | `Store` wrapping `MasterGory` for lock-free, atomic `MasterDatabase` snapshots |
| `pkg/model` | Shared GORM persistence structs for users, auth, inventory, live, realtime, and social data |
| `pkg/protocol` | Generated/curated protocol MessagePack models, enums, polymorphic unions, MasterMemory tables, and Hub method constants |
| `pkg/server` | Composable `App` lifecycle (`NewApp`, `Run`), middleware/route/hub/worker extension points, and vertical route wiring |

### `internal/` — Domain Slices and Shared Internals

Packages under `internal/` cannot be imported outside the module. They contain the business logic, GORM queries, hub implementations, and cross-cutting HTTP/domain helpers:

- **13 vertical domain packages**: `account`, `userdata`, `character`, `poster`, `party`, `live`, `gameplay`, `gacha`, `shop`, `event`, `circle`, `friend`, and `photo`.
- **`realtime`**: MagicGonion StreamingHub implementations registered into `App` via hub builders.
- **`model` support & workers**: domain-adjacent background jobs (`worker`) and shared helpers.

Keeping domain packages in `internal/` lets maintainers refactor service constructors and hook signatures without breaking downstream `pkg/server.App` consumers.

## The 13 Vertical-Slice Domains

Each domain package owns its route registration (`RegisterRoutes`), service struct (`NewService` or package functions), handlers, and persistence queries for a cohesive slice of gameplay:

| Domain package | Primary scope |
| --- | --- |
| `internal/account` | Account registration/login, session tokens, player profile, tutorial state, environment and maintenance endpoints |
| `internal/userdata` | MasterData manifest, `/api/data/user` 30-tag snapshot, Home data, new-account initialization |
| `internal/character` | Character experience, level-up, awakening, talent bloom, sense upgrades, costumes, star rank, character missions |
| `internal/poster` | Poster leveling/limit-breaks/abilities and accessory crafting, upgrades, locking, and selling |
| `internal/party` | Party editing/copy/TripleCast parties, lessons, items, possessions, favorite stamps, and inbox claims |
| `internal/live` | Solo/Bonus/Concert/Ghost/Course live lifecycle, score validation, reward calculation, and rankings |
| `internal/gameplay` | Competitive modes: Auditions, Leagues, TripleCast schedules, and MultiRoom flows |
| `internal/gacha` | Gacha draws, pity/ceilings, rerolls, pickup lineups, draw history, roulette, and shared item granting |
| `internal/shop` | Market refresh/exchange, jewel shop, music score exchange, permanent market, and FlashSale |
| `internal/event` | Story and non-story events, event rankings, mission engine (daily/weekly/beginner/aggregate), Episodes and Comics |
| `internal/circle` | Circle creation/search/membership, support, theater, and mission progress hooks |
| `internal/friend` | Friend requests, approvals, blocks, favorites, and friend-invitation missions |
| `internal/photo` | Photo generation, album presets, frames/slots, favorites, and static photo serving |

Vertical slicing keeps domain tables, handlers, and business rules co-located instead of splitting code into horizontal controller/service/repository layers.

## Acyclic Wiring and Callback Hooks

Domain packages never import one another to construct concrete services. Cross-domain calls are expressed as **function-typed hooks** (`Hooks` structs) or plain function values. All composition happens in one place: `registerCoreRoutes` in `pkg/server/routes.go`.

This produces a directed acyclic dependency graph at compile time while allowing runtime collaboration:

1. Shared service handles are constructed first: `gacha.New(d)`, `live.NewService(d)`, and `event.NewService(d, event.Hooks{...})`.
2. An `ensureInitialized` closure variable breaks the construction cycle between `account` and `userdata`. `account.NewService` captures a closure that dereferences `ensureInitialized` at call time; after `userdata.NewService` is built, `ensureInitialized` is assigned `userdataSvc.EnsureInitialized`.
3. `event` exposes mission reconciliation callbacks (`ReconcileMissionProgress`, `ReconcileBeginnerMissions`, `ReconcileStampMissions`, `UpsertMissionProgress`, `CollectTouchedMissions`) injected into `account`, `userdata`, `character`, `poster`, `party`, `circle`, and `photo`.
4. `account.GetCurrentUser` is injected into `userdata` and `circle`.
5. Small adapter closures bridge signature differences without coupling packages — for example, `gameplay.LiveRewardGrant` values are converted to `live.LiveRewardGrant` in the `GrantLiveRewards` hook, and `friend` receives `gachaSvc.GrantThing` to grant rewards.

`event` also receives `photo.ReadActiveAssignments` as a plain function value rather than importing photo service state. Because wiring is explicit and centralized, adding a new cross-domain behavior means adding a hook field and wiring it in `routes.go`, never introducing a circular package import.

## Shared Infrastructure Contracts

### `internal/deps.Deps`

Every domain handler/service receives a pointer to `deps.Deps`, constructed once by `deps.New` in `NewApp`:

- `Config config.Config` — immutable loaded configuration.
- `Logger *zap.Logger` — shared structured logger.
- `DB *gorm.DB` — PostgreSQL GORM handle backed by the pgx pool.
- `MasterData *masterdata.Store` — atomic typed MasterData holder.
- `Clock core.Clock` — defaults to `core.SystemClock{}` and can be replaced in tests. Use `d.Now()` / `d.NowMs()` rather than `time.Now()` so daily reset and event logic stay consistent.

`Deps` also centralizes transaction semantics and MasterData access:

- `WithTx(ctx, fn)` runs `fn` in a standard GORM transaction.
- `WithSerializableTx(ctx, fn)` runs at PostgreSQL `SERIALIZABLE` isolation and retries up to 3 times when PostgreSQL returns SQLSTATE `40001` (serialization failure). Write paths with contended invariants (inventory, currency, ceilings) should use it or design idempotent conditional updates.
- `MasterDB()` returns the active `*protocol.MasterDatabase` snapshot or an explicit error when MasterData has not been loaded, avoiding nil-pointer panics in handlers.

For downstream embedding, `pkg/server.App` separately exposes a public `server.Deps` (without `Clock` and transaction helpers) to `RouteMounter` callbacks and `Worker` functions.

### `internal/xerr`: Results and Domain Errors

`xerr` defines two shared primitives:

- `Result[T]` bundles a typed `Payload` with `Updates`, `Deletes`, and `Effects` slices describing mutated protocol objects.
- `StatusError` pairs an HTTP `StatusCode` with a machine-readable `Code`, human `Message`, and wrapped `Err`. Helpers (`BadRequest`, `NotFound`, `Conflict`, `Forbidden`, `Unprocessable`, `Internal`) build consistent errors, and `StatusCodeOf(err, fallback)` extracts the status through wrapped error chains.

### `internal/httpwire`: Gin Wire Helpers

`httpwire` standardizes HTTP serialization and parameter validation across the 13 domains:

- `WriteOK` / `WriteOKCompressed` emit the 5-segment MessagePack envelope with optional LZ4 compression of payload and updates.
- `WriteFault` writes a fault segment (`[[faultCode, message]]`), while `WriteStatusProblem` and `WriteValidationProblem` emit RFC 9110 `application/problem+json` bodies with W3C trace IDs for non-2xx protocol errors.
- `ParseRouteInt64`, `ParseQueryInt32`, and `MatchRouteAndOptionalQueryInt64` enforce positive IDs and reject mismatched route/query ID pairs early.
- `BindMsgPackBody[T]` and `BindRequiredMsgPackBody[T]` decode JSON, plain MessagePack, or LZ4 MessagePack bodies; the required variant rejects empty or nil bodies.
- `MustPrincipal` extracts the authenticated `auth.Principal` or aborts with HTTP 401.

## MasterData and Atomic Hot Reload

`pkg/masterdata.Store` embeds `mastergory.Store[protocol.MasterDatabase]`:

1. `LoadFile` (or `LoadBytes`) opens a `mastermemory.db` MasterMemory binary via MasterGory.
2. `protocol.LoadMasterDatabase` decodes all typed tables into an immutable, in-memory `MasterDatabase` graph.
3. `s.inner.Swap(db)` atomically replaces the active snapshot pointer.

In-flight requests holding a previously returned snapshot continue reading a consistent generation without locks, while subsequent calls to `Store.Current()` or `Deps.MasterDB()` observe the new tables immediately. Startup fails fast if a configured `masterdata.file_path` cannot be decoded. Operators or admin extensions can hot-swap updated data at runtime by calling `app.Deps().MasterData.LoadFile(newPath)` (or `LoadBytes`) from a mounted maintenance route or background worker; remember to keep `masterdata.version` and `masterdata.uri` aligned with what clients fetch.

## Extending `pkg/server.App`

`App` is designed for embedding without forking core routes. Chain these fluent methods before calling `Run`:

- `UseHTTPMiddleware(mw ...gin.HandlerFunc)` — prepend custom Gin middleware (runs before core routes).
- `MountHTTPRoutes(fn RouteMounter)` — mount additional HTTP handlers on the shared engine after core routes.
- `UseHubFilters(filters ...magicgonion.StreamingHubFilter)` — append global StreamingHub filters (for auth gates or session revocation) after the built-in panic recovery filter.
- `RegisterHub(hub *magicgonion.HubBuilder)` — add custom StreamingHubs.
- `RegisterWorker(w Worker)` — run supervised background goroutines tied to `App.Run` context cancellation.

`BuildRouter()` exposes `/healthz` returning `200 {"status":"ok"}` for load-balancer and systemd health probes, applies `gin.Recovery()`, and switches Gin to release mode when `server.mode` is `"release"`.
