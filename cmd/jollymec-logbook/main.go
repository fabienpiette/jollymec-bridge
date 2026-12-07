// jollymec-logbook is the optional maintenance logbook for the Jolly Mec stove.
// It subscribes to the bridge's MQTT topics, records events (alarms, refills,
// services, daily summaries), and provides a web UI for the maintenance log.
//
// Configuration is read from the environment; see README.md.
package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	_ "time/tzdata" // scratch image has no zoneinfo; TZ must still work

	mqtt "github.com/eclipse/paho.mqtt.golang"

	"github.com/fabienpiette/jollymec-bridge/internal/logbook/ingest"
	"github.com/fabienpiette/jollymec-bridge/internal/logbook/reminders"
	"github.com/fabienpiette/jollymec-bridge/internal/logbook/store"
	"github.com/fabienpiette/jollymec-bridge/internal/notify"
)

func main() {
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo})))

	cfg, err := loadConfig()
	if err != nil {
		slog.Error("config", "err", err)
		os.Exit(2)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	// --- Store --------------------------------------------------------
	s, err := store.Open(cfg.dataDir)
	if err != nil {
		slog.Error("open store", "dir", cfg.dataDir, "err", err)
		os.Exit(1)
	}
	defer s.Close()

	// Seed starter tasks (manual tasks from the Botero 2 manual)
	if err := s.SeedStarterTasks(ctx, cfg.lang); err != nil {
		slog.Error("seed starter tasks", "err", err)
		os.Exit(1)
	}

	// --- MQTT client ---------------------------------------------------
	mqttClient := newMQTTClient(cfg, s)

	// --- Ingest (MQTT -> entries) --------------------------------------
	publishFunc := func(topic string, payload []byte) error {
		return mqttClient.doPublish(topic, payload)
	}
	ing := ingest.New(s, ingest.Config{
		ModuleID: cfg.moduleID,
		Lang:     cfg.lang,
		Loc:      time.Local,
	}, publishFunc)

	// Set the topics for MQTT subscription
	mqttClient.topics = ing.Topics()

	// Wire MQTT messages to ingest
	mqttClient.onMessage = func(topic string, payload []byte) {
		if err := ing.Handle(ctx, topic, payload, time.Now()); err != nil {
			slog.Warn("ingest failed", "topic", topic, "err", err)
		}
	}

	// --- Reminders -----------------------------------------------------
	// Build the reminders clock from ingest and store
	var notifier *reminders.Notifier
	var reminderSender *notify.Sender

	if cfg.gotifyURL != "" && cfg.gotifyToken != "" {
		gotify := &notify.Gotify{URL: cfg.gotifyURL, Token: cfg.gotifyToken}
		reminderSender = notify.NewSender(gotify, 32, []time.Duration{2 * time.Second, 10 * time.Second, 30 * time.Second})
		go reminderSender.Run(ctx)
	}

	notifier = reminders.NewNotifier(s, reminderSender, cfg.lang)

	// closure over store.HeatingDaysSince for the reminders clock
	heatingDaysSince := func(since time.Time) int {
		n, err := s.HeatingDaysSince(ctx, since, time.Local)
		if err != nil {
			slog.Warn("HeatingDaysSince failed", "err", err)
			return 0
		}
		return n
	}

	// Reminders check: every 10 minutes and on hours changed (debounced 5s)
	var reminderMu sync.Mutex
	var lastReminderCheck time.Time

	checkReminders := func() {
		reminderMu.Lock()
		defer reminderMu.Unlock()
		now := time.Now()
		if now.Sub(lastReminderCheck) < 5*time.Second {
			return
		}
		lastReminderCheck = now

		// Get current hours
		hours, _ := ing.Hours()
		firstRunHours := ing.FirstRunHours()
		firstRun, err := s.FirstRun(ctx)
		if err != nil {
			slog.Warn("get first run failed", "err", err)
			return
		}

		clock := reminders.Clock{
			Now:           now,
			Hours:         hours,
			FirstRunHours: firstRunHours,
			Loc:           time.Local,
			FirstRun:      firstRun,
			HeatingDaysSince: func(t time.Time) int {
				return heatingDaysSince(t)
			},
		}

		tasks, err := s.Tasks(ctx)
		if err != nil {
			slog.Warn("get tasks failed", "err", err)
			return
		}

		var statuses []reminders.Status
		for _, task := range tasks {
			statuses = append(statuses, reminders.Evaluate(task, clock))
		}

		if err := notifier.Check(ctx, statuses); err != nil {
			slog.Warn("reminder check failed", "err", err)
		}
	}

	ing.OnHoursChanged(func() {
		checkReminders()
	})

	// Start reminder ticker (every 10 minutes)
	reminderTicker := time.NewTicker(10 * time.Minute)
	defer reminderTicker.Stop()
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-reminderTicker.C:
				checkReminders()
			}
		}
	}()

	// --- Ticker (daily summary) ------------------------------------------
	tickTicker := time.NewTicker(1 * time.Minute)
	defer tickTicker.Stop()
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-tickTicker.C:
				if err := ing.Tick(ctx, time.Now()); err != nil {
					slog.Warn("tick failed", "err", err)
				}
			}
		}
	}()

	// --- HTTP server -----------------------------------------------------
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("ok"))
	})

	server := &http.Server{
		Addr:              cfg.listen,
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		slog.Info("http server starting", "addr", cfg.listen)
		if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			slog.Error("http server failed", "err", err)
		}
	}()

	// --- MQTT connect ---------------------------------------------------
	mqttClient.connect()

	// --- Wait for shutdown ------------------------------------------------
	<-ctx.Done()
	slog.Info("shutting down")

	// Shutdown HTTP
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer shutdownCancel()
	if err := server.Shutdown(shutdownCtx); err != nil {
		slog.Error("http shutdown failed", "err", err)
	}

	// Disconnect MQTT
	mqttClient.disconnect()

	slog.Info("stopped")
}

// mqttClient wraps the Paho MQTT client for the logbook.
type mqttClient struct {
	cfg       config
	store     *store.Store
	client    mqtt.Client
	topics    []string
	onMessage func(topic string, payload []byte)
	publish   func(topic string, payload []byte) error
}

func newMQTTClient(cfg config, s *store.Store) *mqttClient {
	return &mqttClient{
		cfg:   cfg,
		store: s,
	}
}

func (c *mqttClient) doPublish(topic string, payload []byte) error {
	if c.client == nil || !c.client.IsConnected() {
		return fmt.Errorf("MQTT not connected")
	}
	t := c.client.Publish(topic, 1, false, payload)
	if !t.WaitTimeout(5 * time.Second) {
		return fmt.Errorf("publish timeout")
	}
	if t.Error() != nil {
		return t.Error()
	}
	return nil
}

func (c *mqttClient) connect() {
	opts := mqtt.NewClientOptions().
		AddBroker(c.cfg.mqttURL).
		SetClientID("jollymec-logbook-" + c.cfg.moduleID).
		SetUsername(c.cfg.mqttUser).
		SetPassword(c.cfg.mqttPass).
		SetAutoReconnect(true).
		SetConnectRetry(true).
		SetMaxReconnectInterval(30 * time.Second)

	opts.SetOnConnectHandler(func(client mqtt.Client) {
		slog.Info("MQTT connected", "broker", c.cfg.mqttURL)
		// Subscribe to all ingest topics
		for _, topic := range c.topics {
			if token := client.Subscribe(topic, 1, c.onMQTTMessage); token.Wait() && token.Error() != nil {
				slog.Error("MQTT subscribe failed", "topic", topic, "err", token.Error())
			} else {
				slog.Info("MQTT subscribed", "topic", topic)
			}
		}
	})

	opts.SetConnectionLostHandler(func(client mqtt.Client, err error) {
		slog.Warn("MQTT connection lost", "err", err)
	})

	c.client = mqtt.NewClient(opts)
	if token := c.client.Connect(); token.Wait() && token.Error() != nil {
		slog.Error("MQTT initial connect failed", "err", token.Error())
		// Retry in background - auto-reconnect is enabled
	}
}

func (c *mqttClient) disconnect() {
	if c.client != nil {
		c.client.Disconnect(500)
	}
}

func (c *mqttClient) onMQTTMessage(client mqtt.Client, msg mqtt.Message) {
	if c.onMessage != nil {
		c.onMessage(msg.Topic(), msg.Payload())
	}
}
