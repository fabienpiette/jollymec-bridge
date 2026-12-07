// jollymec-bridge replaces the defunct Jolly Mec / Micronova cloud server for
// a WiFiMi stove module and exposes the stove to Home Assistant over MQTT.
//
// Point wifi.jolly-mec.it at this host (local DNS override); the module
// connects to TCP 1857 on its own. Configuration is read from the environment,
// see README.md.
package main

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	_ "time/tzdata" // scratch image has no zoneinfo; TZ must still work

	mqtt "github.com/eclipse/paho.mqtt.golang"

	"github.com/fabienpiette/jollymec-bridge/internal/ha"
	"github.com/fabienpiette/jollymec-bridge/internal/notify"
	"github.com/fabienpiette/jollymec-bridge/internal/pellets"
	"github.com/fabienpiette/jollymec-bridge/internal/stove"
)

type config struct {
	listen, moduleID, deviceName string
	mqttURL, mqttUser, mqttPass  string
	lang                         stove.Language
	poll                         time.Duration
	eepromPerDay                 int

	// Gotify notifications; off when gotifyURL is empty.
	gotifyURL, gotifyToken string
	notifyEvents           map[notify.Family]bool
	unreachableAfter       time.Duration

	// Pellet estimate; off when pellets.HopperKg is 0.
	pellets pellets.Config
}

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

var defaultDeviceName = map[stove.Language]string{stove.English: "Pellet stove", stove.French: "Poêle"}

func loadConfig() (config, error) {
	c := config{
		listen:   env("LISTEN", ":1857"),
		moduleID: strings.ToLower(strings.ReplaceAll(os.Getenv("MODULE_ID"), ":", "")),
		mqttURL:  os.Getenv("MQTT_URL"),
		mqttUser: os.Getenv("MQTT_USER"),
		mqttPass: os.Getenv("MQTT_PASSWORD"),
	}
	var err error
	if c.lang, err = stove.ParseLanguage(os.Getenv("STOVE_LANGUAGE")); err != nil {
		return c, err
	}
	c.deviceName = env("DEVICE_NAME", defaultDeviceName[c.lang])
	if c.mqttURL == "" {
		return c, fmt.Errorf("MQTT_URL is required (e.g. tcp://homeassistant.local:1883)")
	}
	if c.poll, err = time.ParseDuration(env("POLL_INTERVAL", "15s")); err != nil || c.poll < 5*time.Second {
		return c, fmt.Errorf("POLL_INTERVAL must be a duration ≥ 5s")
	}
	if c.eepromPerDay, err = strconv.Atoi(env("EEPROM_WRITES_PER_DAY", "20")); err != nil || c.eepromPerDay < 0 {
		return c, fmt.Errorf("EEPROM_WRITES_PER_DAY must be a non-negative integer")
	}
	if _, err := hex.DecodeString(c.moduleID); err != nil || len(c.moduleID) != 12 {
		return c, fmt.Errorf("MODULE_ID must be the module's MAC address, 12 hex digits (e.g. 2c3ae8123456); " +
			"if unsure, start with any value: the log shows the id of the module it rejects")
	}
	if err := loadNotifyConfig(&c); err != nil {
		return c, err
	}
	return c, loadPelletConfig(&c)
}

func loadPelletConfig(c *config) error {
	num := func(key, def string) (float64, error) {
		v, err := strconv.ParseFloat(env(key, def), 64)
		if err != nil {
			return 0, fmt.Errorf("%s must be a number", key)
		}
		return v, nil
	}
	hopper, err := num("PELLET_HOPPER_KG", "18")
	if err != nil {
		return err
	}
	p := pellets.Config{HopperKg: hopper}
	type field struct {
		key, def string
		dst      *float64
	}
	// The lifetime counters use these two even with the estimate off.
	for _, f := range []field{
		{"PELLET_BAG_KG", "15", &p.BagKg}, {"PELLET_KG_PER_HOUR_MIN", "0.62", &p.MinKgH},
		{"PELLET_KG_PER_HOUR_MAX", "1.88", &p.MaxKgH},
	} {
		if *f.dst, err = num(f.key, f.def); err != nil {
			return err
		}
	}
	for _, f := range []struct {
		name string
		v    float64
	}{
		{"PELLET_BAG_KG", p.BagKg},
		{"PELLET_KG_PER_HOUR_MIN", p.MinKgH},
		{"PELLET_KG_PER_HOUR_MAX", p.MaxKgH},
	} {
		if f.v <= 0 || math.IsNaN(f.v) || math.IsInf(f.v, 0) {
			return fmt.Errorf("%s must be a number > 0", f.name)
		}
	}
	if p.MinKgH > p.MaxKgH {
		return fmt.Errorf("PELLET_KG_PER_HOUR_MIN must not exceed PELLET_KG_PER_HOUR_MAX")
	}
	if hopper == 0 {
		c.pellets = p // estimate off: thresholds are not read or validated
		return nil
	}
	for _, f := range []field{
		{"PELLET_LOW_KG", "5", &p.LowKg},
		{"PELLET_CRITICAL_KG", "2", &p.CriticalKg}, {"SERVICE_INTERVAL_HOURS", "100", &p.ServiceHours},
	} {
		if *f.dst, err = num(f.key, f.def); err != nil {
			return err
		}
	}
	if err := p.Validate(); err != nil {
		return err
	}
	c.pellets = p
	return nil
}

func loadNotifyConfig(c *config) error {
	c.gotifyURL, c.gotifyToken = os.Getenv("GOTIFY_URL"), os.Getenv("GOTIFY_TOKEN")
	switch {
	case c.gotifyURL == "" && c.gotifyToken == "":
		return nil // notifications off
	case c.gotifyURL == "":
		return fmt.Errorf("GOTIFY_TOKEN is set but GOTIFY_URL is not")
	case c.gotifyToken == "":
		return fmt.Errorf("GOTIFY_URL is set but GOTIFY_TOKEN is not (a Gotify application token)")
	}
	u, err := url.Parse(c.gotifyURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("GOTIFY_URL must be an http(s) URL, e.g. http://gotify.lan:8083")
	}
	// The URL is logged and gets "/message" appended: it must carry no secret
	// (Gotify's docs show ?token=…) and nothing after the path.
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" || strings.HasSuffix(c.gotifyURL, "?") {
		return fmt.Errorf("GOTIFY_URL must be the server's base URL only (no credentials, ?token= or #); put the token in GOTIFY_TOKEN")
	}
	if c.notifyEvents, err = notify.ParseFamilies(os.Getenv("NOTIFY_EVENTS")); err != nil {
		return fmt.Errorf("NOTIFY_EVENTS: %w", err)
	}
	if c.unreachableAfter, err = time.ParseDuration(env("NOTIFY_UNREACHABLE_AFTER", "5m")); err != nil || c.unreachableAfter < time.Minute {
		return fmt.Errorf("NOTIFY_UNREACHABLE_AFTER must be a duration ≥ 1m")
	}
	return nil
}

// hub holds the latest state and fans commands into the active session.
type hub struct {
	mu       sync.Mutex
	last     *stove.State
	lastSeen time.Time
	cmds     chan stove.Command
}

func (h *hub) snapshot() (*stove.State, time.Time) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.last, h.lastSeen
}

func main() {
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo})))
	cfg, err := loadConfig()
	if err != nil {
		slog.Error("config", "err", err)
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	h := &hub{cmds: make(chan stove.Command, 8)}
	id := cfg.moduleID

	// --- Notifications (optional) -------------------------------------------
	var notifier *notify.Service // nil: every call is a no-op
	if cfg.gotifyURL != "" {
		var events []string
		for f := range cfg.notifyEvents {
			events = append(events, string(f))
		}
		slog.Info("notifications enabled", "gotify", cfg.gotifyURL, "events", strings.Join(events, ","),
			"unreachable_after", cfg.unreachableAfter)
		det := notify.NewDetector(notify.DetectorConfig{DeviceName: cfg.deviceName, Lang: cfg.lang,
			Enabled: cfg.notifyEvents, UnreachableAfter: cfg.unreachableAfter}, time.Now())
		gotify := &notify.Gotify{URL: cfg.gotifyURL, Token: cfg.gotifyToken}
		notifier = notify.NewService(det, notify.NewSender(gotify, 32, []time.Duration{2 * time.Second, 10 * time.Second, 30 * time.Second}))
		go notifier.Run(ctx)
	}

	// --- MQTT -----------------------------------------------------------
	publish := func(c mqtt.Client, topic string, retained bool, payload []byte) {
		t := c.Publish(topic, 1, retained, payload)
		if !t.WaitTimeout(5*time.Second) || t.Error() != nil {
			slog.Warn("mqtt publish failed", "topic", topic, "err", t.Error())
		}
	}
	var client mqtt.Client // set before Connect; read by the publishers below

	// --- Pellet estimate (optional) ------------------------------------------
	var pel *pelletHub // nil: disabled, every call is a no-op
	if cfg.pellets.HopperKg > 0 {
		pel = newPelletHub(cfg.pellets, func(b []byte) {
			if client != nil && client.IsConnected() {
				publish(client, ha.PelletsTopic(id), true, b)
			}
		}, notifier)
		slog.Info("pellet estimate enabled", "hopper_kg", cfg.pellets.HopperKg,
			"kg_per_hour", fmt.Sprintf("%g–%g", cfg.pellets.MinKgH, cfg.pellets.MaxKgH),
			"low_kg", cfg.pellets.LowKg, "critical_kg", cfg.pellets.CriticalKg, "service_hours", cfg.pellets.ServiceHours)
	}

	// --- Lifetime counters (always on) ---------------------------------------
	cnt := newCounterHub(cfg.pellets, func(b []byte) {
		if client != nil && client.IsConnected() {
			publish(client, ha.CountersTopic(id), true, b)
		}
	})

	opts := mqtt.NewClientOptions().
		AddBroker(cfg.mqttURL).
		SetClientID("jollymec-bridge-"+id).
		SetUsername(cfg.mqttUser).
		SetPassword(cfg.mqttPass).
		SetAutoReconnect(true).
		SetConnectRetry(true).
		SetMaxReconnectInterval(30*time.Second).
		SetWill(ha.BridgeStatusTopic, "offline", 1, true)
	opts.SetOnConnectHandler(func(c mqtt.Client) {
		slog.Info("mqtt connected", "broker", cfg.mqttURL)
		notifier.OnMQTT(true)
		publish(c, ha.BridgeStatusTopic, true, []byte("online"))
		for topic, payload := range ha.Discovery(id, cfg.deviceName, cfg.lang, cfg.pellets.HopperKg) {
			publish(c, topic, true, payload)
		}
		if pel != nil {
			// The retained message is the saved estimate (restored once) and
			// then the bridge's own echo, which the tracker ignores.
			c.Subscribe(ha.PelletsTopic(id), 1, func(_ mqtt.Client, m mqtt.Message) { pel.onRetained(m.Payload()) })
		}
		// Saved counters (restored once, then the bridge's own echo). If none
		// arrives, seed from the service hours; a no-op once restored.
		c.Subscribe(ha.CountersTopic(id), 1, func(_ mqtt.Client, m mqtt.Message) { cnt.onRetained(m.Payload()) })
		time.AfterFunc(counterSeedAfter, func() {
			h, ok := pel.serviceHours()
			cnt.seedIfUnrestored(h, ok)
		})
		c.Subscribe(ha.CommandPrefix(id)+"#", 1, func(_ mqtt.Client, m mqtt.Message) {
			suffix := strings.TrimPrefix(m.Topic(), ha.CommandPrefix(id))
			if a, ok, err := ha.ParsePelletCommand(suffix, m.Payload(), cfg.pellets.HopperKg); ok {
				if err == nil {
					err = pel.onAction(a)
				}
				if err != nil {
					slog.Warn("pellet command rejected", "topic", m.Topic(), "payload", string(m.Payload()), "err", err)
				}
				return
			}
			last, _ := h.snapshot()
			cmd, err := ha.CommandFor(suffix, m.Payload(), last)
			switch {
			case err != nil:
				slog.Warn("bad command", "topic", m.Topic(), "err", err)
			case cmd == nil:
				slog.Info("command skipped: already in that state", "topic", m.Topic(), "payload", string(m.Payload()))
			default:
				select {
				case h.cmds <- *cmd:
				default:
					slog.Warn("command queue full, dropped", "cmd", cmd.String())
				}
			}
		})
	})
	opts.SetConnectionLostHandler(func(_ mqtt.Client, err error) {
		slog.Warn("mqtt connection lost", "err", err)
		notifier.OnMQTT(false)
	})
	client = mqtt.NewClient(opts)
	client.Connect() // retries in the background (SetConnectRetry)

	onState := func(s stove.State) {
		h.mu.Lock()
		prev := h.last
		h.last, h.lastSeen = &s, time.Now()
		h.mu.Unlock()
		notifier.OnState(s)
		pel.onState(s)
		cnt.onState(s)
		if prev == nil || prev.Code != s.Code || prev.Setpoint != s.Setpoint || prev.Power != s.Power {
			slog.Info("stove", "state", s.Text, "code", s.Code, "room", s.RoomTemp, "setpoint", s.Setpoint, "power", s.Power)
		}
		if client.IsConnected() {
			publish(client, ha.StateTopic(id), true, ha.StatePayload(s, cfg.lang))
			publish(client, ha.AvailabilityTopic(id), true, []byte("online"))
		}
	}

	// Availability watchdog: the stove is "offline" when no fresh snapshot.
	go func() {
		t := time.NewTicker(10 * time.Second)
		defer t.Stop()
		online := false
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				_, seen := h.snapshot()
				fresh := !seen.IsZero() && time.Since(seen) < 4*cfg.poll
				if fresh != online && client.IsConnected() {
					online = fresh
					state := map[bool]string{true: "online", false: "offline"}[fresh]
					slog.Info("stove availability", "state", state)
					publish(client, ha.AvailabilityTopic(id), true, []byte(state))
				}
			}
		}
	}()

	// --- Module listener ---------------------------------------------------
	ln, err := net.Listen("tcp", cfg.listen)
	if err != nil {
		slog.Error("listen", "err", err)
		os.Exit(1)
	}
	go func() { <-ctx.Done(); ln.Close() }()
	slog.Info("waiting for the stove module", "listen", cfg.listen, "module", id, "poll", cfg.poll, "language", cfg.lang)

	scfg := stove.Config{
		ModuleID: id, PollInterval: cfg.poll,
		ReadTimeout: 10 * time.Second, WriteTimeout: 4 * time.Second, WriteRetries: 3,
		EEPROMWritesPerDay: cfg.eepromPerDay, Budget: &stove.Budget{},
		OnEvent: notifier.OnEvent, // nil-safe method value; never blocks the session
	}
	var cancelSession context.CancelFunc = func() {}
	var sessions sync.WaitGroup
	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				break
			}
			slog.Warn("accept", "err", err)
			continue
		}
		if tc, ok := conn.(*net.TCPConn); ok {
			_ = tc.SetKeepAlivePeriod(30 * time.Second)
		}
		slog.Info("module connected", "remote", conn.RemoteAddr().String())
		cancelSession() // the module reconnected: drop the old session
		sessions.Wait()
		notifier.ResetBaseline() // the first reading of a new session is a baseline
		sctx, cancel := context.WithCancel(ctx)
		cancelSession = cancel
		sessions.Go(func() {
			err := stove.Serve(sctx, conn, scfg, h.cmds, onState)
			if err != nil && !errors.Is(err, context.Canceled) {
				slog.Info("module session ended", "err", err)
			}
		})
	}
	cancelSession()
	sessions.Wait()
	if client.IsConnected() {
		publish(client, ha.AvailabilityTopic(id), true, []byte("offline"))
		publish(client, ha.BridgeStatusTopic, true, []byte("offline"))
		client.Disconnect(500)
	}
	slog.Info("stopped")
}
