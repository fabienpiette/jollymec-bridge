# Maintenance Logbook Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Ship `jollymec-logbook`, an optional Go web app next to the bridge that keeps the stove's maintenance history (automatic events from MQTT, manual entries, structured parts, attachments, costs) and wear-based reminders, plus the bridge's new `counters` topic it depends on.

**Architecture:** The bridge gains a monotonic counters tracker published on a retained `jollymec/<id>/counters` topic. The logbook is a second binary in the same module: SQLite store on `/data`, an MQTT ingest that turns bridge messages into entries, a reminders evaluator + Gotify notifier, and server-rendered `html/template` pages enhanced with htmx, all assets embedded.

**Tech Stack:** Go 1.26 (module `github.com/fabienpiette/jollymec-bridge`), `github.com/eclipse/paho.mqtt.golang` (existing), `modernc.org/sqlite` (new, pure Go), htmx 2.0.4 vendored as a static file, `net/http` ServeMux patterns, `html/template`, `embed`.

**Spec:** `docs/superpowers/specs/2026-12-02-maintenance-logbook-design.md` — read it before starting any task.

## Global Constraints

- `CGO_ENABLED=0` builds for linux/amd64, linux/arm64, linux/arm/v7; final images `FROM scratch`, `USER 65532:65532`, read-only root filesystem; the logbook writes only under `DATA_DIR` (default `/data`).
- New dependencies allowed: `modernc.org/sqlite` and the vendored `htmx.min.js` (2.0.4). Nothing needing Node or CGO. No external CDN: every asset embedded.
- The bridge must behave exactly as before for users who never deploy the logbook, except the new retained `counters` topic.
- Labels follow `STOVE_LANGUAGE` (`en` | `fr`), parsed with `stove.ParseLanguage`.
- Money: integer cents, one currency (`CURRENCY`, default `EUR`). Timestamps stored UTC, displayed and day-bucketed in `TZ` (`time.Local`).
- The logbook's only MQTT publish is `jollymec/<id>/set/service` payload `done`, QoS 1, not retained.
- Logbook configuration (environment): `MODULE_ID` (required, 12 hex), `MQTT_URL` (required), `MQTT_USER`, `MQTT_PASSWORD`, `LISTEN` (`:8080`), `DATA_DIR` (`/data`), `STOVE_LANGUAGE` (`en`), `CURRENCY` (`EUR`), `USER_HEADER` (`Remote-User`, empty disables), `MAX_UPLOAD_MB` (`20`), `GOTIFY_URL`, `GOTIFY_TOKEN` (reminders' Gotify off when unset), `BASE_PATH` (`/`).
- Uploads: JPEG, PNG, WebP, HEIC, PDF only; ≤ `MAX_UPLOAD_MB` each; stored at `files/<sha256[:2]>/<sha256>`.
- Gotify priorities: reminder "soon" = 4, "due" = 6.
- Seasonal starter tasks deadline `10-01`; soon window 30 days. Interval tasks soon at `warn_ratio` (default 0.1) of the interval.
- Every POST must pass the same-origin check (`Sec-Fetch-Site` = `same-origin`/`none`, else `Origin` host = request host); `Remote-User` is display-only.
- Tests: `go test -race ./...` green after every task; test-first.
- Commits: Conventional Commits, ending with `Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>`.

## Review Focus

1. **Retained replays after a logbook or broker restart** — the retained `state` message showing code 12 must not create a second alarm entry; a retained `counters` must not double-count day stats. (Test added to Task 9: `TestIngestRestartDuringAlarmNoDuplicate`, `TestIngestCountersReplayNoDoubleCount`.)
2. **Double tap on "mark done" / slow phone network** — the same task marked done twice within 60 s must create one entry. (Task 6: `TestMarkDoneTwiceWithin60sIsIdempotent`; Task 13 uses `hx-disabled-elt`.)
3. **Phone camera uploads** — a 25 MB HEIC or a `.exe` renamed `.jpg` must give a form error in the user's language, not a 500, and nothing written to disk. (Task 5: `TestAddAttachmentTooLarge`, `TestAddAttachmentRejectsDisguisedType`; Task 12: `TestUploadTooLargeShowsError`.)
4. **Bridge counter goes backwards** (retained message deleted, bridge reinstalled) — logbook hours must stay monotonic (offset), lifespans and reminders unaffected. (Task 9: `TestIngestCounterResetKeepsMonotonic`.)
5. **Midnight and DST** — the daily summary is written once per local day even across a restart at 00:00 and on the 23 h / 25 h days. (Task 9: `TestDailySummaryOncePerDayAcrossRestart`, `TestDailySummaryDST`.)

---

## File Structure

Bridge (modified):
- `internal/counters/counters.go` (+ `_test.go`) — monotonic burn-hours / kg tracker, restore and first-start seed.
- `internal/pellets/pellets.go` — export `Burning(code int) bool` (rename of `burning`).
- `internal/ha/ha.go` — `CountersTopic(id)`.
- `cmd/jollymec-bridge/counters.go` (+ `_test.go`) — hub: guard, publish cadence, seed timer.
- `cmd/jollymec-bridge/main.go` — wiring.

Logbook (new):
- `internal/logbook/i18n/i18n.go` — `T(lang, key, args...)`, en/fr tables.
- `internal/logbook/store/` — `store.go` (Open, migrations, kv), `migrations/001_init.sql`, `entries.go`, `parts.go`, `attachments.go`, `tasks.go`, `stats.go` (day stats, costs), `backup.go`; one `_test.go` per file.
- `internal/logbook/reminders/` — `due.go` (pure evaluation), `notifier.go` (once-per-cycle Gotify).
- `internal/logbook/ingest/ingest.go` — MQTT message → store; daily summary; service loop guard.
- `internal/logbook/web/` — `server.go` (routes, middleware), `render.go` (templates, funcs), `journal.go`, `entries.go`, `files.go`, `parts.go`, `tasks.go`, `costs.go`, `settings.go`; `templates/*.html`; `static/` (`htmx.min.js`, `style.css`, `icon.svg`, `manifest.webmanifest`).
- `cmd/jollymec-logbook/main.go`, `config.go` (+ `config_test.go`).
- `Dockerfile` (two targets), `.github/workflows/release.yml` (matrix), `docker-compose.yml`, `README.md`.

---

### Task 1: Bridge — counters tracker

**Files:**
- Create: `internal/counters/counters.go`, `internal/counters/counters_test.go`
- Modify: `internal/pellets/pellets.go` (rename `burning` → exported `Burning`, update its two call sites)

**Interfaces:**
- Consumes: `pellets.Config` (rates `MinKgH`, `MaxKgH`, `BagKg`), `pellets.Rate(c, code, power) float64`, `pellets.Burning(code) bool`.
- Produces:
  ```go
  package counters
  type Counters struct {
      BurnHoursTotal float64   `json:"burn_hours_total"`
      KgTotal        float64   `json:"kg_total"`
      BagKg          float64   `json:"bag_kg"`
      Updated        time.Time `json:"updated"`
  }
  func New(cfg pellets.Config, start time.Time) *Tracker
  func (t *Tracker) OnState(code, power int, now time.Time)
  func (t *Tracker) Restore(c Counters) bool        // false if already restored/seeded
  func (t *Tracker) Seed(serviceHours float64) bool // first start: hours = serviceHours + pending; kg = pending kg
  func (t *Tracker) Restored() bool
  func (t *Tracker) Hours() float64
  func (t *Tracker) Save(now time.Time) Counters     // values rounded to 0.01
  ```

- [ ] **Step 1: Write the failing tests** in `internal/counters/counters_test.go`. Use `cfg := pellets.Config{HopperKg: 18, BagKg: 15, MinKgH: 0.62, MaxKgH: 1.88}` and a fixed `t0`.
  - `TestIntegratesBurningOnly`: Restore(Counters{}), OnState(7,5,t0), OnState(7,5,t0+10m), OnState(0,5,t0+20m), OnState(0,5,t0+30m) → `Hours()≈20/60`, `Save().KgTotal≈1.88*20/60` (±1e-9 before rounding; compare Save with 0.01 tolerance).
  - `TestGapNotIntegrated`: readings 16 min apart while code 7 → Hours()==0.
  - `TestNothingBeforeRestoreThenPendingAdded`: OnState(7,1,t0), OnState(7,1,t0+10m) before restore → `Restored()==false`; Restore(Counters{BurnHoursTotal:100, KgTotal:50}) → `Hours()≈100+10/60`, kg ≈ `50+0.62*10/60`.
  - `TestRestoreOnce`: second `Restore` returns false and changes nothing.
  - `TestSeedFromServiceHours`: pending 10 min of code 7; `Seed(42)` → true, `Hours()≈42+10/60`, `KgTotal≈0.62*10/60·…` (power 1); later `Restore` returns false.
  - `TestMonotonicNoReset`: no method other than Restore/Seed sets values; after OnState sequences Hours never decreases (table of 50 random readings with codes 0–13, asserts non-decreasing).
  - `TestSaveIncludesBag`: `Save(t).BagKg == 15`, `Updated == t`.
- [ ] **Step 2: Run** `go test ./internal/counters/` → FAIL (package missing).
- [ ] **Step 3: Implement** `internal/counters/counters.go`: same gap rule as pellets (`maxGap = 15*time.Minute`, integrate the previous reading's rate/burning over `dt` when `0 < dt <= maxGap`); before restore accumulate into pending fields. Rename `pellets.burning` → `Burning` (doc comment: "codes 6, 7, 8, 10").
- [ ] **Step 4: Run** `go test -race ./internal/...` → PASS.
- [ ] **Step 5: Commit** `feat(counters): monotonic burning hours and kg tracker`.

### Task 2: Bridge — publish the counters topic

**Files:**
- Create: `cmd/jollymec-bridge/counters.go`, `cmd/jollymec-bridge/counters_test.go`
- Modify: `internal/ha/ha.go` (add `CountersTopic`), `internal/ha/ha_test.go`, `cmd/jollymec-bridge/main.go`, `cmd/jollymec-bridge/pellets.go` (add `serviceHours() (float64, bool)`), `README.md` (topic table + "Counters" paragraph)

**Interfaces:**
- Consumes: Task 1 `counters.*`.
- Produces:
  ```go
  // internal/ha
  func CountersTopic(id string) string // Base(id) + "/counters"
  // cmd/jollymec-bridge
  func newCounterHub(cfg pellets.Config, publish func([]byte)) *counterHub
  func (c *counterHub) onState(s stove.State)
  func (c *counterHub) onRetained(b []byte)
  func (c *counterHub) seedIfUnrestored(serviceHours float64, ok bool) // called by the seed timer
  func (p *pelletHub) serviceHours() (float64, bool) // (0,false) when p is nil or not restored
  const counterSeedAfter = 10 * time.Second
  const counterPublishStep = 0.01 // h
  const counterPublishEvery = 5 * time.Minute
  ```

- [ ] **Step 1: Write the failing tests** in `cmd/jollymec-bridge/counters_test.go` (reuse the `pubRecorder` pattern from `pellets_test.go`):
  - `TestCounterHubNoPublishBeforeRestore`: onState ×3 → 0 publications.
  - `TestCounterHubRestorePublishesOnNextState`: onRetained(`{"burn_hours_total":12.5,"kg_total":30,"bag_kg":15}`) then onState → 1 publication whose JSON has `burn_hours_total` ≥ 12.5.
  - `TestCounterHubSeedFromService`: `seedIfUnrestored(42, true)` → publishes immediately with `burn_hours_total` 42; `seedIfUnrestored(0,false)` on a fresh hub → publishes 0.
  - `TestCounterHubSeedIgnoredAfterRestore`: onRetained then seedIfUnrestored(42,true) → value stays 12.5.
  - `TestCounterHubBadJSONIgnored`: onRetained(`{`) → not restored, no panic.
  - `TestCounterHubCadence`: after restore, states 1 s apart while code 0 → no extra publish until 5 min elapsed (inject `now` via a `clock func() time.Time` field).
  - `internal/ha`: `TestCountersTopic`: `CountersTopic("2c3ae8123456") == "jollymec/2c3ae8123456/counters"`.
- [ ] **Step 2: Run** `go test ./cmd/jollymec-bridge/ ./internal/ha/` → FAIL.
- [ ] **Step 3: Implement** the hub (mutex like `pelletHub`; publish when restored and `|hours-lastHours| >= 0.01` or 5 min elapsed, force on restore/seed). In `main.go`: the hub always exists (independent of `PELLET_HOPPER_KG`); call `cnt.onState(s)` in `onState`; in the on-connect handler subscribe `ha.CountersTopic(id)` → `cnt.onRetained`, then `time.AfterFunc(counterSeedAfter, func(){ h, ok := pel.serviceHours(); cnt.seedIfUnrestored(h, ok) })` (safe to fire again on reconnect: seeding is a no-op once restored). Log `counters restored`/`counters seeded` with the hours.
- [ ] **Step 4: Run** `go test -race ./...` → PASS. Add README row: `jollymec/<id>/counters` | JSON `burn_hours_total`, `kg_total` (never reset), `bag_kg`, `updated` (retained; also the saved state).
- [ ] **Step 5: Commit** `feat(bridge): publish monotonic counters on a retained topic`.

### Task 3: Logbook — store foundation (open, migrations, kv) and i18n

**Files:**
- Create: `internal/logbook/store/store.go`, `internal/logbook/store/migrations/001_init.sql`, `internal/logbook/store/store_test.go`, `internal/logbook/i18n/i18n.go`, `internal/logbook/i18n/i18n_test.go`
- Modify: `go.mod`, `go.sum` (`go get modernc.org/sqlite@latest`, record version)

**Interfaces:**
- Produces:
  ```go
  package store
  var ErrNotFound = errors.New("not found")
  func Open(dir string) (*Store, error) // mkdir dir/files; dir/logbook.db; WAL, busy_timeout 5000, foreign_keys on; SetMaxOpenConns(1); apply migrations
  func (s *Store) Close() error
  func (s *Store) Dir() string
  func (s *Store) GetKV(ctx context.Context, key string) (string, bool, error)
  func (s *Store) SetKV(ctx context.Context, key, value string) error
  func (s *Store) FirstRun(ctx context.Context) (time.Time, error) // kv "first_run", set on first Open
  package i18n
  func T(lang stove.Language, key string, args ...any) string // fmt.Sprintf on the table entry; missing key → key
  func Keys(lang stove.Language) []string
  ```
- Schema (`001_init.sql`), one file, all tables from the spec plus `day_stats`:
  - `entry(id INTEGER PK, at TEXT, type TEXT, title TEXT, notes TEXT, cost_cents INTEGER NULL, by TEXT, source TEXT CHECK(source IN('manual','auto')), burn_hours_at REAL NULL, hidden INTEGER DEFAULT 0, created_at TEXT, updated_at TEXT, deleted_at TEXT NULL)`; index on `at`.
  - `part`, `installation`, `task`, `task_done(task_id, entry_id, PRIMARY KEY(task_id, entry_id))`, `attachment` with the spec's columns (`task.season_deadline TEXT NULL`, `task.heating_days_only INTEGER`).
  - `day_stats(day TEXT PK /* YYYY-MM-DD local */, burn_hours REAL, kg REAL)`.
  - `kv(key TEXT PK, value TEXT)`; `schema_version` stored in kv.
  - Times stored as RFC 3339 UTC text.

- [ ] **Step 1: Write the failing tests:**
  - `TestOpenCreatesSchemaIdempotent`: Open(t.TempDir()) twice → no error; `GetKV("schema_version") == "1"`; `files/` exists.
  - `TestKVRoundTrip`: SetKV("a","1"), GetKV → ("1", true); missing key → ("", false, nil).
  - `TestFirstRunStable`: FirstRun on second Open equals the first.
  - `TestOpenFailsOnReadOnlyDir`: dir with mode 0500 → error mentioning the path (skip when running as root).
  - i18n `TestFrenchHasEveryEnglishKey`: `Keys(English)` ⊆ `Keys(French)` and vice versa.
- [ ] **Step 2: Run** `go test ./internal/logbook/...` → FAIL.
- [ ] **Step 3: Implement.** Migrations: embed `migrations/*.sql`, apply in name order those with number > `schema_version`, each in one transaction. i18n tables start with the keys Task 3 tests need; later tasks add keys (the parity test keeps en/fr in step).
- [ ] **Step 4: Run** `go test -race ./internal/logbook/...` → PASS; `GOARCH=arm GOARM=7 CGO_ENABLED=0 go build ./...` → OK.
- [ ] **Step 5: Commit** `feat(logbook): SQLite store with migrations and i18n tables`.

### Task 4: Store — entries

**Files:** Create `internal/logbook/store/entries.go`, `entries_test.go`.

**Interfaces:**
- Produces:
  ```go
  type EntryType string
  const (TypeService EntryType = "service"; TypeCleaning = "cleaning"; TypeRepair = "repair"; TypeTechnician = "technician"; TypeChimneySweep = "chimney_sweep"; TypeRefill = "refill"; TypeAlarm = "alarm"; TypeSummary = "summary"; TypeNote = "note")
  func (t EntryType) Valid() bool
  type Entry struct {
      ID int64; At time.Time; Type EntryType; Title, Notes string
      CostCents *int64; By string; Source string /* "manual"|"auto" */
      BurnHoursAt *float64; Hidden bool; CreatedAt, UpdatedAt time.Time
  }
  var ErrAutoEntry = errors.New("automatic entries cannot be deleted")
  type EntryFilter struct { Types []EntryType; Year int; PartID int64; Query string; IncludeHidden bool; BeforeAt time.Time; BeforeID int64; Limit int }
  func (s *Store) AddEntry(ctx, e Entry) (int64, error)       // validates Type, non-empty Title
  func (s *Store) UpdateEntry(ctx, e Entry) error             // auto entries: only Notes, CostCents, Hidden change
  func (s *Store) Entry(ctx, id int64) (Entry, error)
  func (s *Store) DeleteEntry(ctx, id int64) error            // soft delete; ErrAutoEntry for source auto
  func (s *Store) SetHidden(ctx, id int64, hidden bool) error
  func (s *Store) Entries(ctx, f EntryFilter) ([]Entry, error) // newest first by (at,id); keyset cursor (BeforeAt,BeforeID); Limit default 50
  func (s *Store) LastEntryOfType(ctx, t EntryType) (Entry, error)
  ```

- [ ] **Step 1: Write the failing tests:** `TestAddAndGetEntry` (all fields round-trip, times UTC); `TestAddEntryRejectsBadType`; `TestUpdateAutoEntryOnlyNotesCostHidden` (title change ignored); `TestDeleteManualSoft` (Entries no longer returns it, Entry returns ErrNotFound); `TestDeleteAutoRefused` (ErrAutoEntry); `TestEntriesFilters` (types, year in local time, query matches title and notes case-insensitively incl. "é", hidden excluded by default); `TestEntriesKeysetPagination` (120 entries, pages of 50 → 50/50/20, no duplicates); `TestEntriesPartFilter` (entry linked through installation install/removal entry ids — insert installation rows directly with SQL in the test).
- [ ] **Step 2: Run** `go test ./internal/logbook/store/ -run Entr` → FAIL.
- [ ] **Step 3: Implement** (search with `LIKE` on `lower(title||' '||notes)`, query lowercased with `strings.ToLower`).
- [ ] **Step 4: Run** → PASS.
- [ ] **Step 5: Commit** `feat(logbook): maintenance entries store`.

### Task 5: Store — attachments

**Files:** Create `internal/logbook/store/attachments.go`, `attachments_test.go`, `testdata/` (tiny `x.jpg`, `x.png`, `x.pdf`, `x.heic` header-only sample, `fake.jpg` = ELF bytes).

**Interfaces:**
- Produces:
  ```go
  type Attachment struct { ID int64; OwnerKind string /* entry|part|installation */; OwnerID int64; Filename, Mime string; Size int64; SHA256 string; CreatedAt time.Time }
  var ErrTooLarge = errors.New("file too large"); var ErrFileType = errors.New("file type not allowed")
  func (s *Store) AddAttachment(ctx, ownerKind string, ownerID int64, filename string, r io.Reader, maxBytes int64) (Attachment, error)
  func (s *Store) Attachments(ctx, ownerKind string, ownerID int64) ([]Attachment, error)
  func (s *Store) Attachment(ctx, id int64) (Attachment, error)
  func (s *Store) OpenAttachment(a Attachment) (*os.File, error)
  func (s *Store) DeleteAttachment(ctx, id int64) error // removes the file only when no other row has the same sha256
  ```
- Type detection: first 512 bytes, `http.DetectContentType` for JPEG/PNG/WebP/PDF; HEIC by ISO-BMFF `ftyp` at offset 4 with brand in {`heic`,`heix`,`mif1`,`msf1`,`hevc`} → `image/heic`. Write to a temp file in `files/` while hashing (`io.LimitReader(r, maxBytes+1)`), rename to final path; on any error remove the temp file. Filename: base name only, control chars stripped, max 200 runes.

- [ ] **Step 1: Write the failing tests:** `TestAddAttachmentStoresByHash` (path `files/ab/<sha>`; row fields); `TestAddAttachmentDedup` (same bytes twice → two rows, one file; deleting one keeps the file, deleting both removes it); `TestAddAttachmentTooLarge` (max 10 bytes → ErrTooLarge, `files/` has no new file and no temp file); `TestAddAttachmentRejectsDisguisedType` (`fake.jpg` → ErrFileType); `TestAddAttachmentHEIC` (mime `image/heic`); `TestAttachmentFilenameSanitized` (`"../../a\x00b.pdf"` → `"ab.pdf"`).
- [ ] **Step 2: Run** → FAIL. **Step 3: Implement.** **Step 4: Run** → PASS.
- [ ] **Step 5: Commit** `feat(logbook): attachments stored by content hash`.

### Task 6: Store — parts, installations, tasks

**Files:** Create `internal/logbook/store/parts.go`, `parts_test.go`, `tasks.go`, `tasks_test.go`.

**Interfaces:**
- Produces:
  ```go
  type Part struct { ID int64; Name, Reference, Manufacturer, Supplier, SupplierURL, Notes string; UsualPriceCents *int64; PhotoID *int64; Archived bool }
  func (s *Store) AddPart(ctx, p Part) (int64, error)  // Name required
  func (s *Store) UpdatePart(ctx, p Part) error
  func (s *Store) Part(ctx, id int64) (Part, error)
  func (s *Store) Parts(ctx, includeArchived bool) ([]Part, error) // by name

  type Installation struct { ID, PartID int64; InstalledAt time.Time; RemovedAt *time.Time; InstalledHours float64; RemovedHours *float64; PriceCents *int64; Supplier, RemovalReason, Notes string; InstallEntryID, RemovalEntryID *int64 }
  type Lifespan struct { Days, Hours float64; InPlace bool }
  func (in Installation) Lifespan(now time.Time, hoursNow float64) Lifespan
  // Install adds in; when replaceCurrent, open installations of the same part get RemovedAt=in.InstalledAt,
  // RemovedHours=in.InstalledHours, RemovalReason=reason, RemovalEntryID=in.InstallEntryID. Tasks linked to
  // the part are marked done (same transaction) with the install entry when InstallEntryID != nil.
  func (s *Store) Install(ctx, in Installation, replaceCurrent bool, reason string) (int64, error)
  func (s *Store) Installations(ctx, partID int64) ([]Installation, error) // newest first
  func (s *Store) InstallationsForEntry(ctx, entryID int64) ([]Installation, error)
  func (s *Store) CurrentInstallation(ctx, partID int64) (*Installation, error)

  type Task struct { ID int64; Name, Notes string; EveryHours *float64; EveryDays *int; HeatingDaysOnly bool; SeasonDeadline string /* "MM-DD" or "" */; PartID *int64; LastDoneAt *time.Time; LastDoneHours *float64; WarnRatio float64; Enabled bool; BuiltinKey string }
  func (t Task) Validate() error // at least one of EveryHours/EveryDays/SeasonDeadline; deadline parses as MM-DD, not 02-29; WarnRatio in (0,0.5]
  func (s *Store) AddTask(ctx, t Task) (int64, error)
  func (s *Store) UpdateTask(ctx, t Task) error
  func (s *Store) Task(ctx, id int64) (Task, error)
  func (s *Store) TaskByBuiltin(ctx, key string) (Task, error)
  func (s *Store) Tasks(ctx) ([]Task, error)
  func (s *Store) DeleteTask(ctx, id int64) error
  // MarkDone adds e (when e.ID == 0) or links the existing entry, records task_done, sets LastDoneAt=e.At, LastDoneHours=hours.
  // A second call for the same task within 60 s of LastDoneAt returns the previous entry id and changes nothing.
  func (s *Store) MarkDone(ctx, taskID int64, e Entry, hours float64) (int64, error)
  func (s *Store) TaskHistory(ctx, taskID int64) ([]Entry, error)
  func (s *Store) SeedStarterTasks(ctx, lang stove.Language) error // once (kv "starter_seeded"); idempotent by BuiltinKey
  ```
- Starter tasks (BuiltinKey → definition; names through i18n):
  `ordinary_service` EveryHours 100 · `body_cleaning` EveryDays 7 HeatingDaysOnly ("Stove body cleaning + flame-breaker") · `fume_inspection` EveryDays 30 HeatingDaysOnly · `pellet_tank` EveryDays 30 HeatingDaysOnly (notes: "also every 500–1000 kg burnt") · `door_gasket` EveryDays 30 HeatingDaysOnly · `technician_service` SeasonDeadline "10-01" (notes list the §08.7 checks) · `chimney_sweep` SeasonDeadline "10-01". All WarnRatio 0.1, Enabled.

- [ ] **Step 1: Write the failing tests:** `TestLifespanInPlaceAndRemoved` (installed 2024-10-02 at 100 h, removed 2026-11-14 at 1440 h → Hours 1340, Days ≈ 773, InPlace false; open one → InPlace true using hoursNow); `TestInstallReplacesCurrent` (old gets removal fields); `TestInstallMarksLinkedTaskDone`; `TestTaskValidate` (table: none of the triggers, `13-01`, `02-29`, WarnRatio 0 → errors; valid ones ok); `TestMarkDoneSetsLastDoneAndHistory`; `TestMarkDoneTwiceWithin60sIsIdempotent` (one entry, same id returned); `TestSeedStarterTasksOnce` (7 tasks; second call adds none; after deleting one and calling again, still not re-added); `TestPartsArchivedHidden`.
- [ ] **Step 2: Run** → FAIL. **Step 3: Implement.** **Step 4: Run** → PASS.
- [ ] **Step 5: Commit** `feat(logbook): parts, installations and recurring tasks`.

### Task 7: Store — day stats, costs, backup

**Files:** Create `internal/logbook/store/stats.go`, `stats_test.go`, `backup.go`, `backup_test.go`.

**Interfaces:**
- Produces:
  ```go
  func (s *Store) AddDayStats(ctx, day string, hours, kg float64) error // upsert, adds to existing
  type DayStat struct { Day string; BurnHours, Kg float64 }
  func (s *Store) DayStat(ctx, day string) (DayStat, error)              // zero value when absent
  func (s *Store) HeatingDaysSince(ctx, since time.Time, loc *time.Location) (int, error) // days > since's local day with BurnHours >= 1
  type CostLine struct { Key string; Cents int64 }
  type CostReport struct { ByYear, ByType, ByPart []CostLine; Total int64 }
  func (s *Store) Costs(ctx, loc *time.Location) (CostReport, error) // entry.cost_cents (not deleted) + installation.price_cents; ByPart by part name; ByYear by local year of entry.at / installed_at
  func (s *Store) WriteBackup(ctx, w io.Writer) error // tar.gz: logbook.db from "VACUUM INTO" a temp file under Dir()/tmp (removed after), plus files/ tree
  ```
- [ ] **Step 1: Write the failing tests:** `TestDayStatsAccumulate`; `TestHeatingDaysSince` (days with 0.5 h not counted, 1 h counted, the `since` day excluded); `TestCostsTotals` (entry 120 € + installation 38 € in 2026, deleted entry ignored → Total 15800, ByPart "Igniter" 3800, ByType repair 12000); `TestBackupContainsDBAndFiles` (untar, open the db copy with `Open` on a temp dir, entries present; files present; `tmp/` empty afterwards).
- [ ] **Step 2–4:** run (FAIL), implement, run (PASS).
- [ ] **Step 5: Commit** `feat(logbook): day stats, cost report and backup archive`.

### Task 8: Reminders — evaluation and notifier

**Files:** Create `internal/logbook/reminders/due.go`, `due_test.go`, `notifier.go`, `notifier_test.go`.

**Interfaces:**
- Consumes: `store.Task`, `store.Store` (KV, Tasks, HeatingDaysSince, FirstRun), `notify.Message`.
- Produces:
  ```go
  type State string
  const (OK State = "ok"; Soon State = "soon"; Due State = "due")
  type Clock struct { Now time.Time; Hours *float64 /* nil: unknown */; Loc *time.Location; FirstRun time.Time; HeatingDaysSince func(time.Time) int }
  type Status struct { Task store.Task; State State; HoursLeft *float64; DaysLeft *int; Deadline *time.Time; Progress float64 /* 0..1, max of triggers */ }
  func Evaluate(t store.Task, c Clock) Status
  func SeasonWindow(deadline string, now time.Time, loc *time.Location) (start, end time.Time) // start = previous deadline 00:00 local (exclusive), end = next deadline 00:00 local (inclusive of the day before)
  type Sender interface { Notify(notify.Message) }
  type Notifier struct{ /* store, sender (nil: UI only), lang, deviceName */ }
  func NewNotifier(s *store.Store, snd Sender, lang stove.Language) *Notifier
  func (n *Notifier) Check(ctx context.Context, statuses []Status) error
  ```
- Rules (from the spec): hours trigger due at `LastDoneHours(or 0 at first run)+EveryHours`; soon when remaining ≤ `WarnRatio*EveryHours`. Days trigger counts heating days (`HeatingDaysSince(LastDoneAt or FirstRun)`) when `HeatingDaysOnly`, else calendar days; soon when remaining ≤ `ceil(WarnRatio*EveryDays)`. State = worst of triggers. Hours unknown → hours trigger ignored (never falsely due). Seasonal: OK if LastDoneAt inside the current window, Soon from 30 days before the deadline, Due after the deadline or (no visit in window and today after deadline); a first run mid-season with no history → Due.
- Notifier: key `remind:<taskID>:<LastDoneAt unix or "never">` stores `soon`/`due`; sends once per state per cycle (title `T(lang,"remind.soon"/"remind.due", name)`, priority 4/6); a task going from OK straight to Due sends only "due".

- [ ] **Step 1: Write the failing tests:** table `TestEvaluate` with cases: hours 100 done at 0, now 89 → OK; 91 → Soon (HoursLeft 9); 100 → Due; unknown hours → OK; heating-days 7 with 6 heating days → Soon; 7 → Due; calendar 30 days; both triggers → worst; seasonal deadline 10-01: visit 2026-08-20, now 2026-09-15 → OK; no visit, now 2026-09-05 → Soon; now 2026-10-02 → Due; visit 2026-10-05 for the 2027 season, now 2027-09-05 → Soon; first run 2026-12-02 no history → Due. `TestSeasonWindowDSTAndYearEdges` (Europe/Paris). Notifier: `TestNotifierOncePerStatePerCycle` (Check ×3 with Soon → 1 message; then Due → 1 more; MarkDone changes LastDoneAt → Soon again sends); `TestNotifierNilSenderNoop`; `TestNotifierSurvivesRestart` (new Notifier on same store sends nothing for an already-notified state).
- [ ] **Step 2–4:** run (FAIL), implement, run (PASS). Add the i18n keys.
- [ ] **Step 5: Commit** `feat(logbook): wear-based reminders with once-per-cycle notifications`.

### Task 9: Ingest — MQTT messages to entries

**Files:** Create `internal/logbook/ingest/ingest.go`, `ingest_test.go`.

**Interfaces:**
- Consumes: store (entries, tasks, kv, day stats), `stove.IsAlarm`, `stove.IsKnownCode`, `stove.StateText`, `pellets.Burning`, `counters.Counters`, alarm advice text (copy the per-code advice strings from `internal/notify/texts.go` into i18n keys `alarm.advice.12` / `.13` rather than importing notify internals).
- Produces:
  ```go
  type Config struct { ModuleID string; Lang stove.Language; Loc *time.Location }
  func New(s *store.Store, cfg Config, publish func(topic string, payload []byte) error) *Ingest
  func (i *Ingest) Topics() []string // state, counters, pellets, set/pellets, set/service, bridge status
  func (i *Ingest) Handle(ctx context.Context, topic string, payload []byte, now time.Time) error
  func (i *Ingest) Tick(ctx context.Context, now time.Time) error // daily summary for days < today not yet summarized
  func (i *Ingest) Hours() (hours *float64, source string)       // source "bridge" | "local" | ""
  func (i *Ingest) PublishServiceDone() error                    // publish + remember for 10 s (loop guard)
  func (i *Ingest) OnHoursChanged(f func())                       // reminders re-check hook
  func (i *Ingest) Status() Status                                // {BridgeOnline bool; LastMessage time.Time}
  ```
- Behaviour (spec "Automatic entries"): kv checkpoints `ingest.last_code`, `ingest.alarm_entry`, `ingest.hours_last_raw`, `ingest.hours_offset`, `ingest.kg_last_raw`, `ingest.summary_day`, `ingest.service_seeded`.
  - `state`: code into an alarm (`IsAlarm` or `!IsKnownCode`) from a different checkpointed code → `alarm` auto entry (title `StateText`, notes = advice), store its id; leaving the alarm → append "cleared at HH:MM" to that entry's notes. Same code as the checkpoint → nothing (retained replay). Without counters, integrate local hours (gap 15 min, `pellets.Burning`) into `ingest.hours_local` and day stats.
  - `counters`: delta = raw − last raw; negative delta → offset += last raw (counter reset), delta = raw; add delta hours/kg to the local day of `now`; first message after start only sets the checkpoint (no delta from nothing). Hours = raw + offset.
  - `pellets`: if `service_hours` present, counters known, `ingest.service_seeded` unset and the `ordinary_service` task never done → set its LastDoneHours = hours − service_hours; set the flag.
  - `set/pellets`: `full` / `bag` / number → `refill` auto entry (title from i18n; bag title includes `bag_kg` from the last counters, omitted if unknown).
  - `set/service` `done`: ignored within 10 s of `PublishServiceDone`; otherwise `MarkDone(ordinary_service, service auto entry, hours)`.
  - `Tick`: for the local day before `now` (and any missed days since `ingest.summary_day`, max 7), if `DayStat.BurnHours > 0` → `summary` auto entry at that day 23:59 local, title `"%.1f h · %.1f kg · %d alarm(s)"` (kg omitted when 0/unknown).

- [ ] **Step 1: Write the failing tests** (fake publish recorder; real store on TempDir; fixed times in Europe/Paris):
  - `TestIngestAlarmOpenAndClear` (7 → 12 → 0: one alarm entry, notes end with "cleared at").
  - `TestIngestRestartDuringAlarmNoDuplicate` (12, new Ingest on same store, retained 12 → still one entry).
  - `TestIngestUnknownCodeIsAlarm` (code 21 → alarm entry "Code 21").
  - `TestIngestRefillEntries` (`full`, `bag`, `7.5` → three refill entries; bag title contains "15 kg" after a counters message with bag_kg 15).
  - `TestIngestServiceFromHA` (set/service done → service entry, task done with hours).
  - `TestIngestServiceEchoIgnored` (PublishServiceDone then set/service done 2 s later → no entry; 11 s later → entry).
  - `TestIngestCountersReplayNoDoubleCount` (counters 10.0 then same retained 10.0 after restart → day stats unchanged).
  - `TestIngestCounterResetKeepsMonotonic` (100 → 101 → 0.5 → Hours = 101.5).
  - `TestIngestSeedsServiceTask` (counters 250, pellets service_hours 40 → ordinary_service LastDoneHours 210; second pellets message changes nothing).
  - `TestIngestLocalHoursWithoutCounters` (states only → `Hours()` source "local").
  - `TestDailySummaryOncePerDayAcrossRestart` (Tick at 00:00:30 twice and after a new Ingest → one summary).
  - `TestDailySummaryDST` (2026-10-25, 25 h day: stats on that day summarized once with correct date).
  - `TestDailySummarySkipsIdleDays`.
- [ ] **Step 2–4:** run (FAIL), implement, run (PASS).
- [ ] **Step 5: Commit** `feat(logbook): ingest bridge MQTT messages into the logbook`.

### Task 10: Logbook binary — config, MQTT, scheduler

**Files:** Create `cmd/jollymec-logbook/main.go`, `config.go`, `config_test.go`.

**Interfaces:**
- Consumes: store, ingest, reminders, `notify.Gotify` + `notify.NewSender(g, 32, []time.Duration{2*time.Second, 10*time.Second, 30*time.Second})`, web (Task 11 `web.New`; until Task 11 lands, main serves only `/healthz`).
- Produces: `func loadConfig(getenv func(string) string) (config, error)` with the Global Constraints variables; `MODULE_ID` validated as 12 hex digits (lower-cased); `BASE_PATH` normalised to leading and trailing `/`; `MAX_UPLOAD_MB` 1–200.

- [ ] **Step 1: Write the failing tests:** `TestLoadConfigDefaults`, `TestLoadConfigRequired` (missing MODULE_ID / MQTT_URL), `TestLoadConfigBadModuleID`, `TestLoadConfigBasePathNormalised` (`logbook` → `/logbook/`), `TestLoadConfigGotifyNeedsToken` (URL without token → error), `TestLoadConfigUserHeaderEmptyDisables`.
- [ ] **Step 2: Run** → FAIL. **Step 3: Implement** main: open store, `SeedStarterTasks`, MQTT client id `jollymec-logbook-<id>` (auto-reconnect like the bridge), subscribe `ingest.Topics()` QoS 1 → `Handle(ctx, topic, payload, time.Now())`; ticker 1 min → `Tick`; reminders check every 10 min and on `OnHoursChanged` (debounced 5 s); HTTP server with `ReadHeaderTimeout 10s`; graceful shutdown on SIGTERM; slog text logs like the bridge.
- [ ] **Step 4: Run** `go test -race ./...` and `go run ./cmd/jollymec-logbook` with `DATA_DIR=$(mktemp -d) MODULE_ID=2c3ae8123456 MQTT_URL=tcp://127.0.0.1:1` → starts, logs MQTT retry, `curl -s localhost:8080/healthz` → `ok`.
- [ ] **Step 5: Commit** `feat(logbook): binary with configuration, MQTT and schedulers`.

### Task 11: Web — shell, middleware, journal and entries

**Files:** Create `internal/logbook/web/server.go`, `render.go`, `journal.go`, `entries.go`, `server_test.go`, `entries_test.go`, `templates/layout.html`, `templates/journal.html`, `templates/entry_list.html` (partial), `templates/entry_form.html`, `templates/entry.html`, `static/htmx.min.js` (2.0.4, downloaded from `https://unpkg.com/htmx.org@2.0.4/dist/htmx.min.js`, SHA-256 recorded in a comment in `render.go`), `static/style.css`, `static/icon.svg`, `static/manifest.webmanifest`.
- Modify: `cmd/jollymec-logbook/main.go` (serve `web.New`).

**Interfaces:**
- Produces:
  ```go
  type Deps struct {
      Store *store.Store; Lang stove.Language; Loc *time.Location; Currency, UserHeader, BasePath, Version string
      MaxUploadBytes int64
      Hours func() (*float64, string)            // ingest.Hours
      PublishServiceDone func() error            // ingest.PublishServiceDone
      Reminders func(ctx context.Context) ([]reminders.Status, error)
      Status func() StatusInfo                   // MQTT/Gotify/bridge status for settings
  }
  type StatusInfo struct { MQTTConnected, BridgeOnline, GotifyEnabled bool; LastMessage time.Time }
  func New(d Deps) http.Handler
  ```
- Routes (Go 1.22 patterns, under `BasePath` via `http.StripPrefix`): `GET /{$}` journal; `GET /entries` (full page or `entry_list` partial when `HX-Request`); `GET /entries/new`; `POST /entries`; `GET /entries/{id}`; `GET /entries/{id}/edit`; `POST /entries/{id}`; `POST /entries/{id}/delete`; `POST /entries/{id}/hide`; `GET /static/`; `GET /manifest.webmanifest`; `GET /healthz`.
- Middleware: same-origin check on POST (403 otherwise); headers `Content-Security-Policy: default-src 'self'; img-src 'self' blob:; style-src 'self'; script-src 'self'; frame-ancestors 'none'`, `X-Content-Type-Options: nosniff`, `Referrer-Policy: same-origin`; user from `UserHeader` (trimmed, max 100 runes) into request context.
- Layout: `<meta name="htmx-config" content='{"includeIndicatorStyles":false}'>` (CSP-safe), bottom nav Journal/Pièces/Tâches/Coûts on phone, side nav ≥ 900 px; light/dark via `prefers-color-scheme`; system font stack; touch targets ≥ 44 px. Template funcs: `t` (i18n), `url` (BasePath join), `money` (cents → `38,00 €` for fr, `€38.00` for en), `date`, `hours`.
- Entry form: type select, date/time (default now, local), title, notes, cost (decimal with `,` or `.` → cents), files (`multiple`, `accept="image/*,application/pdf"`), optional "part installed" (part select + price + "replaces the current one" checkbox, default checked) → `store.Install` with `InstalledHours` from `Hours()` (0 when unknown, with a note), optional tasks completed (checkboxes) → `MarkDone` (and `PublishServiceDone` for `ordinary_service`). Submit button `hx-disabled-elt="this"`. Validation errors re-render the form with values kept, status 422.
- Journal: due/soon reminders banner (from `Reminders`), list with filters (type, year, part, search with `hx-trigger="input changed delay:300ms"`), "more" button using the keyset cursor; summary entries collapsed (`<details>`).

- [ ] **Step 1: Write the failing tests** (`httptest`, store on TempDir, fake Deps): `TestJournalRenders` (200, contains entry title, contains `Journal`/`Journal` label per language); `TestEntriesPartialForHX` (no `<html` in body); `TestCreateEntryWithCostAndFiles` (multipart POST → 303 to `/entries/{id}`, cost 3800 from `38,00`, 1 attachment); `TestCreateEntryValidationKeepsValues` (no title → 422, notes still present); `TestPostWithoutSameOriginRejected` (Origin `http://evil.example` → 403; `Sec-Fetch-Site: same-origin` → OK); `TestUserHeaderRecorded` (`Remote-User: Marie` → entry `By == "Marie"`; with UserHeader "" → empty); `TestDeleteAutoEntryHidden` (auto entry delete → 400 / hide → hidden); `TestEntryInstallsPartAndCompletesTask`; `TestServiceTaskDonePublishes` (fake PublishServiceDone called once); `TestSecurityHeaders`; `TestBasePath` (`/logbook/entries` served, links in HTML start with `/logbook/`); `TestEscapesUserContent` (title `<script>` rendered escaped).
- [ ] **Step 2–4:** run (FAIL), implement, run (PASS). Manually: `go run` + open on a phone-width browser window; check journal, add entry with photo.
- [ ] **Step 5: Commit** `feat(logbook): web journal and entries`.

### Task 12: Web — attachments

**Files:** Create `internal/logbook/web/files.go`, `files_test.go`; modify `templates/entry.html` (attachment list, previews), `templates/entry_form.html`.

**Interfaces:**
- Routes: `POST /attachments` (fields `owner_kind`, `owner_id`, `file` multiple; htmx returns the updated attachment list partial); `GET /files/{id}`; `POST /attachments/{id}/delete`.
- Request body limited with `http.MaxBytesReader(w, r, MaxUploadBytes*files+1MB)`; per-file limit via `store.AddAttachment(..., MaxUploadBytes)`.
- Serving: `Content-Type` from the row; images and PDF `inline`, everything else `attachment`; `Content-Disposition` with RFC 5987 `filename*=UTF-8''…`; `Cache-Control: private, max-age=31536000, immutable` (content-addressed).

- [ ] **Step 1: Write the failing tests:** `TestUploadTooLargeShowsError` (21 MB with limit 20 → 413 or form re-render with the translated "file too large" message, nothing stored); `TestUploadDisguisedTypeShowsError`; `TestServeFileInlineImage`; `TestServeFileUnicodeFilename` (`facture-été.pdf` → `filename*=UTF-8''facture-%C3%A9t%C3%A9.pdf`); `TestServeMissingFile404`; `TestDeleteAttachment`.
- [ ] **Step 2–4:** run (FAIL), implement, run (PASS).
- [ ] **Step 5: Commit** `feat(logbook): photo and invoice attachments`.

### Task 13: Web — parts and tasks

**Files:** Create `internal/logbook/web/parts.go`, `parts_test.go`, `tasks.go`, `tasks_test.go`, `templates/parts.html`, `part.html`, `part_form.html`, `install_form.html`, `tasks.html`, `task.html`, `task_form.html`.

**Interfaces:**
- Routes: `GET /parts`, `GET /parts/new`, `POST /parts`, `GET /parts/{id}`, `GET /parts/{id}/edit`, `POST /parts/{id}`, `POST /parts/{id}/archive`, `GET /parts/{id}/install`, `POST /parts/{id}/install` (creates a `repair` entry titled "<part> installed" unless an entry id is given, then `Install`); `GET /tasks`, `GET /tasks/new`, `POST /tasks`, `GET /tasks/{id}`, `GET /tasks/{id}/edit`, `POST /tasks/{id}`, `POST /tasks/{id}/done` (optional note, cost; type from task: technician/chimney tasks → `technician`/`chimney_sweep`, `ordinary_service` → `service` + `PublishServiceDone`, others → `cleaning`), `POST /tasks/{id}/delete`, plus "Suggested" section on `/tasks` listing the manual's daily tasks (brazier/firebox, ash pan, glass) with an "add" button creating `EveryDays 1, HeatingDaysOnly`.
- Part page: info, current piece age (days, hours), installation history with lifespan and price, average lifespan of removed pieces (hours and days), "install new piece".
- Tasks page: grouped Due / Soon / OK with a progress bar (`<progress>`), "mark done" one tap (`hx-post`, `hx-disabled-elt`), "last done" editable on the task form (date + hours).

- [ ] **Step 1: Write the failing tests:** `TestPartsListShowsAge`; `TestPartPageLifespans` (two installations → "1340 h" and average); `TestInstallReplacesAndLogs` (new entry, old installation closed); `TestTasksGroupedByState`; `TestTaskDoneCreatesEntryAndResets`; `TestTaskDoneOrdinaryServicePublishes`; `TestTaskFormRejectsNoTrigger` (422); `TestSeasonalTaskFormDeadline` (`10-01` saved; `02-29` → 422); `TestSuggestedDailyTaskAdd`.
- [ ] **Step 2–4:** run (FAIL), implement, run (PASS).
- [ ] **Step 5: Commit** `feat(logbook): parts and maintenance tasks pages`.

### Task 14: Web — costs and settings

**Files:** Create `internal/logbook/web/costs.go`, `settings.go`, `costs_test.go`, `settings_test.go`, `templates/costs.html`, `templates/settings.html`.

**Interfaces:**
- Routes: `GET /costs` (tables by year, type, part; server-rendered SVG bars per year, `role="img"` with an `aria-label` giving the totals); `GET /settings` (MQTT, bridge, Gotify status; hours and source "bridge counter" / "counted locally — update the bridge" / unknown; data dir size; version); `GET /backup` → `store.WriteBackup` streamed, `Content-Disposition: attachment; filename="jollymec-logbook-YYYY-MM-DD.tar.gz"`.

- [ ] **Step 1: Write the failing tests:** `TestCostsPage` (contains `158,00 €` in fr for the Task 7 fixture); `TestCostsEmpty` (friendly empty state, no SVG); `TestSettingsShowsHoursSource` (local source → the "update the bridge" text); `TestBackupDownload` (200, gzip magic bytes, filename header).
- [ ] **Step 2–4:** run (FAIL), implement, run (PASS).
- [ ] **Step 5: Commit** `feat(logbook): cost report, settings and backup download`.

### Task 15: Packaging, release, docs

**Files:** Modify `Dockerfile`, `.github/workflows/release.yml`, `.github/workflows/ci.yml` (if it builds the image), `docker-compose.yml`, `README.md`.

**Interfaces:**
- Dockerfile: build stage builds both binaries (`go test ./...` once) and creates `/data` owned by `65532:65532`; final stages `FROM scratch AS logbook` (copies `/jollymec-logbook`, `COPY --from=build --chown=65532:65532 /data /data`, `EXPOSE 8080`, `VOLUME /data`, OCI labels with description "Maintenance logbook for Jolly Mec stoves, fed by jollymec-bridge") and `FROM scratch AS bridge` **last**, so `docker build .` still produces the bridge.
- Release workflow: a `strategy.matrix` over `{target: bridge, image: jollymec-bridge}` and `{target: logbook, image: jollymec-logbook}`; `images: ghcr.io/${{ github.repository_owner }}/${{ matrix.image }}`; `target: ${{ matrix.target }}`; same tags, platforms, dry-run on PRs.
- Compose: commented `jollymec-logbook` service: image `ghcr.io/fabienpiette/jollymec-logbook:latest`, `ports: ["8080:8080"]`, env (`MODULE_ID`, `MQTT_*`, `STOVE_LANGUAGE`, `TZ`, optional `GOTIFY_*`, `USER_HEADER`), `volumes: [logbook-data:/data]`, `read_only: true`, `cap_drop: [ALL]`, `security_opt: [no-new-privileges:true]`, `mem_limit: 64m`; top-level `volumes: logbook-data:`.
- README: new "Maintenance logbook" section: what it records, screenshots placeholder removed (none), configuration table, "no login: keep it on the LAN or behind your reverse proxy" with a Caddy `forward_auth` example passing `Remote-User`, "set `SERVICE_INTERVAL_HOURS=0` on the bridge to avoid double service alerts", backup (download button, or `sqlite3 logbook.db ".backup …"` + `files/`), counters topic.

- [ ] **Step 1:** `docker buildx build --platform linux/amd64,linux/arm64,linux/arm/v7 --target logbook .` and `--target bridge` → both succeed; `docker build -t lb --target logbook . && docker run --rm -e MODULE_ID=2c3ae8123456 -e MQTT_URL=tcp://127.0.0.1:1 -p 8080:8080 --read-only lb` → `curl localhost:8080/healthz` = `ok` and a created entry survives a container restart with a named volume.
- [ ] **Step 2:** `docker compose config` on the example with the logbook block uncommented → valid.
- [ ] **Step 3:** Push the branch, open the PR; the release dry run shows tags for both images.
- [ ] **Step 4: Commit** `build(logbook): image, release matrix, compose example and README`.
