package main

import (
	"strings"
	"testing"

	"github.com/fabienpiette/jollymec-bridge/internal/stove"
)

func setEnv(t *testing.T, kv map[string]string) {
	t.Helper()
	for _, k := range []string{"LISTEN", "MODULE_ID", "DEVICE_NAME", "MQTT_URL", "MQTT_USER", "MQTT_PASSWORD",
		"POLL_INTERVAL", "EEPROM_WRITES_PER_DAY", "STOVE_LANGUAGE"} {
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
