// Package ha maps the stove to Home Assistant through MQTT discovery.
//
// Topics (id = module MAC, lower-case):
//
//	jollymec/<id>/state         JSON state, retained
//	jollymec/<id>/availability  "online"/"offline": stove reachable (module connected, fresh data)
//	jollymec/bridge/status      "online"/"offline": the bridge itself (MQTT last will)
//	jollymec/<id>/set/mode      "heat" | "off"
//	jollymec/<id>/set/setpoint  e.g. "19.5"
//	jollymec/<id>/set/power     1–5
package ha

import (
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"strconv"
	"strings"

	"github.com/fabienpiette/jollymec-bridge/internal/stove"
)

const BridgeStatusTopic = "jollymec/bridge/status"

func Base(id string) string              { return "jollymec/" + id }
func StateTopic(id string) string        { return Base(id) + "/state" }
func AvailabilityTopic(id string) string { return Base(id) + "/availability" }
func CommandPrefix(id string) string     { return Base(id) + "/set/" }

var entityNames = map[stove.Language]map[string]string{
	stove.English: {"power": "Power", "state": "State", "state_code": "State code", "room_temp": "Room temperature"},
	stove.French:  {"power": "Puissance", "state": "État", "state_code": "Code d'état", "room_temp": "Température ambiante"},
}

// Discovery returns retained discovery payloads keyed by topic. name is the
// HA device name; lang selects the entity names.
func Discovery(id, name string, lang stove.Language) map[string][]byte {
	names := entityNames[lang]
	dev := map[string]any{
		"identifiers":  []string{"jollymec_" + id},
		"name":         name,
		"manufacturer": "Jolly Mec (Micronova WiFiMi)",
		"model":        "Botero 2",
	}
	avail := []map[string]string{{"topic": BridgeStatusTopic}, {"topic": AvailabilityTopic(id)}}
	common := func(key, ename string) map[string]any {
		return map[string]any{
			"unique_id":         "jollymec_" + id + "_" + key,
			"name":              ename,
			"device":            dev,
			"availability":      avail,
			"availability_mode": "all",
			"state_topic":       StateTopic(id),
		}
	}
	out := map[string][]byte{}
	add := func(component, key string, cfg map[string]any) {
		// Same id HA derives from "<device> <entity>" (it ignores the old
		// object_id); a re-created device then keeps its entity ids.
		cfg["default_entity_id"] = component + "." + slugify(name+" "+cfg["name"].(string))
		b, _ := json.Marshal(cfg)
		out[fmt.Sprintf("homeassistant/%s/jollymec_%s/%s/config", component, id, key)] = b
	}

	climate := common("stove", "")
	delete(climate, "state_topic")
	maps.Copy(climate, map[string]any{
		"modes":                        []string{"off", "heat"},
		"mode_state_topic":             StateTopic(id),
		"mode_state_template":          "{{ value_json.hvac_mode }}",
		"mode_command_topic":           CommandPrefix(id) + "mode",
		"temperature_state_topic":      StateTopic(id),
		"temperature_state_template":   "{{ value_json.setpoint }}",
		"temperature_command_topic":    CommandPrefix(id) + "setpoint",
		"current_temperature_topic":    StateTopic(id),
		"current_temperature_template": "{{ value_json.room_temp }}",
		"action_topic":                 StateTopic(id),
		"action_template":              "{{ value_json.hvac_action }}",
		"min_temp":                     stove.MinSetpoint,
		"max_temp":                     stove.MaxSetpoint,
		"temp_step":                    0.5,
		"precision":                    0.5,
		"temperature_unit":             "C",
	})
	add("climate", "stove", climate)

	power := common("power", names["power"])
	power["command_topic"] = CommandPrefix(id) + "power"
	power["value_template"] = "{{ value_json.power }}"
	power["min"], power["max"], power["step"] = 1, 5, 1
	power["mode"] = "slider"
	power["icon"] = "mdi:fire"
	add("number", "power", power)

	st := common("state", names["state"])
	st["value_template"] = "{{ value_json.text }}"
	st["icon"] = "mdi:fireplace"
	add("sensor", "state", st)

	code := common("state_code", names["state_code"])
	code["value_template"] = "{{ value_json.code }}"
	code["entity_category"] = "diagnostic"
	add("sensor", "state_code", code)

	room := common("room_temp", names["room_temp"])
	room["value_template"] = "{{ value_json.room_temp }}"
	room["device_class"] = "temperature"
	room["state_class"] = "measurement"
	room["unit_of_measurement"] = "°C"
	add("sensor", "room_temp", room)

	return out
}

var foldAccents = strings.NewReplacer(
	"à", "a", "â", "a", "ä", "a", "á", "a", "ã", "a", "å", "a", "æ", "ae",
	"ç", "c", "é", "e", "è", "e", "ê", "e", "ë", "e",
	"î", "i", "ï", "i", "í", "i", "ì", "i", "ñ", "n",
	"ô", "o", "ö", "o", "ó", "o", "ò", "o", "õ", "o", "ø", "o", "œ", "oe",
	"ù", "u", "û", "u", "ü", "u", "ú", "u", "ÿ", "y", "ß", "ss",
)

// slugify mirrors HA's entity-id slug: lower-case ASCII, accents folded,
// every other run of characters becomes a single "_".
func slugify(s string) string {
	s = foldAccents.Replace(strings.ToLower(s))
	var b strings.Builder
	sep := false
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			if sep && b.Len() > 0 {
				b.WriteByte('_')
			}
			b.WriteRune(r)
			sep = false
		} else {
			sep = true
		}
	}
	return b.String()
}

// StatePayload renders a state for StateTopic.
func StatePayload(s stove.State, lang stove.Language) []byte {
	mode, action := "heat", string(s.Mode) // heating / idle
	if s.Mode == stove.ModeOff {
		mode, action = "off", "off"
	}
	b, _ := json.Marshal(map[string]any{
		"room_temp":   s.RoomTemp,
		"setpoint":    s.Setpoint,
		"power":       s.Power,
		"code":        s.Code,
		"text":        stove.StateText(s.Code, lang),
		"hvac_mode":   mode,
		"hvac_action": action,
	})
	return b
}

// CommandFor turns a command message (topic suffix after /set/) into a stove
// command. It returns nil when the stove already is in the requested state,
// to spare EEPROM writes. last may be nil when no state is known yet.
func CommandFor(suffix string, payload []byte, last *stove.State) (*stove.Command, error) {
	v := strings.TrimSpace(string(payload))
	switch suffix {
	case "mode":
		switch v {
		case "heat":
			if last != nil && last.On() {
				return nil, nil
			}
			c := stove.TurnOn()
			return &c, nil
		case "off":
			if last != nil && !last.On() {
				return nil, nil
			}
			c := stove.TurnOff()
			return &c, nil
		}
		return nil, fmt.Errorf("unsupported mode %q", v)
	case "setpoint":
		f, err := strconv.ParseFloat(v, 64)
		if err != nil {
			return nil, fmt.Errorf("setpoint %q: %w", v, err)
		}
		f = math.Round(f*2) / 2
		if last != nil && last.Setpoint == f {
			return nil, nil
		}
		c := stove.SetSetpoint(f)
		return &c, nil
	case "power":
		n, err := strconv.Atoi(strings.TrimSuffix(v, ".0"))
		if err != nil {
			return nil, fmt.Errorf("power %q: %w", v, err)
		}
		if last != nil && last.Power == n {
			return nil, nil
		}
		c := stove.SetPower(n)
		return &c, nil
	}
	return nil, fmt.Errorf("unknown command topic %q", suffix)
}
