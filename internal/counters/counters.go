// Package counters keeps lifetime burning hours and pellet kilograms, from
// the stove's state and power readings.
//
// Unlike the pellet level, these totals never reset: only Restore (the saved
// retained message) or Seed (first start) set them. They use the same
// integration rules as package pellets.
package counters

import (
	"math"
	"time"

	"github.com/fabienpiette/jollymec-bridge/internal/pellets"
)

// maxGap is the longest interval between two readings that is integrated:
// beyond it, what the stove did in between is unknown.
const maxGap = 15 * time.Minute

// Counters is the persisted state (a retained MQTT message).
type Counters struct {
	BurnHoursTotal float64   `json:"burn_hours_total"`
	KgTotal        float64   `json:"kg_total"`
	BagKg          float64   `json:"bag_kg"`
	Updated        time.Time `json:"updated"`
}

// Tracker integrates burning time and consumption. It is not safe for
// concurrent use.
//
// Until restored it keeps what it measured aside, so a restart never
// overwrites the saved totals and a late restore loses nothing.
type Tracker struct {
	cfg      pellets.Config
	restored bool
	hours    float64
	kg       float64

	pendingH, pendingKg float64

	hasLast           bool
	lastCode, lastPow int
	lastAt            time.Time
}

// New starts an unrestored tracker.
func New(cfg pellets.Config, start time.Time) *Tracker { return &Tracker{cfg: cfg, lastAt: start} }

// Restored reports whether the totals are known to be current.
func (t *Tracker) Restored() bool { return t.restored }

// Hours is the lifetime burning hours (only what was kept aside before restore).
func (t *Tracker) Hours() float64 {
	if !t.restored {
		return t.pendingH
	}
	return t.hours
}

// OnState handles a stove reading.
func (t *Tracker) OnState(code, power int, now time.Time) {
	if t.hasLast {
		if dt := now.Sub(t.lastAt); dt > 0 && dt <= maxGap {
			h := dt.Hours()
			kg := pellets.Rate(t.cfg, t.lastCode, t.lastPow) * h
			if !pellets.Burning(t.lastCode) {
				h = 0
			}
			if t.restored {
				t.hours += h
				t.kg += kg
			} else {
				t.pendingH += h
				t.pendingKg += kg
			}
		}
	}
	t.hasLast, t.lastCode, t.lastPow, t.lastAt = true, code, power, now
}

// Restore applies the saved totals, adding what was kept aside. It returns
// false when the tracker was already restored or seeded.
func (t *Tracker) Restore(c Counters) bool {
	if t.restored {
		return false
	}
	t.finish(c.BurnHoursTotal, c.KgTotal)
	return true
}

// Seed starts the totals on first start, from the burning hours already
// counted since the last service. It returns false when already restored or
// seeded.
func (t *Tracker) Seed(serviceHours float64) bool {
	if t.restored {
		return false
	}
	t.finish(serviceHours, 0)
	return true
}

func (t *Tracker) finish(hours, kg float64) {
	t.restored = true
	t.hours, t.kg = hours+t.pendingH, kg+t.pendingKg
	t.pendingH, t.pendingKg = 0, 0
}

// Save is the state to persist, rounded to 0.01.
func (t *Tracker) Save(now time.Time) Counters {
	round := func(v float64) float64 { return math.Round(v*100) / 100 }
	h, kg := t.hours, t.kg
	if !t.restored {
		h, kg = t.pendingH, t.pendingKg
	}
	return Counters{BurnHoursTotal: round(h), KgTotal: round(kg), BagKg: t.cfg.BagKg, Updated: now}
}
