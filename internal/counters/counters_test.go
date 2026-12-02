package counters

import (
	"math"
	"math/rand"
	"testing"
	"time"

	"github.com/fabienpiette/jollymec-bridge/internal/pellets"
)

var (
	cfg = pellets.Config{HopperKg: 18, BagKg: 15, MinKgH: 0.62, MaxKgH: 1.88}
	t0  = time.Date(2026, 1, 1, 8, 0, 0, 0, time.UTC)
)

func near(t *testing.T, name string, got, want, tol float64) {
	t.Helper()
	if math.Abs(got-want) > tol {
		t.Errorf("%s = %v, want %v", name, got, want)
	}
}

func TestIntegratesBurningOnly(t *testing.T) {
	tr := New(cfg, t0)
	tr.Restore(Counters{})
	tr.OnState(7, 5, t0)
	tr.OnState(7, 5, t0.Add(10*time.Minute))
	tr.OnState(0, 5, t0.Add(20*time.Minute))
	tr.OnState(0, 5, t0.Add(30*time.Minute))
	near(t, "hours", tr.Hours(), 20.0/60, 1e-9)
	near(t, "kg", tr.Save(t0).KgTotal, 1.88*20/60, 0.01)
}

func TestGapNotIntegrated(t *testing.T) {
	tr := New(cfg, t0)
	tr.Restore(Counters{})
	tr.OnState(7, 5, t0)
	tr.OnState(7, 5, t0.Add(16*time.Minute))
	if tr.Hours() != 0 {
		t.Errorf("hours = %v, want 0", tr.Hours())
	}
}

func TestNothingBeforeRestoreThenPendingAdded(t *testing.T) {
	tr := New(cfg, t0)
	tr.OnState(7, 1, t0)
	tr.OnState(7, 1, t0.Add(10*time.Minute))
	if tr.Restored() {
		t.Fatal("restored too early")
	}
	if !tr.Restore(Counters{BurnHoursTotal: 100, KgTotal: 50}) {
		t.Fatal("restore refused")
	}
	near(t, "hours", tr.Hours(), 100+10.0/60, 1e-9)
	near(t, "kg", tr.Save(t0).KgTotal, 50+0.62*10/60, 0.01)
}

func TestRestoreOnce(t *testing.T) {
	tr := New(cfg, t0)
	tr.Restore(Counters{BurnHoursTotal: 5})
	if tr.Restore(Counters{BurnHoursTotal: 99}) {
		t.Error("second restore accepted")
	}
	near(t, "hours", tr.Hours(), 5, 1e-9)
}

func TestSeedFromServiceHours(t *testing.T) {
	tr := New(cfg, t0)
	tr.OnState(7, 1, t0)
	tr.OnState(7, 1, t0.Add(10*time.Minute))
	if !tr.Seed(42) {
		t.Fatal("seed refused")
	}
	near(t, "hours", tr.Hours(), 42+10.0/60, 1e-9)
	near(t, "kg", tr.Save(t0).KgTotal, 0.62*10/60, 0.01)
	if tr.Restore(Counters{BurnHoursTotal: 1}) {
		t.Error("restore accepted after seed")
	}
	if tr.Seed(1) {
		t.Error("second seed accepted")
	}
}

func TestMonotonicNoReset(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	tr := New(cfg, t0)
	tr.Restore(Counters{BurnHoursTotal: 3})
	now, prev := t0, tr.Hours()
	for i := 0; i < 50; i++ {
		now = now.Add(time.Duration(rng.Intn(20)) * time.Minute)
		tr.OnState(rng.Intn(14), 1+rng.Intn(5), now)
		if h := tr.Hours(); h < prev {
			t.Fatalf("hours went from %v to %v", prev, h)
		} else {
			prev = h
		}
	}
}

func TestSaveIncludesBag(t *testing.T) {
	tr := New(cfg, t0)
	at := t0.Add(time.Hour)
	c := tr.Save(at)
	if c.BagKg != 15 || !c.Updated.Equal(at) {
		t.Errorf("got %+v", c)
	}
}
