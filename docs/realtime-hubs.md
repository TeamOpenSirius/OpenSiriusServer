# Realtime StreamingHubs

`OpenSiriusServer` hosts realtime multiplayer features in a single process using
MagicGonion (`github.com/TeamOpenSirius/MagicGonion`), a Go implementation of the
MagicOnion StreamingHub protocol. Hub implementations live in
`internal/realtime/`; method and receiver names are centralized in
`internal/protocol/realtime_methods_gen.go` and must remain byte-for-byte stable so
their 32-bit method hashes do not change.

## Transport, Framing, and Dispatch

- **Transport**: HTTP/2 gRPC duplex streams. `App.Run` starts a dedicated
  listener when `server.grpc_addr` is non-empty (default `:5000`) and registers
  `ICommonHub`, `ICircleHub`, and `IMultiLiveHub` via `RegisterAllHubs`.
- **TLS and plaintext**: the built-in TCP listener serves HTTP/2 directly
  (`h2c` behind a cleartext reverse proxy or trusted local network). For TLS,
  terminate at a gRPC-capable reverse proxy or supply credentials through
  `magicgonion.WithGRPCOptions(grpc.Creds(...))`. Keep HTTP/2 end-to-end and do
  not mix HTTP/1.1 on the gRPC listener.
- **Client compatibility header**: clients send
  `x-magiconion-streaminghub-version: 2` on the hub stream handshake.
- **Codec**: MagicGonion forces `RawCodec`, carrying raw MessagePack bytes in
  gRPC messages rather than protobuf envelopes. LZ4 BlockArray MessagePack
  extension `98` (`0x62`) payloads are transparently decompressed on receive.
- **Method IDs**: hub methods and receiver callbacks are addressed by signed
  32-bit FNV-1a (`FNV1A32`) of the method name, e.g. `FNV1A32("JoinAsync")`.
- **Service path**: each hub registers its gRPC service under the hub name
  (`ICommonHub`, `ICircleHub`, `IMultiLiveHub`) with duplex-streaming handlers.

### Wire Frames

| Direction | Array layout | Meaning |
| --- | --- | --- |
| Client request (with response) | `[messageId, methodId, args]` | Correlates a reply to `messageId` |
| Client fire-and-forget | `[methodId, args]` | No response frame expected |
| Server response | `[messageId, methodId, result]` | Successful return value |
| Server error | `[messageId, statusCode, detail, message]` | gRPC status code plus hub detail |
| Server push | `[methodId, args]` | Receiver event broadcast to client |

Hub errors use `magicgonion.NewReturnStatusError(code, message)`. Typical codes
are `Unauthenticated` (16) for missing/revoked/expired sessions,
`FailedPrecondition` (9) for calling a hub before `JoinAsync` or performing an
action in an invalid room phase, `InvalidArgument` (3) for malformed argument
arrays, and `Unavailable` (14) when session storage cannot be queried.
`RecoveryHubFilter` is always installed so a panicking handler is logged with
its stack trace instead of crashing the process. Additional global filters can
be attached with `App.UseHubFilters`.

## Session Authentication and Presence

Every hub derives identity from the gRPC `authorization` metadata header with a
`Bearer <token>` value (scheme case-insensitive). `authenticateRealtime`
validates on each `JoinAsync` and revalidates on subsequent calls:

1. Hash the bearer token and look up `auth_sessions` by `access_token_hash`.
2. Reject sessions that are revoked or expired, accounts fenced by
   `net_game_is_fenced(account_id)`, or accounts whose status is not `0`.
3. Load `user_profiles` and resolve the active circle from `circle_members`
   joined to active `circles` (falling back to the profile's `circle_id`).
4. Touch `auth_sessions.last_used_at` at most once per 60 seconds.

The cached principal stores `AccountID`, `SessionID`, `HashUserID`, display
name, and circle. `ICommonHub` and `ICircleHub` revalidate on every
post-join call and reject if `AccountID` or `SessionID` changes. `IMultiLiveHub`
forces revalidation for state transitions and caches validation for up to 2
seconds during high-frequency in-game sync.

Successful joins upsert a row into `realtime_presence_connections` keyed by
connection ID with hub kind (`1` Common, `2` Circle, `3` MultiLive), last-seen
timestamp, and a 60-second lease. Disconnect hooks remove the connection row
(10-second cleanup timeout) and advance `auth_accounts.last_login_at` when an
account principal was established. Idle streams hold no open database
transaction or account lock; PostgreSQL is accessed in short queries.

## ICommonHub (2 methods)

`CommonHub` manages cross-feature online presence and friend invitations.

| Method | Behavior | Push / return |
| --- | --- | --- |
| `JoinAsync` | Authenticates, joins group `common`, records presence, marks connection joined. Idempotent when repeated. | Pushes `OnJoin` to self; returns `nil` |
| `GetMultiLiveInvitationsFromFriendAsync` | Marks overdue pending invitations expired (`status = 4`), then returns up to 100 pending, unexpired rows for the caller ordered by `invited_at DESC`. | Returns `MultiLiveInvitation[]` |

Before `JoinAsync` completes, other `ICommonHub` methods fail with
`FailedPrecondition`. Each `MultiLiveInvitation` includes sender display and
character/trophy/icon-frame metadata, `multi_live_type`, `hall_id`, snapshot
member count, and `invited_at`. Disconnection removes the connection from the
in-memory member index and deletes its presence row.

## ICircleHub (7 methods)

`CircleHub` provides persistent circle chat and activity feeds. Circle groups
are derived from membership (`circle:<circle_id>`); users without an active
circle join an isolated `circle:unassigned:<connectionId>` group and receive
empty chat/log results. Only `OnJoin` is pushed on join for client compatibility.

| Method | Rules and persistence |
| --- | --- |
| `JoinAsync` | Authenticates, resolves active circle, joins its group, registers presence (`hub = 2`), pushes `OnJoin`. |
| `TrySendChatAsync` | Requires active circle membership. Message length is measured in UTF-16 code units and must be `<= 1000`; an empty message is accepted only with `stamp_id`. Returns `CircleChatSendResult` (`None`, `LongWordLength`, or `NotFinishedJoin`). |
| `GetChatsAsync` | Takes optional `lastCircleChatsId`; returns non-deleted rows with `id > lastCircleChatID` ordered `id ASC`, capped at 200 entries. |
| `GetReadChatAsync` | Returns `CircleReadChat { LastReadChatId, LatestChatId }`, clamping the read cursor to the latest non-deleted chat ID. |
| `SaveReadChatAsync` | Clamps cursor to `[0, latestChatId]` and upserts with `GREATEST(existing, incoming)` for monotonic read positions. Pushes `OnReceiveReadChat` to self. |
| `DeleteChatAsync` | Soft-deletes only the caller's own non-deleted message in the active circle (`deleted_at`, `deleted_by_account_id`). Broadcasts `OnDeleteChat(chatId)` only when a row was updated. |
| `GetActivityLogsAsync` | Returns up to 100 newest circle activity logs from `realtime_circle_activity_logs` in chronological order, or `[]` if circle membership changed. |

Chat rows persist in `realtime_circle_chats` (sender hash and display name,
optional stamp ID, optional mention hash, character/awakening/icon-frame
metadata, `sent_at`) and broadcast `OnReceiveChat(chat)` after commit. Read
cursors live in `realtime_circle_chat_read_states` with one row per
`(circle_id, account_id)`.

## IMultiLiveHub (22 methods)

`MultiLiveHub` runs four-player realtime rooms and TeamChallenge sessions in
memory, backed by PostgreSQL match, invitation, and team-challenge records.
Rooms and barriers are process-local and protected by a single hub mutex; run
only one MultiLive replica against a given player population.

### Methods and Push Events

| Group | Client methods | Primary receiver events |
| --- | --- | --- |
| Lobby (6) | `CreatePrivateHallAsync`, `OpenPrivateRoomAsync`, `JoinPublicHallAsync`, `JoinPrivateHallWithKeyCodeAsync`, `JoinPrivateHallFromInviteAsync`, `FetchUsersAsync` | `OnJoin`, `OnJoinedRoom`, `OnLeaveAnyOne`, `OnDestroy` |
| Invitations & team setup (4) | `NotifyCircleMemberAsync`, `NotifyFriendsAsync`, `ReadyForDecideMember` (no `Async` suffix on wire), `DecideMemberAsync` | `OnReadyDecideMember`, `OnCountDownDecideMember`, `OnReadyGroup` |
| Selection (5) | `SelectMusicAsync`, `SelectDifficultyAsync`, `SelectStampAsync`, `SelectGoalDifficultyForTeamChallengeAsync`, `SelectMusicDifficultyAndPartyForTeamChallengeAsync` | `OnSelectMusic`, `OnLotMusic`, `OnLotMusicFaultStatus`, `OnSelectDifficulty`, `OnSelectStamp`, `OnSelectDifficultyAndPartyForTeamChallenge`, `OnStartSessionForTeamChallenge` |
| Play & results (7) | `ReadyGameAsync`, `BeforeGameCalculateAsync`, `StartGameAsync`, `SyncInGameStatusAsync`, `ExitGameAsync`, `EntryFinalResultAsync`, `ContinuePlayAsync` | `OnGoGame`, `OnBeforeGameCalculate`, `OnPlayGame`, `OnSyncInGameStatus`, `OnExitAllGames`, `OnExitAllGamesForTeamChallenge`, `OnSyncGameResult`, `OnForceDisconnected` |

### Rooms, Key Codes, and Entry Rules

- **Positions and phases**: member positions are 1–4 and lowest-free reuse keeps
  rejoining members within the four-slot protocol. Rooms move through
  `Recruiting`, `MemberDeciding`, `MusicSelecting`, `MusicDecided`,
  `WaitingForGameReady`, `BeforeGameCalculate`, `Playing`,
  `CollectingResults`, `FinalResult`, `Continuing`, and `Destroyed`. Every
  operation checks an explicit phase whitelist via `canExecute`.
- **Public vs private**: public matchmaking only joins rooms in `Recruiting`
  and auto-starts member decision with at least 2 members. Private halls
  support a 1-member manual start minimum and use a unique random 8-digit
  key code (`10000000`–`99999999`) indexed by `byKey`. `OpenPrivateRoomAsync`
  is host-only and restricted to private rooms.
- **Rejoining and restrictions**: an account can hold only one room membership
  at a time; rejoining a room rebinds the existing member slot to the new
  connection. Entry checks reject banned/restricted accounts or stale
  invitations according to `activeMultiLiveRestriction`.
- **Invitations**: `NotifyFriendsAsync` and `NotifyCircleMemberAsync` write
  `realtime_multi_live_invitations` rows and deliver friend/circle push
  notifications (`OnNotifyInviteMultiLiveFromFriend` via presence). Joining
  from an invite accepts the pending invitation atomically and cancels stale
  host invitations when appropriate.
- **Idle timeouts**: maintenance cleans up expired rooms after 120 seconds of
  public inactivity, 1800 seconds for private rooms, and 900 seconds for active
  matches.

### Host Failover and Barriers

If the host disconnects or leaves outside active play, `hostMemberID` fails over
to the lowest remaining member ID; when the last member leaves, the room is
destroyed and removed from `byKey`.

Multi-player synchronization uses round-scoped barriers keyed by
`(roundNumber, stage)` with explicit `expected` and `arrived` member sets.
Stages cover `DecideMember`, `BeforeGameCalculate`, `ReadyGame`, `StartGame`,
`ExitGame`, `FinalResult`, `ContinuePlay`, and `TeamChallengeSelection`.
Barrier completion advances phases and emits events such as `OnReadyGroup`,
`OnGoGame`, `OnBeforeGameCalculate`, `OnPlayGame`, `OnExitAllGames`, and
`OnSyncGameResult`. Departing or disconnected members are removed from barrier
expectations so remaining players cannot deadlock.

### Music, Difficulty, and TeamChallenge

- **20-second deadline**: non-TeamChallenge selection opens a 20-second
  `musicDeadlineAt` window, guarded by a sequence token so stale timer callbacks
  are ignored. Expiry triggers `rollMusicLocked` as a timeout.
- **Weighted random draw**: concrete song selections form a vote-weighted
  candidate pool (duplicate picks add weight). Random, AFK, or non-submitting
  players do not inject extra random candidates. The full MultiLive-allowed
  pool is used only when no concrete vote exists. Long-version and invisible
  music IDs are rejected. Failure emits `OnLotMusicFaultStatus` and returns
  the room to `Recruiting`; success broadcasts `OnLotMusic`.
- **Stella gating**: selecting Stella difficulty checks `music_states` for
  `stella_released` (or released Olivier status) for that song, unless the
  player has at least 20 Olivier-released songs, which unlocks Stella broadly.
  Music purchase (`unlocked`) is not required to select a track.
- **TeamChallenge**: goal difficulty selection rolls goals and persists party
  and selection records in `realtime_multi_live_team_challenge_member_selections`,
  broadcasting TeamChallenge-specific start and difficulty events.

### In-Game Sync, Disconnects, and Results

- `SyncInGameStatusAsync(comboCount, comboType, life)` validates non-negative
  values and valid combo type, rate-limits per member to one accepted update per
  100 ms, and broadcasts `OnSyncInGameStatus` to all *other* room members.
- `SelectStampAsync` is similarly rate-limited to one stamp per member per
  250 ms and broadcasts `OnSelectStamp`.
- **Disconnect retention**: during `Playing` or `CollectingResults` with an
  active match, a disconnected member is retained with status `Disconnected`,
  `IsExitGame = true`, and `IsAFK = true` so results can still aggregate.
  `expected_result_count` is decremented idempotently and never drops below the
  schema floor; exit/final/continue barriers are auto-arrived for the departed
  member. If *all* members disconnect, the match is aborted with reason
  `all_members_disconnected` and the room is destroyed immediately.
- **Persistence and final results**: matches persist in match/member tables via
  `createMatchRecord`, `startMatchRecord`, `beginResultCollection`, and
  `submitMatchMemberResult`. `EntryFinalResultAsync` marks the member present
  at the result screen and emits final sync when aggregation completes; MVP
  members are recorded with `setMVPMembers`.
- **`ContinuePlayAsync` rounds**: requires the member to have arrived at the
  current round's `FinalResult` barrier. Calls are idempotent once a round has
  already rolled into `Recruiting` for the next round. When the `ContinuePlay`
  barrier completes, disconnected members are pruned, `roundNumber` advances,
  per-round selections and barriers reset, and the room returns to
  `Recruiting` for the next round.
