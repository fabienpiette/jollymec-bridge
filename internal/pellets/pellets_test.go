package pellets

import (
	"encoding/json"
	"math"
	"strings"
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 1, 8, 0, 0, 0, time.Local)

func defaults() Config {
	return Config{HopperKg: 18, BagKg: 15, MinKgH: 0.62, MaxKgH: 1.88, LowKg: 5, CriticalKg: 2, ServiceHours: 100}
}

func tr() *Tracker { return New(defaults(), t0) }

func at(min float64) time.Time { return t0.Add(time.Duration(min * float64(time.Minute))) }

func ptr(f float64) *float64 { return &f }

func near(a, b float64) bool { return math.Abs(a-b) < 0.011 }

func level(t *testing.T, k *Tracker) float64 {
	t.Helper()
	l := k.Level()
	if l == nil {
		t.Fatal("level is unknown")
	}
	return *l
}

// burn feeds one reading per minute from minute `from` to `to` included.
func burn(k *Tracker, code, power int, from, to float64) []Alert {
	var out []Alert
	for m := from; m <= to; m++ {
		out = append(out, k.OnState(code, power, at(m))...)
	}
	return out
}

func mustApply(t *testing.T, k *Tracker, a Action, now time.Time) []Alert {
	t.Helper()
	al, err := k.Apply(a, now)
	if err != nil {
		t.Fatal(err)
	}
	return al
}

func TestRate(t *testing.T) {
	c := defaults()
	for _, x := range []struct {
		code, power int
		want        float64
	}{{7, 1, 0.62}, {7, 5, 1.88}, {8, 3, 1.25}, {10, 5, 0.62}, {3, 4, 0.62},
		{0, 3, 0}, {9, 3, 0}, {11, 3, 0}, {12, 3, 0}, {13, 3, 0}, {42, 3, 0}} {
		if got := Rate(c, x.code, x.power); !near(got, x.want) {
			t.Errorf("Rate(code %d, power %d) = %v, want %v", x.code, x.power, got, x.want)
		}
	}
}

func TestUnknownUntilAction(t *testing.T) {
	k := tr()
	if al := burn(k, 7, 3, 0, 120); len(al) != 0 || k.Level() != nil || k.Restored() {
		t.Fatalf("alerts %v level %v restored %v", al, k.Level(), k.Restored())
	}
}

func TestFullThenBurn(t *testing.T) {
	k := tr()
	mustApply(t, k, Action{Kind: ActionFull}, at(0))
	burn(k, 7, 3, 0, 60)
	if l := level(t, k); !near(l, 16.75) {
		t.Fatalf("level %v, want 16.75", l)
	}
	if !near(k.ServiceHours(), 1.0) {
		t.Fatalf("service hours %v, want 1", k.ServiceHours())
	}
}

func TestIntegratesPreviousRate(t *testing.T) {
	k := tr()
	mustApply(t, k, Action{Kind: ActionFull}, at(0))
	k.OnState(7, 1, at(0))
	k.OnState(7, 5, at(10)) // 10 min at power 1
	k.OnState(7, 5, at(20)) // 10 min at power 5
	want := 18 - 0.62/6 - 1.88/6
	if l := level(t, k); !near(l, want) {
		t.Fatalf("level %v, want %v (previous reading's rate)", l, want)
	}
}

func TestGapNotIntegrated(t *testing.T) {
	k := tr()
	mustApply(t, k, Action{Kind: ActionFull}, at(0))
	k.OnState(7, 5, at(0))
	k.OnState(7, 5, at(20))
	if l := level(t, k); l != 18 {
		t.Fatalf("level %v, want 18 (gap over 15 min skipped)", l)
	}
}

func TestBagCapped(t *testing.T) {
	k := tr()
	mustApply(t, k, Action{Kind: ActionBag}, at(0))
	if l := level(t, k); l != 15 {
		t.Fatalf("bag from unknown: %v, want 15", l)
	}
	mustApply(t, k, Action{Kind: ActionSet, Kg: 10}, at(1))
	mustApply(t, k, Action{Kind: ActionBag}, at(2))
	if l := level(t, k); l != 18 {
		t.Fatalf("10 + bag: %v, want 18 (capped)", l)
	}
	mustApply(t, k, Action{Kind: ActionSet, Kg: 2}, at(3))
	mustApply(t, k, Action{Kind: ActionBag}, at(4))
	if l := level(t, k); l != 17 {
		t.Fatalf("2 + bag: %v, want 17", l)
	}
}

func TestSetOutOfRange(t *testing.T) {
	k := tr()
	mustApply(t, k, Action{Kind: ActionSet, Kg: 9}, at(0))
	for _, kg := range []float64{-1, 18.5} {
		if _, err := k.Apply(Action{Kind: ActionSet, Kg: kg}, at(1)); err == nil {
			t.Errorf("Set %v accepted", kg)
		}
	}
	if l := level(t, k); l != 9 {
		t.Fatalf("level changed to %v", l)
	}
}

func TestLowAndCriticalOnce(t *testing.T) {
	k := tr()
	mustApply(t, k, Action{Kind: ActionSet, Kg: 6}, at(0))
	al := burn(k, 7, 5, 0, 180) // 1.88 kg/h: below 2 kg after ~128 min
	if len(al) != 2 || al[0] != AlertLow || al[1] != AlertCritical {
		t.Fatalf("alerts %v, want [low critical]", al)
	}
	mustApply(t, k, Action{Kind: ActionFull}, at(181))
	al = burn(k, 7, 5, 181, 181+60*13.5) // 18 → below 5 kg
	if len(al) == 0 || al[0] != AlertLow {
		t.Fatalf("after refill: %v, want low again", al)
	}
}

func TestAlarm12SnapsToZero(t *testing.T) {
	k := tr()
	mustApply(t, k, Action{Kind: ActionSet, Kg: 4}, at(0))
	k.OnState(5, 3, at(0))
	if al := k.OnState(12, 3, at(1)); len(al) != 0 {
		t.Fatalf("alarm 12 alerts %v, want none (the alarm notification covers it)", al)
	}
	if l := level(t, k); l != 0 {
		t.Fatalf("level %v, want 0", l)
	}
	mustApply(t, k, Action{Kind: ActionFull}, at(2))
	if al := burn(k, 7, 5, 2, 2+60*7); len(al) == 0 || al[0] != AlertLow {
		t.Fatalf("after refill: %v, want low", al)
	}
}

func TestAlarm12BeforeRestore(t *testing.T) {
	k := tr()
	k.OnState(5, 3, at(0)) // ignition, as on 2026-12-01
	k.OnState(12, 3, at(1))
	if l := level(t, k); l != 0 || !k.Restored() {
		t.Fatalf("level %v restored %v", l, k.Restored())
	}
	if k.Restore(Saved{LevelKg: ptr(10)}) {
		t.Fatal("late retained message accepted after alarm 12")
	}
	if l := level(t, k); l != 0 {
		t.Fatalf("level %v after ignored restore", l)
	}
}

func TestServiceAlert(t *testing.T) {
	k := tr()
	k.Restore(Saved{LevelKg: ptr(18), ServiceHours: 99.5})
	if al := burn(k, 7, 1, 0, 40); len(al) != 1 || al[0] != AlertService {
		t.Fatalf("alerts %v, want [service]", al)
	}
	mustApply(t, k, Action{Kind: ActionServiceDone}, at(41))
	if k.ServiceHours() != 0 {
		t.Fatalf("service hours %v after reset", k.ServiceHours())
	}
	// Re-armed: the next 100 h of burning raise it again, exactly once.
	n := 0
	for _, a := range burn(k, 7, 1, 42, 42+60*101) {
		if a == AlertService {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("service alerts after reset: %d, want 1", n)
	}
}

func TestLateRestoreKeepsPendingUse(t *testing.T) {
	k := tr()
	burn(k, 7, 3, 0, 60) // 1.25 kg, 1 h, unrestored
	if !k.Restore(Saved{LevelKg: ptr(10), ServiceHours: 50}) {
		t.Fatal("restore refused")
	}
	if l := level(t, k); !near(l, 8.75) || !near(k.ServiceHours(), 51) {
		t.Fatalf("level %v service %v, want 8.75 and 51", l, k.ServiceHours())
	}
}

func TestRestoreIgnoredOnceRestored(t *testing.T) {
	k := tr()
	mustApply(t, k, Action{Kind: ActionFull}, at(0))
	if k.Restore(Saved{LevelKg: ptr(3)}) {
		t.Fatal("restore accepted after a user action")
	}
	if l := level(t, k); l != 18 {
		t.Fatalf("level %v", l)
	}
}

func TestRestoreNullLevel(t *testing.T) {
	k := tr()
	k.Restore(Saved{LevelKg: nil, ServiceHours: 20})
	if al := burn(k, 7, 5, 0, 600); len(al) != 0 || k.Level() != nil || !k.Restored() {
		t.Fatalf("alerts %v level %v", al, k.Level())
	}
	if !near(k.ServiceHours(), 30) {
		t.Fatalf("service %v, want 30", k.ServiceHours())
	}
}

func TestSaveRoundTrip(t *testing.T) {
	k := tr()
	mustApply(t, k, Action{Kind: ActionFull}, at(0))
	k.OnState(7, 3, at(0))
	b, _ := json.Marshal(k.Save(at(1)))
	for _, key := range []string{`"level_kg":18`, `"hours_left":14.4`, `"service_hours":0`, `"updated":"2026-12-01T08:01:00`} {
		if !strings.Contains(string(b), key) {
			t.Errorf("saved %s lacks %s", b, key)
		}
	}
	b, _ = json.Marshal(tr().Save(at(0)))
	if !strings.Contains(string(b), `"level_kg":null`) || !strings.Contains(string(b), `"hours_left":null`) {
		t.Errorf("unknown level saved as %s", b)
	}
}

func TestValidate(t *testing.T) {
	if err := defaults().Validate(); err != nil {
		t.Fatal(err)
	}
	bad := map[string]func(*Config){
		"min > max":       func(c *Config) { c.MinKgH = 2 },
		"critical >= low": func(c *Config) { c.CriticalKg = 5 },
		"bag > hopper":    func(c *Config) { c.BagKg = 20 },
		"negative":        func(c *Config) { c.LowKg = -1 },
	}
	for name, f := range bad {
		c := defaults()
		f(&c)
		if c.Validate() == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

// A restart must not repeat alerts already sent for the saved level.
func TestRestoreBelowLowDoesNotRepeat(t *testing.T) {
	k := tr()
	k.Restore(Saved{LevelKg: ptr(4), ServiceHours: 120})
	if al := burn(k, 7, 1, 0, 60); len(al) != 0 {
		t.Fatalf("alerts %v after restoring 4 kg / 120 h, want none", al)
	}
	if al := burn(k, 7, 5, 61, 61+60); len(al) != 1 || al[0] != AlertCritical {
		t.Fatalf("crossing 2 kg later: %v, want [critical]", al)
	}
}

// A restart while the stove still shows alarm 12 (owner already refilled and
// pressed "Hopper full") must not wipe the saved refill: only a transition
// into 12 means "just ran out".
func TestAlarm12OnFirstReadingKeepsSavedLevel(t *testing.T) {
	k := tr()
	k.OnState(12, 3, at(0)) // first reading after a restart
	if k.Restored() || k.Level() != nil {
		t.Fatalf("first reading 12 restored the tracker (level %v)", k.Level())
	}
	if !k.Restore(Saved{LevelKg: ptr(18), ServiceHours: 10}) {
		t.Fatal("saved refill refused")
	}
	k.OnState(12, 3, at(1))
	if l := level(t, k); l != 18 {
		t.Fatalf("level %v, want the saved 18", l)
	}
	k.OnState(0, 3, at(2))
	k.OnState(12, 3, at(3)) // a real new alarm still snaps to 0
	if l := level(t, k); l != 0 {
		t.Fatalf("level %v after a new alarm 12, want 0", l)
	}
}
