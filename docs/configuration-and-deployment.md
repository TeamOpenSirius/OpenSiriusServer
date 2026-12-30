# Configuration and Deployment

`OpenSiriusServer` reads a single YAML file supplied via the `-config` flag (for example, `./opensirius-server -config /etc/opensirius/config.yaml`). If `-config` is omitted, the binary runs with `config.Default()` values — which are suitable only for local experiments because the database DSN and MasterData path default to empty.

Configuration is parsed once at process startup. Changing YAML values requires a service restart (only the in-memory MasterData snapshot itself can be swapped at runtime).

## How YAML Loading Works

`config.LoadFile(path)` starts from `Default()` and unmarshals the YAML document on top of it. Consequences:

- Any field omitted from your YAML keeps its default value (`server` addresses/mode and `log` defaults).
- `database.dsn`, `masterdata.file_path`, `masterdata.version`, `masterdata.uri`, and `episodes.index_path` have **no non-empty defaults**.
- Relative paths in `masterdata.file_path` and `episodes.index_path` are resolved against the **process working directory** (`WorkingDirectory` in systemd), not the directory containing `config.yaml`. Prefer absolute paths in production.

A complete example:

```yaml
server:
  http_addr: ":8080"
  grpc_addr: ":5000"
  mode: "release"

database:
  dsn: "postgres://opensirius:change-me@127.0.0.1:5432/opensirius?sslmode=disable"

masterdata:
  file_path: "/var/lib/opensirius/mastermemory.db"
  version: "1.0.0"
  uri: "mastermemory.db"

episodes:
  index_path: ""

log:
  level: "info"
  format: "console"
```

## `config.yaml` Field Reference

The canonical schema lives in `internal/config/config.go`.

| YAML path | Go field / type | Default | Description |
| --- | --- | --- | --- |
| `server.http_addr` | `Server.HTTPAddr` (`string`) | `":8080"` | TCP bind address for the Gin HTTP server (`http.Server.Addr`). Use `"127.0.0.1:8080"` when running behind a same-host reverse proxy. |
| `server.grpc_addr` | `Server.GRPCAddr` (`string`) | `":5000"` | TCP bind address for the MagicGonion gRPC server. If set to `""` (or if no hubs are registered), the realtime listener is not started. |
| `server.mode` | `Server.Mode` (`string`) | `"debug"` | Gin mode selector. `"release"` sets `gin.ReleaseMode` and switches GORM SQL logging from `Info` to `Warn`. Any other value behaves as debug. |
| `database.dsn` | `Database.DSN` (`string`) | `""` | PostgreSQL connection DSN accepted by GORM's postgres driver (`pgx/v5`). When empty, `NewApp` skips opening a database pool (`Deps.DB` is `nil`). |
| `masterdata.file_path` | `MasterData.FilePath` (`string`) | `""` | Path to the MasterMemory binary (`mastermemory.db`). When non-empty, `NewApp` loads and decodes it during startup and fails fast on error. When empty, the store starts empty and `Deps.MasterDB()` returns an error until loaded. |
| `masterdata.version` | `MasterData.Version` (`string`) | `""` (code fallback `"1.0.0-oss"`) | Version string reported in the MasterData manifest (`/api/data/master`) and advertised to clients. Set this to match the supplied `mastermemory.db` build. |
| `masterdata.uri` | `MasterData.URI` (`string`) | `""` (code fallback `"mastermemory.db"`) | Relative URI path returned in the MasterData manifest telling clients where to download the MasterData binary. |
| `episodes.index_path` | `Episodes.IndexPath` (`string`) | `""` | Optional path to a localized episode scene-asset index JSON file. Empty disables indexed episode scene paths. |
| `log.level` | `Log.Level` (`string`) | `"info"` | Zap log level parsed case-insensitively (`debug`, `info`, `warn`, `error`, etc.). Unrecognized values are ignored and keep the base config level. |
| `log.format` | `Log.Format` (`string`) | `"console"` | `"json"` selects Zap production JSON output; any other value selects development console output with colored level names. |

### Behavior Notes on Specific Fields

- **`masterdata.version` and `uri` are metadata, not a downloader.** The Go server does not fetch MasterData from a remote URL at startup. It reads `file_path` from local disk and serves `version`/`uri` in the manifest response. You are responsible for placing the matching `mastermemory.db` file on disk and, if clients download it via `uri`, making that file reachable at the advertised URI through your HTTP route or static file host.
- **Episode index caching:** when `episodes.index_path` is non-empty, the `event` domain reads the JSON once per configured path and caches the parsed episode-ID-to-relative-path map in memory. The document must have `"Version": 2` and a matching `"Assets"` map; unreadable or invalid files yield an empty index (unindexed episodes report no scene source rather than crashing). Changing the file requires restarting or changing the path because parsed entries are cached for the life of the process.

## PostgreSQL Setup, Pools, and Migrations

### Creating a Database and Role

PostgreSQL 14+ is recommended. Create a dedicated database and least-privilege role:

```sql
CREATE ROLE opensirius WITH LOGIN PASSWORD 'replace-with-strong-password';
CREATE DATABASE opensirius OWNER opensirius ENCODING 'UTF8';
```

Point `database.dsn` at that database. For local Unix-socket or loopback connections `sslmode=disable` is fine; for remote database hosts use `sslmode=require` (or `verify-full` with proper CA roots).

### Pool and Transaction Behavior

`internal/db.Open` opens a GORM session over `pgx` using GORM's default SQL logger (`Warn` in release mode, `Info` in debug mode, which logs SQL statements and parameters — prefer `release` outside development). `internal/db.Open` does not override `sql.DB` pool limits, so Go's standard `database/sql` defaults apply (unbounded max open connections, 2 idle connections, unlimited connection lifetime). Under heavy load, bound PostgreSQL `max_connections` appropriately or tune pool limits in a custom bootstrap using `gdb.DB()` (`SetMaxOpenConns`, `SetMaxIdleConns`, `SetConnMaxLifetime`).

Domain code should use `Deps.WithTx` for atomic multi-row writes and `Deps.WithSerializableTx` where concurrent read-modify-write cycles can conflict; the latter retries up to 3 attempts on SQLSTATE `40001`.

### Embedded Schema Migrations

Schema migrations live in `internal/db/migrations/*.sql` and are embedded into the binary with `go:embed`. The exported helper:

```go
err := db.Migrate(ctx, gdb)
```

creates the bookkeeping table `sirius_schema_migrations(version, applied_at)` if needed, reads already-applied filenames, sorts migration filenames lexicographically, and applies each unapplied file inside its own transaction together with the bookkeeping insert. A failed migration rolls back its transaction and stops at that file, making re-runs safe after fixing the cause.

**Important:** `internal/server.NewApp` opens the GORM pool but does **not** call `db.Migrate` itself. Run migrations before serving traffic — either from a small bootstrap wrapper binary that calls `db.Open` then `db.Migrate` before `server.NewApp`, or as a pre-deployment step against the same DSN. Keep migrations running as the table owner so subsequent `ALTER`/`CREATE` statements succeed.

## MasterData and Episode Storage Layout

A clean on-disk layout separates immutable binaries/config from mutable state:

```text
/opt/opensirius/
├── opensirius-server          # compiled Go binary
└── config.yaml                # root-readable only if it contains credentials (0600)
/etc/opensirius/
└── config.yaml                # optional system config location
/var/lib/opensirius/
├── mastermemory.db            # MasterMemory database (Mode 0644)
└── scene-assets.json          # optional Version 2 episode scene index
```

The repository intentionally ships no `mastermemory.db` or commercial game assets; supply your own legally obtained files. Back up PostgreSQL regularly with `pg_dump` (and schedule retention), since account progression, currencies, gacha histories, and social data all live there. Back up `mastermemory.db` alongside its matching `version`/`uri` pair so client manifests and server-decoded tables never drift apart.

## Linux `systemd` Deployment Template

Build on the target host or cross-compile a static Linux binary (CGO is not required by pgx):

```bash
go build -trimpath -ldflags="-s -w" -o opensirius-server ./cmd/server
```

Install it and create an unprivileged service account:

```bash
sudo useradd --system --home /var/lib/opensirius --shell /usr/sbin/nologin opensirius
sudo install -d -o opensirius -g opensirius -m 0750 /var/lib/opensirius
sudo install -m 0755 opensirius-server /opt/opensirius/opensirius-server
sudo install -d -m 0755 /etc/opensirius
sudo install -m 0600 config.yaml /etc/opensirius/config.yaml
```

Example `/etc/systemd/system/opensirius.service`:

```ini
[Unit]
Description=OpenSiriusServer (HTTP + MagicGonion Realtime)
After=network-online.target postgresql.service
Wants=network-online.target

[Service]
Type=simple
User=opensirius
Group=opensirius
WorkingDirectory=/var/lib/opensirius
ExecStart=/opt/opensirius/opensirius-server -config /etc/opensirius/config.yaml
Restart=on-failure
RestartSec=3s
TimeoutStopSec=15s

# Hardening
NoNewPrivileges=true
PrivateTmp=true
ProtectSystem=strict
ProtectHome=true
ReadWritePaths=/var/lib/opensirius
CapabilityBoundingSet=
AmbientCapabilities=

[Install]
WantedBy=multi-user.target
```

Enable and verify:

```bash
sudo systemctl daemon-reload
sudo systemctl enable --now opensirius
sudo systemctl status opensirius
journalctl -u opensirius -f
curl -fsS http://127.0.0.1:8080/healthz
```

`ProtectSystem=strict` makes the filesystem read-only except `ReadWritePaths`; the server itself only needs read access to `mastermemory.db` and the episode index (unless you serve/upload mutable photo files under a directory you also expose via `ReadWritePaths`). Because the process handles `SIGTERM` via `signal.NotifyContext`, systemd stops gracefully drain HTTP within 5 seconds and stop realtime hubs cleanly.

## Reverse Proxy Notes (HTTP + gRPC)

Bind both application ports to loopback (`http_addr: "127.0.0.1:8080"`, `grpc_addr: "127.0.0.1:5000"`) and expose only the proxy's ports 80/443 to the public internet.

### HTTP Routing

- Forward ordinary HTTP/1.1 and HTTP/2 requests to `http://127.0.0.1:8080`.
- Preserve the original `Host` and `X-Forwarded-For` / `X-Forwarded-Proto` headers if your middleware or URL generation depends on them.
- The 5-segment MessagePack endpoints may use LZ4 compression inside the body; standard reverse proxies pass `application/vnd.msgpack` responses through unchanged. Do not enable aggressive response buffering/rewriting on binary endpoints, and set generous client body/read timeouts for snapshot downloads.

### Realtime gRPC (h2c) Routing

MagicGonion speaks gRPC over cleartext HTTP/2 (h2c) on `grpc_addr`. Nginx (with `grpc_pass`) or Caddy can terminate public TLS and forward plaintext HTTP/2 upstream:

```nginx
# HTTP vhost on 443
location / {
    proxy_pass http://127.0.0.1:8080;
    proxy_set_header Host $host;
    proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
    proxy_set_header X-Forwarded-Proto $scheme;
}

# Dedicated realtime hostname/vhost on 443 (TLS terminated at proxy)
# Requires a separate server {} block whose ssl_certificate matches the realtime domain:
# location / {
#     grpc_pass grpc://127.0.0.1:5000;
#     grpc_read_timeout 3600s;
#     grpc_send_timeout 3600s;
# }
```

StreamingHub connections are long-lived bidirectional streams: configure long gRPC idle/read timeouts at the proxy, disable proxy response buffering for gRPC, and ensure HTTP/2 is enabled on the public TLS listener (`listen 443 ssl http2;`). Never expose port `5000` directly without TLS unless you intentionally run a cleartext test environment.

## Logging and Secret Hygiene

### Structured Logs

`internal/core.NewLogger` builds a `zap.Logger`:

- `format: "json"` emits structured production JSON — preferred under `systemd`/`journald` so fields (`addr`, `method`, error strings) remain queryable and no ANSI color escapes pollute log collectors.
- `format: "console"` uses development console encoding with capitalized color levels — convenient for local terminals.
- `log.level: "info"` is a sensible production baseline; use `"debug"` temporarily while diagnosing protocol or gameplay issues.

In `server.mode: "debug"`, GORM's logger runs at `Info` level and logs executed SQL and bound parameters on every query. That is noisy and can expose player data in logs — always use `"release"` in production.

Do not log session tokens, login tokens, linkage keys, authorization headers, or full DSN strings containing passwords. Zap writes to stderr/stdout, which `journald` captures automatically; use standard `journald` size/retention limits (`SystemMaxUse=`) to prevent disk exhaustion.

### Protecting Configuration and Secrets

- The database password lives inside `database.dsn`. Store production `config.yaml` with mode `0600` owned by `root` (or `root:opensirius` `0640`) and never commit real passwords to version control.
- Prefer environment-variable substitution or a pre-start template rendered from a secrets manager if your deployment workflow manages secrets outside files; note that the stock `config.LoadFile` does not expand `${ENV}` placeholders on its own — render the file before `ExecStart` (for example via an `ExecStartPre` script or systemd `EnvironmentFile` consumed by a wrapper).
- Keep `config.yaml` outside the web-served static directories and exclude local config backups from release archives.
- Rotate database credentials immediately if a config file or process environment has been exposed; deleting a secret from a repository working tree does not remove it from Git history.
