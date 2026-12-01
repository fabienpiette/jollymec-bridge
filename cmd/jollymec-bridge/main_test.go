package main

import (
	"strings"
	"testing"

	"github.com/fabienpiette/jollymec-bridge/internal/stove"
)

func setEnv(t *testing.T, kv map[string]string) {
	t.Helper()
	for _, k := range []string{"LISTEN", "MODULE_ID", "DEVICE_NAME", "MQTT_URL", "MQTT_USER", "MQTT_PASSWORD",
		"POLL_INTERVAL", "EEPROM_WRITES_PER_DAY", "STOVE_LANGUAGE",
		"GOTIFY_URL", "GOTIFY_TOKEN", "NOTIFY_EVENTS", "NOTIFY_UNREACHABLE_AFTER"} {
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
