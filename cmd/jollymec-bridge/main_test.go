package main

import (
	"strings"
	"testing"

	"github.com/fabienpiette/jollymec-bridge/internal/pellets"
	"github.com/fabienpiette/jollymec-bridge/internal/stove"
)

func setEnv(t *testing.T, kv map[string]string) {
	t.Helper()
	for _, k := range []string{"LISTEN", "MODULE_ID", "DEVICE_NAME", "MQTT_URL", "MQTT_USER", "MQTT_PASSWORD",
		"POLL_INTERVAL", "EEPROM_WRITES_PER_DAY", "STOVE_LANGUAGE",
		"GOTIFY_URL", "GOTIFY_TOKEN", "NOTIFY_EVENTS", "NOTIFY_UNREACHABLE_AFTER",
		"PELLET_HOPPER_KG", "PELLET_BAG_KG", "PELLET_KG_PER_HOUR_MIN", "PELLET_KG_PER_HOUR_MAX",
		"PELLET_LOW_KG", "PELLET_CRITICAL_KG", "SERVICE_INTERVAL_HOURS"} {
		t.Setenv(k, kv[k])
	}
}

func TestLoadConfigDefaults(t *testing.T) {
	setEnv(t, map[string]string{"MODULE_ID": "2C:3A:E8:12:34:56", "MQTT_URL": "tcp://broker:1883"})
	c, err := loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if c.moduleID != "2c3ae8123456" || c.lang != stove.English || c.deviceName != "Pellet stove" ||
		c.listen != ":1857" || c.poll.String() != "15s" || c.eepromPerDay != 20 {
		t.Fatalf("unexpected defaults: %+v", c)
	}
}

func TestLoadConfigFrench(t *testing.T) {
	setEnv(t, map[string]string{"MODULE_ID": "2c3ae8123456", "MQTT_URL": "tcp://broker:1883", "STOVE_LANGUAGE": "fr"})
	c, err := loadConfig()
	if err != nil || c.lang != stove.French || c.deviceName != "Poêle" {
		t.Fatalf("got %+v, %v", c, err)
	}
	t.Setenv("DEVICE_NAME", "Salon")
	if c, _ = loadConfig(); c.deviceName != "Salon" {
		t.Fatalf("DEVICE_NAME ignored: %q", c.deviceName)
	}
}

func TestLoadConfigErrors(t *testing.T) {
	ok := map[string]string{"MODULE_ID": "2c3ae8123456", "MQTT_URL": "tcp://broker:1883"}
	for name, c := range map[string]struct{ key, val, want string }{
		"no MQTT_URL":       {"MQTT_URL", "", "MQTT_URL"},
		"no MODULE_ID":      {"MODULE_ID", "", "MODULE_ID"},
		"MODULE_ID not hex": {"MODULE_ID", "zz3ae8123456", "MODULE_ID"},
		"MODULE_ID short":   {"MODULE_ID", "2c3ae8", "MODULE_ID"},
		"poll too fast":     {"POLL_INTERVAL", "1s", "POLL_INTERVAL"},
		"bad budget":        {"EEPROM_WRITES_PER_DAY", "-1", "EEPROM_WRITES_PER_DAY"},
		"bad language":      {"STOVE_LANGUAGE", "de", "language"},
	} {
		t.Run(name, func(t *testing.T) {
			env := map[string]string{}
			for k, v := range ok {
				env[k] = v
			}
			env[c.key] = c.val
			setEnv(t, env)
			if _, err := loadConfig(); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err = %v, want mention of %s", err, c.want)
			}
		})
	}
}

func TestLoadConfigGotify(t *testing.T) {
	base := map[string]string{"MODULE_ID": "2c3ae8123456", "MQTT_URL": "tcp://broker:1883"}
	with := func(kv map[string]string) map[string]string {
		m := map[string]string{}
		for k, v := range base {
			m[k] = v
		}
		for k, v := range kv {
			m[k] = v
		}
		return m
	}

	setEnv(t, base)
	if c, err := loadConfig(); err != nil || c.gotifyURL != "" {
		t.Fatalf("notifications must be off by default: %+v %v", c, err)
	}

	setEnv(t, with(map[string]string{"GOTIFY_URL": "http://gotify:8083", "GOTIFY_TOKEN": "tok"}))
	c, err := loadConfig()
	if err != nil || c.gotifyURL != "http://gotify:8083" || c.gotifyToken != "tok" ||
		len(c.notifyEvents) != 5 || c.unreachableAfter.String() != "5m0s" {
		t.Fatalf("defaults: %+v %v", c, err)
	}

	setEnv(t, with(map[string]string{"GOTIFY_URL": "http://g", "GOTIFY_TOKEN": "tok", "NOTIFY_EVENTS": "fault"}))
	if c, err := loadConfig(); err != nil || len(c.notifyEvents) != 1 {
		t.Fatalf("one family: %+v %v", c, err)
	}

	for name, c := range map[string]struct {
		env  map[string]string
		want string
	}{
		"url without token": {map[string]string{"GOTIFY_URL": "http://g"}, "GOTIFY_TOKEN"},
		"token without url": {map[string]string{"GOTIFY_TOKEN": "tok"}, "GOTIFY_URL"},
		"bad scheme":        {map[string]string{"GOTIFY_URL": "ftp://g", "GOTIFY_TOKEN": "tok"}, "GOTIFY_URL"},
		"too short delay":   {map[string]string{"GOTIFY_URL": "http://g", "GOTIFY_TOKEN": "tok", "NOTIFY_UNREACHABLE_AFTER": "30s"}, "NOTIFY_UNREACHABLE_AFTER"},
		"unknown event":     {map[string]string{"GOTIFY_URL": "http://g", "GOTIFY_TOKEN": "tok", "NOTIFY_EVENTS": "nope"}, "nope"},
		// The token goes in GOTIFY_TOKEN; a URL carrying it would be logged and break the path.
		"token in url query": {map[string]string{"GOTIFY_URL": "http://g/message?token=secret", "GOTIFY_TOKEN": "tok"}, "GOTIFY_URL"},
		"credentials in url": {map[string]string{"GOTIFY_URL": "http://user:secret@g", "GOTIFY_TOKEN": "tok"}, "GOTIFY_URL"},
		"fragment in url":    {map[string]string{"GOTIFY_URL": "http://g/#x", "GOTIFY_TOKEN": "tok"}, "GOTIFY_URL"},
	} {
		t.Run(name, func(t *testing.T) {
			setEnv(t, with(c.env))
			if _, err := loadConfig(); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err = %v, want mention of %s", err, c.want)
			}
		})
	}
}

func TestLoadConfigPellets(t *testing.T) {
	base := map[string]string{"MODULE_ID": "2c3ae8123456", "MQTT_URL": "tcp://broker:1883"}
	with := func(k, v string) map[string]string {
		m := map[string]string{k: v}
		for bk, bv := range base {
			m[bk] = bv
		}
		return m
	}
	setEnv(t, base)
	c, err := loadConfig()
	want := pellets.Config{HopperKg: 18, BagKg: 15, MinKgH: 0.62, MaxKgH: 1.88, LowKg: 5, CriticalKg: 2, ServiceHours: 100}
	if err != nil || c.pellets != want {
		t.Fatalf("defaults: %+v %v", c.pellets, err)
	}

	setEnv(t, map[string]string{"MODULE_ID": "2c3ae8123456", "MQTT_URL": "tcp://b:1883", "PELLET_HOPPER_KG": "0"})
	if c, err := loadConfig(); err != nil || c.pellets.HopperKg != 0 {
		t.Fatalf("disabled: %+v %v", c.pellets, err)
	}

	for name, kv := range map[string][2]string{
		"min > max":       {"PELLET_KG_PER_HOUR_MIN", "2"},
		"critical >= low": {"PELLET_CRITICAL_KG", "5"},
		"bag > hopper":    {"PELLET_BAG_KG", "20"},
		"not a number":    {"PELLET_LOW_KG", "abc"},
		"negative":        {"SERVICE_INTERVAL_HOURS", "-1"},
	} {
		t.Run(name, func(t *testing.T) {
			setEnv(t, with(kv[0], kv[1]))
			if _, err := loadConfig(); err == nil {
				t.Fatalf("%s=%s accepted", kv[0], kv[1])
			}
		})
	}
}

func TestLoadConfigPelletRatesValidatedWhenEstimateOff(t *testing.T) {
	base := map[string]string{"MODULE_ID": "2c3ae8123456", "MQTT_URL": "tcp://b:1883", "PELLET_HOPPER_KG": "0"}
	with := func(k, v string) map[string]string {
		m := map[string]string{}
		for bk, bv := range base {
			m[bk] = bv
		}
		m[k] = v
		return m
	}
	for name, kv := range map[string][2]string{
		"min > max":    {"PELLET_KG_PER_HOUR_MIN", "2"},
		"min zero":     {"PELLET_KG_PER_HOUR_MIN", "0"},
		"max zero":     {"PELLET_KG_PER_HOUR_MAX", "0"},
		"min negative": {"PELLET_KG_PER_HOUR_MIN", "-1"},
		"max negative": {"PELLET_KG_PER_HOUR_MAX", "-1"},
		"bag zero":     {"PELLET_BAG_KG", "0"},
		"bag negative": {"PELLET_BAG_KG", "-1"},
		"min NaN":      {"PELLET_KG_PER_HOUR_MIN", "NaN"},
		"max inf":      {"PELLET_KG_PER_HOUR_MAX", "Inf"},
		"bag inf":      {"PELLET_BAG_KG", "+Inf"},
	} {
		t.Run(name, func(t *testing.T) {
			setEnv(t, with(kv[0], kv[1]))
			_, err := loadConfig()
			if err == nil {
				t.Fatalf("%s=%s accepted with hopper=0", kv[0], kv[1])
			}
		})
	}
}

// The lifetime counters need the consumption rates and bag size even when
// the pellet estimate is off.
func TestLoadConfigConsumptionDefaultsWithEstimateOff(t *testing.T) {
	base := map[string]string{"MODULE_ID": "2c3ae8123456", "MQTT_URL": "tcp://b:1883", "PELLET_HOPPER_KG": "0"}
	setEnv(t, base)
	c, err := loadConfig()
	if err != nil || c.pellets.HopperKg != 0 || c.pellets.MinKgH != 0.62 || c.pellets.MaxKgH != 1.88 || c.pellets.BagKg != 15 {
		t.Fatalf("defaults: %+v %v", c.pellets, err)
	}
	base["PELLET_KG_PER_HOUR_MIN"], base["PELLET_KG_PER_HOUR_MAX"], base["PELLET_BAG_KG"] = "0.5", "2", "10"
	setEnv(t, base)
	c, err = loadConfig()
	if err != nil || c.pellets.MinKgH != 0.5 || c.pellets.MaxKgH != 2 || c.pellets.BagKg != 10 {
		t.Fatalf("overrides: %+v %v", c.pellets, err)
	}
}
