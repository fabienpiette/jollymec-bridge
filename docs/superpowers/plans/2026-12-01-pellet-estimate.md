# Pellet Level Estimate Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Estimate the pellets left in the hopper and the burning hours since service, expose them in HA with refill/correction/service buttons, persist them as a retained MQTT message, and alert through Gotify before the hopper runs out.

**Architecture:** A pure `internal/pellets.Tracker` (injected clock) integrates consumption from state readings and handles actions, restore and threshold alerts. `internal/ha` adds discovery and command parsing; `internal/notify` turns tracker alerts into messages; `main` wires config, the retained topic and publishing.

**Tech Stack:** Go 1.27 stdlib + existing paho client.

**Spec:** `docs/superpowers/specs/2026-12-01-pellet-estimate-design.md`

## Global Constraints

- Defaults (Botero 2 8 kW): `PELLET_HOPPER_KG=18`, `PELLET_BAG_KG=15`, `PELLET_KG_PER_HOUR_MIN=0.62`, `PELLET_KG_PER_HOUR_MAX=1.88`, `PELLET_LOW_KG=5`, `PELLET_CRITICAL_KG=2`, `SERVICE_INTERVAL_HOURS=100`; `PELLET_HOPPER_KG=0` disables the feature, `SERVICE_INTERVAL_HOURS=0` disables the service reminder.
- Config errors: negative values, min > max, critical ≥ low, bag > hopper.
- Rates: codes 7, 8 → `min + (max−min)×(p−1)/4`; codes 1–6 and 10 → `min`; everything else 0. Integrate the **previous** reading's rate; gaps > 15 min are not integrated.
- Burning hours: codes 6, 7, 8, 10, same gap rule.
- Alarm 12 entry → level 0, low/critical marked sent, tracker restored.
- Never publish the retained topic before restored; restore accepted at any time until restored; a user action restores (and wins).
- Retained topic `jollymec/<id>/pellets`, JSON `{"level_kg": number|null, "hours_left": number|null, "service_hours": number, "updated": RFC3339}`; publish on level change ≥ 0.1 kg, on every action, at least every 5 min while burning.
- Commands: `jollymec/<id>/set/pellets` (`full`, `bag`, or a number 0…hopper), `jollymec/<id>/set/service` (`done`).
- Alerts: low (priority 5), nearly empty (8), service (5); once each, re-armed when the level/counter goes back above/below its threshold by an action. No alert while the level is unknown.
- Notification family `pellets` (low, critical, service), in the default `NOTIFY_EVENTS`.
- Entity names en / fr: Pellets left / Pellets restants (number), Hours left / Autonomie (sensor), Hopper full / Trémie pleine (button), +1 bag / +1 sac (button), Hours since service / Heures depuis entretien (sensor), Service done / Entretien fait (button).
- No stove command is ever sent by this feature.

## Review Focus

1. Bridge restart while the stove burns, broker retained message arrives late: no loss, no double counting → Task 1 `TestLateRestoreKeepsPendingUse`.
2. The bridge's own retained publish echoing back after restore must not reset anything → Task 1 `TestRestoreIgnoredOnceRestored`.
3. Garbage or out-of-range correction (`-3`, `40`, `abc`) is rejected, level unchanged → Task 2 `TestParsePelletCommand` + Task 1 `TestSetOutOfRange`.
4. Power changed between two readings: the elapsed time uses the previous power → Task 1 `TestIntegratesPreviousRate`.
5. Alarm 12 while still not restored: level 0, restored; a late retained message is then ignored → Task 1 `TestAlarm12BeforeRestore`.

---

### Task 1: pellets tracker

**Files:** Create `internal/pellets/pellets.go`, `internal/pellets/pellets_test.go`

**Interfaces — Produces:**
- `type Config struct { HopperKg, BagKg, MinKgH, MaxKgH, LowKg, CriticalKg, ServiceHours float64 }`; `func (c Config) Validate() error`
- `type Alert int` with `AlertLow`, `AlertCritical`, `AlertService`
- `type ActionKind int` with `ActionFull`, `ActionBag`, `ActionSet`, `ActionServiceDone`; `type Action struct { Kind ActionKind; Kg float64 }`
- `type Saved struct { LevelKg *float64 `json:"level_kg"`; HoursLeft *float64 `json:"hours_left"`; ServiceHours float64 `json:"service_hours"`; Updated time.Time `json:"updated"` }`
- `func New(cfg Config, start time.Time) *Tracker` (not goroutine-safe)
- `(*Tracker).OnState(code, power int, now time.Time) []Alert`
- `(*Tracker).Apply(a Action, now time.Time) ([]Alert, error)` (ActionSet outside 0…HopperKg → error, nothing changes)
- `(*Tracker).Restore(s Saved) bool` (false when already restored)
- `(*Tracker).Restored() bool`
- `(*Tracker).Level() *float64`, `(*Tracker).HoursLeft() *float64` (level ÷ current rate; nil when unknown or rate 0), `(*Tracker).ServiceHours() float64`
- `(*Tracker).Save(now time.Time) Saved`
- `func Rate(cfg Config, code, power int) float64`

- [ ] **Step 1: Failing tests** (helper `tr()` = New(8 kW defaults), `at(min)` = t0 + minutes)
  - `TestRate`: power 1 code 7 → 0.62; power 5 code 7 → 1.88; power 3 code 8 → 1.25; code 10 power 5 → 0.62; code 3 → 0.62; codes 0, 9, 11, 12, 13, 42 → 0.
  - `TestUnknownUntilAction`: new tracker, `OnState(7,3)` for 2 h → `Level()==nil`, no alerts, `Restored()==false`.
  - `TestFullThenBurn`: `Apply(Full)` → 18; readings code 7 power 3 every minute for 60 min → level 16.75 ± 0.01; `ServiceHours()` 1.0 ± 0.01.
  - `TestIntegratesPreviousRate`: Full; `OnState(7,1,at(0))`, `OnState(7,5,at(60))` → consumed 0.62 (not 1.88).
  - `TestGapNotIntegrated`: Full; `OnState(7,5,at(0))`, `OnState(7,5,at(20))` → level 18 (gap > 15 min).
  - `TestBagCapped`: Set 10 → Bag → 18; Set 2 → Bag → 17; unknown → Bag → 15.
  - `TestSetOutOfRange`: Set −1 and Set 18.5 → error, level unchanged.
  - `TestLowAndCriticalOnce`: Set 6, burn at power 5 until < 2 kg → exactly `[AlertLow]` then `[AlertCritical]`, nothing more; Full re-arms: burning below 5 again → `AlertLow` again.
  - `TestAlarm12SnapsToZero`: Set 4, `OnState(12)` → level 0, no alerts; Full then burn below 5 → `AlertLow`.
  - `TestAlarm12BeforeRestore`: new tracker, `OnState(12)` → level 0, `Restored()`; `Restore(Saved{LevelKg: 10})` → false, level 0.
  - `TestServiceAlert`: `ServiceHours: 100`, restored with service 99.5 → 30 min at code 7 → `[AlertService]` once; `Apply(ServiceDone)` → 0, re-armed.
  - `TestLateRestoreKeepsPendingUse`: new tracker burns 60 min power 3 (1.25 kg, 1 h) unrestored → `Restore(Saved{LevelKg:10, ServiceHours:50})` true → level 8.75, service 51.
  - `TestRestoreIgnoredOnceRestored`: Full, `Restore(Saved{LevelKg: 3})` → false, level 18.
  - `TestRestoreNullLevel`: `Restore(Saved{LevelKg:nil, ServiceHours:20})` → restored, level nil, service 20, no alerts while burning.
  - `TestSaveRoundTrip`: `json.Marshal(Save())` of a restored tracker → `level_kg`, `hours_left`, `service_hours`, `updated` keys; unknown level → `"level_kg":null`.
  - `TestValidate`: defaults OK; min > max, critical ≥ low, bag > hopper, negative → errors.
- [ ] **Step 2:** `go test ./internal/pellets/` → FAIL (package missing).
- [ ] **Step 3:** Implement. Keep `pendingKg`/`pendingHours` while unrestored; low/critical flags re-armed only when an action leaves the level ≥ the threshold; Set/Full/Bag/ServiceDone restore the tracker.
- [ ] **Step 4:** `go test -race ./internal/pellets/` → PASS.
- [ ] **Step 5:** Commit `feat(pellets): consumption tracker with restore and alerts`.

### Task 2: Home Assistant entities and commands

**Files:** Modify `internal/ha/ha.go`, `internal/ha/ha_test.go`, `internal/ha/example_test.go`, `examples/home-assistant/dashboard.yaml`

**Interfaces:** Consumes Task 1 `pellets.Action`. Produces:
- `func PelletsTopic(id string) string` (= `Base(id)+"/pellets"`)
- `func Discovery(id, name string, lang stove.Language, hopperKg float64) map[string][]byte` (hopperKg 0 → no pellet entities)
- `func ParsePelletCommand(suffix string, payload []byte, hopperKg float64) (pellets.Action, bool, error)` (`bool` false when the suffix is not `pellets`/`service`)

- [ ] **Step 1: Failing tests**
  - `TestDiscoveryPellets`: with hopper 18, en → topics `number/…/pellets`, `sensor/…/hours_left`, `button/…/refill_full`, `button/…/refill_bag`, `sensor/…/service_hours`, `button/…/service_done` exist; number has `min` 0, `max` 18, `step` 0.5, `unit_of_measurement` "kg", `command_topic` ending `/set/pellets`, `state_topic` = PelletsTopic; button `refill_full` has `payload_press` "full", `refill_bag` "bag", `service_done` command topic `/set/service` payload "done"; fr `default_entity_id` of the bag button = `button.poele_1_sac`, number = `number.poele_pellets_restants`. With hopper 0 → none of these topics.
  - `TestParsePelletCommand`: `pellets` "full"→Full, "bag"→Bag, "12.5"→Set 12.5, "-3"/"40"/"abc"→error; `service` "done"→ServiceDone, "x"→error; `mode` → ok=false.
  - Update existing callers of `Discovery` in tests to pass 18; `TestExampleDashboardEntityIDs` keeps requiring every created entity, so the example dashboard gets the pellet entities.
- [ ] **Step 2:** `go test ./internal/ha/` → FAIL.
- [ ] **Step 3:** Implement. Unknown level renders as HA "unknown": number `value_template` maps null to `None` with `payload_reset: "None"`; sensors map null to `None` likewise. Service button: `entity_category` "config" (HA rejects "diagnostic" for buttons in some versions — ruling to ledger if changed). Add to `examples/home-assistant/dashboard.yaml` a "Pellets" section: the number as a tile, both refill buttons, hours left, plus service hours and button.
- [ ] **Step 4:** `go test -race ./internal/ha/` → PASS.
- [ ] **Step 5:** Commit `feat(ha): pellet entities and commands`.

### Task 3: notifications

**Files:** Modify `internal/notify/detector.go`, `internal/notify/texts.go`, `internal/notify/service.go`, tests `detector_test.go`, `service_test.go`

**Interfaces:** Consumes Task 1 `pellets.Alert`. Produces `FamilyPellets = "pellets"` (in `ParseFamilies("")`), `(*Detector).OnPellets(alerts []pellets.Alert, levelKg *float64, hoursLeft *float64, now time.Time) []Message`, `(*Service).OnPellets(alerts []pellets.Alert, levelKg, hoursLeft *float64)` (nil-safe).

- [ ] **Step 1: Failing tests**
  - `TestParseFamilies` default count 5; `"pellets"` accepted.
  - `TestPelletAlerts` (fr): Low with level 4.9, hours 3.9 → priority 5, title contains "pellets bas", body contains "4.9" or "4,9" and "estim"; Critical → priority 8, "presque vides"; Service → priority 5, "entretien". English variant: "low", "nearly empty", "service".
  - `TestPelletsFamilyDisabled`: Enabled without pellets → no messages.
  - `TestNilServiceIsNoop` covers `OnPellets`.
- [ ] **Step 2:** `go test ./internal/notify/` → FAIL.
- [ ] **Step 3:** Implement; texts per spec table, saying the level is an estimate.
- [ ] **Step 4:** `go test -race ./internal/notify/` → PASS.
- [ ] **Step 5:** Commit `feat(notify): pellet low, nearly empty and service alerts`.

### Task 4: configuration, persistence and wiring

**Files:** Modify `cmd/jollymec-bridge/main.go`, `cmd/jollymec-bridge/main_test.go`

**Interfaces:** Consumes Tasks 1–3.

- [ ] **Step 1: Failing tests** (`setEnv` reset list gains the seven variables)
  - `TestLoadConfigPellets`: defaults → hopper 18, bag 15, min 0.62, max 1.88, low 5, critical 2, service 100; `PELLET_HOPPER_KG=0` → feature off, other pellet vars not validated; errors for min > max (`PELLET_KG_PER_HOUR_MIN=2`), critical ≥ low, bag > hopper, `abc`.
  - `TestLoadConfigGotify` default family count 5.
- [ ] **Step 2:** `go test ./cmd/...` → FAIL.
- [ ] **Step 3:** Implement: config; a mutex-guarded tracker in `main`; on MQTT connect subscribe `PelletsTopic(id)` and pass messages to `Restore` (ignored once restored); route `/set/pellets` and `/set/service` through `ParsePelletCommand` → `Apply` → publish + `notifier.OnPellets`; in `onState` call `OnState(s.Code, s.Power, now)` → alerts to `notifier.OnPellets`; publish `Save()` retained when restored and (level moved ≥ 0.1 kg since last publish, or an action happened, or 5 min since last publish while rate > 0); discovery gets `cfg.hopperKg`.
- [ ] **Step 4:** `go vet ./... && go test -race ./...` → PASS.
- [ ] **Step 5: Manual check** with `eclipse-mosquitto:2` (no auth) and no module: (a) publish retained `{"level_kg":7,"service_hours":42}` on `jollymec/2c3ae8123456/pellets` before starting the bridge → bridge restores (log line); (b) `mosquitto_pub -t jollymec/2c3ae8123456/set/pellets -m bag` → retained topic shows `level_kg` 18 (capped) and service 42; (c) `-m 40` → log "rejected", retained unchanged; (d) start the bridge against an empty broker, wait 10 s → nothing published on the pellets topic.
- [ ] **Step 6:** Commit `feat: pellet estimate wired to MQTT, HA and Gotify`.

### Task 5: documentation

**Files:** Modify `README.md` (config rows; "Pellet estimate" section: model, buttons, persistence and the "unknown until first refill" rule, retained-data loss note; notifications table gains `pellets`), `docker-compose.yml` (commented `PELLET_*` / `SERVICE_INTERVAL_HOURS`), `docs/protocol.md` unchanged.

- [ ] **Step 1:** Write the sections, values matching the spec.
- [ ] **Step 2:** `MQTT_USER=x MQTT_PASSWORD=x docker compose -f docker-compose.yml config >/dev/null` → exit 0.
- [ ] **Step 3:** Commit `docs: pellet estimate`.
