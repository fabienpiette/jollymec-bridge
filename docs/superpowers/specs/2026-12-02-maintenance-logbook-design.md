# Maintenance logbook — design

## Why
The stove has a history the owner wants to keep in one place: services,
refills and alarms the bridge already sees, but also repairs, parts bought and
replaced, technician visits and their invoices. Today that history is
nowhere: the bridge keeps a single `service_hours` counter that "Service
done" resets, and paper invoices get lost. The logbook serves everything at
once: memory ("when did we change the igniter?"), proof (chimney sweep and
annual service for the insurer), patterns (how long a part lasts, what the
stove costs per year) and foresight (what maintenance is coming).

Users: the owner and his wife, on phone and PC, at home.

## Goals
- A separate, optional Go app, `jollymec-logbook`, deployed next to the bridge
  (same compose file), that works without any other service.
- A timeline of maintenance entries, manual and automatic.
- Automatic entries from what the bridge publishes on MQTT: services,
  refills, alarms, a daily summary.
- Structured parts: a catalog of parts, and installations of each part in the
  stove, with lifespan in calendar time **and burning hours**.
- Costs per entry and per installation, totals per year, per part, per type.
- Attachments (invoice PDFs, photos taken with the phone camera).
- Wear-based reminders: recurring tasks due by burning hours, by calendar, or
  whichever comes first, notified through Gotify.
- A modern, simple UI, phone-first, French and English.

## Non-goals (first version)
- Integration with Paperless-ngx, Homebox or other apps (later, maybe).
- Built-in user accounts or login (see Access).
- Several stoves in one logbook. *(My call: one bridge = one stove = one
  logbook; the data model keeps a stove id column so it can grow.)*
- Spare parts stock / inventory counts, reorder automation.
- Offline mode, native apps, PDF export.
- Writing to the stove. The logbook's only MQTT publish is `set/service done`.

## Anti-goals
- A log drowned in noise: the stove cleans its brazier several times a day;
  that is not a logbook entry.
- Notification spam: each reminder warns at most twice per cycle (coming up,
  due), never again on restart.
- Losing data: the database and files are the only state, on one volume; a
  crash, a restart or an upgrade never loses an entry, and a backup is one
  folder copy.
- Making the bridge depend on the logbook: the bridge works the same with or
  without it.

## Constraints
- Public project (MIT): every stove-specific value is configurable or
  editable in the UI; defaults are the Botero 2.
- Multi-arch image (amd64, arm64, arm/v7), cross-compiled with
  `CGO_ENABLED=0`, `FROM scratch`, non-root, read-only root filesystem with
  one writable volume.
- Same repo and module as the bridge, released together (same tag).
- Standard library first. Allowed new dependencies: a pure-Go SQLite driver
  and htmx (vendored as a static file). Nothing that needs Node or CGO.
- Labels follow `STOVE_LANGUAGE` (`en` | `fr`), like the bridge.

## Approaches (chosen: 1)
1. **Server-rendered Go pages + htmx** — `html/template`, htmx for partial
   updates (inline forms, filters, uploads), one hand-written stylesheet; all
   embedded with `embed`. No JS toolchain, small image, HTML testable with
   `go test`. Weaker for very app-like interactions, which a logbook does not
   need. **Chosen by the owner.**
2. Go JSON API + single-page app (Svelte/Vue): most app-like, API ready for
   integrations, but a Node toolchain in CI and Docker, JS dependency churn,
   two codebases. Rejected: too heavy for a household tool.
3. Like 1 with `templ` + Alpine.js: compile-checked templates, but a code
   generator in the build for gains that matter on large UIs. Rejected.

Where it lives (decided with the owner): a **separate app**, not inside the
bridge, optional, deployed in the same compose file. No external integrations
in the first version: everything handled internally.

## Decided with the owner
- Separate optional Go app next to the bridge; no Paperless/Homebox in v1.
- Track automatic events, manual maintenance, repairs, parts, invoices.
- **Structured parts** (catalog + installations), not free text.
- **Wear-based reminders**.
- Users: owner and wife, phone and PC. **No built-in login (option A)**: LAN,
  optionally behind the owner's reverse proxy with Pocket ID; the proxy's user
  header, when present, records who added an entry.
- UI built with approach 1.
- Yearly technician tasks: **once per heating season, before a deadline**
  (option B), not "12 months after the last visit". Deadline 1 October is my
  default, editable per task.

## Architecture
```
stove ── WiFiMi ── TCP 1857 ── jollymec-bridge ── MQTT broker ── Home Assistant
                                     │                 │
                                     │ (+ counters    │ subscribe: state, counters, pellets,
                                     │   topic)        │ set/pellets, set/service
                                     │                 │ publish:   set/service done
                                     │           jollymec-logbook ── HTTP :8080 ── browsers
                                     │                 │
                                     │           /data: logbook.db + files/
                                     └── Gotify ◄──────┘ (reminders)
```

- Binary `cmd/jollymec-logbook`, packages under `internal/logbook/…`
  *(builder decides the split; suggested: `store` (SQLite, migrations),
  `ingest` (MQTT → events), `reminders`, `web` (handlers, templates, assets))*.
- Reuses `internal/stove` for state code labels and `ParseLanguage`, and
  `internal/notify`'s Gotify client *(builder: extract the sender if it is
  too bound to the bridge's detector)*.
- Own image `ghcr.io/fabienpiette/jollymec-logbook`, built by the same release
  workflow from the same tag. *(My call: a second Dockerfile target or a
  build arg; builder decides.)*

## Bridge change: a total burning-hours counter
The logbook needs a burning-hours clock that never resets and does not miss
hours while the logbook is down. The bridge is the only process always
connected to the stove, and already integrates burning hours (codes 6, 7, 8,
10, gap rule 15 min) for the service reminder.

**My call (after the builder check):** the bridge publishes a new retained
topic `jollymec/<id>/counters`, independent of the pellet estimate (the
`pellets` topic only exists when `PELLET_HOPPER_KG > 0`):

```json
{"burn_hours_total": 1234.56, "kg_total": 987.6, "bag_kg": 15, "updated": "RFC3339"}
```

- `burn_hours_total`: burning hours (codes 6, 7, 8, 10, gap rule 15 min, the
  same integration as today), monotonic, never reset by any button.
- `kg_total`: estimated pellets burnt, from the same consumption model as the
  pellet estimate (rates `PELLET_KG_PER_HOUR_MIN`/`MAX` have defaults even
  when the hopper estimate is off), monotonic. Not affected by refills or
  level corrections.
- `bag_kg`: `PELLET_BAG_KG`, so the logbook can title "+1 bag (15 kg)" without
  duplicating the bridge's configuration.
- Restore: like the pellet state, the counters are restored from their own
  retained message before anything is published, and hours burnt before the
  restore are kept aside and added afterwards. **First start after the
  upgrade** (no `counters` message yet): wait for the retained-message window
  as today, then start `burn_hours_total` from the current `service_hours`
  (the best figure available; 0 if the pellet state is absent too) and
  `kg_total` from 0, and publish.
- Published on the same cadence as the pellet state (on change ≥ 0.01 h or
  every 5 min) and on restore.

The logbook reads `counters`. When absent (older bridge), it integrates hours
itself from the `state` topic with the same rule, has no kg figures, and says
so on the settings page.

**Ordinary-service task seeding:** on first start, if the bridge's `pellets`
payload has `service_hours`, the builtin ordinary-service task's
`last_done_hours` is set to `burn_hours_total − service_hours`, so the task
and HA's "Hours since service" agree from day one.

*(Open for later: the Micronova board probably has its own hours counter in
memory, address unknown; not needed.)*

## Data model (SQLite)
All timestamps UTC, shown in `TZ`. Money as integer cents, one currency
(`CURRENCY`, default `EUR`). Hours as REAL burning hours from the counter.

- **entry** — one event on the timeline.
  `id, at, type, title, notes, cost_cents (nullable), by (nullable),
  source ('manual'|'auto'), burn_hours_at (nullable), created_at, updated_at,
  deleted_at`.
  `type`: `service`, `cleaning`, `repair`, `technician`, `chimney_sweep`,
  `refill`, `alarm`, `summary`, `note`. *(My call; labels translated.)*
  Auto entries are editable (notes, cost, attachments) but not deletable
  from the UI, only hideable *(my call: the log is evidence)*.
- **part** — catalog. `id, name, reference, manufacturer, supplier,
  supplier_url, usual_price_cents, notes, photo_attachment_id, archived`.
- **installation** — one physical piece of a part in the stove.
  `id, part_id, installed_at, removed_at (nullable), installed_hours,
  removed_hours (nullable), price_cents, supplier, removal_reason, notes,
  install_entry_id, removal_entry_id`.
  Lifespan = removed − installed (days and burning hours; "so far" while in
  place). Installing a new piece of a part with one in place proposes to
  remove the old one in the same form.
- **task** — recurring reminder. `id, name, notes, every_hours (nullable),
  every_days (nullable), heating_days_only (bool), season_deadline
  (nullable, `MM-DD`: once per heating season before this date, see
  Reminders), part_id (nullable), last_done_at, last_done_hours, warn_ratio (default 0.1),
  enabled, builtin_key (nullable)`. At least one trigger. Due when any
  trigger is reached (whichever comes first). Linked to a part, installing a
  new piece of that part counts as doing the task.
- **task_done** — `task_id, entry_id` (doing a task logs an entry; the task
  history is these entries).
- **attachment** — `id, owner_kind ('entry'|'part'|'installation'), owner_id,
  filename, mime, size, sha256, stored_name, created_at`. Files in
  `/data/files/<sha256[:2]>/<sha256>`; served with the original filename.
  Allowed: images (JPEG, PNG, WebP, HEIC), PDF. Max 20 MB each
  *(`MAX_UPLOAD_MB`)*. Images are stored as uploaded *(my call: no resize in
  v1; thumbnails are the browser scaling them)*.
- **kv** — ingest checkpoints (last state code, last pellet level, last
  `burn_hours_total`, last summary day, reminder notification state).

Migrations: numbered SQL files embedded in the binary, applied at start in a
transaction; `schema_version` in `kv`. Soft delete (`deleted_at`) for entries,
parts archived not deleted, so links never dangle.

## Automatic entries (MQTT ingest)
Subscribes to `jollymec/<id>/state`, `jollymec/<id>/counters`, `jollymec/<id>/pellets`,
`jollymec/<id>/set/pellets`, `jollymec/<id>/set/service`,
`jollymec/bridge/status`. `MODULE_ID` as for the bridge.

| Trigger | Entry |
|---|---|
| `set/pellets` `full` / `bag` / a number | `refill` "Hopper filled" / "+1 bag (15 kg)" / "Level set to N kg" |
| `set/service done` (from HA, not its own echo) | `service` "Ordinary service", marks the builtin ordinary-service task done |
| state code changes **into** an alarm code (12, 13, and any code the bridge labels as alarm) | `alarm` with the bridge's label and advice |
| alarm cleared (code leaves the alarm) | appended to the same entry's notes with the time, not a new entry |
| local midnight, if the stove burned that day | `summary`: burning hours, estimated kg (`kg_total` difference; omitted with an older bridge), alarms count *(my call; one per day, collapsed in the timeline by default)* |

Not logged: cleaning cycles (codes 8, 9), ignition, stand-by, on/off,
setpoint and power changes (HA's history has them).

Retained messages are redelivered on (re)connect: the ingest compares with
the checkpoint in `kv` and only logs real transitions, so a restart does not
duplicate an alarm or a refill. `set/*` messages are not retained, so a
refill pressed while the logbook is down is missed *(accepted: the user can
add it by hand; the timeline shows "logbook offline from … to …" gaps,
detected from `burn_hours_total` jumps or downtime > 15 min — builder
decides which is simplest)*.

**Loop guard for `set/service`.** When the user marks the ordinary-service
task done in the UI, the logbook writes the entry, then publishes
`set/service done` (QoS 1, not retained) and remembers it for 10 s; a
`set/service done` received in that window is its own echo and ignored.

## Reminders
- Due computation: `hours_due = last_done_hours + every_hours`,
  `date_due = last_done_at + every_days`; due = first reached. Never done →
  counted from the logbook's first run (start of history) *(my call; the user
  can set "last done" when creating the task)*.
- **Seasonal tasks (decided with the owner: once per heating season, before
  a deadline).** A task with `season_deadline` (`MM-DD`, default `10-01`
  for the starter tasks, editable per task) must be done once per season.
  The current season's window runs from the previous deadline (exclusive) to
  the next deadline (inclusive). The task is `ok` if it was done inside the
  window, `soon` from 30 days before the deadline, `due` after it until done.
  A visit in August counts for the deadline of 1 October of the same year; a
  first start in December with no history shows the task `due` (no record of
  a visit this season) and the user can set "last done" to clear it. These
  tasks ignore `every_*` and heating days.
  **Late visits (confirmed by the owner, 2026-12-07):** a visit in the
  6 months after a deadline D, that is in (D, D + 6 months], is a late
  visit for D: it clears the task for the winter that D opened, not for the
  next deadline. A visit later than D + 6 months counts for the next
  deadline. A second visit in a season already covered changes nothing.
- States: `ok`, `soon` (within `warn_ratio` of the interval; 30 days for
  seasonal tasks), `due`, `overdue` (builder may drop if not useful).
- Checked every 10 min and on each `burn_hours_total` change.
- Gotify (`GOTIFY_URL`, `GOTIFY_TOKEN`, same as the bridge, optional): one
  message on `soon` (priority 4), one on `due` (priority 6). Sent-state stored
  per task cycle in `kv`, reset when the task is done. Without Gotify the
  reminders only show in the UI.
- When both apps run, the README tells the user to set
  `SERVICE_INTERVAL_HOURS=0` on the bridge to avoid a double alert.

### Starter tasks (Botero 2 manual, §08.6 and §08.7 chart)
Created on first start, flagged `builtin_key`, editable, deletable, can be
disabled. Daily user tasks (brazier/firebox, ash pan, glass) are **not**
created: daily reminders would be spam *(my call; listed in the task page's
"Suggested" section to add if wanted)*.

| Task | Trigger | By |
|---|---|---|
| Ordinary service ("Ordinary Service" message) | every 100 h | user; synced with bridge `set/service` |
| Stove body cleaning + flame-breaker | every 7 days *(only while the stove burned in that week — builder: simplest is every 7 days of burning-day count, or calendar)* | user |
| Fume inspection cleaning | every 30 days | user |
| Pellet tank cleaning | every 30 days (manual: also every 500–1000 kg burnt) | user |
| Door gasket check | every 30 days ("periodically") | user |
| Annual technician service (flue, fume pass, fans, igniter, gaskets, safety devices, glass, gear motor; obligatory yearly) | once per season, before 1 October | technician |
| Chimney sweep (flue) | once per season, before 1 October | technician |

The weekly/monthly calendar triggers should not fire in summer when the
stove is off. **My call:** calendar tasks of the user kind count only days
on which the stove burned (≥ 1 h); seasonal technician tasks use the real
calendar. Shown on the task form as "count only heating days".

## UI
Phone-first, responsive; on PC the same pages use the width (timeline +
side panel, cost tables). French and English. Installable as a PWA
(manifest + icon; no service worker caching beyond what install needs).
No login; header `Remote-User` (name configurable: `USER_HEADER`, empty to
disable) fills `entry.by` and is shown as "added by …".

Pages:
- **Journal (home)**: due/soon reminders on top; timeline, newest first,
  infinite scroll or "more"; filters by type, year, part; text search over
  title/notes; `+` button opens "add entry".
- **Entry form**: type, date/time (default now), title, notes, cost, photos
  (camera on phone via `<input type=file accept="image/*,application/pdf"
  capture>` without forcing camera), linked part installations (install /
  remove a part in the same form), tasks it completes.
- **Entry page**: details, attachments with previews, links to parts/tasks.
- **Parts**: list with "in place since" and current age (days, hours);
  part page: info, installation history with lifespans and costs, average
  lifespan, "install new piece".
- **Tasks**: list by state (due, soon, ok), each with progress bar
  (hours and/or days); task page: settings, history; "mark done" (one tap,
  optional note/cost).
- **Costs**: totals per year, per type, per part; table, plus a simple bar
  per year *(SVG rendered server-side; no chart library)*.
- **Settings/info**: MQTT and Gotify status, hours source (bridge counter or
  local), data path and size, version.

```
┌─────────────────────────────┐
│ Poêle · Carnet        [+]   │
│ ⚠ Joint de porte — dû dans  │
│   45 h                      │
│ ─────────────────────────── │
│ 02/12  🔧 Entretien 100 h   │
│ 30/11  ⛽ Trémie pleine      │
│ 29/11  🚨 Alarme 12 (pellets)│
│ 14/11  🔩 Allumeur remplacé  │
│        38 € · 📎 facture     │
│ ─────────────────────────── │
│ [Journal] [Pièces] [Tâches] │
└─────────────────────────────┘
```

Look: clean, light and dark (system preference), system font stack, large
touch targets, no external CDN (everything embedded, works without internet).
The builder decides the visual details.

## Configuration (environment)
| Variable | Default | |
|---|---|---|
| `MODULE_ID` | required | same as the bridge |
| `MQTT_URL`, `MQTT_USER`, `MQTT_PASSWORD` | required URL | same broker as the bridge |
| `LISTEN` | `:8080` | HTTP address |
| `DATA_DIR` | `/data` | database + files |
| `STOVE_LANGUAGE` | `en` | `en` \| `fr` |
| `TZ` | container | day boundaries, display |
| `CURRENCY` | `EUR` | display only |
| `USER_HEADER` | `Remote-User` | empty disables |
| `MAX_UPLOAD_MB` | `20` | per file |
| `GOTIFY_URL`, `GOTIFY_TOKEN` | unset | reminders off when unset |
| `BASE_PATH` | `/` | when served under a sub-path by a proxy |

Compose: a second, commented-out service in `docker-compose.yml` with a
named volume on `/data`, `read_only: true`, `cap_drop: [ALL]`,
`no-new-privileges`, `mem_limit: 64m` *(builder adjusts after measuring)*.
Image runs as 65532: the README shows how to make the volume writable.

## Security
- No auth by design; the README says so plainly and shows Caddy + forward
  auth. Default bind is all interfaces inside the container; the compose
  example publishes the port to the LAN only.
- CSRF: no cookies, but still require `Origin`/`Sec-Fetch-Site` same-origin
  on every POST *(my call; cheap, stops cross-site form posts from another
  tab)*.
- Uploads: size limit before reading, type sniffed from content
  (`http.DetectContentType` + HEIC magic), stored by hash, never executed;
  served with `Content-Disposition` and `X-Content-Type-Options: nosniff`;
  PDFs inline, everything else as download if not an image.
- Templates auto-escape; strict CSP (self only; htmx works without inline
  script).
- The `Remote-User` header is trusted only for display, never for access.

## Backup
One folder (`/data`). SQLite in WAL mode; the README gives the safe backup:
`sqlite3 logbook.db ".backup …"` or stop the container, plus `files/`.
*(My call: a "Download backup" button in Settings producing a `.tar.gz` of a
consistent DB snapshot + files — builder may defer to v1.1 if large.)*

## Testing
Test-first, like the bridge:
- store: migrations from empty, CRUD, soft delete, lifespan and cost
  queries, attachment dedup by hash.
- ingest: table tests feeding MQTT messages (including retained replays and
  restarts) → expected entries; loop guard; alarm open/close; daily summary
  at midnight in `TZ`, DST days.
- reminders: due computation for hours, days, both, seasonal; heating-days
  counting; notification once per state per cycle; reset on done; part
  installation completing a task.
- web: handler tests with `httptest` (status, key HTML fragments, htmx
  partials), upload limits and type checks, CSRF rejection, i18n labels.
- bridge: `counters` published with the pellet estimate off; monotonic,
  restored, not reset by service or refill, nothing published before
  restore; first start seeded from `service_hours`.
- reminders: seasonal window edges (visit before/after the deadline, first
  start mid-season, deadline on 29 Feb not allowed).
- An end-to-end test with an embedded or test MQTT broker if one is easy in
  pure Go; otherwise ingest tested through its message handler.

## Left to the builder
- Package split, SQLite driver choice among pure-Go ones (expected
  `modernc.org/sqlite`), migration mechanism details.
- Visual design details, icon, exact copy (French and English).
- How the release workflow builds the second image.
- Offline-gap detection method; overdue state; backup button timing.
