# WiFiMi ↔ server protocol (reverse-engineered)

The Micronova **WiFiMi** module (ESP8266) fitted to Jolly Mec stoves talks to a
server at `wifi.jolly-mec.it` (formerly a CNAME of `wifi.micronovasrl.com`).
That server no longer exists, but the module keeps trying to reach it, so a
local server can take its place. This is what `jollymec-bridge` does.

Everything below was observed on a **Jolly Mec Botero 2** (module firmware
`ver=00.22`) and checked against the stove's own display. Other models share the
protocol, but their memory map may differ.

Sources: our own captures, and the Jeedom community thread "Poêles Jolly Mec"
(posts 87–104), plus the command tables of the JollyMecApi project.

## Transport

- The module resolves `wifi.jolly-mec.it` and opens **TCP 1857**. Plain text and binary, **no TLS**.
- There are no message terminators: messages are concatenated in the stream.
- Without a reply, the module repeats its login every ~3 s and reconnects every ~55 s.
- After the server drops the connection, the module comes back on its own after about a minute.

## Text messages (session)

| Direction | Bytes |
|---|---|
| module → server | `###login customerCode=732584 id=<mac> security=<secret> ver=00.22 type=1` |
| server → module | `*** login accepted - server ver: 1.0.20.2` (no terminator) |
| module → server | `###echo` every ~6 s |
| server → module | `***echo` |

- `id` is the module's MAC address, lower-case hex without separators.
- `security=` acts as the module's password (probably the registration code on
  its label). The server does not need to check it. Keep it private anyway.

## Binary frames (data)

```
"##" | cmd (1) | len (2, big-endian) | payload (len) | CRC-16/XMODEM (2, big-endian)
CRC computed over everything before it, "##" included.
```

Examples: `2323 a0 0000 f768`, `2323 a2 0002 6b22 9eeb`.

| cmd | Direction | Payload | Meaning |
|---|---|---|---|
| `a0` | server → module | empty | request a full memory dump |
| `a0` | module → server | 384 bytes | **RAM 0x00–0x7F (128) + EEPROM 0x00–0xFF (256)** |
| `a1` | server → module | `[addr, value]` | write one RAM byte |
| `a1` | module → server | empty (`2323a10000c058`) | RAM write acknowledged |
| `a2` | server → module | `[addr, value]` | write one EEPROM byte |
| `a2` | module → server | empty (`2323a200009908`) | EEPROM write acknowledged |

## Memory map, Botero 2 (offset in the 384-byte dump)

| Dump offset | Area / address | Meaning | Scale |
|---|---|---|---|
| `0x000` | RAM 0x00 | CPU counter | changes on every read |
| `0x001` | RAM 0x01 | room temperature | ÷2 °C |
| `0x021` | RAM 0x21 | stove state | code, see below |
| `0x0EB` | EEPROM 0x6B | temperature setpoint | ÷2 °C |
| `0x150` | EEPROM 0xD0 | power level | 1–5 |

### State codes (RAM 0x21)

| Code | Display (French) | Meaning |
|---|---|---|
| `0` | Off | switched off |
| `1`–`6` | Allumage | ignition phases; the display shows the same label for all |
| `7` | *(no state text)* | running ("Travail") |
| `9` | – | cleaning, per JollyMecApi; not observed yet |
| `10` | Attente stand-by | about to go to stand-by |
| `11` | Stand-by | switched on, waiting (room above the setpoint) |
| `12` | Finit pellet | **alarm**: out of pellets (seen during ignition, before `13`) |
| `13` | Manque allumage | **alarm**: ignition failure; reset from the display returns to `0` |

Observed on 2026-12-01: ignition `1→2→3→5`, then `12` (no pellets), then `13`
(ignition failed), then `0` after a reset on the display. Whether an off
command (`a1 [0xE8, 0xAA]`) also resets an alarm is not known yet.

## Commands (Botero 2)

| Action | Frame | Effect |
|---|---|---|
| Turn **off** | `a1 [0xE8, 0xAA]` → `2323a10002e8aa2e72` | state → 0 |
| Turn **on** | `a1 [0xE8, 0x55]` → `2323a10002e8553082` | state 0 → 1 (ignition) |
| Set setpoint | `a2 [0x6B, celsius × 2]` | e.g. `a2 6b 26` = 19 °C |
| Set power | `a2 [0xD0, 1..5]` | power level |

RAM 0xE8 is a command register (it is not part of the dump): 0x55 = on,
0xAA = off, the same values as JollyMecApi's serial commands.

⚠️ **One request at a time.** The module silently drops a request that arrives
while it is still answering another one: a write sent at the same instant as an
`a0` poll got no ACK. Send a write only when no reply is pending, wait for its
ACK, and retry if none comes within a few seconds.

⚠️ **EEPROM wear.** `a2` writes the control board's EEPROM, which tolerates a
limited number of writes. Don't change the setpoint or power in fast loops; for
thermostat-style control, prefer on/off (RAM, unlimited).

## Joining the module to Wi-Fi

After a reset from the stove's menu, the module opens an access point named
`JollyMec-Wifi_XXXXXX` (last 6 hex digits of its MAC) and serves a setup page at
`http://192.168.1.1/`.

- `GET /cgi-bin/network.js?discover` lists the networks it can see;
  `GET /cgi-bin/network.js?get_current` shows the current connection.
- `GET /save_connection_data.js?radio=c10&ssid=<SSID>&pwd=<password>&Activate=Connect`
  saves the network (what the setup page's form sends).
- **Quirk:** after a reset, the module's *first* HTTP answer, whatever the URL,
  is a "WiFi Module (AP mode) was restarted … redirect" page. Send one
  throw-away request (e.g. `get_current`) first, or the submission is lost
  without an error.
- The access point's subnet is `192.168.1.0/24`. If your home network uses the
  same range, make sure your requests go out through the Wi-Fi interface joined
  to the module (for example `curl --interface <wifi-if> …`).

The module then joins the network and starts dialling `wifi.jolly-mec.it`.

## How this was found

The module's DNS lookups and TCP connection were redirected to a capture host
(targeted ARP spoofing of the module only, DNS answered locally, TCP 1857
redirected to a fake server), and the stove's display was compared with memory
dumps before and after each change made on the control panel.
