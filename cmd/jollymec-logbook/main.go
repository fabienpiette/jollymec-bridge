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
	"sync/atomic"
	"syscall"
	"time"

	_ "time/tzdata" // scratch image has no zoneinfo; TZ must still work

	mqtt "github.com/eclipse/paho.mqtt.golang"

	"github.com/fabienpiette/jollymec-bridge/internal/logbook/auth"
	"github.com/fabienpiette/jollymec-bridge/internal/logbook/ingest"
	"github.com/fabienpiette/jollymec-bridge/internal/logbook/reminders"
	"github.com/fabienpiette/jollymec-bridge/internal/logbook/store"
	"github.com/fabienpiette/jollymec-bridge/internal/logbook/web"
	"github.com/fabienpiette/jollymec-bridge/internal/notify"
)

var version = "dev"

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
	mqttClient := newMQTTClient(cfg)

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

	// Track MQTT connection state via callbacks with atomic flag
	var mqttConnected atomic.Bool
	mqttClient.onConnect = func() {
		mqttConnected.Store(true)
		slog.Info("MQTT connected", "broker", cfg.mqttURL)
	}
	mqttClient.onConnectionLost = func(err error) {
		mqttConnected.Store(false)
		slog.Warn("MQTT connection lost", "err", err)
	}

	// --- Reminders -----------------------------------------------------
	// Build the reminders notifier
	var reminderSender *notify.Sender
	var sender reminders.Sender // interface type for nil-checking

	if cfg.gotifyURL != "" && cfg.gotifyToken != "" {
		gotify := &notify.Gotify{URL: cfg.gotifyURL, Token: cfg.gotifyToken}
		reminderSender = notify.NewSender(gotify, 32, []time.Duration{2 * time.Second, 10 * time.Second, 30 * time.Second})
		go reminderSender.Run(ctx)
		sender = reminderSender
	}

	notifier := reminders.NewNotifier(s, sender, cfg.lang)

	// closure over store.HeatingDaysSince for the reminders clock
	heatingDaysSince := func(since time.Time) int {
		n, err := s.HeatingDaysSince(ctx, since, time.Local)
		if err != nil {
			slog.Warn("HeatingDaysSince failed", "err", err)
			return 0
		}
		return n
	}

	// evaluateAll evaluates all tasks for reminders, used by both notifier and web.
	// It uses the EvaluateAll function from the reminders package.
	evaluateAll := func(ctx context.Context) ([]reminders.Status, error) {
		hours, _ := ing.Hours()
		firstRunHours := ing.FirstRunHours()
		firstRun, err := s.FirstRun(ctx)
		if err != nil {
			return nil, fmt.Errorf("get first run failed: %w", err)
		}
		return reminders.EvaluateAll(ctx, s, hours, firstRunHours, time.Local, firstRun, heatingDaysSince)
	}

	// Reminders check with proper debounce using a timer
	var reminderMu sync.Mutex
	var reminderTimer *time.Timer

	// doCheckReminders performs the actual reminder check using evaluateAll
	doCheckReminders := func() {
		if err := checkPellets(ctx, s, notifier, time.Now(), time.Local); err != nil {
			slog.Warn("pellet stock check failed", "err", err)
		}
		statuses, err := evaluateAll(ctx)
		if err != nil {
			slog.Warn("evaluateAll failed", "err", err)
			return
		}
		if err := notifier.Check(ctx, statuses); err != nil {
			slog.Warn("reminder check failed", "err", err)
		}
	}

	// checkReminders debounces calls to doCheckReminders with a 5s timer
	checkReminders := func() {
		reminderMu.Lock()
		defer reminderMu.Unlock()

		// If timer is already armed, stop and reset it
		if reminderTimer != nil {
			reminderTimer.Stop()
		}

		// Arm a new timer for 5 seconds debounce
		reminderTimer = time.AfterFunc(5*time.Second, doCheckReminders)
	}

	// Wire OnHoursChanged to trigger debounced reminders check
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

	// Run initial reminders check after MQTT is connected or after 30s timeout
	go func() {
		select {
		case <-time.After(30 * time.Second):
			checkReminders()
		case <-ctx.Done():
			return
		}
	}()

	// --- Ticker (daily summary, abandoned invoice uploads) ----------------
	sweepImports := func() {
		if n, err := web.SweepImports(cfg.dataDir, 24*time.Hour); err != nil {
			slog.Warn("sweep invoice uploads", "err", err)
		} else if n > 0 {
			slog.Info("removed abandoned invoice uploads", "count", n)
		}
	}
	sweepImports()
	lastSweep := time.Now()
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
				if time.Since(lastSweep) >= time.Hour {
					sweepImports()
					lastSweep = time.Now()
				}
			}
		}
	}()

	// --- HTTP server -----------------------------------------------------
	// Build web handler
	var login *auth.OIDC
	if cfg.oidc != nil {
		if login, err = auth.New(*cfg.oidc, s, time.Now); err != nil {
			slog.Error("login settings", "err", err)
			os.Exit(1)
		}
		if len(cfg.oidc.Allowed) == 0 {
			slog.Warn("OIDC_ALLOWED_SUBS is empty: nobody can log in; the refusal page shows the id to add")
		}
		slog.Info("login required", "issuer", cfg.oidc.Issuer)
	}
	webHandler := web.New(web.Deps{
		Auth:               login,
		Store:              s,
		Lang:               cfg.lang,
		Loc:                time.Local,
		Currency:           cfg.currency,
		UserHeader:         cfg.userHeader,
		BasePath:           cfg.basePath,
		Version:            version,
		MaxUploadBytes:     int64(cfg.maxUploadMB) << 20,
		Hours:              ing.Hours,
		PublishServiceDone: ing.PublishServiceDone,
		Reminders: func(ctx context.Context) ([]web.ReminderStatus, error) {
			statuses, err := evaluateAll(ctx)
			if err != nil {
				return nil, err
			}
			// Convert reminders.Status to web.ReminderStatus. All states are
			// returned so the tasks page can show every task's progress; the
			// journal only displays the due and soon ones.
			var result []web.ReminderStatus
			for _, st := range statuses {
				result = append(result, web.ReminderStatus{
					Task:      st.Task,
					State:     string(st.State),
					HoursLeft: st.HoursLeft,
					DaysLeft:  st.DaysLeft,
					Deadline:  st.Deadline,
					Progress:  st.Progress,
				})
			}
			return result, nil
		},
		Status: func() web.StatusInfo {
			return web.StatusInfo{
				MQTTConnected: mqttConnected.Load(),
				BridgeOnline:  ing.Status().BridgeOnline,
				GotifyEnabled: cfg.gotifyURL != "" && cfg.gotifyToken != "",
				LastMessage:   ing.Status().LastMessage,
			}
		},
	})

	server := &http.Server{
		Addr:              cfg.listen,
		Handler:           webHandler,
		ReadHeaderTimeout: 10 * time.Second,
	}

	// Start HTTP server and handle listen errors
	go func() {
		slog.Info("http server starting", "addr", cfg.listen)
		if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			slog.Error("http server failed", "err", err)
			// Cancel context to trigger graceful shutdown
			stop()
		}
	}()

	// --- MQTT connect (non-blocking) ------------------------------------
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
	cfg              config
	client           mqtt.Client
	topics           []string
	onMessage        func(topic string, payload []byte)
	onConnect        func()
	onConnectionLost func(err error)
}

func newMQTTClient(cfg config) *mqttClient {
	return &mqttClient{
		cfg: cfg,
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
		if c.onConnect != nil {
			c.onConnect()
		}
	})

	opts.SetConnectionLostHandler(func(client mqtt.Client, err error) {
		slog.Warn("MQTT connection lost", "err", err)
		if c.onConnectionLost != nil {
			c.onConnectionLost(err)
		}
	})

	c.client = mqtt.NewClient(opts)
	// Do not wait on Connect() - it blocks and auto-reconnect handles failures
	c.client.Connect()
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
