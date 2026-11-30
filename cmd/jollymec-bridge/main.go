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
	"net"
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
	"github.com/fabienpiette/jollymec-bridge/internal/stove"
)

type config struct {
	listen, moduleID, deviceName string
	mqttURL, mqttUser, mqttPass  string
	lang                         stove.Language
	poll                         time.Duration
	eepromPerDay                 int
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
	return c, nil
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

	// --- MQTT -----------------------------------------------------------
	publish := func(c mqtt.Client, topic string, retained bool, payload []byte) {
		t := c.Publish(topic, 1, retained, payload)
		if !t.WaitTimeout(5*time.Second) || t.Error() != nil {
			slog.Warn("mqtt publish failed", "topic", topic, "err", t.Error())
		}
	}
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
		publish(c, ha.BridgeStatusTopic, true, []byte("online"))
		for topic, payload := range ha.Discovery(id, cfg.deviceName, cfg.lang) {
			publish(c, topic, true, payload)
		}
		c.Subscribe(ha.CommandPrefix(id)+"#", 1, func(_ mqtt.Client, m mqtt.Message) {
			suffix := strings.TrimPrefix(m.Topic(), ha.CommandPrefix(id))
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
	opts.SetConnectionLostHandler(func(_ mqtt.Client, err error) { slog.Warn("mqtt connection lost", "err", err) })
	client := mqtt.NewClient(opts)
	client.Connect() // retries in the background (SetConnectRetry)

	onState := func(s stove.State) {
		h.mu.Lock()
		prev := h.last
		h.last, h.lastSeen = &s, time.Now()
		h.mu.Unlock()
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
