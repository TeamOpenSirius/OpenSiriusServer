# Live & Competitive Gameplay

This guide describes the Live lifecycle, scoring, progression, rewards, and
competitive modes implemented in `OpenSiriusServer`. The primary packages are
`internal/live` (solo Live sessions, settlement, timing, and course helpers) and
`internal/gameplay` (Auditions, Leagues, TripleCast, and MultiRoom modes).

## Architecture Overview

- `internal/live` exposes HTTP routes under `/api/Lives`, persists sessions in
  `live_sessions`, and updates `live_stage_states`, `user_profiles`, and
  `sp_rate_states` inside database transactions.
- `internal/gameplay` provides `GameplayModesService`, which handles competitive
  enrollment, phase gating, snapshots, rankings, settlement helpers, and
  cross-cycle rewards. Cross-service calls use explicit hooks (for example,
  `Hooks.GrantLiveRewards`) and shared transactions.
- Protocol responses use the standard five-part API envelope: a MessagePack or
  LZ4-packed payload object followed by updated data objects and effect lists.

## Live Modes and Session States

Two mode number spaces are used and must not be confused:

- **Public session modes** (`LiveMode*` in `internal/live/types.go`):
  Normal = 0, Lesson = 1, Ghost = 2, MultiLive = 3, Concert = 4, Bonus = 5,
  TripleCast = 6, MusicCourse = 7, TrialParty = 8, Tournament = 9,
  MultiRoom = 10.
- **Persisted compatibility modes** (`csLiveMode*` stored in
  `live_sessions.mode`): Normal = 1, Audition = 2, League = 3, Concert = 4,
  Bonus = 5, Ghost = 6, TrialParty = 7, Lesson = 8, MusicCourse = 9,
  TripleCast = 10, MultiLive = 11, MultiRoom = 12.

Session lifecycle states are `Started` (1), `Completed` (2), `Retired` (3), and
`Expired` (4). Sessions expire one hour (`liveSessionLifetimeMs`) after start.

## Solo Live Lifecycle

### Start

`StartLive` (`internal/live/start.go`) validates the Live, Music, LiveSetting, and
Party references, extracts start metadata (`UseStamina`, `StaminaConsumptionRatio`,
`AuditionId`, `LeagueMasterId`, `ConcertStageMasterId`, `BonusLiveStageMasterId`,
`GhostLiveMasterId`, and `TrialPartyEventStageMasterId`), and snapshots the
five-member party.

Stamina resolution uses `MusicMaster.StaminaConsumption` as the base cost
(long-version songs have a zero base cost):

- Normal non-story Live: `baseStamina * ratio`, defaulting to ratio `1` even if
  `UseStamina=false` is sent. Explicit positive ratios multiply the base cost.
- Other modes with `UseStamina=true`: ratio is clamped to `[1, 100]` and
  multiplied by `baseStamina`.
- Long-version songs or modes without `UseStamina` have `stamina_cost = 0`.

If stamina is insufficient, `StartLive` returns `InsufficientStaminaError`
(wrapping `ErrLiveInsufficientStamina`) carrying the required and current values.
On success it deducts stamina, records `stamina_before` and `stamina_settled`,
allocates an `active_live_id`, and stores the start payload. Special modes return
their tailored results, such as `StartTripleCastLiveResult` with three ordered
`LiveUnitWithOrder` entries.

### Finish and Validation

`FinishLive` and `finishLiveCore` (`internal/live/finish.go`) run in three phases:

1. **Phase One (validation and session load):** loads the latest started session
   (or a synthetic session for legacy entry points), decodes start metadata, and
   resolves mode flags (`isAudition`, `isGhost`, `isMusicCourse`, etc.).
   Completed sessions replay their persisted response blob so retries are
   idempotent and never double-grant rewards or stamina deductions.
2. **Phase Two (performance and progression):** computes score from
   `BaseScoreBlocks` plus Sense and Star Act scores when blocks are supplied,
   derives achievement rate and clear lamp, settles stamina exactly once via
   `stamina_settled`, updates `live_stage_states` (play/clear counts, best score,
   best combo, best achievement rate, best live rate, and best clear lamp), and
   updates `sp_rate_states` for eligible Olivier charts. Non-Audition chart plays
   also emit the union `Live` update; Auditions track stage progress separately.
3. **Phase Three (rewards and profile updates):** updates Player Rate and Rank
   progression, grants character experience (`staminaCost * 50` base gain scaled
   by character rarity), rolls Live drops and coins where allowed, checks
   achievement-rate reward thresholds from `RewardRuleMaster`, and persists the
   serialized `FinishLiveResult` for replay.

`FinishLiveResult` always normalizes slice fields (`LeagueRewards`,
`AuditionRewards`, `StoryEventRewards`, `LiveDropThings`,
`AccessoryAutoSellConvertThings`) to non-nil values and returns an empty
`LeagueResult` object when no League settlement applies.

### Retire

`RetireLive` (`POST /api/Lives/Retire`) marks all of the caller's `Started`
sessions as `Retired` with updated timestamps, immediately invalidating their
`active_live_id` values. Retiring is idempotent and returns a boolean success
result. Starting a fresh Music Course round similarly retires prior active
sessions so stale identifiers cannot be settled.

### CalculateTimingEvents

`POST /api/Lives/CalculateTimingEvents` binds `CalculateTimeEventPayload` and
returns an empty `LiveTimeEvent` (`EmptyLiveTimeEvent()`), leaving timing-event
calculation to the client. `CalculateLessonTimingEvents` behaves the same way for
lesson payloads; malformed bodies receive HTTP 400 with a nil `LiveTimeEvent`.

## Scoring, Rates, and Rank Progression

### Achievement Rate and Clear Lamp

`calculateAchievementRateFromBlocks` (`internal/live/scoring.go`) treats every
non-nil entry in `BaseScoreBlocks` as one note and applies judgment weights:

| Judgment | Weight |
|---|---:|
| MISS / BAD | 0 |
| GOOD | 0.5 |
| GREAT | 0.8 |
| PERFECT | 1.0 |
| PERFECT_STAR | 1.01 |

```text
achievementRate = (0.5*GOOD + 0.8*GREAT + 1.0*PERFECT + 1.01*PERFECT_STAR) * 100 / totalNotes
```

An all-`PERFECT_STAR` chain therefore reaches `101.0`. Legacy summary-only calls
estimate achievement from the combo ratio (`97.5 + 2.5 * maxCombo/noteCount` for
clears, `60 * ratio` for failures). Clear lamps are ordered
`None < Clear < FullCombo < AllPerfect`; All Perfect requires every judgment to
be PERFECT or PERFECT_STAR (All Perfect Plus requires all PERFECT_STAR), while
Full Combo requires `maxCombo >= noteCount`. Rate grades (`S` through `SSS`) use
thresholds from `100.00` (`S`) up to `100.95` (`SSS`).

### Per-Live Rate and Player Rate

Rated Lives must not be long-version songs and must have difficulty between
Normal and Stella (Olivier and unrated difficulties are excluded). Achievement
below `97.5` yields a Live Rate of `0`. Otherwise `calculateLiveRate` adds a
piecewise-linear adjustment to `LiveMaster.Level`:

| Achievement threshold | Adjustment |
|---|---:|
| >= 101.00 | +6.05 |
| 100.95 | +6.00 |
| 100.75 | +4.50 |
| 100.50 | +3.00 |
| 100.25 | +2.25 |
| 100.00 | +1.50 |
| 99.00 | +0.75 |
| 98.00 | 0.00 |
| 97.50 | -1.00 |

Values between breakpoints are linearly interpolated; results below 101% are
floored to two decimal places.

Player Rate sums the top `playerRateBestCount = 30` positive `best_notation_rate`
values across `live_stage_states`. The service stores exact totals in
`player_rate_exact` and rounded integers in `player_rate`, and tracks historical
maxima in `max_player_rate_exact` and `max_player_rate`. `RateResult` reports
`BestEver`/`ThisTime` for achievement and Live rate plus `TotalRateBefore` and
`TotalRateAfter` (omitted for Audition, Ghost, MultiRoom, and Music Course).

### Olivier SP Rate (Song Stars)

Olivier charts use `LiveMaster.Level` 101–110 (Olivier I–X). Song stars combine
three independently maximized historical components in `sp_rate_states`:

```text
point = achievement_star + accuracy_star + lamp_star
maxPoint = 10 * (level - 101) + 70   (70 for I through 160 for X)
```

- **A (achievement star):** discrete table for 100.00%–100.90% bands; `100.95%`
  or higher awards the full maximum. Below 100.00% piecewise formulas apply for
  99%, 98%, 95–97%, 90–94%, and 80–89% bands, clamped to `[0, maxPoint]`.
- **B (accuracy star):** count of `PERFECT + GREAT + GOOD + BAD + MISS` (all non
  `PERFECT_STAR` notes); adds 1 for each threshold in `[100, 75, 50, 30, 10]`
  that the count is `<=` (range 0–5).
- **C (lamp star):** Clear = 0, Full Combo = 2, All Perfect = 5.

`SpRateUpdateResult` compares the stored pre-settlement total (`BestEver`) with
the merged historical component sum (`ThisTime`), which need not equal the raw
component sum of a single play.

### Player Rank Points

Rank point awards per settlement are:

- Audition: `0`
- Lesson: `1500` (`lessonRankPointReward`)
- Other eligible Lives: the persisted session `staminaCost`

`calculatePlayerRankProgression` repeatedly consumes `point_to_level_up` from
`PlayerRankMaster` (for released ranks only, capped by `player_rank_limit` and
the master maximum rank) and accumulates `max_stamina` recovery on each rank-up.

## Rewards, Stamina, and Mission Pass

### Live Drops and Coins

Drop eligibility is controlled by `LiveDropFrameGroupMaster` frame conditions
(stamina consumed, score, achievement rate, and Star Act counts). Within an
eligible frame, candidate rows are selected by weighted lottery: default weight
100, with Accessories weighted by rarity (SR = 15, SSR = 2). Item quantities are
scaled by `staminaCost / music.StaminaConsumption` unless the frame is unaffected
by increase effects. Live drops are suppressed for Audition, Ghost, MultiRoom,
Trial Party, and TripleCast sessions.

Coins are computed separately (`calculateLiveCoinQuantity`):

- Lesson: flat `10000`.
- Multi Live: `floor(score / 20920)`.
- Stamina-consuming solo Live: `floor(score * staminaCost / 25000)`.

Achievement-rate rewards are checked against the chart's `RewardRuleMaster`
rows and granted once when newly crossed. Party characters receive experience
scaled by stamina cost and rarity (`Rare1` = 0.3, `Rare2` = 0.5, `Rare3` = 0.8).

### Mission Pass Integration

Mission Pass phase rewards are claimed through the event subsystem
(`MissionPassReceiveRewards` in `internal/event/mission_pass.go`), which validates
the active `MissionPassMaster` and grants free and unlocked premium phase
rewards. Eligible Live finishes also grant Mission Pass points during
settlement, updating `mission_pass_states` for the active pass and emitting
`MissionPass` data-object updates alongside the other protocol updates so
clients see the new point totals immediately.

## Competitive Modes

### Auditions

`GameplayModesService` (`audition_rewards.go`, `audition.go`,
`audition_copy.go`) supports:

- `SettleAudition`: persists phase progress in `audition_clear_states`, updates
  ordinary chart records for manual plays, and grants first-time phase/star
  rewards (`AuditionRewards`) without stamina drops or coins. Audition Live Rate
  can contribute to rating aggregation, but Player Rank Points remain zero.
- `GetAuditionInformation`: returns public high-score party snapshots per
  cleared phase from `audition_clear_party_snapshots`.
- `GetAuditionHighScoreParty`: returns the caller's highest-scoring snapshot
  across phases, or an empty `AuditionClearParty` if none exists.
- `CopyAuditionHighScoreParty`: copies a saved snapshot into an owned normal
  Party, reusing character/equipment instances where available and falling back
  to matching master IDs (clearing unresolvable equipment slots).

### Theater Leagues

Leagues follow `LeagueMaster` timestamps (`DisplayStartAt`, `CountingStartAt`,
`DisplayEndAt`) with lazy lifecycle advancement (`advanceLeagueLifecycle`) on
relevant requests rather than a background cron:

- **Open period** (`DisplayStartAt <= now < CountingStartAt`): enrollment and
  League Live play are allowed. Players are grouped by current class.
- **Counting period** (`CountingStartAt <= now < DisplayEndAt`): new starts are
  rejected; group ranks are frozen and persisted.
- **Closed period** (`now >= DisplayEndAt`): `createLeagueHistories` persists
  group, class-global, and all-class global placements into league history.

`SettleLeague` updates `best_score` only on improvement, increments `play_count`
on every play, refreshes party snapshots and high-score party/slot protocol
objects, and returns rank borders and play rewards. `ReceiveLeagueRewards`
(`GET /api/Leagues` flow) grants previous-cycle rewards once as Inbox messages:
class change rewards, first-reach class rewards, group ranking packages (30-day
expiry), and all-class global ranking items (long-lived inbox entries).

### TripleCast

TripleCast schedules use four phases (`internal/gameplay/triplecast.go`):
`upcoming` (`now < DisplayStartAt`), `playable` (`DisplayStartAt <= now <
CountingStartAt`), `counting` (`CountingStartAt <= now < DisplayEndAt`), and
closed/past (`now >= DisplayEndAt`). Top-menu queries select the active round in
both playable and counting phases; only `playable` allows creating a
TripleCast session.

`StartTripleCastLive` (`startTripleCastSession`) builds three ordered LiveUnits
from the three enrolled parties, hashes the start request for idempotent replay,
and persists a TripleCast session with `stamina_cost = 0`. `SettleTripleCast`
(`triplecast_live.go`) updates three-party high-score combinations, group ranks
restricted to the player's current class, and promotion/retention score borders
(`GameTripleCastBorders`). `UserProfile.LeagueClass` always reflects Theater
League, while TripleCast uses `LeagueUserBasics.CurrentClassType`. Group IDs sent
over the protocol use the protocol group identifier to avoid client cache
duplication.

### Ghost Live

`MatchingGhostLive` matches the caller against a real opponent and projects the
opponent's party and performance data into the snapshot carried by
`GhostLiveResult` (rather than returning a fixed Draw placeholder). Starting a
Ghost Live (`GhostLiveMasterId` metadata) selects persisted mode `csLiveModeGhost`
(6). Ghost live settlement compares the caller's performance against the matched
opponent snapshot to produce the match outcome, while treating Ghost separately
from regular drop and rate paths (`grantsLiveDrops` excludes Ghost and RateResult
is omitted). Time events can be derived from the Ghost master's Sense notation
master, and Ghost sessions do not award standard chart drops.

### Music Courses

Music Course sessions use `csLiveModeMusicCourse` (9) and run as a sequential
set list. Intermediate songs keep partial results server-side without emitting a
final course record; the last song aggregates total achievement rate and
determines course certification (Normal or Hot gauge), best lamp across the
round, and reward-group eligibility. Settlement persists course state, protocol
objects (Unions 163 `MusicCourse`, 164 `TournamentQualifying`, and 178
`MusicCourseRanking`), and certification rewards atomically, deduplicated by
course reward receipts. `GetCourseRanking` and `SelectMusicCourseRandomMusic` in
`internal/live/course_ranking.go` support ranking and random-song selection.

### Concert, Bonus, and Trial Party Stages

Start metadata routes these modes into compatibility modes 4 (Concert), 5
(Bonus), and 7 (Trial Party), while their public mode constants are 4, 5, and 8:

- **Concert / Bonus:** follow normal Live settlement with mode-specific start
  metadata; stamina follows the normal `useStamina` rules and standard
  progression applies. `ReadConcertTips` returns a success boolean.
- **Trial Party Event Stage:** expects `PartyId=0` and zero stamina cost
  (mode 7 persisted). Sessions are excluded from standard Live drops, and trial
  party state/progress is tracked independently of regular party snapshots.
