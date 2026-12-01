package notify

import (
	"context"
	"testing"
	"time"

	"github.com/fabienpiette/jollymec-bridge/internal/pellets"
	"github.com/fabienpiette/jollymec-bridge/internal/stove"
)

func TestNilServiceIsNoop(t *testing.T) {
	var s *Service
	s.OnState(st(7))
	s.OnEvent(stove.Event{Kind: stove.EventWriteGaveUp})
	s.OnMQTT(false)
	s.ResetBaseline()
	s.OnPellets([]pellets.Alert{pellets.AlertLow}, nil, nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	done := make(chan struct{})
	go func() { s.Run(ctx); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Run did not return after cancel")
	}
}

func TestServiceDelivers(t *testing.T) {
	r := &recorder{}
	fams, _ := ParseFamilies("")
	d := NewDetector(DetectorConfig{DeviceName: "Stove", Lang: stove.English, Enabled: fams, UnreachableAfter: time.Hour}, time.Now())
	s := NewService(d, NewSender(r, 8, nil))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s.Run(ctx)
	s.OnMQTT(true)
	for _, c := range []int{0, 3, 7} {
		s.OnState(st(c))
	}
	got := waitDelivered(t, r, 1)
	if len(got) != 1 || got[0].Priority != prioLifecycle {
		t.Fatalf("got %+v", got)
	}
}
