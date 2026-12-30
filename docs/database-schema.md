# PostgreSQL Database Schema

`OpenSiriusServer` persists accounts, sessions, player state, social graphs, and
live-service state in PostgreSQL. The schema is installed and evolved entirely
through **79 embedded SQL migration files** in `internal/db/migrations/`, executed by
the Go migration runner in `internal/db/migrate.go`.

## 1. Migration Model

`internal/db/migrate.go` embeds `migrations/*.sql` at compile time via `go:embed`.
`Migrate(ctx, gdb)`:

1. Creates `sirius_schema_migrations (version text PRIMARY KEY, applied_at bigint)`
   if it does not exist. `applied_at` is recorded as Unix epoch milliseconds.
2. Reads all previously applied version filenames into a set.
3. Sorts directory entries **lexicographically by filename** and skips entries
   already recorded.
4. Executes each pending SQL file and inserts its filename into
   `sirius_schema_migrations` inside a **single transaction per file**. A failed
   statement rolls back both the DDL and its bookkeeping row.

Operators should apply migrations before serving traffic. Because ordering is
lexicographic by full filename, version prefixes (`V0001__...`, etc.) and duplicate
numeric prefixes retain deterministic file-name order; there is also a historical
gap at `V0044` (the count of 79 files, not contiguous numbering, is authoritative).

## 2. Common Storage Conventions

- **Account identity**: internal primary keys are `bigint` (`user_id` on
  player-owned tables references the account ID). Public-facing player numbers
  come from `public_user_id_sequence` (migration `V0005`), while protocol object
  IDs come from `protocol_object_id_sequence` (see Section 5).
- **Time**: most domain timestamps and expiry fields are stored as `bigint` Unix
  milliseconds (`created_at`, `updated_at`, `expires_at`, `revoked_at`).
  Schedule/master documents may also appear in `jsonb` columns. Wire conversion
  to JST wall-clock times happens at projection time, not in storage.
- **Optimistic concurrency**: most mutable player-state tables carry `revision`
  and `updated_at` columns. `V0002` adds triggers (`user_state_revision_trigger`)
  that maintain revision/timestamp bumps and `user_state_revisions` counters.
- **JSONB**: flexible master documents (`master_data_documents`, `V0020`) and
  preference blobs (`user_preferences.preference_json`) use PostgreSQL `jsonb`.
- **Idempotency and audit**: `sys_idempotency_keys` and `sys_audit_logs` (`V0006`)
  support safe operation replay and auditing; `asset_transactions` and
  `asset_transaction_entries` (`V0015`) form a double-entry-style asset ledger.

## 3. Major Table Groups

The schema spans foundational tables (`V0001`–`V0010`), gameplay and social state
(`V0011`–`V0039`), and later fidelity, realtime, and music extensions (`V0040`–
`V0075`).

### Accounts, Credentials, and Sessions (`V0001`, `V0007`, `V0051`)

| Table | Purpose |
| --- | --- |
| `auth_accounts` | Account root: `public_user_id`, `account_uuid`, `user_key`, status, ban/deletion state, login timestamps |
| `auth_credentials` | Login tokens (`login...`) and linked provider tokens; stores SHA-256 `secret_hash` plus lookup `identifier` |
| `auth_external_tokens`, `auth_devices` | External auth material and device metadata |
| `auth_sessions` | Bearer session hashes, `issued_at`, `expires_at`, `revoked_at`, client version; partial unique index enforces one active session per account |
| `account_confirmation_codes` | 8-digit confirmation codes, expiry, and hashes (protected columns separated from `account_confirmation_code_secrets`) |
| `account_takeover_credentials` | 12-digit linkage code, PBKDF2 hash, salt, iteration count, and revision |

Registration seeds `user_profiles` with `tutorial_status = 0` (`Start`) and
`protocol_object_id = 1`, plus jewel and coin rows in `asset_wallets`.

### Player Profile, Wallets, and Preferences (`V0001`, `V0003`, `V0008`)

- `user_profiles`: display name, rank and rank points, stamina and restore anchor,
  rank cap, circle link/restriction, `game_start_at`, `hash_user_id`, ban level,
  `tutorial_status`, profile decoration IDs, and home-skin fields.
- `asset_wallets`: jewel and coin balances keyed by currency type; item
  quantities live in `asset_item_stacks` (`V0004`).
- `user_preferences`, `user_home_display_preferences`, `user_login_states`,
  `user_notification_states`, `user_restriction_states`, `user_bonuses`,
  `user_limits`, and `friend_invitation_states`: per-account singleton rows
  (`user_id` key) projected into `UserPreference`, `HomeDisplayPreference`,
  `UserBonus`, `Restriction`, and related union objects.
- `notifications` and `asset_reward_grants` / `asset_reward_grant_items` (`V0008`)
  track user-facing notices and granted rewards; `user_info` reward badges and
  `flash_sale` / `roulette` states (`V0009`, `V0024`) handle limited-time offers.

### Roster: Characters, Posters, Costumes, and Accessories (`V0004`, `V0034`)

| Table group | Representative tables |
| --- | --- |
| Characters | `character_instances` (level, experience, sense levels, master IDs), `character_links`, `character_experience_operations`, `character_bulk_level_up_operations`, `character_sense_enhance_operations` |
| Costumes & accessories | `costume_instances`, `costume_favorites`, `accessory_instances`, `user_accessory_auto_sell_settings` (`V0016`) |
| Posters & music media | `poster_instances`, `music_states` (`V0011`), `user_music_videos` (`V0017`), `albums`, `album_pages`, `album_presets`, `user_album_states`, `comic_states` (`V0018`) |

`character_instances` and `music_states` are checked by `GetUserData` to decide
whether a new account still needs roster/music initialization. Character EXP is
persisted as lifetime cumulative experience.

### Parties, Lessons, Items, and Inbox (`V0004`, `V0025`, `V0028`)

- **Parties**: `parties` and `party_slots` store team composition and slot order;
  audition party snapshots (`V0035`) and multi-room state (`V0033`, including
  `multi_rooms`, `multi_room_members`, `multi_room_invites`, and attempt results)
  preserve activity-specific formations.
- **Lessons**: `user_character_lessons`, `user_character_lesson_slots`, and
  `daily_lesson_states` (`V0028`) track lesson progression.
- **Inbox / mail**: `mail_messages`, `mail_attachments`, and `mail_recipients`
  (`V0025`–`V0026`) separate global message definitions, attachment bundles, and
  per-user read/claim/deletion state, projected as `Inbox` objects.
- **Items**: `asset_item_stacks` and `user_buff_item_statuses` (`V0019`) track
  stackable item balances and timed buff effects.

### Lives, Auditions, Leagues, and Triple Cast (`V0013`, `V0029`, `V0038`)

- **Live results & courses**: `live_sessions` (`V0028`), `live_results`,
  `live_stage_states`, `live_result_rewards`, `live_drop_limits`, `ghost_live_*`,
  `music_course_states`, `music_course_attempts`, and `live_achievements` (`V0038`).
- **Song mastery & charts**: `song_chart_statistics` (`V0069`), chart progress,
  revisions, and local boundaries (`V0068`, `V0071`).
- **Auditions & leagues**: `audition_clear_states`, `audition_clear_party_snapshots`,
  and `audition_clear_states` rewards; `league_user_basics`, `league_groups`,
  `league_states`, and `league_history_states` (`V0029`).
- **Triple Cast**: `triple_cast_user_basics`, `triple_cast_groups` and members,
  `triple_cast_parties` and slots (`V0013`), `triple_cast_history_states`
  (`V0043`), and `triple_cast_high_score_parties` / slots (`V0038`).

### Gacha and Shops (`V0022`, `V0030`, `V0038`)

`gacha_states`, `gacha_detail_roll_states`, `gacha_draws`, `gacha_draw_results`,
and the `gacha_reroll_*` tables (`V0030`) record pity/roll counters, draw history,
results, and reroll-session state machines. Shops use `shop_view_states` (`V0022`),
`shop_purchase_limits`, `shop_purchases`, `user_jewel_shop_states`, and market
tables (`user_markets`, `user_market_slots`, `user_permanent_market_things`,
`V0038`) to persist purchase counts and exchange quotas.

### Events, Missions, and Episodes (`V0004`, `V0021`, `V0027`, `V0031`)

- **Missions**: `mission_progress`, `character_missions`, `pickup_character_mission_states`,
  `gradual_mission_groups`, `mission_pass_states`, `user_trophies` (`V0023`),
  `imported_trophy_states` (`V0045`), and `user_game_hints` / `user_time_limited_controls`.
- **Events**: `event_user_states`, `event_progress_entries`, `event_final_settlements`,
  `event_final_reward_grants`, and `event_camp_total_snapshots` (`V0021`), plus
  `event_reward_claims`, `event_box_gacha_states`, and `trial_party_event_*`
  (`V0031`) and auxiliary event-type state tables (`V0031`, `V0043`, `V0048`).
- **Story & episodes**: `story_episode_states` (`V0027`) and `theater_story_states`
  (`V0038`) store read/unlock progress.

### Circles, Friends, and Photos (`V0012`, `V0028`, `V0032`)

- **Friends**: `social_friendships`, `social_blocks`, `social_friend_favorites`
  (`V0012`), plus friend-invitation mission/invitation protocol state (`V0047`).
- **Circles**: `circles`, `circle_members`, `circle_banners`, `circle_join_requests`,
  `circle_invitations`, and `circle_support_*` (`V0032`, `V0070`). Chat and activity
  records are stored in `realtime_circle_chats` and `realtime_circle_activity_logs`.
- **Photos**: `photos` (`V0028`) stores captured decoration/photo state.

### Realtime Persistence (`V0033`, `V0037`)

`V0037` persists multiplayer coordination and presence: `realtime_circle_chat_read_states`,
`realtime_multi_live_invitations`, `realtime_multi_live_restrictions`,
`realtime_multi_live_matches` and match members, timing counts, team-challenge
selections/results, and `realtime_presence_connections`. Durable tables store
room/match lifecycle state while transient socket routing stays in server memory.

## 4. Referential and Lifecycle Behavior

Most per-user tables key on `user_id` and cascade or clean up with account
removal; later cleanup migrations remove orphaned account content (`V0057`).
Deletion via the account API is **soft deletion** of `auth_accounts` (`status`
set to deleted) paired with setting `revoked_at` on all active `auth_sessions`.
Single-active-session uniqueness is partial (`WHERE revoked_at IS NULL`), so
revoked historical sessions never block a fresh login.

## 5. `protocol_object_id_sequence`

`V0004` creates:

```sql
CREATE SEQUENCE protocol_object_id_sequence AS bigint START WITH 1 INCREMENT BY 1;
```

It allocates global, monotonically increasing `bigint` identifiers for protocol
data objects (union `Id` fields, such as `protocol_data_objects`, `asset_item_stacks`,
`character_instances`, and `poster_instances`). `V0063` advances `last_value` with
`setval` (using `is_called = false`) to at least `MAX(id) + 1` of existing instance
tables so freshly allocated IDs cannot collide with backfilled or restored rows.

`db.NextProtocolObjectID(ctx, db)` executes
`SELECT nextval('protocol_object_id_sequence')` and rejects non-positive results.
`public_user_id_sequence` (`V0005`) is separate and generates public-facing user
numbers for `auth_accounts.public_user_id`.

## 6. Transactions and `WithSerializableTx`

`internal/db/tx.go` provides two transaction helpers on GORM connections:

- `WithTx(ctx, db, fn)`: standard `db.WithContext(ctx).Transaction(fn)` at the
  driver default isolation level. Used for routine multi-row account creation,
  session rotation, and snapshot reconciliation.
- `WithSerializableTx(ctx, db, fn)`: runs `fn` with
  `sql.TxOptions{Isolation: sql.LevelSerializable}` and retries transient
  concurrency failures.

### Retry Policy

`WithSerializableTx` makes **at most 3 attempts** (`serializableTxMaxAttempts = 3`).
After each failed attempt it checks, in order:

1. If `lastErr == nil`, return success.
2. If the error is not retryable or `ctx.Err() != nil`, return the error immediately.
3. Otherwise sleep with a timer for `10 * (attempt + 1)` milliseconds—**10 ms before
   retry 2 and 20 ms before retry 3**—aborting early with the last error if the
   context is canceled.

Retry classification (`isSerializableTxRetryable`) matches PostgreSQL error codes
via `pgconn.PgError`:

- `40001` — `serialization_failure`
- `40P01` — `deadlock_detected`

It also falls back to case-insensitive message matching for `"40001"`, `"40p01"`,
`"could not serialize"`, `"serialization failure"`, and `"deadlock detected"`.

### Caller Guidance

Because `fn` may run more than once, callers must keep it **idempotent and free of
non-transactional side effects** (no external HTTP calls, no emitted events before
commit, and no reusing in-memory counters incremented outside `fn`). Return fresh
reads and allocations from inside the transaction closure. Snapshot reconciliation
additionally takes `pg_advisory_xact_lock(accountID)` inside `WithTx` to serialize
per-player background updates without cross-player contention.
