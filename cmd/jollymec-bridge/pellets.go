package main

import (
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"sync"
	"time"

	"github.com/fabienpiette/jollymec-bridge/internal/notify"
	"github.com/fabienpiette/jollymec-bridge/internal/pellets"
	"github.com/fabienpiette/jollymec-bridge/internal/stove"
)

// pelletHub guards the tracker and decides when to publish its state. A nil
// *pelletHub (feature disabled) ignores everything.
type pelletHub struct {
	mu       sync.Mutex
	t        *pellets.Tracker
	publish  func([]byte) // retained publish of the pellets topic
	notifier *notify.Service

	lastLevel *float64
	lastAt    time.Time
}

const (
	pelletPublishStep  = 0.1 // kg
	pelletPublishEvery = 5 * time.Minute
)

func newPelletHub(cfg pellets.Config, publish func([]byte), n *notify.Service) *pelletHub {
	return &pelletHub{t: pellets.New(cfg, time.Now()), publish: publish, notifier: n}
}

// saveLocked returns the payload to publish, or nil. The tracker publishes
// nothing until restored, so a restart never overwrites the saved state.
func (p *pelletHub) saveLocked(force bool, now time.Time) []byte {
	if !p.t.Restored() {
		return nil
	}
	l := p.t.Level()
	moved := (l == nil) != (p.lastLevel == nil) || (l != nil && math.Abs(*l-*p.lastLevel) >= pelletPublishStep)
	if !force && !moved && now.Sub(p.lastAt) < pelletPublishEvery {
		return nil
	}
	p.lastLevel, p.lastAt = l, now
	b, _ := json.Marshal(p.t.Save(now))
	return b
}

func (p *pelletHub) after(alerts []pellets.Alert, payload []byte, level, left *float64) {
	if payload != nil {
		p.publish(payload)
	}
	p.notifier.OnPellets(alerts, level, left)
}

func (p *pelletHub) onState(s stove.State) {
	if p == nil {
		return
	}
	now := time.Now()
	p.mu.Lock()
	alerts := p.t.OnState(s.Code, s.Power, now)
	payload := p.saveLocked(len(alerts) > 0, now)
	level, left := p.t.Level(), p.t.HoursLeft()
	p.mu.Unlock()
	p.after(alerts, payload, level, left)
}

// onRetained handles the retained pellets topic: the saved state on start,
// the bridge's own publications afterwards (ignored by the tracker).
func (p *pelletHub) onRetained(b []byte) {
	if p == nil {
		return
	}
	var s pellets.Saved
	if err := json.Unmarshal(b, &s); err != nil {
		slog.Warn("pellet state unreadable, ignored", "err", err)
		return
	}
	p.mu.Lock()
	ok := p.t.Restore(s)
	if ok {
		p.lastLevel, p.lastAt = p.t.Level(), time.Now()
	}
	level, svc := p.t.Level(), p.t.ServiceHours()
	p.mu.Unlock()
	if ok {
		slog.Info("pellet state restored", "level_kg", fmtKg(level), "service_hours", svc)
	}
}

func (p *pelletHub) onAction(a pellets.Action) error {
	if p == nil {
		return errors.New("pellet estimate disabled (PELLET_HOPPER_KG=0)")
	}
	now := time.Now()
	p.mu.Lock()
	alerts, err := p.t.Apply(a, now)
	var payload []byte
	if err == nil {
		payload = p.saveLocked(true, now)
	}
	level, left := p.t.Level(), p.t.HoursLeft()
	p.mu.Unlock()
	if err != nil {
		return err
	}
	slog.Info("pellet estimate updated", "level_kg", fmtKg(level))
	p.after(alerts, payload, level, left)
	return nil
}

func (p *pelletHub) level() *float64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.t.Level()
}

// serviceHours is the burning hours since the last service; false when the
// estimate is disabled (nil p) or not restored yet.
func (p *pelletHub) serviceHours() (float64, bool) {
	if p == nil {
		return 0, false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.t.Restored() {
		return 0, false
	}
	return p.t.ServiceHours(), true
}

func fmtKg(v *float64) any {
	if v == nil {
		return "unknown"
	}
	return math.Round(*v*10) / 10
}
