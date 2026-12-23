package main

import (
	"strconv"
	"strings"
	"testing"

	"github.com/fabienpiette/jollymec-bridge/internal/stove"
)

func setEnv(t *testing.T, kv map[string]string) {
	t.Helper()
	// Set only the keys that are in the map
	// Keys not in the map will remain unset in the environment
	for k, v := range kv {
		t.Setenv(k, v)
	}
}

func TestLoadConfigDefaults(t *testing.T) {
	env := map[string]string{
		"MODULE_ID": "2c3ae8123456",
		"MQTT_URL":  "tcp://broker:1883",
	}
	setEnv(t, env)
	c, err := loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if c.moduleID != "2c3ae8123456" {
		t.Fatalf("moduleID: got %q, want %q", c.moduleID, "2c3ae8123456")
	}
	if c.mqttURL != "tcp://broker:1883" {
		t.Fatalf("mqttURL: got %q, want %q", c.mqttURL, "tcp://broker:1883")
	}
	if c.listen != ":8080" {
		t.Fatalf("listen: got %q, want %q", c.listen, ":8080")
	}
	if c.dataDir != "/data" {
		t.Fatalf("dataDir: got %q, want %q", c.dataDir, "/data")
	}
	if c.lang != stove.English {
		t.Fatalf("lang: got %q, want %q", c.lang, stove.English)
	}
	if c.currency != "EUR" {
		t.Fatalf("currency: got %q, want %q", c.currency, "EUR")
	}
	if c.userHeader != "Remote-User" {
		t.Fatalf("userHeader: got %q, want %q", c.userHeader, "Remote-User")
	}
	if c.maxUploadMB != 20 {
		t.Fatalf("maxUploadMB: got %d, want %d", c.maxUploadMB, 20)
	}
	if c.basePath != "/" {
		t.Fatalf("basePath: got %q, want %q", c.basePath, "/")
	}
	if c.gotifyURL != "" || c.gotifyToken != "" {
		t.Fatalf("gotify: got URL=%q token=%q, want both empty", c.gotifyURL, c.gotifyToken)
	}
}

func TestLoadConfigRequired(t *testing.T) {
	for name, missing := range map[string]string{
		"missing MODULE_ID": "MODULE_ID",
		"missing MQTT_URL":  "MQTT_URL",
	} {
		t.Run(name, func(t *testing.T) {
			env := map[string]string{
				"MODULE_ID": "2c3ae8123456",
				"MQTT_URL":  "tcp://broker:1883",
			}
			delete(env, missing)
			setEnv(t, env)
			if _, err := loadConfig(); err == nil || !strings.Contains(err.Error(), missing) {
				t.Fatalf("err = %v, want mention of %s", err, missing)
			}
		})
	}
}

func TestLoadConfigBadModuleID(t *testing.T) {
	for name, id := range map[string]string{
		"not hex":     "zz3ae8123456",
		"too short":   "2c3ae8",
		"too long":    "2c3ae81234567",
		"with spaces": "2c3ae8 123456",
		"with dashes": "2c3ae8-123456",
	} {
		t.Run(name, func(t *testing.T) {
			setEnv(t, map[string]string{"MODULE_ID": id, "MQTT_URL": "tcp://broker:1883"})
			if _, err := loadConfig(); err == nil {
				t.Fatalf("MODULE_ID=%q accepted, want error", id)
			}
		})
	}
	// Uppercase and colons are accepted (normalised to lowercase without colons)
	for name, raw := range map[string]string{
		"uppercase":              "2C3AE8123456",
		"with colons":            "2c:3a:e8:12:34:56",
		"mixed case with colons": "2C:3A:E8:12:34:56",
	} {
		t.Run(name, func(t *testing.T) {
			setEnv(t, map[string]string{"MODULE_ID": raw, "MQTT_URL": "tcp://broker:1883"})
			c, err := loadConfig()
			if err != nil {
				t.Fatalf("MODULE_ID=%q: err = %v, want nil", raw, err)
			}
			if c.moduleID != "2c3ae8123456" {
				t.Fatalf("moduleID: got %q, want %q", c.moduleID, "2c3ae8123456")
			}
		})
	}
}

func TestLoadConfigBasePathNormalised(t *testing.T) {
	// Note: "empty" as a key means BASE_PATH="", not BASE_PATH="empty"
	for input, want := range map[string]string{
		"":          "/",
		" ":         "/",
		"  ":        "/",
		"logbook":   "/logbook/",
		"/logbook":  "/logbook/",
		"logbook/":  "/logbook/",
		"/logbook/": "/logbook/",
		"a/b/c":     "/a/b/c/",
		"/a/b/c":    "/a/b/c/",
		"a/b/c/":    "/a/b/c/",
		"/a/b/c/":   "/a/b/c/",
	} {
		name := input
		if input == "" {
			name = "empty"
		} else if input == " " {
			name = "space"
		} else if input == "  " {
			name = "two spaces"
		}
		t.Run(name, func(t *testing.T) {
			setEnv(t, map[string]string{
				"MODULE_ID": "2c3ae8123456",
				"MQTT_URL":  "tcp://broker:1883",
				"BASE_PATH": input,
			})
			c, err := loadConfig()
			if err != nil {
				t.Fatalf("err = %v", err)
			}
			if c.basePath != want {
				t.Fatalf("basePath: got %q, want %q", c.basePath, want)
			}
		})
	}
}

func TestLoadConfigGotifyNeedsToken(t *testing.T) {
	for name, kv := range map[string]map[string]string{
		"URL without token": {"GOTIFY_URL": "http://gotify:8083"},
		"token without URL": {"GOTIFY_TOKEN": "secret"},
	} {
		t.Run(name, func(t *testing.T) {
			env := map[string]string{
				"MODULE_ID": "2c3ae8123456",
				"MQTT_URL":  "tcp://broker:1883",
			}
			for k, v := range kv {
				env[k] = v
			}
			setEnv(t, env)
			if _, err := loadConfig(); err == nil || !strings.Contains(err.Error(), "GOTIFY") {
				t.Fatalf("err = %v, want mention of GOTIFY", err)
			}
		})
	}
}

func TestLoadConfigGotifyValid(t *testing.T) {
	setEnv(t, map[string]string{
		"MODULE_ID":    "2c3ae8123456",
		"MQTT_URL":     "tcp://broker:1883",
		"GOTIFY_URL":   "http://gotify:8083",
		"GOTIFY_TOKEN": "secret",
	})
	c, err := loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if c.gotifyURL != "http://gotify:8083" || c.gotifyToken != "secret" {
		t.Fatalf("gotify: URL=%q token=%q", c.gotifyURL, c.gotifyToken)
	}
}

func TestLoadConfigUserHeaderEmptyDisables(t *testing.T) {
	t.Run("explicitly empty", func(t *testing.T) {
		// When USER_HEADER is explicitly set to empty string, it should be empty (disabled)
		setEnv(t, map[string]string{
			"MODULE_ID":   "2c3ae8123456",
			"MQTT_URL":    "tcp://broker:1883",
			"USER_HEADER": "",
		})
		c, err := loadConfig()
		if err != nil {
			t.Fatal(err)
		}
		if c.userHeader != "" {
			t.Fatalf("userHeader: got %q, want empty (disabled)", c.userHeader)
		}
	})
	t.Run("default when not set", func(t *testing.T) {
		// When USER_HEADER is not set, it should default to Remote-User
		setEnv(t, map[string]string{
			"MODULE_ID": "2c3ae8123456",
			"MQTT_URL":  "tcp://broker:1883",
			// USER_HEADER not set
		})
		c, err := loadConfig()
		if err != nil {
			t.Fatal(err)
		}
		if c.userHeader != "Remote-User" {
			t.Fatalf("userHeader default: got %q, want %q", c.userHeader, "Remote-User")
		}
	})
}

func TestLoadConfigMaxUploadMBRange(t *testing.T) {
	for name, val := range map[string]string{
		"zero":     "0",
		"negative": "-1",
		"too big":  "201",
		"bad":      "abc",
	} {
		t.Run(name, func(t *testing.T) {
			setEnv(t, map[string]string{
				"MODULE_ID":     "2c3ae8123456",
				"MQTT_URL":      "tcp://broker:1883",
				"MAX_UPLOAD_MB": val,
			})
			if _, err := loadConfig(); err == nil {
				t.Fatalf("MAX_UPLOAD_MB=%q accepted, want error", val)
			}
		})
	}
	for name, want := range map[string]int{
		"min":     1,
		"max":     200,
		"mid":     100,
		"default": 20,
	} {
		t.Run(name, func(t *testing.T) {
			val := ""
			if name != "default" {
				val = strconv.Itoa(want)
			}
			setEnv(t, map[string]string{
				"MODULE_ID":     "2c3ae8123456",
				"MQTT_URL":      "tcp://broker:1883",
				"MAX_UPLOAD_MB": val,
			})
			c, err := loadConfig()
			if err != nil {
				t.Fatalf("MAX_UPLOAD_MB=%q: err = %v", val, err)
			}
			if c.maxUploadMB != want {
				t.Fatalf("maxUploadMB: got %d, want %d", c.maxUploadMB, want)
			}
		})
	}
}

func TestLoadConfigOIDC(t *testing.T) {
	base := map[string]string{"MODULE_ID": "2c3ae8123456", "MQTT_URL": "tcp://broker:1883"}
	setEnv(t, base)
	c, err := loadConfig()
	if err != nil || c.oidc != nil {
		t.Fatalf("login on without settings: %+v %v", c.oidc, err)
	}
	full := map[string]string{"OIDC_ISSUER": "https://id.test", "OIDC_CLIENT_ID": "c", "OIDC_CLIENT_SECRET": "s",
		"OIDC_REDIRECT_URL": "https://poele.test/auth/oidc/callback", "OIDC_ALLOWED_SUBS": " a, b ,,c "}
	for k, v := range full {
		t.Setenv(k, v)
	}
	c, err = loadConfig()
	if err != nil || c.oidc == nil || strings.Join(c.oidc.Allowed, "|") != "a|b|c" || c.oidc.BasePath != "/" {
		t.Fatalf("%+v %v", c.oidc, err)
	}
	t.Setenv("OIDC_CLIENT_SECRET", "")
	if _, err := loadConfig(); err == nil {
		t.Error("half the OIDC settings accepted")
	}
	t.Setenv("OIDC_CLIENT_SECRET", "s")
	t.Setenv("BASE_PATH", "/logbook")
	if _, err := loadConfig(); err == nil {
		t.Error("callback outside the base path accepted")
	}
}
