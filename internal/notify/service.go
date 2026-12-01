package notify

import (
	"context"
	"sync"
	"time"

	"github.com/fabienpiette/jollymec-bridge/internal/pellets"
	"github.com/fabienpiette/jollymec-bridge/internal/stove"
)

// Service connects a Detector to a Sender for the rest of the bridge. Every
// method is safe for concurrent use and never blocks on delivery. A nil
// *Service does nothing, so callers need no "notifications enabled" checks.
type Service struct {
	mu sync.Mutex
	d  *Detector
	s  *Sender
}

// NewService wires a detector to a sender.
func NewService(d *Detector, s *Sender) *Service { return &Service{d: d, s: s} }

func (v *Service) apply(f func(d *Detector, now time.Time) []Message) {
	if v == nil {
		return
	}
	v.mu.Lock()
	ms := f(v.d, time.Now())
	v.mu.Unlock()
	for _, m := range ms {
		v.s.Notify(m)
	}
}

// OnState handles a fresh stove reading.
func (v *Service) OnState(s stove.State) {
	v.apply(func(d *Detector, now time.Time) []Message { return d.OnState(s, now) })
}

// OnEvent handles a session event; usable as stove.Config.OnEvent.
func (v *Service) OnEvent(e stove.Event) {
	v.apply(func(d *Detector, now time.Time) []Message { return d.OnEvent(e, now) })
}

// OnMQTT records the broker connection state.
func (v *Service) OnMQTT(connected bool) {
	v.apply(func(d *Detector, now time.Time) []Message { return d.OnMQTT(connected, now) })
}

// OnPellets reports pellet-estimate alerts.
func (v *Service) OnPellets(alerts []pellets.Alert, levelKg, hoursLeft *float64) {
	if len(alerts) == 0 {
		return
	}
	v.apply(func(d *Detector, now time.Time) []Message { return d.OnPellets(alerts, levelKg, hoursLeft, now) })
}

// ResetBaseline is called when a module (re)connects.
func (v *Service) ResetBaseline() {
	v.apply(func(d *Detector, _ time.Time) []Message { d.ResetBaseline(); return nil })
}

// Run delivers messages and checks for unreachability every 30 s, until ctx ends.
func (v *Service) Run(ctx context.Context) {
	if v == nil {
		<-ctx.Done()
		return
	}
	go v.s.Run(ctx)
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			v.apply(func(d *Detector, now time.Time) []Message { return d.Tick(now) })
		}
	}
}
