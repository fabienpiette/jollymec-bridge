package main

import (
	"encoding/json"
	"testing"

	"github.com/fabienpiette/jollymec-bridge/internal/pellets"
	"github.com/fabienpiette/jollymec-bridge/internal/stove"
)

type pubRecorder struct{ got []pellets.Saved }

func (r *pubRecorder) publish(b []byte) {
	var s pellets.Saved
	_ = json.Unmarshal(b, &s)
	r.got = append(r.got, s)
}

func newTestHub(r *pubRecorder) *pelletHub {
	cfg := pellets.Config{HopperKg: 18, BagKg: 15, MinKgH: 0.62, MaxKgH: 1.88, LowKg: 5, CriticalKg: 2, ServiceHours: 100}
	return newPelletHub(cfg, r.publish, nil)
}

// An ordinary restart must never overwrite the saved state with "unknown".
func TestPelletHubNoPublishBeforeRestore(t *testing.T) {
	r := &pubRecorder{}
	p := newTestHub(r)
	for i := 0; i < 5; i++ {
		p.onState(stove.State{Code: 7, Power: 3})
	}
	if len(r.got) != 0 {
		t.Fatalf("published %d times before restore: %+v", len(r.got), r.got)
	}
	p.onRetained([]byte(`{"level_kg":7,"service_hours":42}`))
	if err := p.onAction(pellets.Action{Kind: pellets.ActionBag}); err != nil {
		t.Fatal(err)
	}
	last := r.got[len(r.got)-1]
	if last.LevelKg == nil || *last.LevelKg != 18 || last.ServiceHours < 42 {
		t.Fatalf("after restore + bag: %+v", last)
	}
}

func TestPelletHubOwnEchoIgnored(t *testing.T) {
	r := &pubRecorder{}
	p := newTestHub(r)
	_ = p.onAction(pellets.Action{Kind: pellets.ActionFull})
	p.onRetained([]byte(`{"level_kg":3,"service_hours":0}`)) // e.g. an older retained copy
	if l := p.level(); l == nil || *l != 18 {
		t.Fatalf("level %v, want 18", l)
	}
}

func TestPelletHubNilIsNoop(t *testing.T) {
	var p *pelletHub
	p.onState(stove.State{Code: 7})
	p.onRetained([]byte(`{}`))
	if err := p.onAction(pellets.Action{Kind: pellets.ActionFull}); err == nil {
		t.Fatal("action accepted while the pellet estimate is disabled")
	}
}
