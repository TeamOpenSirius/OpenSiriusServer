# OpenSirius Server Documentation

Technical documentation for the open-source Go `OpenSiriusServer` core.

> [!NOTE]
> All documentation in this directory describes the open-source `OpenSiriusServer` architecture, wire protocol, database schema, gameplay mechanics, and deployment practices. No copyrighted game assets, credentials, or private infrastructure details are included.

## Guides

| Document | Scope |
| --- | --- |
| [architecture.md](architecture.md) | Go vertical-slice package layout, `internal/server.App` runtime, dependency & hook wiring |
| [configuration-and-deployment.md](configuration-and-deployment.md) | `config.yaml` schema, PostgreSQL setup, MasterData & episode index loading, Linux deployment & security hygiene |
| [wire-protocol-and-sync.md](wire-protocol-and-sync.md) | 5-segment MessagePack/LZ4 wire format, `IDataObject` unions, `/api/data/user` ordering, session & tutorial lifecycles |
| [database-schema.md](database-schema.md) | PostgreSQL table domains, 79 embedded SQL migrations, serializable transaction retries & protocol object ID sequence |
| [gameplay-lives.md](gameplay-lives.md) | Live lifecycle (`Start`, `FinishAndValidate`), achievement/player/Olivier SP rates, Auditions, Leagues, TripleCast, Ghost Live & Music Courses |
| [progression-and-economy.md](progression-and-economy.md) | Characters, Star Rank, Posters/Accessories, Gacha probabilities, Shops, Missions, Events, Episodes/Comics, Photos & Circles/Friends |
| [realtime-hubs.md](realtime-hubs.md) | MagicGonion gRPC + MessagePack StreamingHubs (`ICommonHub`, `ICircleHub`, `IMultiLiveHub`), barriers, matchmaking & chat persistence |
