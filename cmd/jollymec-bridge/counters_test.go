package main

import (
	"encoding/json"
	"math"
	"testing"
	"time"

	"github.com/fabienpiette/jollymec-bridge/internal/counters"
	"github.com/fabienpiette/jollymec-bridge/internal/pellets"
	"github.com/fabienpiette/jollymec-bridge/internal/stove"
)

type cntRecorder struct{ got []counters.Counters }

func (r *cntRecorder) publish(b []byte) {
	var c counters.Counters
	_ = json.Unmarshal(b, &c)
	r.got = append(r.got, c)
}

func newTestCounterHub(r *cntRecorder) *counterHub {
	cfg := pellets.Config{HopperKg: 18, BagKg: 15, MinKgH: 0.62, MaxKgH: 1.88, LowKg: 5, CriticalKg: 2, ServiceHours: 100}
	return newCounterHub(cfg, r.publish)
}

func TestCounterHubNoPublishBeforeRestore(t *testing.T) {
	r := &cntRecorder{}
	c := newTestCounterHub(r)
	for i := 0; i < 3; i++ {
		c.onState(stove.State{Code: 7, Power: 3})
	}
	if len(r.got) != 0 {
		t.Fatalf("published %d times before restore", len(r.got))
	}
}

func TestCounterHubRestorePublishesOnNextState(t *testing.T) {
	r := &cntRecorder{}
	c := newTestCounterHub(r)
	c.onRetained([]byte(`{"burn_hours_total":12.5,"kg_total":30,"bag_kg":15}`))
	c.onState(stove.State{Code: 7, Power: 3})
	if len(r.got) != 1 || r.got[0].BurnHoursTotal < 12.5 {
		t.Fatalf("got %+v", r.got)
	}
}

func TestCounterHubSeedFromService(t *testing.T) {
	r := &cntRecorder{}
	c := newTestCounterHub(r)
	c.seedIfUnrestored(42, true)
	if len(r.got) != 1 || r.got[0].BurnHoursTotal != 42 {
		t.Fatalf("got %+v", r.got)
	}
	r2 := &cntRecorder{}
	c2 := newTestCounterHub(r2)
	c2.seedIfUnrestored(0, false)
	if len(r2.got) != 1 || r2.got[0].BurnHoursTotal != 0 {
		t.Fatalf("got %+v", r2.got)
	}
}

func TestCounterHubSeedIgnoredAfterRestore(t *testing.T) {
	r := &cntRecorder{}
	c := newTestCounterHub(r)
	c.onRetained([]byte(`{"burn_hours_total":12.5,"kg_total":30,"bag_kg":15}`))
	c.seedIfUnrestored(42, true)
	c.onState(stove.State{Code: 7, Power: 3})
	if len(r.got) != 1 || r.got[0].BurnHoursTotal != 12.5 {
		t.Fatalf("got %+v", r.got)
	}
}

func TestCounterHubBadJSONIgnored(t *testing.T) {
	r := &cntRecorder{}
	c := newTestCounterHub(r)
	c.onRetained([]byte(`{`))
	if c.t.Restored() {
		t.Fatal("restored from bad JSON")
	}
}

func TestCounterHubRejectsInvalidValues(t *testing.T) {
	for _, p := range []string{
		`{"burn_hours_total":-1,"kg_total":3}`,
		`{"burn_hours_total":1,"kg_total":-3}`,
		`{"burn_hours_total":1e999,"kg_total":3}`,
	} {
		r := &cntRecorder{}
		c := newTestCounterHub(r)
		c.onRetained([]byte(p))
		if c.t.Restored() {
			t.Errorf("restored from %s", p)
		}
	}
	// NaN cannot be written in JSON, so exercise the check directly.
	if validCounters(counters.Counters{BurnHoursTotal: math.NaN(), KgTotal: 1}) {
		t.Error("NaN accepted")
	}
}

func TestCounterHubCadence(t *testing.T) {
	r := &cntRecorder{}
	c := newTestCounterHub(r)
	now := time.Unix(1_700_000_000, 0)
	c.clock = func() time.Time { return now }
	c.onRetained([]byte(`{"burn_hours_total":1,"kg_total":1}`))
	c.onState(stove.State{Code: 0}) // first reading: publishes (forced after restore)
	base := len(r.got)
	for i := 0; i < 100; i++ { // off: nothing changes
		now = now.Add(time.Second)
		c.onState(stove.State{Code: 0})
	}
	if len(r.got) != base {
		t.Fatalf("extra publishes while idle: %d -> %d", base, len(r.got))
	}
	now = now.Add(5 * time.Minute)
	c.onState(stove.State{Code: 0})
	if len(r.got) != base+1 {
		t.Fatalf("no periodic publish: %d -> %d", base, len(r.got))
	}
}
