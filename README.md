# jollymec-bridge

Keep controlling a **Jolly Mec** pellet stove over Wi-Fi now that its cloud is
gone, locally, from **Home Assistant**.

Jolly Mec stoves with the Micronova **WiFiMi** Wi-Fi module used to be
controlled through `wifi.jolly-mec.it`, a server that no longer exists. The
module is still alive and keeps calling that address. `jollymec-bridge` answers
in its place on your own network and exposes the stove to Home Assistant over
MQTT. No hardware change, no cloud, no app.

```
stove ──serial── WiFiMi module ──Wi-Fi──▶ wifi.jolly-mec.it
                                            │ local DNS override → your host
                                            ▼ TCP 1857
                                     jollymec-bridge
                                            │ MQTT (discovery)
                                            ▼
                                     Home Assistant
```

> Not affiliated with Jolly Mec or Micronova. It talks to your stove's control
> board using a reverse-engineered protocol: use it at your own risk.

## What you get in Home Assistant

One device, found automatically through MQTT discovery:

| Entity | What |
|---|---|
| Climate | on/off, setpoint 12–26 °C by 0.5 °C, room temperature, heating/idle |
| Power (number) | power level 1–5 |
| State (sensor) | Off, Ignition, Running, Running (cleaning), Shutting down, Stand-by pending, Stand-by, and the alarms Out of pellets, Ignition failure |
| State code (sensor, diagnostic) | raw state code |
| Room temperature (sensor) | °C, with long-term statistics |
| Pellets left (number) | [estimated](#pellet-estimate) kg in the hopper; type a value to correct it |
| Hours left (sensor) | pellets left at the current consumption |
| Hopper full, +1 bag (buttons) | record a refill |
| Hours since service (sensor), Service done (button) | burning hours for the maintenance reminder |

Entities become *unavailable* when the bridge is down or the stove has not
answered for 4 poll intervals.

A ready-made dashboard (built-in cards only: thermostat, power buttons, status,
24 h and 7-day history) is in
[`examples/home-assistant/dashboard.yaml`](examples/home-assistant/dashboard.yaml).
Paste it into a new dashboard's raw configuration editor; its header lists the
entity ids to use with French labels.

## Compatibility

Tested on a **Jolly Mec Botero 2** with a WiFiMi module (firmware `00.22`).
Other Jolly Mec models using the same module speak the same protocol, but their
memory map may differ: check the readings against your stove's display before
sending commands. Reports for other models are welcome.

## Setup

### 1. Find your module's id

The id is the module's Wi-Fi MAC address, as 12 lower-case hex digits (for
example `2c3ae8123456`). Look for it in your router's list of connected devices.
The module's setup network `JollyMec-Wifi_XXXXXX` shows its last 6 digits. If
you are unsure, start the bridge with any value: when the module connects, the
log shows `rejecting module … id=<its id>`.

If the module is not on your Wi-Fi yet, see
[Joining the module to Wi-Fi](docs/protocol.md#joining-the-module-to-wi-fi).

### 2. Redirect the module to the bridge

The module must resolve `wifi.jolly-mec.it` to the host running the bridge. Add
a local DNS override on the DNS server your Wi-Fi clients use:

- **AdGuard Home:** Filters → DNS rewrites → `wifi.jolly-mec.it` → `<bridge IP>`
- **Pi-hole:** Local DNS → DNS Records → `wifi.jolly-mec.it` → `<bridge IP>`
- **dnsmasq / OpenWrt:** `address=/wifi.jolly-mec.it/<bridge IP>`

Check with `dig +short wifi.jolly-mec.it @<your DNS server>`.

### 3. Run the bridge

You need an MQTT broker reachable by Home Assistant (for example the Mosquitto
add-on) and a user for the bridge.

```bash
docker run -d --name jollymec-bridge --restart unless-stopped \
  -p 1857:1857 \
  -e MODULE_ID=2c3ae8123456 \
  -e MQTT_URL=tcp://homeassistant.local:1883 \
  -e MQTT_USER=jollymec -e MQTT_PASSWORD='…' \
  -e TZ=Europe/Paris \
  ghcr.io/fabienpiette/jollymec-bridge:latest
```

Or use [`docker-compose.yml`](docker-compose.yml). The image is about 6 MB,
built for `amd64`, `arm64` and `arm/v7`, and runs as a non-root user.

Within a minute the log should show `mqtt connected`, `module logged in` and a
first `stove state=…` line, and the device appears in Home Assistant
(Settings → Devices & services → MQTT).

### Configuration

| Variable | Default | Description |
|---|---|---|
| `MODULE_ID` | *(required)* | the module's MAC, 12 hex digits; other modules are rejected |
| `MQTT_URL` | *(required)* | e.g. `tcp://homeassistant.local:1883` |
| `MQTT_USER`, `MQTT_PASSWORD` | – | MQTT credentials |
| `STOVE_LANGUAGE` | `en` | `en` or `fr`: entity and state labels (`fr` matches the stove's French display) |
| `DEVICE_NAME` | `Pellet stove` (`Poêle` in French) | Home Assistant device name, also used for the entity ids |
| `POLL_INTERVAL` | `15s` | how often the stove is read (minimum `5s`) |
| `EEPROM_WRITES_PER_DAY` | `20` | cap on setpoint and power changes per day, see below |
| `LISTEN` | `:1857` | listen address for the module |
| `TZ` | UTC | time zone; the EEPROM budget resets at local midnight |
| `GOTIFY_URL`, `GOTIFY_TOKEN` | – | enable [notifications](#notifications-gotify): server URL and an application token |
| `NOTIFY_EVENTS` | all four | comma list of `unreachable`, `fault`, `command`, `lifecycle` |
| `NOTIFY_UNREACHABLE_AFTER` | `5m` | delay before "unreachable" alerts (minimum `1m`) |
| `PELLET_HOPPER_KG` | `18` | hopper capacity; `0` disables the [pellet estimate](#pellet-estimate) |
| `PELLET_BAG_KG` | `15` | weight added by "+1 bag" |
| `PELLET_KG_PER_HOUR_MIN`, `PELLET_KG_PER_HOUR_MAX` | `0.62`, `1.88` | consumption at power 1 and power 5 (your stove's manual, "technical data") |
| `PELLET_LOW_KG`, `PELLET_CRITICAL_KG` | `5`, `2` | "pellets low" and "nearly empty" thresholds |
| `SERVICE_INTERVAL_HOURS` | `100` | burning hours between services; `0` disables the reminder |

### Notifications (Gotify)

Optional, and independent of Home Assistant: the bridge pushes alerts straight
to a [Gotify](https://gotify.net) server, so you are warned even when Home
Assistant or the MQTT broker is down. Create an application in Gotify and set
`GOTIFY_URL` and `GOTIFY_TOKEN`; the token is sent in a header and never logged.

| Event (`NOTIFY_EVENTS`) | When | Priority |
|---|---|---|
| `unreachable` | no reading from the stove for `NOTIFY_UNREACHABLE_AFTER` (also when the module never connects), or the MQTT broker lost that long; a "back" message when it recovers | 8, back 5 |
| `fault` | an alarm: out of pellets (code 12) or ignition failure (13), named in the message with what to do; ignition ended in Off without the stove lighting; a state code outside the known table, probably another alarm | 8 |
| `command` | a command the stove never acknowledged; the daily EEPROM budget reached (once a day) | 5 |
| `lifecycle` | the stove lit after a start from Off; the stove switched off. Relights after stand-by send nothing | 2 |
| `pellets` | estimated pellets below `PELLET_LOW_KG` (5), then below `PELLET_CRITICAL_KG` (8); service interval reached (5) | 5 / 8 / 5 |

Messages follow `STOVE_LANGUAGE` and start with `DEVICE_NAME`. Nothing is sent
for the first reading after a start or a reconnection. A slow or unreachable
Gotify never delays the stove: messages wait in a small queue and are retried.

### Pellet estimate

There is no level sensor in the hopper, so the bridge **estimates** the
pellets left from what it sees every poll: the stove's state and power level.
The defaults are a Jolly Mec Botero 2 8 kW (18 kg hopper, 0.62 kg/h at power 1
to 1.88 kg/h at power 5); set the `PELLET_*` variables from your stove's manual.

- **Counting:** running and brazier cleaning consume at the power level's rate
  (linear between power 1 and 5); ignition and ECO at the power 1 rate; off,
  stand-by, shutdown and alarms consume nothing. A gap of more than 15 min
  between two readings is not counted.
- **Refills:** press *Hopper full* (level = capacity) or *+1 bag* (adds a bag,
  capped at the capacity), or type the level you see. An "out of pellets"
  alarm (code 12) sets the level to 0.
- **Unknown until the first refill:** until then the level shows *unknown* and
  no pellet alert is sent.
- **Saved in MQTT:** the estimate is a retained message on
  `jollymec/<id>/pellets`, so it survives restarts without a volume. After a
  restart the bridge publishes nothing there until it has read it back. If the
  broker loses its retained messages, press a refill button once.
- **Service reminder:** burning hours since *Service done*; an alert at
  `SERVICE_INTERVAL_HOURS` (the Botero 2 shows "Ordinary Service" every 100 h).

### Counters

Independently of the estimate, the bridge keeps lifetime totals that are never
reset: burning hours and kilograms burned (from the same consumption rates), on
the retained topic `jollymec/<id>/counters`. Like the estimate, they are read
back after a restart and nothing is published until then. On a first start
(no saved message after 10 s) the hours start from the hours since the last
service, or 0 when unknown. Kilograms use the consumption rates
(`PELLET_KG_PER_HOUR_*`), also when `PELLET_HOPPER_KG=0`.

It drifts with pellet quality: expect to correct it now and then, and keep a
margin before relying on the last kilos.

## Good to know

- **EEPROM wear.** Setpoint and power are stored in the control board's EEPROM,
  which tolerates a limited number of writes. The bridge skips changes that
  would not change anything and caps them per day (`EEPROM_WRITES_PER_DAY`).
  Turning the stove on and off is unlimited. Avoid automations that move the
  setpoint every few minutes; switch the stove on and off instead.
- **One request at a time.** The module drops a request that arrives while it
  is busy. The bridge serializes polls and commands, waits for each
  acknowledgement and retries.
- **Restarts.** When the bridge restarts, the module reconnects on its own after
  about a minute. Commands sent from Home Assistant meanwhile are queued (up to 8)
  as long as the bridge itself keeps running.

## MQTT topics

`<id>` is the module id.

| Topic | Payload |
|---|---|
| `jollymec/<id>/state` | JSON: `room_temp`, `setpoint`, `power`, `code`, `text`, `hvac_mode`, `hvac_action` (retained) |
| `jollymec/<id>/availability` | `online` / `offline` (retained) |
| `jollymec/bridge/status` | `online` / `offline`, MQTT last will (retained) |
| `jollymec/<id>/set/mode` | `heat` or `off` |
| `jollymec/<id>/set/setpoint` | e.g. `19.5` |
| `jollymec/<id>/set/power` | `1`–`5` |
| `jollymec/<id>/pellets` | JSON: `level_kg` (null = unknown), `hours_left`, `service_hours`, `updated` (retained; also the saved state) |
| `jollymec/<id>/counters` | JSON: `burn_hours_total`, `kg_total` (never reset), `bag_kg`, `updated` (retained; also the saved state) |
| `jollymec/<id>/set/pellets` | `full`, `bag`, or a level in kg |
| `jollymec/<id>/set/service` | `done` |

## Protocol

The module ↔ server protocol, the Botero 2 memory map and the state codes are
documented in [docs/protocol.md](docs/protocol.md).

## Maintenance logbook

`jollymec-logbook` is an optional companion web app that keeps the stove's
maintenance history. It subscribes to the bridge's MQTT topics and records
events automatically, and lets you add your own notes and documents.

What it records:

- **Automatic events** from the bridge: alarms (e.g. out of pellets, ignition
  failure), refills, "service done" actions, and a daily heating summary (burn
  hours and pellets burned, from the `counters` topic).
- **Manual entries** in the journal: service, cleaning, repair, technician
  visit, chimney sweep, refill or a free-form note, with date, notes, who did
  it and an optional cost.
- **Parts**: catalogue of consumables/spares with a reference, expected
  lifetime, stock, and the installations recorded on the stove (linked to a
  service entry).
- **Maintenance tasks**: interval (by burning hours) or seasonal reminders,
  seeded with the Botero 2 starter tasks; marking a task done logs a service
  entry and publishes `jollymec/<id>/set/service` (`done`) so the bridge resets
  its service counter.
- **Costs**: yearly totals and per-category breakdown.
- **Attachments**: photos/PDFs (JPEG, PNG, WebP, HEIC, PDF) on entries, parts
  and installations.

Pages: Journal (timeline with filters), Entries, Parts, Tasks, Costs, Settings,
and a Backup download. The web UI follows `STOVE_LANGUAGE` (`en` or `fr`).

There is **no login** unless you set one up. Keep it on the LAN, use the
built-in OpenID Connect login, or put it behind an authenticating proxy.

**OpenID Connect login** (Pocket ID, Authelia, Keycloak, …). Create a
confidential client in your provider with the callback
`https://<host><BASE_PATH>auth/oidc/callback`, then set the four `OIDC_*`
variables below. Only the user ids (`sub`) listed in `OIDC_ALLOWED_SUBS` get
in: log in once, the refusal page shows your id, add it and restart. Sessions
last 30 days and are stored in the database; removing an id locks it out at
once. The user's name (`name`, else `preferred_username`, else `email`) is
recorded as the author of manual changes, and `USER_HEADER` is ignored.
`/healthz`, `/static/` and the web manifest stay open. The provider is
contacted at the first login, so the logbook starts and records the stove's
events even when it is down.

**Authenticating proxy.** It can pass the user name in a header (default
`Remote-User`) and the logbook records it as the author of manual changes
(display only). Example with Caddy `forward_auth`:

```caddyfile
logbook.example.com {
	forward_auth authelia:9091 {
		uri /api/authz/forward-auth
		copy_headers Remote-User
	}
	reverse_proxy jollymec-logbook:8080
}
```

Set `USER_HEADER` to empty to disable reading the header entirely.

> Set `SERVICE_INTERVAL_HOURS=0` on the bridge if you use the logbook's service
> reminders, to avoid double service alerts.

### Run the logbook

The image is published alongside the bridge and listens on port 8080. It stores
its data (SQLite database and attachments) under `/data` — mount it as a
volume. See the commented `jollymec-logbook` service in
[`docker-compose.yml`](docker-compose.yml).

```bash
docker run -d --name jollymec-logbook --restart unless-stopped \
  -p 8080:8080 \
  -e MODULE_ID=2c3ae8123456 \
  -e MQTT_URL=tcp://homeassistant.local:1883 \
  -e MQTT_USER=jollymec -e MQTT_PASSWORD='…' \
  -e STOVE_LANGUAGE=en \
  -e TZ=Europe/Paris \
  -v logbook-data:/data \
  --read-only --cap-drop ALL --security-opt no-new-privileges:true \
  ghcr.io/fabienpiette/jollymec-logbook:latest
```

### Logbook configuration

| Variable | Default | Description |
|---|---|---|
| `MODULE_ID` | *(required)* | the module's MAC, 12 hex digits (same as the bridge) |
| `MQTT_URL` | *(required)* | e.g. `tcp://homeassistant.local:1883` |
| `MQTT_USER`, `MQTT_PASSWORD` | – | MQTT credentials |
| `LISTEN` | `:8080` | HTTP listen address |
| `DATA_DIR` | `/data` | where the database and attachments are stored |
| `STOVE_LANGUAGE` | `en` | `en` or `fr`: UI labels and reminder messages |
| `CURRENCY` | `EUR` | currency code shown with costs (amounts stored as integer cents) |
| `TZ` | UTC | time zone for display and daily bucketing |
| `USER_HEADER` | `Remote-User` | header carrying the authenticated user name; empty disables it |
| `MAX_UPLOAD_MB` | `20` | maximum size per uploaded file (1–200 MB) |
| `GOTIFY_URL`, `GOTIFY_TOKEN` | – | optional Gotify server and application token for maintenance reminders and the low pellet stock alert (both set or both empty) |
| `OIDC_ISSUER` | – | OpenID Connect provider URL; setting any `OIDC_*` requires a login |
| `OIDC_CLIENT_ID`, `OIDC_CLIENT_SECRET` | – | the logbook's client in the provider |
| `OIDC_REDIRECT_URL` | – | `https://<host><BASE_PATH>auth/oidc/callback`, as registered in the provider |
| `OIDC_ALLOWED_SUBS` | – | user ids allowed in, separated by commas; empty lets nobody in |
| `BASE_PATH` | `/` | URL base path when served behind a reverse proxy under a prefix |

The logbook reads the bridge's retained `jollymec/<id>/state` and
`jollymec/<id>/counters` topics (and `availability`); it publishes only
`jollymec/<id>/set/service` with payload `done` when you mark a service task as
done.

### Backup

The Settings page has a **Download backup** button (a `.tar.gz` of the database
and `files/`). You can also back up from the host: stop writes or copy a
consistent SQLite snapshot, plus the `files/` directory:

```bash
sqlite3 /path/to/logbook.db ".backup '/path/to/logbook-backup.db'"
```

## Development

```bash
go test -race ./...
docker build -t jollymec-bridge .   # runs the tests too
```

Code layout: `internal/proto` (framing, CRC, login), `internal/stove` (memory
map, session with the module, EEPROM budget), `internal/ha` (MQTT discovery and
commands), `cmd/jollymec-bridge` (configuration and wiring).

## License

[MIT](LICENSE)
