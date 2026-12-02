package ha

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/fabienpiette/jollymec-bridge/internal/pellets"
	"github.com/fabienpiette/jollymec-bridge/internal/stove"
)

const id = "2c3ae8123456"

func TestDiscoveryConfigs(t *testing.T) {
	cfgs := Discovery(id, "Pellet stove", stove.English, 0)
	want := map[string]bool{
		"homeassistant/climate/jollymec_" + id + "/stove/config":     false,
		"homeassistant/number/jollymec_" + id + "/power/config":      false,
		"homeassistant/sensor/jollymec_" + id + "/state/config":      false,
		"homeassistant/sensor/jollymec_" + id + "/state_code/config": false,
		"homeassistant/sensor/jollymec_" + id + "/room_temp/config":  false,
	}
	for topic, payload := range cfgs {
		if _, ok := want[topic]; !ok {
			t.Errorf("unexpected topic %s", topic)
			continue
		}
		want[topic] = true
		var m map[string]any
		if err := json.Unmarshal(payload, &m); err != nil {
			t.Fatalf("%s: invalid JSON: %v", topic, err)
		}
		if m["unique_id"] == nil || m["device"] == nil || m["availability"] == nil {
			t.Errorf("%s: missing unique_id/device/availability", topic)
		}
	}
	for topic, seen := range want {
		if !seen {
			t.Errorf("missing %s", topic)
		}
	}
	var climate map[string]any
	_ = json.Unmarshal(cfgs["homeassistant/climate/jollymec_"+id+"/stove/config"], &climate)
	if climate["min_temp"] != stove.MinSetpoint || climate["max_temp"] != stove.MaxSetpoint || climate["temp_step"] != 0.5 {
		t.Errorf("climate limits wrong: %v %v %v", climate["min_temp"], climate["max_temp"], climate["temp_step"])
	}
	if !strings.Contains(climate["mode_command_topic"].(string), "/set/mode") {
		t.Errorf("mode topic %v", climate["mode_command_topic"])
	}
}

// default_entity_id must reproduce the ids HA itself derives from
// "<device name> <entity name>", so a re-created device keeps its ids.
// The French case is what HA 2026.11 generated for a real "Poêle" device.
func TestDefaultEntityIDs(t *testing.T) {
	prefix := "homeassistant/%s/jollymec_" + id + "/%s/config"
	for _, c := range []struct {
		name string
		lang stove.Language
		want map[[2]string]string
	}{
		{"Poêle", stove.French, map[[2]string]string{
			{"climate", "stove"}:     "climate.poele",
			{"number", "power"}:      "number.poele_puissance",
			{"sensor", "state"}:      "sensor.poele_etat",
			{"sensor", "state_code"}: "sensor.poele_code_d_etat",
			{"sensor", "room_temp"}:  "sensor.poele_temperature_ambiante",
		}},
		{"Pellet stove", stove.English, map[[2]string]string{
			{"climate", "stove"}:     "climate.pellet_stove",
			{"number", "power"}:      "number.pellet_stove_power",
			{"sensor", "state"}:      "sensor.pellet_stove_state",
			{"sensor", "state_code"}: "sensor.pellet_stove_state_code",
			{"sensor", "room_temp"}:  "sensor.pellet_stove_room_temperature",
		}},
	} {
		cfgs := Discovery(id, c.name, c.lang, 0)
		for key, wantID := range c.want {
			topic := fmt.Sprintf(prefix, key[0], key[1])
			var m map[string]any
			if err := json.Unmarshal(cfgs[topic], &m); err != nil {
				t.Fatalf("%s: %v", topic, err)
			}
			if m["default_entity_id"] != wantID {
				t.Errorf("%s (%s): default_entity_id = %v, want %s", topic, c.lang, m["default_entity_id"], wantID)
			}
			if _, ok := m["object_id"]; ok {
				t.Errorf("%s: deprecated object_id still sent", topic)
			}
		}
	}
}

func TestSlugify(t *testing.T) {
	for in, want := range map[string]string{
		"Poêle":                       "poele",
		"Poêle Code d'état":           "poele_code_d_etat",
		"Poêle Température ambiante":  "poele_temperature_ambiante",
		"  Salon -- Poêle (Botero 2)": "salon_poele_botero_2",
		"Ça marche à l'œil":           "ca_marche_a_l_oeil",
	} {
		if got := slugify(in); got != want {
			t.Errorf("slugify(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestStatePayload(t *testing.T) {
	b := StatePayload(stove.State{RoomTemp: 22.5, Setpoint: 19, Power: 2, Code: 10, Mode: stove.ModeIdle}, stove.French)
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	if m["room_temp"] != 22.5 || m["setpoint"] != 19.0 || m["power"] != 2.0 || m["text"] != "Attente stand-by" ||
		m["hvac_mode"] != "heat" || m["hvac_action"] != "idle" {
		t.Fatalf("bad payload %s", b)
	}
	b = StatePayload(stove.State{Code: 10, Mode: stove.ModeIdle}, stove.English)
	_ = json.Unmarshal(b, &m)
	if m["text"] != "Stand-by pending" {
		t.Fatalf("en text %s", b)
	}
	b = StatePayload(stove.State{Code: 0, Mode: stove.ModeOff}, stove.English)
	_ = json.Unmarshal(b, &m)
	if m["hvac_mode"] != "off" || m["hvac_action"] != "off" {
		t.Fatalf("off payload %s", b)
	}
}

func TestCommandFor(t *testing.T) {
	on := &stove.State{Setpoint: 19, Power: 2, Mode: stove.ModeIdle}
	off := &stove.State{Setpoint: 19, Power: 2, Mode: stove.ModeOff}
	alarm := &stove.State{Code: 13, Setpoint: 19, Power: 2, Mode: stove.ModeIdle} // as decoded for code 13
	cases := []struct {
		name    string
		topic   string
		payload string
		state   *stove.State
		want    string // "" = no command
		wantErr bool
	}{
		{"heat when off", "mode", "heat", off, "on(0)", false},
		{"off when on", "mode", "off", on, "off(0)", false},
		{"heat when already on: no write", "mode", "heat", on, "", false},
		{"setpoint change", "setpoint", "20.5", on, "setpoint(20.5)", false},
		{"same setpoint: no EEPROM write", "setpoint", "19", on, "", false},
		{"same setpoint as 19.0", "setpoint", "19.0", on, "", false},
		{"power change", "power", "3", on, "power(3)", false},
		{"same power: no EEPROM write", "power", "2", on, "", false},
		{"unknown state: still send", "setpoint", "19", nil, "setpoint(19)", false},
		{"off during an alarm is sent (may reset it)", "mode", "off", alarm, "off(0)", false},
		{"garbage", "setpoint", "abc", on, "", true},
		{"bad mode", "mode", "cool", on, "", true},
		{"unknown topic", "fan", "1", on, "", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cmd, err := CommandFor(c.topic, []byte(c.payload), c.state)
			if (err != nil) != c.wantErr {
				t.Fatalf("err=%v wantErr=%v", err, c.wantErr)
			}
			got := ""
			if cmd != nil {
				got = cmd.String()
			}
			if got != c.want {
				t.Fatalf("got %q want %q", got, c.want)
			}
		})
	}
}

func TestStatePayloadAlarm(t *testing.T) {
	var m map[string]any
	_ = json.Unmarshal(StatePayload(stove.State{Code: 12, Mode: stove.ModeIdle}, stove.French), &m)
	if m["text"] != "Finit pellet" || m["hvac_mode"] != "heat" || m["hvac_action"] != "idle" {
		t.Fatalf("alarm payload %v", m)
	}
}

func TestDiscoveryPellets(t *testing.T) {
	topic := func(component, key string) string {
		return "homeassistant/" + component + "/jollymec_" + id + "/" + key + "/config"
	}
	get := func(cfgs map[string][]byte, component, key string) map[string]any {
		t.Helper()
		b, ok := cfgs[topic(component, key)]
		if !ok {
			t.Fatalf("missing %s/%s", component, key)
		}
		var m map[string]any
		if err := json.Unmarshal(b, &m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	en := Discovery(id, "Pellet stove", stove.English, 18)
	n := get(en, "number", "pellets")
	if n["min"] != 0.0 || n["max"] != 18.0 || n["step"] != 0.5 || n["unit_of_measurement"] != "kg" ||
		!strings.HasSuffix(n["command_topic"].(string), "/set/pellets") || n["state_topic"] != PelletsTopic(id) {
		t.Errorf("pellets number %v", n)
	}
	get(en, "sensor", "hours_left")
	get(en, "sensor", "service_hours")
	if b := get(en, "button", "refill_full"); b["payload_press"] != "full" || !strings.HasSuffix(b["command_topic"].(string), "/set/pellets") {
		t.Errorf("refill_full %v", b)
	}
	if b := get(en, "button", "refill_bag"); b["payload_press"] != "bag" {
		t.Errorf("refill_bag %v", b)
	}
	if b := get(en, "button", "service_done"); b["payload_press"] != "done" || !strings.HasSuffix(b["command_topic"].(string), "/set/service") {
		t.Errorf("service_done %v", b)
	}

	fr := Discovery(id, "Poêle", stove.French, 18)
	if b := get(fr, "button", "refill_bag"); b["default_entity_id"] != "button.poele_1_sac" {
		t.Errorf("fr bag id %v", b["default_entity_id"])
	}
	if n := get(fr, "number", "pellets"); n["default_entity_id"] != "number.poele_pellets_restants" {
		t.Errorf("fr pellets id %v", n["default_entity_id"])
	}

	for tp := range Discovery(id, "Pellet stove", stove.English, 0) {
		for _, key := range []string{"/pellets/", "/hours_left/", "/service_hours/", "/refill_", "/service_done/"} {
			if strings.Contains(tp, key) {
				t.Errorf("hopper 0 still creates %s", tp)
			}
		}
	}
}

func TestParsePelletCommand(t *testing.T) {
	for _, c := range []struct {
		suffix, payload string
		want            pellets.Action
		ok, err         bool
	}{
		{"pellets", "full", pellets.Action{Kind: pellets.ActionFull}, true, false},
		{"pellets", "bag", pellets.Action{Kind: pellets.ActionBag}, true, false},
		{"pellets", "12.5", pellets.Action{Kind: pellets.ActionSet, Kg: 12.5}, true, false},
		{"pellets", "-3", pellets.Action{}, true, true},
		{"pellets", "40", pellets.Action{}, true, true},
		{"pellets", "abc", pellets.Action{}, true, true},
		{"service", "done", pellets.Action{Kind: pellets.ActionServiceDone}, true, false},
		{"service", "x", pellets.Action{}, true, true},
		{"mode", "heat", pellets.Action{}, false, false},
	} {
		a, ok, err := ParsePelletCommand(c.suffix, []byte(c.payload), 18)
		if ok != c.ok || (err != nil) != c.err || (err == nil && a != c.want) {
			t.Errorf("%s %q → %+v ok=%v err=%v", c.suffix, c.payload, a, ok, err)
		}
	}
}

func TestCountersTopic(t *testing.T) {
	if got := CountersTopic("2c3ae8123456"); got != "jollymec/2c3ae8123456/counters" {
		t.Fatalf("got %q", got)
	}
}
