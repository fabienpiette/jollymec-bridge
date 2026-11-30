# Gotify Notifications Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Optional Gotify push notifications from jollymec-bridge (unreachable, fault, command, lifecycle), independent of Home Assistant.

**Architecture:** New `internal/notify` package: a pure `Detector` turns stove states, session events and MQTT changes into `Message`s; a `Sender` delivers them asynchronously to a `Notifier` (the Gotify client); a nil-safe `Service` glues both for `main`. `internal/stove` gains exported code helpers and an `OnEvent` callback.

**Tech Stack:** Go 1.27 standard library only (`net/http`, `encoding/json`, `net/http/httptest` in tests).

**Spec:** `docs/superpowers/specs/2026-11-30-gotify-notifications-design.md`

## Global Constraints

- No new module dependency (go.mod `require` stays paho only).
- Notifications off unless both `GOTIFY_URL` and `GOTIFY_TOKEN` are set; only one set = config error.
- `NOTIFY_EVENTS` default `unreachable,fault,command,lifecycle`; unknown name = config error.
- `NOTIFY_UNREACHABLE_AFTER` default `5m`, minimum `1m`.
- Priorities: unreachable 8, back 5, fault 8, command 5, lifecycle 2.
- Token only in header `X-Gotify-Key`; never in URL, logs or error strings.
- Gotify HTTP timeout 10 s; queue 32 (drop oldest); 3 retries with backoff.
- Nothing in the notification path may block the stove session goroutine.
- Messages in `STOVE_LANGUAGE` (en/fr); title prefixed with `DEVICE_NAME`.
- gofmt, `go vet`, `go test -race ./...` clean after every task.

## Review Focus

1. Gotify down or slow: stove commands and polling continue; `Notify` returns immediately → Task 2 test `TestSenderNeverBlocks`.
2. Bridge restarted while the stove burns: first reading is a baseline, no "lit"/"off" → Task 3 test `TestBaselineIsSilent`.
3. Module reconnects mid-ignition (`ResetBaseline`), then reaches Running: no "lit", no fault → Task 3 test `TestReconnectMidIgnition`.
4. Readings or MQTT flapping around the threshold: exactly one alert and one "back" per outage; an MQTT blip shorter than the threshold sends nothing → Task 3 tests `TestUnreachableOncePerOutage`, `TestMQTTBlipIsSilent`.
5. `GOTIFY_URL` behind a reverse-proxy path or with a trailing slash (`http://h/gotify/`) posts to `/gotify/message`; error text never contains the token → Task 2 test `TestGotifyURLPathAndNoTokenLeak`.

---

### Task 1: stove helpers and session events

**Files:**
- Modify: `internal/stove/stove.go` (phase helpers ~L95; `Config` ~L180; budget drop ~L291; write give-up ~L330)
- Test: `internal/stove/stove_test.go`

**Interfaces:**
- Produces:
  - `func IsIgnition(code int) bool` (1–6), `func IsKnownCode(code int) bool` (0–7, 9, 10, 11), `const CodeOff = 0`, `const CodeRunning = 7`
  - `type EventKind int` with `EventWriteGaveUp`, `EventBudgetReached`
  - `type Event struct { Kind EventKind; Cmd string }` (`Cmd` = `Command.String()`)
  - `Config.OnEvent func(Event)`; nil = ignored; called synchronously from the session goroutine (callee must not block)

- [ ] **Step 1: Write failing tests**
  - `TestCodeHelpers`: `IsIgnition` true for 1..6, false for 0,7,10; `IsKnownCode` true for 0..7,9,10,11, false for 8,12,42.
  - `TestOnEventWriteGaveUp`: fakeModule that never ACKs `a2`; `WriteRetries: 2`; send `SetSetpoint(20)`; expect exactly one `Event{Kind: EventWriteGaveUp, Cmd: "setpoint(20)"}`.
  - `TestOnEventBudgetReached`: `EEPROMWritesPerDay: 1`, module ACKs; send `SetPower(3)` then `SetPower(4)`; expect one `Event{Kind: EventBudgetReached, Cmd: "power(4)"}`.
- [ ] **Step 2:** `go test ./internal/stove/` → FAIL (undefined).
- [ ] **Step 3:** Implement the helpers next to `phaseOf`, the types, and `cfg.OnEvent` calls at the budget-drop and write-give-up sites (only when `pending.cmd != nil`). Read timeouts emit nothing.
- [ ] **Step 4:** `go test -race ./internal/stove/` → PASS.
- [ ] **Step 5:** Commit `feat(stove): code helpers and session events for notifications`.

### Task 2: Gotify client and async sender

**Files:**
- Create: `internal/notify/notify.go` (types, Gotify), `internal/notify/sender.go`
- Test: `internal/notify/gotify_test.go`, `internal/notify/sender_test.go`

**Interfaces:**
- Produces:
  - `type Message struct { Title, Body string; Priority int }`
  - `type Notifier interface { Send(ctx context.Context, m Message) error }`
  - `type Gotify struct { URL, Token string; Client *http.Client }` (nil Client = 10 s timeout client); `func (g *Gotify) Send(ctx context.Context, m Message) error`: POST `<URL without trailing slash>/message`, JSON `{"title","message","priority"}`, header `X-Gotify-Key`; non-2xx → error with status code only.
  - `func NewSender(n Notifier, queue int, backoff []time.Duration) *Sender`; `(*Sender).Notify(m Message)` never blocks, drops the oldest when full (logs title only); `(*Sender).Run(ctx context.Context)` delivers in order, retries `len(backoff)` times, then logs and moves on.

- [ ] **Step 1: Write failing tests**
  - `TestGotifySend`: httptest server asserts method POST, path `/message`, header `X-Gotify-Key: tok`, JSON body title/message/priority equal to the sent `Message{"T","B",8}`.
  - `TestGotifyURLPathAndNoTokenLeak`: URL `srv.URL+"/gotify/"` → path `/gotify/message`; server returns 401 → `err != nil` and `!strings.Contains(err.Error(), "tok")`.
  - `TestSenderRetries`: notifier fails twice then succeeds, backoff `{1ms,1ms,1ms}` → delivered once, 3 attempts.
  - `TestSenderNeverBlocks`: notifier blocks forever; queue 2; 100 `Notify` calls return within 100 ms total; after unblocking, the last 2 messages are the ones delivered.
- [ ] **Step 2:** `go test ./internal/notify/` → FAIL.
- [ ] **Step 3:** Implement. Queue as a mutex-guarded slice plus a 1-buffered wake channel (simplest drop-oldest).
- [ ] **Step 4:** `go test -race ./internal/notify/` → PASS.
- [ ] **Step 5:** Commit `feat(notify): Gotify client and non-blocking sender`.

### Task 3: Detector

**Files:**
- Create: `internal/notify/detector.go`, `internal/notify/texts.go`
- Test: `internal/notify/detector_test.go`

**Interfaces:**
- Consumes: Task 1 helpers and `stove.Event`; `stove.State`, `stove.Language`, `stove.StateText`.
- Produces:
  - `type Family string`: `FamilyUnreachable = "unreachable"`, `FamilyFault = "fault"`, `FamilyCommand = "command"`, `FamilyLifecycle = "lifecycle"`
  - `func ParseFamilies(s string) (map[Family]bool, error)` ("" → all four; trims spaces; unknown → error naming it)
  - `type DetectorConfig struct { DeviceName string; Lang stove.Language; Enabled map[Family]bool; UnreachableAfter time.Duration }`
  - `func NewDetector(cfg DetectorConfig, start time.Time) *Detector` (start counts as the last reading, so "never connected" alerts after `UnreachableAfter`)
  - methods, each returning `[]Message` (not goroutine-safe; Task 4 locks): `OnState(s stove.State, now time.Time)`, `OnEvent(e stove.Event, now time.Time)`, `OnMQTT(connected bool, now time.Time)`, `Tick(now time.Time)`, `ResetBaseline()`

Rules (spec, "Events"): baseline on the first `OnState` after start/`ResetBaseline` (updates last-reading time, may send "back", no fault/lifecycle). Ignition entered from Off sets `fromOff`; from any other code clears it. 1–6 → 7 with `fromOff` = lit. 1–6 → 0 = fault (or "off" if the fault family is disabled). Other → 0 = off. Entry into an unknown code = fault (once per entry). Budget event: once per local calendar day. Disabled families produce nothing. Titles `"<DeviceName>: <short>"`; bodies include the state text, room and setpoint where known. French and English strings live in `texts.go`.

- [ ] **Step 1: Write failing tests** (table helpers feeding code sequences; `States(codes...)` builds `stove.State` with `Text` from `StateText`)
  - `TestParseFamilies`: "" → 4; `"fault, lifecycle"` → 2; `"faults"` → error containing `faults`.
  - `TestBaselineIsSilent`: first state 7, then 7 → no messages.
  - `TestLitFromOff`: 0,1,3,6,7 → one lifecycle message, priority 2; then 7,11,1,7 → none (relight).
  - `TestOff`: 7,0 → one lifecycle message (off).
  - `TestIgnitionFailure`: 0,2,5,0 → one fault message, priority 8, no "off"; with fault disabled → one lifecycle "off".
  - `TestUnknownCode`: 7,42,42,7,42 → two fault messages mentioning `42`.
  - `TestReconnectMidIgnition`: 0,3, `ResetBaseline`, 4,7 → no messages.
  - `TestUnreachableOncePerOutage`: state at t0; `Tick(t0+4m)` none; `Tick(t0+5m)` one (priority 8); `Tick(t0+9m)` none; state at t0+10m → one "back" (priority 5); `Tick(t0+11m)` none.
  - `TestNeverConnected`: `NewDetector(start)`, `Tick(start+5m)` → one unreachable.
  - `TestMQTTBlipIsSilent`: `OnMQTT(false,t0)`, `OnMQTT(true,t0+2m)`, `Tick(t0+6m)` → none. And lost at t0, `Tick(t0+5m)` → one; `OnMQTT(true)` → one back.
  - `TestCommandEvents`: `EventWriteGaveUp` → one, priority 5, body contains `setpoint(20)`; two `EventBudgetReached` same day → one; next day → one more.
  - `TestDisabledFamilies`: `Enabled` only lifecycle → unreachable/fault/command inputs yield nothing.
  - `TestFrenchTexts`: `Lang: French` → a lit message title contains `allumé` (exact French copy is the builder's choice, but must be French).
- [ ] **Step 2:** `go test ./internal/notify/` → FAIL.
- [ ] **Step 3:** Implement `Detector` and `texts.go`.
- [ ] **Step 4:** `go test -race ./internal/notify/` → PASS.
- [ ] **Step 5:** Commit `feat(notify): event detector (unreachable, fault, command, lifecycle)`.

### Task 4: Service, configuration and wiring

**Files:**
- Create: `internal/notify/service.go`, `internal/notify/service_test.go`
- Modify: `cmd/jollymec-bridge/main.go` (config ~L29–75; MQTT handlers ~L120–144; `onState` ~L148; `stove.Config` ~L193; accept loop ~L213), `cmd/jollymec-bridge/main_test.go`

**Interfaces:**
- Consumes: Tasks 1–3.
- Produces: `func NewService(d *Detector, s *Sender) *Service`; nil-receiver-safe methods `OnState(stove.State)`, `OnEvent(stove.Event)`, `OnMQTT(connected bool)`, `ResetBaseline()`, `Run(ctx context.Context)` (runs the sender, calls `Tick` every 30 s). Each locks a mutex, calls the detector with `time.Now()`, hands messages to `Sender.Notify`.

- [ ] **Step 1: Write failing tests**
  - `TestNilServiceIsNoop`: `var s *Service`; all methods callable, no panic; `Run` returns when ctx is cancelled.
  - `TestServiceDelivers`: real Detector + Sender with a recording notifier; `OnState(0)`, `OnState(3)`, `OnState(7)` → recorder receives one message within 1 s.
  - main_test: `TestLoadConfigGotify`: both set → `cfg.gotifyURL` set, events = 4, after = 5m; `NOTIFY_EVENTS=fault` → 1 family; only `GOTIFY_URL` → error containing `GOTIFY_TOKEN`; only token → error containing `GOTIFY_URL`; `GOTIFY_URL=ftp://x` → error; `NOTIFY_UNREACHABLE_AFTER=30s` → error; `NOTIFY_EVENTS=nope` → error. Add the new keys to `setEnv`'s reset list.
- [ ] **Step 2:** `go test ./...` → FAIL.
- [ ] **Step 3:** Implement `service.go`; extend `config` (`gotifyURL`, `gotifyToken`, `notifyEvents map[notify.Family]bool`, `unreachableAfter`) and `loadConfig`; in `main` build the service only when Gotify is configured (log `notifications enabled url=<url> events=<list>`, never the token), start `Run`, call `OnMQTT(true)` in the connect handler, `OnMQTT(false)` in the lost handler, `OnState` in `onState`, `ResetBaseline` on each accepted module connection, and set `scfg.OnEvent = svc.OnEvent`.
- [ ] **Step 4:** `go vet ./... && go test -race ./...` → PASS.
- [ ] **Step 5: Manual check** with a throwaway Gotify: `docker run -d --rm --name gotify-test -p 18080:80 gotify/server`, create an app (`curl -su admin:admin -X POST localhost:18080/application -H 'Content-Type: application/json' -d '{"name":"test"}'` → token), run the bridge with `GOTIFY_URL=http://localhost:18080`, that token, `NOTIFY_UNREACHABLE_AFTER=1m`, a local mosquitto and no module → after ~1 min `curl -su admin:admin localhost:18080/message` lists one "unreachable" message. Stop both containers.
- [ ] **Step 6:** Commit `feat: optional Gotify notifications`.

### Task 5: Documentation

**Files:**
- Modify: `README.md` (Configuration table; new "Notifications (Gotify)" section listing the four families, triggers and priorities from the spec), `docker-compose.yml` (commented `GOTIFY_URL`, `GOTIFY_TOKEN`, `NOTIFY_EVENTS`, `NOTIFY_UNREACHABLE_AFTER` lines; token via `${GOTIFY_TOKEN}`)

- [ ] **Step 1:** Write the sections; wording must match the spec's event table and defaults.
- [ ] **Step 2:** `docker compose -f docker-compose.yml config >/dev/null` with `MQTT_USER=x MQTT_PASSWORD=x` → exit 0.
- [ ] **Step 3:** Commit `docs: Gotify notifications`.
