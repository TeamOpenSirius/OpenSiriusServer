# Wire Protocol and Client State Synchronization

`OpenSiriusServer` speaks a compact binary HTTP protocol over MessagePack, with LZ4
block compression on selected segments, explicit polymorphic union framing, and
JST-oriented wall-clock timestamps. This document specifies the wire contracts and
the state/session machines that keep a client synchronized with PostgreSQL.

## 1. Media Type and Five-Segment Envelope

Successful and domain-fault responses use:

```http
Content-Type: application/vnd.msgpack
X-FM: 0
```

The response body is **five concatenated MessagePack values** written to one
contiguous byte stream (`internal/apiwire/wire.go`). There is no outer array and no
length prefix around the stream:

| Position | Segment | Default when empty | Typical contents |
| --- | --- | --- | --- |
| 1 | `faults` | `[]` | Fault entries encoded as `[faultCode, message]` arrays |
| 2 | `payload` | `nil` if unset, otherwise the value | Endpoint result object, boolean result, or snapshot array |
| 3 | `updates` | `[]` | `IDataObject` union values created or modified in the transaction |
| 4 | `deletes` | `[]` | `IDataObject` union values removed from client caches |
| 5 | `effects` | `[]` | `INotificationObject` union values (toasts, mission-cleared notices, etc.) |

`apiwire.Result.Encode` MessagePack-encodes each segment independently and
concatenates the resulting bytes. Nil slices for `faults`, `updates`, `deletes`,
and `effects` are normalized to empty arrays. `StatusCode` defaults to HTTP `200`
when omitted. `WriteFault` writes a non-empty first segment and a `nil` payload:

```text
[[400, "reason"]], nil, [], [], []
```

### Plain and Problem Responses

Most routes use `httpwire.WriteOK` or `WriteOKCompressed`. A few endpoints use
`httpwire.WritePlainMsgPack`, which emits **one uncompressed MessagePack object**
without the five-segment wrapper. Transport or validation failures outside the
game envelope are returned as `application/problem+json` bodies with `type`,
`title`, `status`, `traceId`, and optional `errors`.

## 2. X-FM and LZ4 Compression

`X-FM` is the feature-maintenance status bitmask header. `OpenSiriusServer` writes
`X-FM: 0` on standard five-segment responses, indicating that no feature
maintenance bits are active. Compression is **not** negotiated through `X-FM`;
it is selected per segment by the route.

### Segment Compression

Each of `payload`, `updates`, `deletes`, and `effects` has an independent
`Compress*` flag on `apiwire.Result`; `faults` is never compressed by the helper.
When a segment's flag is true, its serialized MessagePack bytes are compressed
into `Lz4BlockArray` before being appended to the stream. Uncompressed segments
remain ordinary MessagePack values, so a client decoder must inspect the shape
and extension type of each top-level segment rather than assuming uniform
compression.

Common compressed routes include:

- `/api/data/user`: payload compressed (`Lz4BlockArray`), mutation arrays plain.
- `POST /api/Player/UpdateTutorial`: payload plain (`BooleanResult`), `updates`
  compressed (`Lz4BlockArray`).
- `POST /api/Account/GetConfirmationCode`: payload compressed, updates empty.

### LZ4 Framing (`Lz4Block` and `Lz4BlockArray`)

Compression and decompression are provided by the `MasterGory` helper package and
follow MessagePack LZ4 extension conventions:

- **`Lz4Block` (extension type `99`)**: an ext value whose payload contains a
  MessagePack integer uncompressed byte length followed by one LZ4 block. The
  decompressor also accepts a legacy 4-byte big-endian length header.
- **`Lz4BlockArray` (extension type `98`)**: a MessagePack array of
  `N + 1` items. Element 0 is an ext `98` value containing the MessagePack-encoded
  sequence of uncompressed chunk sizes. Elements `1..N` are MessagePack `bin`
  values holding the LZ4-compressed chunks. Input is split into 64 KiB chunks.
- **Fallback**: if a block is incompressible, compression falls back to the raw
  MessagePack bytes rather than forcing a larger LZ4 envelope.

`apiwire.ReadRequest` handles request bodies as follows: a `Content-Type`
containing `json` is decoded with JSON; otherwise the body is passed through
`DecompressLz4Ext` (accepting uncompressed MessagePack, `Lz4Block`, or either the
standard or legacy `Lz4BlockArray` representation) and then decoded as MessagePack.
Empty request bodies yield the zero value of the target type. Decompression
enforces a 256 MiB uncompressed-size safety cap.

## 3. Union Framing: IDataObject and INotificationObject

Polymorphic protocol objects are encoded with a two-element MessagePack array
(`internal/protocol/unions_gen.go`):

```text
[tag: int32, value: object]
```

A Go `nil` union value serializes as MessagePack `nil` (`0xc0`). On decode,
`[tag, value]` selects the concrete struct type for `tag`; a non-2-element array is
rejected. If `Key` is left `0` during marshaling, well-known concrete Go types such
as `*User`, `*UserProfile`, `*Character`, and `*Party` are mapped to their canonical
tags automatically, while explicit non-zero keys are preserved.

Representative `IDataObject` tags:

| Tag | Object | Tag | Object |
| --- | --- | --- | --- |
| 0 | `User` | 6 | `Party` |
| 1 | `UserProfile` | 7 | `PartySlot` |
| 2 | `UserPreference` | 40 | `Currency` |
| 3 | `HomeDisplayPreference` | 41 | `Inbox` |
| 4 | `Character` | 66 | `GameHint` |
| 5 | `CharacterBase` | 122 | `GradualMissionGroup` |

`INotificationObject` uses the same `[tag, value]` envelope for `effects`:

| Tag | Notification |
| --- | --- |
| 0 | `MissionCleared` |
| 1 | `FriendRequest` |
| 2 | `AcceptFriendRequest` |
| 3 | `MultiLiveRestriction` |

When a mutation touches state (for example currency exchange or profile edits),
the endpoint must return the authoritative updated `Item`, `Currency`, `User`, or
`Mission` objects in `updates` alongside a successful payload. Returning only a
boolean success flag leaves the client cache stale until another snapshot.

## 4. JST Wall-Clock Wire Timestamps

Persistent timestamps in PostgreSQL are generally Unix epoch milliseconds. The
wire model, however, expects certain profile/activity timestamps to carry the
**JST wall-clock fields tagged as UTC** (`internal/core/wiretime.go`).

`JSTWireTimeFromMs(ms)` converts Unix milliseconds into `Asia`+`09:00` local time
using the fixed zone `JST = UTC+9` (`internal/core/clock.go`), extracts year, month, day,
hour, minute, second, and nanosecond, and reconstructs a `time.Time` in `time.UTC`.
Consequently, `12:00 JST` (`03:00 UTC`) is emitted on the wire as `12:00 UTC`.

Rules and related helpers:

- Non-positive millisecond inputs and nil optional pointers produce Go's zero
  `time.Time`, which clients treat as unset.
- `MasterJSTInstant(value)` performs the inverse interpretation for master-data
  schedule timestamps: it treats the supplied date/time fields as JST and converts
  them back to a real UTC instant.
- `GameDayStartJST(t)` returns the `05:00 JST` boundary of the active game day;
  times before 05:00 belong to the previous game day.
- `SameJSTDay(a, b)` and `ActivePeriodKeyJST(ms)` compare calendar days and produce
  `YYYY-MM-DD` period keys in JST.

Profile fields converted with this convention include `MaxStaminaRestoredAt`,
`GameStartAt`, `CircleUsageRestrictionsEndTime`, and `SplashLastDisplayedAt`.

## 5. `/api/data/user` Snapshot and Ordering

`/api/data/user` (GET or POST, authenticated) returns its snapshot in `payload`
compressed with `Lz4BlockArray`. The payload is an array of `IDataObject?`
entries—each a `[tag, value]` union or `nil`—rather than a single `ApiActionResult`
object. `updates`, `deletes`, and `effects` are empty.

### Assembly and Reconciliation

`BuildUserDataSnapshot` (`internal/userdata/snapshot_core.go`) first ensures core
character and music state exist (`EnsureInitialized`) and then runs
`reconcileUserDataSnapshotState` inside a transaction guarded by a PostgreSQL
advisory transaction lock on `account_id`. Reconciliation refreshes weekly
missions, daily free-jewel shop states, and mission progress before the read.

Snapshot entries are collected by domain: core profile/user/bonus/currency,
characters and character bases/lessons, items and accessories, parties, mission
and shop progress, events/leagues, and social state. Entries with nil values are
skipped.

### Client-Compatible Slot Ordering

The client applies snapshot objects sequentially and repository initialization can
observe earlier objects immediately, so dependency sorting is not enough. The
payload preserves six deliberate `nil` slots via `orderUserDataSnapshot`:

1. `nil`
2. Tags `4, 5, 96, 162, 179, 94, 150, 41, 109, 40`
   (`Character`, `CharacterBase`, etc.)
3. `nil`
4. Tags `97, 48, 122`
5. `nil`
6. Tags `6, 7, 124, 125, 174, 0, 1, 3, 2, 66, 67, 192, 128`
7. `nil`
8. Tag `148`
9. `nil`
10. All remaining tags in ascending numeric tag order (order preserved within a tag).
11. Final `nil`.

If snapshot construction fails, the handler returns HTTP 200 with a compressed
empty list payload rather than a partial snapshot.

## 6. Bearer Session Lifecycle

### Credentials and Token Hashing

Registration creates a persistent `login...` token stored as a
`credential_type = 'login_token'` row in `auth_credentials`, plus an initial
profile, default wallets, login state, preferences, and an active session. Only
the SHA-256 digest (`auth.HashToken`) is persisted in `secret_hash`.

`Authenticate` validates a login token, checks account status (deleted accounts
are rejected; suspended accounts return a ban result), and creates a session
token prefixed with `sess`. Session tokens are 30-day (`sessionTTL`) credentials
returned in plaintext only once to the caller; PostgreSQL stores only
`SHA-256(token)` in `auth_sessions.access_token_hash`.

### Single-Active-Session Rotation

`createSessionTx` (`internal/account/register.go`) runs inside a transaction:

1. Sets `revoked_at = nowMs` on every existing `auth_sessions` row for the account
   where `revoked_at IS NULL`.
2. Inserts the new session row with a fresh random ID, token hash, issue time,
   expiry (`now + 30 days`), and client version.

Migration `V0051` enforces this invariant at the database layer with the partial
unique index `ux_auth_sessions_single_active_account` on `(account_id)` where
`revoked_at IS NULL`. The last completed login wins; a device holding a valid
`login...` token can re-authenticate and supersede the current session.

### Request Authentication

`apiwire.ExtractToken` checks `Authorization: Bearer <token>` (case-insensitive
scheme) first, then falls back to `X-Authorization`, `X-Session-Token`,
`X-Auth-Token`, or `X-Access-Token` headers or query parameters.
`auth.RequireSession` hashes the presented token and looks for a session with:

- matching `access_token_hash`,
- `revoked_at IS NULL`, and
- `expires_at > now`.

Missing or invalid sessions receive HTTP `401`. A valid session loads its
`auth_accounts` row and stores `Principal{AccountID, PublicUserID, AccountUUID,
SessionID}` in the request context. `Login` updates `last_login_at` and
`last_used_at` and returns login reward/notification state. `Delete` marks the
account deleted and revokes all unrevoked sessions in one transaction.

## 7. Confirmation Codes and Account Takeover

These credentials serve distinct purposes and are never interchangeable:

| Credential | Purpose | Lifetime / storage |
| --- | --- | --- |
| Confirmation code | Serial-code / external verification flow | 8 decimal digits, 10-minute TTL |
| Linkage code + takeover password | Account handoff to another device | 12-digit linkage code + password |
| Login token (`login...`) | Long-lived re-authentication via `Authenticate` | SHA-256 hash at rest |
| Session token (`sess...`) | Bearer token for authenticated APIs | 30 days, single active per account |

### Confirmation Codes

`POST /api/Account/GetConfirmationCode` requires a bearer session and takes no
request body. `GetOrCreateConfirmationCode` returns an existing code unchanged if
its `expires_at` is still in the future, reporting the integer remaining seconds.
Otherwise it generates a fresh 8-digit code with a 10-minute expiry and upserts
`account_confirmation_codes` (incrementing `revision`), returning
`[ConfirmationCode, RemainingSeconds]`. The payload is LZ4-compressed.

### Password and Provider Takeover

- `RegisterTakeOverPassword` (authenticated) requires a password of at least 4
  characters. It derives a 32-byte key with PBKDF2-HMAC-SHA256 (210,000 iterations,
  fresh 16-byte salt) and stores hash, salt, iteration count, and a new 12-digit
  linkage code in `account_takeover_credentials`.
- `GetTakeOverAccount` (anonymous) looks up the linkage code, re-derives the key
  with the stored salt/iterations, and compares with `subtle.ConstantTimeCompare`.
- `TakeOverWithAccountConnect` (anonymous) resolves a linked provider credential
  saved via `ConnectAccount` (`provider:<id>:<token>` identifier).

On success, `issueTakeOverResult` verifies the account is normal and has a profile,
creates a **fresh `login...` credential**, and returns
`{IsSuccess, UserId (public user ID string), Name, Rank, LoginToken}`. It does not
create a `sess...` session; the client must call `Authenticate` next. Failures
return `IsSuccess: false` with empty strings and rank `0` rather than a transport
error. Transition-token endpoints (`GetPrecedenceTransitionToken`,
`GetRoootTransitionToken`) return base64url-encoded random handoff strings for
client transitions.

## 8. Tutorial State Machine

`user_profiles.tutorial_status` tracks onboarding progress. New registrations start
at `TutorialStatus_Start` (`0`). Accepted enum values are:

| Value | Name | Typical stage |
| --- | --- | --- |
| 0 | `Start` | Initial registration state |
| 1 | `TutorialDownLoad` | Tutorial asset download |
| 2 | `MainScenario` | Opening story segment |
| 3 | `TheaterMovie` | Theater intro movie |
| 4 | `Home` | First home-screen entry |
| 5 | `InGame` | Tutorial live / gameplay stage |
| 6 | `MiniTalk` | Post-live tutorial conversation |
| 99 | `Finish` | Tutorial complete (column default for legacy rows) |

The client advances through `0 -> 1 -> 2 -> 3 -> 4 -> 5 -> 6 -> 99`; tutorial live
stages run locally in the client rather than through normal live start/finish APIs.

`POST /api/Player/UpdateTutorial` (authenticated) accepts `UpdateTutorialPayload`
with `TutorialStatus` at array key 0. `IsAllowedTutorialStatus` strictly allows
only `0,1,2,3,4,5,6,99`. Any other value—or a decode error—returns HTTP `400` with
a `BooleanResult{IsSuccess: false}` payload and no database write.

On a valid submission, `UpdateTutorial` updates `tutorial_status` and `updated_at`
on `user_profiles` and re-reads the full `User` projection. If the profile row
does not exist (`RowsAffected == 0`), it returns a 500 domain error. A successful
response has:

- payload: uncompressed `BooleanResult{IsSuccess: true}`;
- `updates`: LZ4-compressed array containing the complete Union `0` `User` object;
- empty `deletes` and `effects`.

The handler writes state directly and returns the current `User`; clients that
retry a stage receive the authoritative profile representation in `updates`.
