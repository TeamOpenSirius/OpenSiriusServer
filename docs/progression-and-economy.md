# Progression, Economy, Events, and Social Systems

Technical reference for the progression, economy, event, and social vertical slices in `OpenSiriusServer`.
Domain logic lives in `internal/{character,poster,party,gacha,shop,event,circle,friend,photo}` and shares PostgreSQL state, MasterData catalogs, and the unified protocol update pipeline.

## Shared Conventions

- **Transactions:** Mutating operations execute inside serializable or transaction-scoped GORM blocks. Currency deductions, inventory grants, progression rows, and mission updates commit or roll back together.
- **Responses:** Domain services return a payload plus `updates`, `deletes`, and `effects` lists. Handlers serialize these through `httpwire` using the client's MessagePack/LZ4 framing.
- **Idempotency:** Receipts, read-state rows, purchase limits, and unique ledger keys prevent duplicate grants on retries or replayed requests. Inbox and event mutations preserve stable `protocol_object_id` values.
- **Time:** Game-day boundaries follow Japan Standard Time (`core.JST`, UTC+9). The daily rollover is 05:00 JST; weekly missions reset on Monday at 05:00 JST.
- **Reconciliation:** Read paths and claim handlers reconcile derived mission progress before projecting UserData, so persisted state and client snapshots converge without drifting.

## Character Progression

Implementation: `internal/character`.

### Experience, Awakening, and Talent Bloom

Character instances (`character_instances`) track `level`, `experience`, `awakening_level`, `talent_stage`, `bloom_level`, `sense_level`, `star_rank`, and `key_mission_level`.

- **Experience:** `POST /api/Characters/:characterId/AddExperience` consumes EXP materials, applies level curves from MasterData, and caps at the allowed maximum level. `POST /api/Characters/BulkLevelUp` performs multi-character upgrades in one transaction.
- **Awakening:** `POST /api/Characters/:characterId/Awaken` validates awakening materials and coins, advances `awakening_level`, and can unlock or advance sense and side-story eligibility. `SwitchCharacterDisplayAwakeningStatusAsync` toggles the visual awakening display independently of mechanical power.
- **Talent Bloom:** `POST /api/Characters/:characterId/BloomTalent/:stageTo` advances talent stages according to MasterData bloom plans and item costs. Bloom progression unlocks additional ability or poster-related benefits.
- **Sense:** `POST /api/Characters/:characterId/EnhanceSenseLevel/:levelTo` consumes sense materials and raises `sense_level` (including secondary sense where applicable). Sense rank cannot exceed the caps implied by the character's awakening and story unlocks.
- **Side Stories and Link Characters:** `ReleaseSideStory` consumes the required items and advances released episode state. `LinkCharacter` and `ReceiveLinkCharacterReward` manage link-character relationships and stage rewards; link state is keyed by character base master ID.
- **Costumes and Favorites:** `POST /api/CharacterBases/:characterBaseMasterId/SetCostume/:costumeMasterId` selects an owned costume for a character base. Favorites, portal characters, and selection types are updated through their dedicated endpoints.

All character mutations emit updated `Character`, `CharacterBase`, item stack, and currency objects, and feed character mission reconciliation.

### Star Rank and Character Missions

Star Rank starts at rank `0`. `character_star_rank_master` defines the `next_rank_point` cost of each step, and `star_rank_reward_master` (expanded through reward groups) defines rank-up rewards.

1. Gaining star points adds to the remaining `total_star_point` pool on `CharacterBase`.
2. The settlement loop advances across as many ranks as the balance affords, subtracting each step's point cost.
3. Rank and remaining points are synchronized across all character instances sharing the same `CharacterBaseMasterId`.
4. Rewards for every crossed rank in `(before, after]` are granted atomically. Reward `Id` values of `0` (such as generic Jewel rewards) are preserved verbatim, never converted to null.

Character Missions are keyed by `(CharacterBaseMasterId, CharacterMissionMasterId)` and fall into 11 metric categories:

| Category | Metric |
| --- | --- |
| 1 | Lives cleared with the character in the party |
| 2 | Star Acts triggered with the character as leader |
| 3 | Sum of levels across owned cards of the character base |
| 4 | Read character side stories |
| 5 | Total Sense level |
| 6 | Talent Bloom advancements |
| 7 | Distinct owned posters depicting the character |
| 8 | Unlocked poster story episodes (`episode_type` mapping) |
| 9 | Photos featuring the character |
| 10 | Read spot stories |
| 11 | Distinct owned non-default stamps for the character |

Reconciliation computes `max(existing, computed)` progress and distinguishes cleared stages from claimed rewards: `RewardReceivedStageOrder` never exceeds `ClearedStageOrder`, and `CompletedLevel` advances only when a category's stages are fully claimed.

Key Mission level gates visible categories: a character with `key_mission_level = N` only exposes mission categories with level `<= N + 1`. Locked categories are excluded from reconciliation output rather than pre-populated. Claim endpoints (`receiveAllMission`, `receiveKeyMission`, `BulkReceiveAllMission`) run reconciliation and star rank settlement inside the same transaction.

## Posters and Accessories

Implementation: `internal/poster`.

### Posters

- **Level Up:** `POST /api/Posters/:uPosterId/LevelUp/:levelTo` consumes poster enhancement items and coins up to the target level.
- **Breakthrough:** `POST /api/Posters/:uPosterId/Breakthrough/:phaseTo` consumes duplicate-poster breakthrough materials to advance `breakthrough_phase` and raises the level cap.
- **`ItemConsumeBreakThroughCount`:** Material-driven breakthroughs increment `item_consume_breakthrough_count` alongside `breakthrough_phase`, satisfying `0 <= item_consume_breakthrough_count <= breakthrough_phase`. Breakthroughs from duplicate gacha conversions raise `breakthrough_phase` without incrementing the material count. Both full snapshots and incremental responses project this field consistently.
- **Stories and Display:** `UpdateReleasedPosterStory/:posterEpisodeType` unlocks story entries using `episode_type` (not the internal row order) and refreshes poster and character mission states. `SetFavorite` and `ChangePosterAlternativeImage` update presentation state.

### Accessories

Accessories support `LevelUp/:levelTo`, `SwitchLock`, `SetFavorite`, and `SetAccessoryAutoSell`. `Sell` converts unlocked, selected accessories into currency/items and respects lock and auto-sell flags. `IncreaseAcquirableAccessoryLimit` expands the account's accessory capacity using the configured currency cost. All mutations return complete `Accessory` projections.

## Parties, Lessons, Items, Stamps, and Inboxes

Implementation: `internal/party`.

### Parties and Lessons

- **Parties:** `/api/Parties` supports rename, slot editing, recommended-party editing, copying to another order, position swaps, leader assignment, and multi-party setup. Route IDs and query parameters must match.
- **Triple Cast:** Dedicated endpoints edit Triple Cast basics, party slots, leader position, and party names while enforcing party-slot ownership and uniqueness rules.
- **Lessons:** Lesson parties are created and edited per `characterBaseMasterId` (`/api/Lessons/:characterBaseMasterId/CreateParty`, `SetParty`, `SetPartyLeader`). `FinishLesson` settles stamina consumption, lesson drops, star points, and lesson slot unlocks. Lesson completion contributes to star rank progression and lesson-dependent character missions. Player rank limit items are distinct from character star-rank acting-power items.

### Items and Character Pieces

`POST /api/Items/UseBuffItem/:itemMasterId` consumes buff items and records active buff effects. `UseStaminaRecoveryItems` restores stamina up to the system cap (with MasterData-determined recovery amounts and item stacking rules). `ExchangeCharacterPiece` converts character pieces into other currencies or items according to exchange MasterData.

### Favorite Stamps

`AddFavoriteStamp/:mStampId`, `RemoveFavoriteStamp/:mStampId`, and `SortFavoriteStamps` persist the ordered favorite list and return `BooleanResult` plus a full `Stamp` union update reflecting owned stamps and `favorite_stamps` ordinals.

- Default stamps may be favorited without an inventory row; non-default stamps require ownership.
- Removing the last favorite emits an empty array rather than leaving a stale cached list.
- Sorting requires an exact permutation of the current favorites and assigns temporary ordinals above existing maxima to avoid unique-key collisions.

### Inboxes

`POST /api/Inboxes/CheckPackagesAsync` inspects available packages, while `/:inboxId/Receive` and `/BulkReceive` claim entries. Receipt runs inside a transaction, validates claim/expiry windows, grants attached things through the shared reward pipeline, and marks the inbox rows received so replays return no duplicate assets.

## Cross-Domain Reward and Ledger Rules

Shared grant logic connects gacha, shops, missions, events, lessons, and inbox claims so asset changes behave consistently regardless of entry point:

- **First-time characters and posters:** Granting a new character initializes its character instance, character base link, and default costume state. First-time posters initialize `poster_instances` with zero material-breakthrough count and initial story unlock state.
- **Duplicate conversion:** Duplicate characters and posters follow the configured conversion tables. Duplicate posters may advance breakthrough when configured by reward rules, while excess copies convert into items, star points, or shop currencies and return updated item stacks in `updates`.
- **Wallets:** Wallets separate paid and free balances (`paid_amount` and `free_amount`). Paid-only costs reject with `insufficient_paid_jewel` when the paid balance is short; mixed free/paid costs never deduct the same unit twice.
- **Effect deduplication:** Business hooks return updated mission rows alongside `MissionCleared` notifications only on the transition into a cleared state, avoiding repeated banner notifications during reconciliation.

### Mission Trigger Sources

Progress flows into the mission engine from live clears, stamina consumption, lesson completion, photo generation and enhancement, gacha draws, market purchases, story and episode reads, poster breakthroughs, and stamp ownership. Each domain package passes progress maps into the reconciliation callback inside its open transaction so mission state and the triggering reward commit atomically.

## Gacha and Shops

Implementations: `internal/gacha` and `internal/shop`.

### Gacha Probabilities and Pools

Base rarity weights and pickup totals depend on pool configuration (`GachaCardTypes` and rarity-boost flags):

| Pool | Rarity distribution | Pickup total |
| --- | --- | --- |
| Character standard | 2-star 75%, 3-star 20%, 4-star 5% | 1.5% |
| Character rarity-boosted | 70% / 20% / 10% | 1.5% |
| Poster standard | R 80%, SR 16%, SSR 4% | 1.2% |
| Poster rarity-boosted | R 76%, SR 16%, SSR 8% | 1.2% |

Multiple pickups within the same rarity share the pickup probability evenly. Probability distribution builders normalize weights across eligible candidates, returning an `empty_gacha_probability` rejection if a filtered candidate set is empty.

### Fixed Slots, Ceilings, and Special Pool Types

- **Fixed emissions (`FixedPrizeCount`):** Only the trailing `fixed_prize_count` slots in a multi-pull use the guaranteed distribution. Guaranteed 4-star/SSR pools restrict fixed slots to the highest rarity. Pickup Selection pools enforce MasterData `MinSelectCount`/`MaxSelectCount` bounds, and both fixed pickup slots and ceiling rewards draw only from the user's selected `gacha_thing_id` set.
- **Multi-step pools:** Steps are linked by a step-up group and dispatched by the step's own `gacha_master_id` detail. Step 5 fixed slots draw from highest-rarity candidates rather than the generic guaranteed pool.
- **200-roll pickup ceiling:** Cycle count is `currentRollCount % 200`. When a pull crosses or reaches the 200 boundary within the cycle, the final drawn slot is replaced by a randomly chosen current pickup (from `pickup_order` candidates or the persisted selected things). The ceiling triggers once per 200-cycle crossing, independently of `roll_bonuses` milestone grants.
- **Currency and ticket costs:** `is_free` draws consume nothing. Ticket-configured entries consume only the specified tickets. Paid-only entries consume `paid_jewel_amount` exclusively from the paid wallet. Standard jewel entries spend `free_jewel_amount` (free balance first, remainder from paid balance) without double-charging either wallet.

### Gacha Responses, Reroll, and Roulettes

`POST /api/Gachas/Roll/:routeGachaDetailMasterId` echoes the **detail master ID** in `MGachaMasterId` and returns the five-segment response envelope. Duplicate characters or posters convert into repeat rewards using `OriginalType`/`OriginalId`, and only the first acquisition in a pull is flagged new. Request idempotency keys and persisted result payloads prevent duplicate deductions or grants on retries.

- **ReRoll:** Pools with `GachaType = ReRoll` use four-star-guaranteed fixed slots for both initial and subsequent rerolls (`ReRollLimit` enforced). Candidate sessions are persisted separately and committed to inventory/currency state only by `DecideReRollGacha`.
- **Roulettes:** `POST /api/Roulettes/Roll` consumes the configured roulette ticket or currency and grants the landed reward through the shared grant service.

### Shops and Markets

Endpoints under `/api/Shops` cover item purchase, market exchange, permanent market exchange, exchange shops, and music score exchange.

- **Exchange shops:** `ExchangeShopThing/:mExchangeShopThingId/:quantity` resolves the reward definition from `exchange_shop_master__lineup_things.id` (never treating a reward master ID as the lineup row ID). It checks open periods and purchase limits, deducts material stacks, and grants `Character` or `Poster` rewards—including first-time initialization of base/costume rows or duplicate conversion—in one transaction.
- **Market refresh:** `GetOrRefreshMarket` maintains per-user market generations and slot snapshots. Automatic refresh boundaries are 11:00, 23:00, and the previous day's 23:00 boundary (covering the pre-11:00 window). `RefreshMarketWithJewel` charges an escalating jewel fee by daily refresh count (10, 20, 30, ..., 50).
- **Daily free pack:** Jewel shop item `4101` is bounded by the 05:00 JST period key stored on the user jewel shop state and purchase-limit rows (`PurchaseLimit = 1`). Repeat purchases within the period return current state without re-granting items, and the response projects `PurchaseCount`, `TotalPurchaseCount`, and `RePurchaseDate` on `JewelShop`.
- **Music score exchange:** `ExchangeMusicScore/:mLiveId` exchanges duplicate music score items using live/music MasterData rules.

### Flash Sale

`POST /api/FlashSale/ReadFlashSaleStage` marks the specified flash sale stage IDs as completed and records `read_at` in `user_flash_sale_stage_states`. The response returns `FlashSaleStage` objects (union key 151) with `IsCompleted: true`.

## Mission Engine and Mission Pass

Implementation: `internal/event/mission_*.go` and `internal/character/mission_*.go`.

Mission progress is stored per `(user_id, mission_master_id, period_key)` with `progress`, `target`, `status`, `current_stage_master_id`, and claim timestamps.

| Category | `period_key` | Reset / visibility |
| --- | --- | --- |
| Daily | `daily:yyyy-MM-dd` | 05:00 JST daily rollover |
| Weekly | `weekly:yyyy-MM-dd` (Monday) | Monday 05:00 JST rollover |
| Beginner | `permanent` | Permanent; Day 1–7 groups unlock by elapsed days since `game_start_at` |
| Normal | `permanent` | Permanent multi-stage achievements |
| Limit (standard) | `limit:{missionId}:{startAt}` | Open only during MasterData event window |
| Limit (comeback) | `comeback:{campaignId}` | Scoped to the user's active comeback campaign |
| Theater / SiriusDay | `permanent` | Visible and claimable only inside open periods |

Reconciliation runs inside business transactions or before snapshot/claim serialization and aggregates sub-missions into Daily, Weekly, and Beginner summary tasks. Beginner missions 1–42 include aggregate milestone tasks, reconciled idempotently so untriggered zero-progress tasks are not misread by the client as complete. Newly cleared missions produce `MissionCleared` effects once and appear in `updates`.

Multi-stage missions advance `current_stage_master_id` while preserving cumulative progress; the final stage sets `claimed_at`. Claims write stage state and grant rewards atomically.

**Mission Pass:** `MissionPassReceiveRewards` tracks claimed **phase IDs** (which may be non-contiguous such as 10, 20, 30) in `free_claimed_json` and `premium_claimed_json`, returning actual `FreeRewardReceivedPhase` / `SpRewardReceivedPhase` values with unclaimed phases represented as `0`. Pass points reconcile consistently with mission-point item balances, and `ExchangeMissionPoint` converts surplus pass points.

## Events

Implementation: `internal/event`.

### Story, Non-Story, and Rankings

- **Story events:** Support tip reading (`ReadTips`), total-point reward claims, circle point/mission reward claims and count resets, camp selection, and high-score buff growth. Story event episode reading checks event term windows so event-only reward packages are granted only inside the event period.
- **Non-story events:** Provide box gacha rolls (`RollEventBoxGacha`) and box resets (`ResetEventBoxGacha`), plus trial-party editing (`EditTrialPartyEventParty`).
- **Rankings:** `TopEventRanking` / `StoryEventTopRanking` and `MyEventRanking` / `MyStoryEventRanking` query live event ranking data validated against event ranking MasterData. Persistent tables `event_final_settlements` and `event_final_reward_grants` back idempotent final reward records by event, reward kind, rank, and user.
- **JST MasterData semantics:** Event dates serialize with a trailing `Z` despite representing JST wall-clock times; scheduling and open-window checks interpret the wall-clock components in UTC+9 before converting to UTC.

### Character Point Events

`POST /api/Events/CharacterPoint/SetCharacter/{eventId}/{characterBaseId}` stores the chosen character base in the user event state and progress entries (`progress_type = 1`, `progress_master_id = 0`) in one transaction. Mutations such as SetCharacter and ReadTips emit the `CharacterPointEvent` union update, whereas `CharacterPoint/GetInformation/{id}` returns only `CharacterPointEventInformationResult` with empty update/delete/effect frames. UserData snapshots include persisted character-point event rows independently of generic active-event filtering.

### Dugong Run

`POST /api/Events/DugongRun/{courseId}/Clear/{clearType}` persists course clears by **course group ID** (so groups without an `EventMasterId` still record state) in the event user state's `cleared_course_ids` and `no_mistake_course_ids` sets.

- `clearType = 0` (`Failed`) adds nothing; `1` (`Clear`) adds to `ClearedCourseIds`; `2` (`NoMisstake`) adds to both sets.
- Sets are sorted, deduplicated, and never downgraded by subsequent weaker clears.
- Threshold rewards are counted against the distinct cleared courses in the group **including the current course**, and already-claimed thresholds are never granted twice. The response returns `ReceivedThing[]` plus the updated `DugongRun` object and reward asset updates.

## Episodes and Comics

Implementation: `internal/event/episode.go`, `scene_index.go`, and `comic.go`.

- **GetDetails:** `POST` (and `GET`) on `/api/Episodes/{episodeMasterId}/GetDetails` returns `EpisodeResult` (`EpisodeTitle`, `StoryType`, `EpisodeOrder`, `EpisodeDetailAssetSource`) with empty updates/deletes/effects. It is strictly read-only and creates no episode progress rows.
- **Scene asset index:** If `Episodes.IndexPath` is configured, the server loads and caches a version-2 JSON document containing `Version: 2` and an `Assets` map. Each entry must have a positive `EpisodeMasterId` matching its map key, non-empty `RelativePath` and `FileName`, and `FileSize > 0`. Paths are normalized to forward slashes; leading slashes are trimmed and entries containing `..` are rejected. `EpisodeDetailAssetSource` receives the validated normalized path. Missing or malformed index files yield an empty asset source rather than failing the episode request.
- **Read:** `POST /api/Episodes/{episodeMasterId}/Read` verifies story availability windows, upserts episode read state, and grants first-read and all-read reward packages. Repeat reads after completion (`status >= 2`) return success with an empty `ReceivedThing[]` and no duplicate grants. Reading updates `ReadEpisodeOrder` and character/story mission progress.

Comics are marked read through `ReadComic`, which records read state and returns earned `ReceivedThing[]` rewards and mission updates under the same idempotent claim discipline.

## Photos and Album Presets

Implementation: `internal/photo`.

### Photo Generation and Progression

- **Generation:** `GeneratePhoto` and `GeneratePhotos` (batch cap 20) create photos from film, frame, and character inputs; `RegeneratePhoto` re-rolls an existing photo and `FinishGeneratePhoto` completes the pending generation flow. Original and thumbnail image payloads are stored via the asset storage layer (default size limits: 16 MiB original, 2 MiB thumbnail), served via `/photo/original/...` and thumbnail routes.
- **Level Up:** `PhotoLevelUp` consumes coin and material groups resolved by photo rarity and current/target level.
- **Abilities:** `ChangePhotoAbility` consumes `PhotoEffectChangeItemMaster` items (e.g., `130301`–`130304` select specific stat groups; `130305` is the flexible selector). `AbilityVarietyUp` uses Luminous Oil (`130306`) with stepwise costs (3, 6, 9, 12...). `SetCharacterBaseTags` manages up to 32 tags per character base.
- **Inventory and Album:** `Sell` handles batches up to 10 photos, and `SwitchLock` toggles protection. Album arranging (`AlbumSimpleArranging`, `AlbumDetailArranging`, `AlbumReset`) updates album pages and layout JSON. Album level aggregates owned photo levels up to a cap of 400. `IncreaseAcquirablePhotoLimit` raises capacity in phases (up to 19 increases, 10 jewels per phase, +20 capacity each). `WatchMusicVideo` and `WatchTheaterStory` record viewing state for photo-related unlocks and missions.

### Album Preset Synchronization

Presets use one-based `presetOrder` on the wire (`preset_index = presetOrder - 1` in storage) and names capped at 64 UTF-16 code units.

`POST /api/Photo/Preset/Change/:presetOrder` runs in a serializable transaction that:

1. Validates the preset and updates `current_preset_order`.
2. Reconciles active album assignments and `Photo.UseAlbumPage` flags using **only** the selected preset's pages.
3. Synchronizes account album level and reconciles beginner photo missions.
4. Returns `BooleanResult`, the updated `Album`, pages of the selected preset in `updates`, pages of inactive presets in `deletes`, and all owned `Photo` updates (so cleared `UseAlbumPage` flags also reach the client).

`Preset/SetName/:presetOrder` returns the updated `AlbumPreset` with its existing protocol ID and preserves renaming of inactive presets without changing the active selection. Album publishing and album main page queries reflect the selected preset's published state.

## Circles and Friends

Implementations: `internal/circle` and `internal/friend`.

### Circles

Under `/api/Circles`, circles support creation (`Create`), detail lookup, listing/search (`Condition`), banner editing, join requests (`Join`, `JoinPreRequest`), invitations (`Invited`), and membership management (member info, role/authority changes, kicks, and departures). Authority checks govern administrative edits, and join conditions restrict entry.

- **Membership and social projection:** Circle state is projected into UserData consistently with friend search and member counts. Leader/vice-leader permissions are enforced server-side for edits and member actions.
- **Support:** Members can view support company and theater level information (`GetSupportAndTheaterLevelInformation`), configure a support company, and donate support points. Daily support point contributions are capped per user, and support donations advance support level and level limits according to MasterData.
- **Theater:** `ReceiveTheaterStamina` accrues theater stamina over elapsed time (bounded by accumulated stamina caps and player rank max stamina) and credits stamina up to the system stamina cap (`3000`), updating stamina recovery timestamps without exceeding `PlayerRank` stamina limits. Theater story viewing is recorded through the Photo endpoints.

### Friends and Invitations

Friend routes under `/api/Friends` and request routes support listing, searching, sending, cancelling, accepting, and denying requests, plus removing friends, marking favorites, and blocking/unblocking users (`BlockUser`, `RemoveBlockUser`, `BlockUsers`). `POST /api/ReceivedRequest` and `GET /api/SendingRequest` return incoming and outgoing pending lists. Blocking removes or suppresses conflicting friend relationships and projects `UserBlock` (union key 188) updates.

Friend invitations live under `/api/FriendInvitation`:

- `Input` binds an invitation code to an eligible account (preventing self-invitation or conflicting bindings).
- `Update` and `Check` refresh or inspect invitation progress counts, clamping overflow safely.
- `Receive` grants invitation mission rewards idempotently in a single transaction, returning granted `ReceivedThing` rewards and updated invitation state.
