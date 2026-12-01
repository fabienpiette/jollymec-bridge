package notify

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/fabienpiette/jollymec-bridge/internal/pellets"
	"github.com/fabienpiette/jollymec-bridge/internal/stove"
)

// Family groups notifications; each can be enabled separately.
type Family string

const (
	FamilyUnreachable Family = "unreachable"
	FamilyFault       Family = "fault"
	FamilyCommand     Family = "command"
	FamilyLifecycle   Family = "lifecycle"
	FamilyPellets     Family = "pellets" // pellet estimate low / nearly empty, service due
)

var allFamilies = []Family{FamilyUnreachable, FamilyFault, FamilyCommand, FamilyLifecycle, FamilyPellets}

// Gotify priorities (0–10).
const (
	prioAlert     = 8
	prioBack      = 5
	prioCommand   = 5
	prioLifecycle = 2
)

// ParseFamilies parses a comma-separated list; "" enables every family.
func ParseFamilies(s string) (map[Family]bool, error) {
	out := map[Family]bool{}
	if strings.TrimSpace(s) == "" {
		for _, f := range allFamilies {
			out[f] = true
		}
		return out, nil
	}
	for _, part := range strings.Split(s, ",") {
		f := Family(strings.ToLower(strings.TrimSpace(part)))
		known := false
		for _, k := range allFamilies {
			known = known || f == k
		}
		if !known {
			return nil, fmt.Errorf("unknown notification event %q (want unreachable, fault, command, lifecycle, pellets)", part)
		}
		out[f] = true
	}
	return out, nil
}

// DetectorConfig tunes a Detector.
type DetectorConfig struct {
	DeviceName       string
	Lang             stove.Language
	Enabled          map[Family]bool
	UnreachableAfter time.Duration
}

// Detector turns stove states, session events and MQTT changes into
// messages. It is not safe for concurrent use.
type Detector struct {
	cfg DetectorConfig
	tx  texts

	lastReading time.Time
	stoveDown   bool
	mqttLostAt  time.Time // zero while connected
	mqttDown    bool

	prev      *int // last code; nil until the baseline reading
	fromOff   bool // the current ignition started from Off
	budgetDay string
}

// NewDetector starts the clocks at start: no reading or no MQTT connection
// within UnreachableAfter of it raises an alert.
func NewDetector(cfg DetectorConfig, start time.Time) *Detector {
	tx, ok := catalog[cfg.Lang]
	if !ok {
		tx = catalog[stove.English]
	}
	return &Detector{cfg: cfg, tx: tx, lastReading: start, mqttLostAt: start}
}

func (d *Detector) msg(f Family, prio int, title, body string) []Message {
	if !d.cfg.Enabled[f] {
		return nil
	}
	return []Message{{Title: title, Body: body, Priority: prio}}
}

// ResetBaseline makes the next reading a baseline (new module session).
func (d *Detector) ResetBaseline() { d.prev = nil }

// OnState handles a fresh stove reading.
func (d *Detector) OnState(s stove.State, now time.Time) []Message {
	var out []Message
	name, tx := d.cfg.DeviceName, d.tx
	d.lastReading = now
	if d.stoveDown {
		d.stoveDown = false
		out = append(out, d.msg(FamilyUnreachable, prioBack, fmt.Sprintf(tx.back, name),
			fmt.Sprintf(tx.backBody, stove.StateText(s.Code, d.cfg.Lang), s.RoomTemp))...)
	}
	c := s.Code
	if d.prev == nil {
		d.prev, d.fromOff = &c, false
		return out
	}
	p := *d.prev
	*d.prev = c
	if c == p {
		return out
	}
	switch {
	case stove.IsIgnition(c) && !stove.IsIgnition(p):
		d.fromOff = p == stove.CodeOff
	case c == stove.CodeRunning && stove.IsIgnition(p):
		if d.fromOff {
			out = append(out, d.msg(FamilyLifecycle, prioLifecycle, fmt.Sprintf(tx.lit, name),
				fmt.Sprintf(tx.litBody, s.Setpoint, s.RoomTemp))...)
		}
		d.fromOff = false
	case c == stove.CodeOff:
		if stove.IsIgnition(p) && d.cfg.Enabled[FamilyFault] {
			out = append(out, d.msg(FamilyFault, prioAlert, fmt.Sprintf(tx.ignition, name), tx.ignitionBody)...)
		} else {
			out = append(out, d.msg(FamilyLifecycle, prioLifecycle, fmt.Sprintf(tx.off, name),
				fmt.Sprintf(tx.offBody, s.RoomTemp))...)
		}
		d.fromOff = false
	}
	if stove.IsAlarm(c) {
		out = append(out, d.msg(FamilyFault, prioAlert, fmt.Sprintf(tx.alarm, name, stove.StateText(c, d.cfg.Lang)),
			strings.TrimSpace(fmt.Sprintf(tx.alarmBody, c)+" "+tx.alarmAdvice[c]))...)
	} else if !stove.IsKnownCode(c) {
		out = append(out, d.msg(FamilyFault, prioAlert, fmt.Sprintf(tx.unknown, name, c), fmt.Sprintf(tx.unknownBody, c))...)
	}
	return out
}

// OnEvent handles a session event.
func (d *Detector) OnEvent(e stove.Event, now time.Time) []Message {
	name, tx := d.cfg.DeviceName, d.tx
	switch e.Kind {
	case stove.EventWriteGaveUp:
		return d.msg(FamilyCommand, prioCommand, fmt.Sprintf(tx.gaveUp, name), fmt.Sprintf(tx.gaveUpBody, e.Cmd))
	case stove.EventBudgetReached:
		if day := now.Format("2006-01-02"); day != d.budgetDay {
			d.budgetDay = day
			return d.msg(FamilyCommand, prioCommand, fmt.Sprintf(tx.budget, name), fmt.Sprintf(tx.budgetBody, e.Cmd))
		}
	}
	return nil
}

// OnMQTT records the broker connection state.
func (d *Detector) OnMQTT(connected bool, now time.Time) []Message {
	if connected {
		d.mqttLostAt = time.Time{}
		if d.mqttDown {
			d.mqttDown = false
			return d.msg(FamilyUnreachable, prioBack, fmt.Sprintf(d.tx.mqttBack, d.cfg.DeviceName), d.tx.mqttBackBody)
		}
		return nil
	}
	if d.mqttLostAt.IsZero() {
		d.mqttLostAt = now
	}
	return nil
}

// Tick raises the "unreachable" alerts; call it periodically.
func (d *Detector) Tick(now time.Time) []Message {
	var out []Message
	after, name := d.cfg.UnreachableAfter, d.cfg.DeviceName
	if !d.stoveDown && now.Sub(d.lastReading) >= after {
		d.stoveDown = true
		out = append(out, d.msg(FamilyUnreachable, prioAlert, fmt.Sprintf(d.tx.unreachable, name),
			fmt.Sprintf(d.tx.unreachableBody, minutes(after)))...)
	}
	if !d.mqttLostAt.IsZero() && !d.mqttDown && now.Sub(d.mqttLostAt) >= after {
		d.mqttDown = true
		out = append(out, d.msg(FamilyUnreachable, prioAlert, fmt.Sprintf(d.tx.mqttDown, name),
			fmt.Sprintf(d.tx.mqttDownBody, minutes(after)))...)
	}
	return out
}

func minutes(d time.Duration) string {
	return fmt.Sprintf("%d min", int(d.Round(time.Minute)/time.Minute))
}

// OnPellets turns pellet-estimate alerts into messages. levelKg and hoursLeft
// may be nil (unknown).
func (d *Detector) OnPellets(alerts []pellets.Alert, levelKg, hoursLeft *float64, _ time.Time) []Message {
	var out []Message
	name, tx := d.cfg.DeviceName, d.tx
	kg := d.number(levelKg)
	for _, a := range alerts {
		switch a {
		case pellets.AlertLow:
			left := ""
			if hoursLeft != nil {
				left = fmt.Sprintf(tx.hoursLeft, d.number(hoursLeft))
			}
			out = append(out, d.msg(FamilyPellets, prioCommand, fmt.Sprintf(tx.pelletsLow, name), fmt.Sprintf(tx.pelletsLowBody, kg, left))...)
		case pellets.AlertCritical:
			out = append(out, d.msg(FamilyPellets, prioAlert, fmt.Sprintf(tx.pelletsCritical, name), fmt.Sprintf(tx.pelletsCriticalBody, kg))...)
		case pellets.AlertService:
			out = append(out, d.msg(FamilyPellets, prioCommand, fmt.Sprintf(tx.service, name), tx.serviceBody)...)
		}
	}
	return out
}

// number renders one decimal, with a decimal comma in French.
func (d *Detector) number(v *float64) string {
	if v == nil {
		return "?"
	}
	s := strconv.FormatFloat(*v, 'f', 1, 64)
	if d.cfg.Lang == stove.French {
		s = strings.Replace(s, ".", ",", 1)
	}
	return s
}
