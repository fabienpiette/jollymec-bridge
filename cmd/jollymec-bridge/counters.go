package main

import (
	"encoding/json"
	"log/slog"
	"math"
	"sync"
	"time"

	"github.com/fabienpiette/jollymec-bridge/internal/counters"
	"github.com/fabienpiette/jollymec-bridge/internal/pellets"
	"github.com/fabienpiette/jollymec-bridge/internal/stove"
)

const (
	counterSeedAfter    = 10 * time.Second // wait for the retained message before seeding
	counterPublishStep  = 0.01             // h
	counterPublishEvery = 5 * time.Minute
)

// counterHub guards the lifetime counters and decides when to publish them.
// It publishes nothing until the saved state is restored or seeded, so a
// restart never overwrites the totals.
type counterHub struct {
	mu      sync.Mutex
	t       *counters.Tracker
	publish func([]byte) // retained publish of the counters topic
	clock   func() time.Time

	lastHours float64
	lastAt    time.Time // zero: nothing published yet
}

func newCounterHub(cfg pellets.Config, publish func([]byte)) *counterHub {
	return &counterHub{t: counters.New(cfg, time.Now()), publish: publish, clock: time.Now}
}

// saveLocked returns the payload to publish, or nil.
func (c *counterHub) saveLocked(force bool, now time.Time) []byte {
	if !c.t.Restored() {
		return nil
	}
	h := c.t.Hours()
	if !force && !c.lastAt.IsZero() && math.Abs(h-c.lastHours) < counterPublishStep && now.Sub(c.lastAt) < counterPublishEvery {
		return nil
	}
	c.lastHours, c.lastAt = h, now
	b, _ := json.Marshal(c.t.Save(now))
	return b
}

func (c *counterHub) onState(s stove.State) {
	now := c.clock()
	c.mu.Lock()
	c.t.OnState(s.Code, s.Power, now)
	payload := c.saveLocked(false, now)
	c.mu.Unlock()
	if payload != nil {
		c.publish(payload)
	}
}

func validCounters(s counters.Counters) bool {
	for _, v := range []float64{s.BurnHoursTotal, s.KgTotal} {
		if v < 0 || math.IsNaN(v) || math.IsInf(v, 0) {
			return false
		}
	}
	return true
}

// onRetained handles the retained counters topic: the saved totals on start,
// the bridge's own publications afterwards (ignored by the tracker).
func (c *counterHub) onRetained(b []byte) {
	var s counters.Counters
	if err := json.Unmarshal(b, &s); err != nil {
		slog.Warn("counters unreadable, ignored", "err", err)
		return
	}
	if !validCounters(s) {
		slog.Warn("counters invalid, ignored", "burn_hours_total", s.BurnHoursTotal, "kg_total", s.KgTotal)
		return
	}
	c.mu.Lock()
	ok := c.t.Restore(s)
	h := c.t.Hours()
	c.mu.Unlock()
	if ok {
		slog.Info("counters restored", "burn_hours_total", math.Round(h*100)/100)
	}
}

// seedIfUnrestored starts the totals when no saved message arrived: from the
// hours since the last service when known, else from zero. A no-op once
// restored, so it is safe to call on every reconnect.
func (c *counterHub) seedIfUnrestored(serviceHours float64, ok bool) {
	if !ok {
		serviceHours = 0
	}
	now := c.clock()
	c.mu.Lock()
	seeded := c.t.Seed(serviceHours)
	var payload []byte
	if seeded {
		payload = c.saveLocked(true, now)
	}
	c.mu.Unlock()
	if !seeded {
		return
	}
	slog.Info("counters seeded", "burn_hours_total", serviceHours)
	if payload != nil {
		c.publish(payload)
	}
}
