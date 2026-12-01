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

Messages follow `STOVE_LANGUAGE` and start with `DEVICE_NAME`. Nothing is sent
for the first reading after a start or a reconnection. A slow or unreachable
Gotify never delays the stove: messages wait in a small queue and are retried.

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

## Protocol

The module ↔ server protocol, the Botero 2 memory map and the state codes are
documented in [docs/protocol.md](docs/protocol.md).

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
