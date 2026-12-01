# Pellet level estimate — design

## Why
On 2026-12-01 the stove started on its own with an empty hopper, ran out of
pellets during ignition (alarm 12), failed to ignite (alarm 13) and needed a
brazier clean-out and LOAD PELLET before restarting. The owner wants to be
warned **before** the hopper runs out, whenever that happens, without relying
on Home Assistant (same principle as the Gotify notifications).

## Goals
- Estimate the pellets left in the hopper from what the bridge already sees
  (state code and power level every poll) and the stove's consumption figures.
- Show it in HA, with buttons to record a refill.
- Warn through Gotify when the level gets low, then again when nearly empty.
- Count burning hours and remind the owner of the manufacturer's service
  interval ("Ordinary Service" every 100 h).

## Non-goals
- Measuring the real level (no sensor exists), learning or auto-calibrating
  the consumption, predicting refill dates.
- Writing anything to the stove: this feature never sends a stove command.

## Anti-goals
- Alert spam: each alert fires once per hopper (re-armed by a refill).
- A confident-looking number that is wrong after a restart: when the level is
  not known, HA shows *unknown* and no alert fires, rather than guessing.
- Breaking the read-only, stateless container or requiring a volume.

## Constraints
- Container is read-only and stateless (no volume).
- Public project: every stove-specific figure is configurable; defaults are the
  Botero 2 8 kW (owner's stove).
- Messages and entity names follow `STOVE_LANGUAGE` (en/fr).
- Standard library + the existing paho client only.

## Approaches (chosen: A)
- **A. In the bridge, state saved as a retained MQTT message.** The bridge
  integrates consumption, exposes entities through MQTT discovery, raises the
  alerts with the existing Gotify notifier. Chosen: alerts independent of HA,
  container stays stateless, the feature ships to every user.
- B. In Home Assistant (templates, utility_meter, automations): no bridge code,
  but the alert would depend on HA and the logic would live in one user's HA
  config. Rejected.
- C. In the bridge, state in a file on a Docker volume: breaks the read-only
  container and adds a mandatory volume for everyone, no gain over A. Rejected.

## Decided with the owner
- Refills: usually **to the top** (button "Hopper full" → level = capacity);
  when the hopper was empty, **one 15 kg bag** (button "+1 bag" → level + bag,
  capped at capacity).
- Alert **whenever the level is low**, at any time of day.
- Two thresholds (proposed by me, accepted with approach A): **low** at 5 kg
  (priority 5), **nearly empty** at 2 kg (priority 8, rings at night).

## Consumption model
Rate in kg/h by state code (`p` = power level 1–5, linear between the
manual's two figures, which are all it gives):

| State | Rate |
|---|---|
| 7, 8 (running, cleaning while running) | `min + (max − min) × (p − 1) / 4` |
| 10 (ECO, before stand-by) | `min` (reduced output) |
| 1–6 (ignition, includes pellet pre-load) | `min` |
| 0, 9, 11, 12, 13, unknown | 0 |

Between two readings, the bridge integrates the **previous** reading's rate
over the elapsed time. A gap longer than **15 min** (bridge or stove
unreachable) is not integrated, because the state during the gap is unknown;
a log line says how much time was skipped. *(My call: under-estimating
consumption after a long gap is the lesser evil, and any refill resets it.)*

Burning hours: time spent in codes 6, 7, 8, 10, same gap rule.

**Alarm 12 ("out of pellets") snaps the level to 0** *(decided with the
owner)*: the stove itself reports an empty hopper, so the estimate follows,
whatever it was. The low and nearly-empty alerts are marked as already sent
(no duplicate of the alarm notification, which already says to refill); the
next refill re-arms them. A level that was unknown also becomes 0.

## Configuration (environment, defaults = Botero 2 8 kW)
| Variable | Default | Meaning |
|---|---|---|
| `PELLET_HOPPER_KG` | `18` | hopper capacity; `0` disables the whole feature |
| `PELLET_BAG_KG` | `15` | weight added by the "+1 bag" button |
| `PELLET_KG_PER_HOUR_MIN` | `0.62` | consumption at power 1 / reduced output |
| `PELLET_KG_PER_HOUR_MAX` | `1.88` | consumption at power 5 |
| `PELLET_LOW_KG` | `5` | "pellets low" threshold |
| `PELLET_CRITICAL_KG` | `2` | "nearly empty" threshold (must be < low) |
| `SERVICE_INTERVAL_HOURS` | `100` | burning hours between services; `0` disables |

Invalid values (negative, min > max, critical ≥ low, bag > hopper) are config
errors at start-up.

## Home Assistant entities (MQTT discovery, same device)
| Entity | Type | Notes |
|---|---|---|
| Pellets left / Pellets restants | `number`, kg, 0…capacity, step 0.5, box | shows the estimate; **setting it corrects the estimate** (e.g. after a look in the hopper). *unknown* until first set or refill |
| Hours left / Autonomie | `sensor`, h | level ÷ current rate; *unknown* when not burning |
| Hopper full / Trémie pleine | `button` | level = capacity |
| +1 bag / +1 sac | `button` | level = min(level + bag, capacity); from unknown, level = bag |
| Burning hours since service / Heures depuis entretien | `sensor`, h, diagnostic | |
| Service done / Entretien fait | `button`, diagnostic | resets the service counter |

The *number* is my call (instead of a read-only sensor): it lets the owner
correct a drift without a new button. Commands arrive on
`jollymec/<id>/set/pellets` (`full`, `bag`, or a number) and
`jollymec/<id>/set/service` (`done`).

## Persistence
- Retained topic `jollymec/<id>/pellets`: JSON `{"level_kg": …|null,
  "service_hours": …, "updated": RFC3339}`. Published when the level changes
  by ≥ 0.1 kg, on every button/correction, and at least every 5 min while
  burning.
- **Never overwrite before restoring** *(my call, raised by the builder
  check)*: after start, the tracker is "not restored" and publishes nothing to
  the retained topic. It becomes restored when (a) the retained message
  arrives, at any time, even long after start (the broker may come up after
  the bridge), or (b) the owner presses a refill/service button or corrects the
  level, which is newer than any saved state and wins; a retained message
  arriving after that is ignored. Consumption integrated while "not restored"
  is kept and subtracted from the restored level, so a late restore loses
  nothing. Until restored, HA shows the level as unknown and no pellet alert
  fires. A broker with no retained message at all → unknown level and 0
  service hours until the first button press.
- If the broker loses retained data, the level is unknown until the next
  refill or correction (stated in the README).

## Notifications (new family `pellets`, enabled by default)
| Trigger | Priority | Message (fr example) |
|---|---|---|
| level crosses below `PELLET_LOW_KG` | 5 | "Poêle : pellets bas — ≈ 5 kg restants (≈ 4 h à puissance 3). Remplir la trémie." |
| level crosses below `PELLET_CRITICAL_KG` | 8 | "Poêle : pellets presque vides — ≈ 2 kg restants. Remplir avant l'arrêt (sinon alarme et nettoyage du brasier)." |
| service hours reach `SERVICE_INTERVAL_HOURS` | 5 | "Poêle : entretien ordinaire — 100 h de fonctionnement. Nettoyage selon le manuel, puis « Entretien fait »." |

Each fires once; a refill or correction above the threshold re-arms it.
`NOTIFY_EVENTS` gains `pellets` (low, nearly empty, service), included in
the default. Messages say the level is an estimate.

## Shape of the code (builder's latitude on names)
- `internal/pellets`: pure tracker (injected clock) — integrate, refill, add
  bag, correct, service reset, threshold crossings; JSON (un)marshal of the
  saved state.
- `internal/ha`: discovery for the new entities and parsing of the new
  command topics.
- `internal/notify`: texts and the `pellets` family.
- `cmd/jollymec-bridge`: config, restore at start, publish, wiring.
- README (config table, entities, notifications), example dashboard,
  `docs/protocol.md` data unchanged.

## Left to the builder
Exact entity ids beyond the naming pattern, message wording, rounding of the
displayed values, internal type names.
