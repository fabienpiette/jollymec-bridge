// Package main provides the logbook binary.
package main

import (
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"

	"github.com/fabienpiette/jollymec-bridge/internal/logbook/auth"
	"github.com/fabienpiette/jollymec-bridge/internal/stove"
)

// config holds the logbook's environment configuration.
type config struct {
	moduleID    string
	mqttURL     string
	mqttUser    string
	mqttPass    string
	listen      string
	dataDir     string
	lang        stove.Language
	currency    string
	userHeader  string
	maxUploadMB int
	gotifyURL   string
	gotifyToken string
	basePath    string
	tz          string
	// oidc is nil when no login is configured.
	oidc *auth.Settings
}

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

// loadConfig reads the logbook configuration from the environment.
// MODULE_ID must be 12 hex digits (lower-cased).
// MQTT_URL is required.
// BASE_PATH is normalised to have a leading slash and a trailing slash.
// MAX_UPLOAD_MB must be 1-200.
// GOTIFY_URL and GOTIFY_TOKEN must both be set or both empty.
func loadConfig() (config, error) {
	c := config{
		listen:      env("LISTEN", ":8080"),
		dataDir:     env("DATA_DIR", "/data"),
		currency:    env("CURRENCY", "EUR"),
		maxUploadMB: 20,
		basePath:    "/",
		tz:          env("TZ", ""),
	}

	// MODULE_ID: required, 12 hex digits
	id := strings.ToLower(os.Getenv("MODULE_ID"))
	if id == "" {
		return c, fmt.Errorf("MODULE_ID is required (12 hex digits)")
	}
	// Remove colons if present (MAC address format)
	id = strings.ReplaceAll(id, ":", "")
	if len(id) != 12 {
		return c, fmt.Errorf("MODULE_ID must be 12 hex digits (e.g. 2c3ae8123456)")
	}
	if _, err := strconv.ParseInt(id, 16, 64); err != nil {
		return c, fmt.Errorf("MODULE_ID must be 12 hex digits (e.g. 2c3ae8123456): %w", err)
	}
	c.moduleID = id

	// MQTT_URL: required
	c.mqttURL = os.Getenv("MQTT_URL")
	if c.mqttURL == "" {
		return c, fmt.Errorf("MQTT_URL is required (e.g. tcp://homeassistant.local:1883)")
	}
	c.mqttUser = os.Getenv("MQTT_USER")
	c.mqttPass = os.Getenv("MQTT_PASSWORD")

	// STOVE_LANGUAGE
	var err error
	c.lang, err = stove.ParseLanguage(os.Getenv("STOVE_LANGUAGE"))
	if err != nil {
		return c, fmt.Errorf("STOVE_LANGUAGE: %w", err)
	}

	// USER_HEADER: "Remote-User" by default, empty string disables
	if v, ok := os.LookupEnv("USER_HEADER"); ok {
		c.userHeader = v // including empty string means disabled
	} else {
		c.userHeader = "Remote-User"
	}

	// BASE_PATH: normalise to leading and trailing /
	bp := strings.TrimSpace(env("BASE_PATH", "/"))
	if bp == "" || bp == "/" {
		c.basePath = "/"
	} else {
		bp = strings.TrimLeft(bp, "/")
		bp = strings.TrimRight(bp, "/")
		c.basePath = "/" + bp + "/"
	}

	// MAX_UPLOAD_MB: 1-200
	if s := env("MAX_UPLOAD_MB", "20"); s != "" {
		v, err := strconv.Atoi(s)
		if err != nil || v < 1 || v > 200 {
			return c, fmt.Errorf("MAX_UPLOAD_MB must be an integer between 1 and 200")
		}
		c.maxUploadMB = v
	}

	// GOTIFY_URL and GOTIFY_TOKEN: both or neither
	c.gotifyURL = os.Getenv("GOTIFY_URL")
	c.gotifyToken = os.Getenv("GOTIFY_TOKEN")
	if (c.gotifyURL == "" && c.gotifyToken != "") || (c.gotifyURL != "" && c.gotifyToken == "") {
		return c, fmt.Errorf("GOTIFY_URL and GOTIFY_TOKEN must both be set or both empty")
	}
	if c.gotifyURL != "" {
		u, err := url.Parse(c.gotifyURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return c, fmt.Errorf("GOTIFY_URL must be an http(s) URL with a host")
		}
		if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			return c, fmt.Errorf("GOTIFY_URL must not contain credentials, query parameters, or fragments")
		}
	}

	// OIDC_*: a login, all or nothing.
	set := auth.Settings{Issuer: os.Getenv("OIDC_ISSUER"), ClientID: os.Getenv("OIDC_CLIENT_ID"),
		ClientSecret: os.Getenv("OIDC_CLIENT_SECRET"), RedirectURL: os.Getenv("OIDC_REDIRECT_URL"), BasePath: c.basePath}
	if set.Issuer != "" || set.ClientID != "" || set.ClientSecret != "" || set.RedirectURL != "" {
		if _, err := auth.New(set, nil, nil); err != nil {
			return c, err
		}
		for _, s := range strings.FieldsFunc(os.Getenv("OIDC_ALLOWED_SUBS"), func(r rune) bool { return r == ',' || r == ' ' }) {
			set.Allowed = append(set.Allowed, s)
		}
		c.oidc = &set
	}

	return c, nil
}
