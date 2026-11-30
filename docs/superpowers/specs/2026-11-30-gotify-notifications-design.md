# Gotify notifications — design

## Why
The owner wants stove alerts pushed to their existing Gotify instance **without
depending on Home Assistant**: when HA or the MQTT broker is down, the bridge is
the only component that still knows what the stove is doing. The feature is
**optional**: with no Gotify configured, the bridge behaves exactly as today.

## Goals / non-goals / anti-goals
- Goals: push the four event families below to one Gotify application; usable
  by any public user (generic config, English/French messages).
- Non-goals: other services (ntfy, Telegram…), configuring notifications from
  HA/MQTT, mapping Micronova alarm codes to names (unknown codes are reported raw).
- Anti-goals: a slow or unreachable Gotify must **never** delay stove control;
  the token must never appear in logs; no notification spam (stand-by cycling,
  restarts, repeated failures).

## Approaches (chosen: A)
- **A. Built-in Gotify client** behind a small `Notifier` interface, standard
  library only. Chosen: does exactly what is needed, no new dependency, the
  interface leaves room for other services later.
- B. shoutrrr library (many services from one URL): broader, but many new
  dependencies for a one-dependency, 6 MB image. Rejected.
- (Publishing events on MQTT for another tool to forward: rejected, it depends
  on the broker, which defeats the purpose.)

## Configuration (environment)
| Variable | Default | Meaning |
|---|---|---|
| `GOTIFY_URL` | – | e.g. `http://gotify.lan:8083`. Empty = notifications off |
| `GOTIFY_TOKEN` | – | Gotify **application** token. Required when `GOTIFY_URL` is set (config error otherwise, and vice versa) |
| `NOTIFY_EVENTS` | `unreachable,fault,command,lifecycle` | comma list; unknown names = config error |
| `NOTIFY_UNREACHABLE_AFTER` | `5m` | delay before "unreachable" alerts (min `1m`) |

Messages use `STOVE_LANGUAGE` (en/fr) and `DEVICE_NAME` in the title.

## Events (decided with the owner: all four, each can be disabled)
| Family | Trigger | Gotify priority |
|---|---|---|
| `unreachable` | no fresh stove reading for `NOTIFY_UNREACHABLE_AFTER` (also when the module never connects after start); "back" on the next reading. *My call:* same for the **MQTT broker** lost that long, "back" on reconnect | 8 / back 5 |
| `fault` | ignition (codes 1–6) ends in Off (0) without reaching Running (7): "failed ignition, or switched off by hand during ignition" (the two can't be told apart). A state code outside the known table: "unknown state code N (probable alarm)", once per entry into that code | 8 |
| `command` | a write still unacknowledged after its retries; the daily EEPROM budget reached (once per day, not per dropped command) | 5 |
| `lifecycle` | **Lit**: Running reached after an ignition that started from Off. **Off**: any state → 0 (unless already reported as a fault). Relights from Stand-by (10/11 → ignition → 7) send nothing | 2 |

The first reading after start (or after a reconnection) is a baseline: it never
produces a lifecycle or fault message by itself.

## Shape of the code
- `internal/notify`: `Notifier` interface; Gotify client (POST `/message`,
  token in the `X-Gotify-Key` header, never in the URL, 10 s timeout); async
  sender with a bounded queue (32, drops oldest with a log line) and 3 retries
  with backoff; a **detector**: pure logic fed with stove states, session
  events and MQTT/availability changes, returning the messages to send.
  Unit-tested with state sequences and an `httptest` Gotify.
- `internal/stove`: `Config.OnEvent` callback (nil-safe) for "write gave up"
  and "EEPROM budget reached"; no blocking work in the callback.
- `cmd/jollymec-bridge`: config parsing and tests, wiring of detector +
  sender, unreachability timer (fed by the existing availability watchdog and
  the MQTT connection handlers).
- README: configuration table, events table. `docker-compose.yml` example:
  commented `GOTIFY_*` lines.

## Left to the builder
Exact message wording, backoff values, internal type names.
