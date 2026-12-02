// Package pellets estimates the pellets left in the hopper and the burning
// hours since the last service, from the stove's state and power readings.
//
// It is an estimate: consumption figures come from the manufacturer (at the
// lowest and highest power levels), the level is reset by the owner's
// refills and corrections, and an "out of pellets" alarm snaps it to zero.
package pellets

import (
	"errors"
	"fmt"
	"math"
	"time"
)

// Config holds the stove's figures. Defaults are a Jolly Mec Botero 2 8 kW.
type Config struct {
	HopperKg     float64 // hopper capacity
	BagKg        float64 // weight added by "+1 bag"
	MinKgH       float64 // consumption at power 1 / reduced output
	MaxKgH       float64 // consumption at power 5
	LowKg        float64 // "pellets low" threshold
	CriticalKg   float64 // "nearly empty" threshold
	ServiceHours float64 // burning hours between services; 0 disables the reminder
}

// Validate rejects inconsistent figures.
func (c Config) Validate() error {
	for name, v := range map[string]float64{"hopper": c.HopperKg, "bag": c.BagKg, "min rate": c.MinKgH,
		"max rate": c.MaxKgH, "low threshold": c.LowKg, "critical threshold": c.CriticalKg, "service interval": c.ServiceHours} {
		if v < 0 || math.IsNaN(v) {
			return fmt.Errorf("pellets: %s must not be negative", name)
		}
	}
	switch {
	case c.HopperKg == 0:
		return errors.New("pellets: hopper capacity must be > 0")
	case c.MinKgH > c.MaxKgH:
		return errors.New("pellets: consumption at power 1 must not exceed consumption at power 5")
	case c.CriticalKg >= c.LowKg:
		return errors.New("pellets: the nearly-empty threshold must be below the low threshold")
	case c.LowKg > c.HopperKg:
		return errors.New("pellets: the low threshold must not exceed the hopper capacity")
	case c.BagKg > c.HopperKg:
		return errors.New("pellets: a bag must not exceed the hopper capacity")
	}
	return nil
}

// maxGap is the longest interval between two readings that is integrated:
// beyond it, what the stove did in between is unknown.
const maxGap = 15 * time.Minute

// Rate is the consumption in kg/h for a state code and power level (1–5).
func Rate(c Config, code, power int) float64 {
	switch {
	case code == 7 || code == 8: // running, cleaning while running
		p := min(max(power, 1), 5)
		return c.MinKgH + (c.MaxKgH-c.MinKgH)*float64(p-1)/4
	case (code >= 1 && code <= 6) || code == 10: // ignition (pre-load), ECO
		return c.MinKgH
	}
	return 0
}

// Burning reports whether the stove is burning pellets in a state code
// (codes 6, 7, 8, 10).
func Burning(code int) bool { return (code >= 6 && code <= 8) || code == 10 }

const codeOutOfPellets = 12

// Alert is a threshold crossing worth notifying.
type Alert int

const (
	AlertLow      Alert = iota + 1 // level fell below the low threshold
	AlertCritical                  // level fell below the nearly-empty threshold
	AlertService                   // burning hours reached the service interval
)

// ActionKind is what the owner did.
type ActionKind int

const (
	ActionFull        ActionKind = iota + 1 // hopper filled to the top
	ActionBag                               // one bag added
	ActionSet                               // level corrected to Kg
	ActionServiceDone                       // service performed
)

// Action is an owner's input from Home Assistant.
type Action struct {
	Kind ActionKind
	Kg   float64 // for ActionSet
}

// Saved is the persisted state (a retained MQTT message).
type Saved struct {
	LevelKg      *float64  `json:"level_kg"`
	HoursLeft    *float64  `json:"hours_left"`
	ServiceHours float64   `json:"service_hours"`
	Updated      time.Time `json:"updated"`
}

// Tracker integrates consumption. It is not safe for concurrent use.
//
// Until restored (from the saved state, or by an owner's action) it keeps
// what it consumed aside and reports an unknown level, so a restart never
// overwrites the saved state and a late restore loses nothing.
type Tracker struct {
	cfg      Config
	restored bool
	level    *float64
	service  float64

	pendingKg, pendingH float64

	hasLast           bool
	lastCode, lastPow int
	lastAt            time.Time
	lowSent, critSent bool
	serviceSent       bool
}

// New starts an unrestored tracker.
func New(cfg Config, start time.Time) *Tracker { return &Tracker{cfg: cfg, lastAt: start} }

// Restored reports whether the level and counter are known to be current.
func (t *Tracker) Restored() bool { return t.restored }

// Level is the estimated kg left, nil when unknown.
func (t *Tracker) Level() *float64 {
	if !t.restored || t.level == nil {
		return nil
	}
	l := *t.level
	return &l
}

// HoursLeft is the level divided by the current rate, nil when unknown or
// when the stove is not consuming.
func (t *Tracker) HoursLeft() *float64 {
	l := t.Level()
	if l == nil || !t.hasLast {
		return nil
	}
	r := Rate(t.cfg, t.lastCode, t.lastPow)
	if r <= 0 {
		return nil
	}
	h := *l / r
	return &h
}

// ServiceHours is the burning time since the last service.
func (t *Tracker) ServiceHours() float64 { return t.service }

// OnState handles a stove reading.
func (t *Tracker) OnState(code, power int, now time.Time) []Alert {
	var out []Alert
	if t.hasLast {
		if dt := now.Sub(t.lastAt); dt > 0 && dt <= maxGap {
			h := dt.Hours()
			out = append(out, t.consume(Rate(t.cfg, t.lastCode, t.lastPow)*h)...)
			if Burning(t.lastCode) {
				out = append(out, t.addHours(h)...)
			}
		}
	}
	// Only a transition into 12 means "just ran out": a first reading of 12
	// (bridge restarted during an alarm) may predate a refill already saved.
	entering12 := code == codeOutOfPellets && t.hasLast && t.lastCode != codeOutOfPellets
	t.hasLast, t.lastCode, t.lastPow, t.lastAt = true, code, power, now
	if entering12 {
		// The stove itself reports an empty hopper: the estimate follows. The
		// alarm notification already says to refill, so no pellet alert.
		t.becomeRestored()
		zero := 0.0
		t.level, t.lowSent, t.critSent = &zero, true, true
	}
	return out
}

func (t *Tracker) consume(kg float64) []Alert {
	if kg <= 0 {
		return nil
	}
	if !t.restored {
		t.pendingKg += kg
		return nil
	}
	if t.level == nil {
		return nil
	}
	l := max(0, *t.level-kg)
	t.level = &l
	return t.checkLevel()
}

func (t *Tracker) addHours(h float64) []Alert {
	if !t.restored {
		t.pendingH += h
		return nil
	}
	t.service += h
	if t.cfg.ServiceHours > 0 && !t.serviceSent && t.service >= t.cfg.ServiceHours {
		t.serviceSent = true
		return []Alert{AlertService}
	}
	return nil
}

func (t *Tracker) checkLevel() []Alert {
	if t.level == nil {
		return nil
	}
	var out []Alert
	if !t.lowSent && *t.level < t.cfg.LowKg {
		t.lowSent = true
		out = append(out, AlertLow)
	}
	if !t.critSent && *t.level < t.cfg.CriticalKg {
		t.critSent = true
		out = append(out, AlertCritical)
	}
	return out
}

// becomeRestored is an owner's action or the stove's own report: newer than
// any saved state. Consumption kept aside is dropped (the level is set
// fresh), burning hours kept aside start the counter.
func (t *Tracker) becomeRestored() {
	if t.restored {
		return
	}
	t.restored, t.service, t.pendingKg, t.pendingH = true, t.pendingH, 0, 0
}

// Apply handles an owner's action.
func (t *Tracker) Apply(a Action, now time.Time) ([]Alert, error) {
	var l float64
	switch a.Kind {
	case ActionFull:
		l = t.cfg.HopperKg
	case ActionBag:
		l = t.cfg.BagKg
		if cur := t.Level(); cur != nil {
			l = min(*cur+t.cfg.BagKg, t.cfg.HopperKg)
		}
	case ActionSet:
		if a.Kg < 0 || a.Kg > t.cfg.HopperKg || math.IsNaN(a.Kg) {
			return nil, fmt.Errorf("pellet level %g outside 0–%g kg", a.Kg, t.cfg.HopperKg)
		}
		l = a.Kg
	case ActionServiceDone:
		t.becomeRestored()
		t.service, t.serviceSent = 0, false
		return nil, nil
	default:
		return nil, fmt.Errorf("unknown pellet action %d", a.Kind)
	}
	t.becomeRestored()
	t.level = &l
	if l >= t.cfg.LowKg {
		t.lowSent = false
	}
	if l >= t.cfg.CriticalKg {
		t.critSent = false
	}
	return t.checkLevel(), nil
}

// Restore applies the saved state, unless the tracker is already restored
// (an owner's action or the bridge's own echo is newer). It returns whether
// the state was used.
func (t *Tracker) Restore(s Saved) bool {
	if t.restored {
		return false
	}
	t.restored = true
	t.level = nil
	if s.LevelKg != nil {
		l := max(0, *s.LevelKg-t.pendingKg)
		t.level = &l
		// Alerts for a level already below a threshold were sent before the
		// restart: don't send them again.
		t.lowSent, t.critSent = l < t.cfg.LowKg, l < t.cfg.CriticalKg
	}
	t.service = s.ServiceHours + t.pendingH
	t.serviceSent = t.cfg.ServiceHours > 0 && t.service >= t.cfg.ServiceHours
	t.pendingKg, t.pendingH = 0, 0
	return true
}

// Save is the state to persist.
func (t *Tracker) Save(now time.Time) Saved {
	round := func(p *float64) *float64 {
		if p == nil {
			return nil
		}
		r := math.Round(*p*100) / 100
		return &r
	}
	return Saved{LevelKg: round(t.Level()), HoursLeft: round(t.HoursLeft()),
		ServiceHours: math.Round(t.service*100) / 100, Updated: now}
}
