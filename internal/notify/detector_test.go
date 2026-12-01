package notify

import (
	"strings"
	"testing"
	"time"

	"github.com/fabienpiette/jollymec-bridge/internal/pellets"
	"github.com/fabienpiette/jollymec-bridge/internal/stove"
)

var t0 = time.Date(2026, 11, 30, 18, 0, 0, 0, time.Local)

func newDet(lang stove.Language, enabled ...Family) *Detector {
	fams := map[Family]bool{}
	if len(enabled) == 0 {
		fams, _ = ParseFamilies("")
	}
	for _, f := range enabled {
		fams[f] = true
	}
	d := NewDetector(DetectorConfig{DeviceName: "Stove", Lang: lang, Enabled: fams, UnreachableAfter: 5 * time.Minute}, t0)
	d.OnMQTT(true, t0) // the broker is up unless a test says otherwise
	return d
}

func st(code int) stove.State {
	return stove.State{Code: code, Text: stove.StateText(code, stove.English), RoomTemp: 20.5, Setpoint: 19}
}

// feed sends codes one second apart from t0 and returns every message.
func feed(d *Detector, codes ...int) []Message {
	var out []Message
	for i, c := range codes {
		out = append(out, d.OnState(st(c), t0.Add(time.Duration(i)*time.Second))...)
	}
	return out
}

func prios(ms []Message) []int {
	var p []int
	for _, m := range ms {
		p = append(p, m.Priority)
	}
	return p
}

func TestParseFamilies(t *testing.T) {
	if f, err := ParseFamilies(""); err != nil || len(f) != 5 || !f[FamilyPellets] {
		t.Fatalf("default: %v %v", f, err)
	}
	if f, err := ParseFamilies("fault, lifecycle"); err != nil || len(f) != 2 || !f[FamilyFault] || !f[FamilyLifecycle] {
		t.Fatalf("two: %v %v", f, err)
	}
	if _, err := ParseFamilies("faults"); err == nil || !strings.Contains(err.Error(), "faults") {
		t.Fatalf("unknown name: %v", err)
	}
}

func TestBaselineIsSilent(t *testing.T) {
	if ms := feed(newDet(stove.English), 7, 7); len(ms) != 0 {
		t.Fatalf("got %+v", ms)
	}
}

func TestLitFromOff(t *testing.T) {
	d := newDet(stove.English)
	ms := feed(d, 0, 1, 3, 6, 7)
	if len(ms) != 1 || ms[0].Priority != 2 {
		t.Fatalf("lit: %+v", ms)
	}
	if ms := feed(d, 7, 11, 1, 7); len(ms) != 0 {
		t.Fatalf("relight from stand-by must be silent: %+v", ms)
	}
}

func TestOff(t *testing.T) {
	ms := feed(newDet(stove.English), 7, 0)
	if len(ms) != 1 || ms[0].Priority != 2 {
		t.Fatalf("off: %+v", ms)
	}
}

func TestIgnitionFailure(t *testing.T) {
	ms := feed(newDet(stove.English), 0, 2, 5, 0)
	if len(ms) != 1 || ms[0].Priority != 8 {
		t.Fatalf("fault: %+v", ms)
	}
	ms = feed(newDet(stove.English, FamilyLifecycle), 0, 2, 5, 0)
	if len(ms) != 1 || ms[0].Priority != 2 {
		t.Fatalf("fault disabled → plain off: %+v", ms)
	}
}

func TestUnknownCode(t *testing.T) {
	ms := feed(newDet(stove.English), 7, 42, 42, 7, 42)
	if len(ms) != 2 {
		t.Fatalf("got %+v", ms)
	}
	for _, m := range ms {
		if m.Priority != 8 || !strings.Contains(m.Title+m.Body, "42") {
			t.Fatalf("bad message %+v", m)
		}
	}
}

func TestReconnectMidIgnition(t *testing.T) {
	d := newDet(stove.English)
	ms := feed(d, 0, 3)
	d.ResetBaseline()
	ms = append(ms, feed(d, 4, 7)...)
	if len(ms) != 0 {
		t.Fatalf("got %+v", ms)
	}
}

func TestUnreachableOncePerOutage(t *testing.T) {
	d := newDet(stove.English)
	d.OnState(st(7), t0)
	if ms := d.Tick(t0.Add(4 * time.Minute)); len(ms) != 0 {
		t.Fatalf("too early: %+v", ms)
	}
	if ms := d.Tick(t0.Add(5 * time.Minute)); len(ms) != 1 || ms[0].Priority != 8 {
		t.Fatalf("alert: %+v", ms)
	}
	if ms := d.Tick(t0.Add(9 * time.Minute)); len(ms) != 0 {
		t.Fatalf("repeated: %+v", ms)
	}
	if ms := d.OnState(st(7), t0.Add(10*time.Minute)); len(ms) != 1 || ms[0].Priority != 5 {
		t.Fatalf("back: %+v", ms)
	}
	if ms := d.Tick(t0.Add(11 * time.Minute)); len(ms) != 0 {
		t.Fatalf("after back: %+v", ms)
	}
}

func TestNeverConnected(t *testing.T) {
	if ms := newDet(stove.English).Tick(t0.Add(5 * time.Minute)); len(ms) != 1 || ms[0].Priority != 8 {
		t.Fatalf("got %+v", ms)
	}
}

func TestMQTTBlipIsSilent(t *testing.T) {
	d := newDet(stove.English)
	d.OnState(st(7), t0)
	ms := d.OnMQTT(false, t0)
	ms = append(ms, d.OnMQTT(true, t0.Add(2*time.Minute))...)
	d.OnState(st(7), t0.Add(6*time.Minute))
	ms = append(ms, d.Tick(t0.Add(6*time.Minute))...)
	if len(ms) != 0 {
		t.Fatalf("blip: %+v", ms)
	}
	d.OnMQTT(false, t0.Add(10*time.Minute))
	d.OnState(st(7), t0.Add(15*time.Minute))
	if ms := d.Tick(t0.Add(15 * time.Minute)); len(ms) != 1 || ms[0].Priority != 8 {
		t.Fatalf("mqtt alert: %+v", ms)
	}
	if ms := d.OnMQTT(true, t0.Add(16*time.Minute)); len(ms) != 1 || ms[0].Priority != 5 {
		t.Fatalf("mqtt back: %+v", ms)
	}
}

func TestCommandEvents(t *testing.T) {
	d := newDet(stove.English)
	ms := d.OnEvent(stove.Event{Kind: stove.EventWriteGaveUp, Cmd: "setpoint(20)"}, t0)
	if len(ms) != 1 || ms[0].Priority != 5 || !strings.Contains(ms[0].Body, "setpoint(20)") {
		t.Fatalf("gave up: %+v", ms)
	}
	b := stove.Event{Kind: stove.EventBudgetReached, Cmd: "power(4)"}
	ms = append(d.OnEvent(b, t0), d.OnEvent(b, t0.Add(time.Hour))...)
	if len(ms) != 1 {
		t.Fatalf("budget same day: %+v", ms)
	}
	if ms := d.OnEvent(b, t0.Add(24*time.Hour)); len(ms) != 1 {
		t.Fatalf("budget next day: %+v", ms)
	}
}

func TestDisabledFamilies(t *testing.T) {
	d := newDet(stove.English, FamilyLifecycle)
	var ms []Message
	ms = append(ms, d.Tick(t0.Add(time.Hour))...)
	ms = append(ms, d.OnEvent(stove.Event{Kind: stove.EventWriteGaveUp, Cmd: "on(0)"}, t0)...)
	ms = append(ms, feed(d, 7, 42)...)
	if len(ms) != 0 {
		t.Fatalf("disabled families sent %+v", ms)
	}
	// 42 → 0 is an "off", then 0 → 1 → 7 a "lit"
	if ms := feed(d, 0, 1, 7); len(ms) != 2 || ms[0].Priority != 2 || ms[1].Priority != 2 {
		t.Fatalf("lifecycle: %+v", ms)
	}
}

func TestFrenchTexts(t *testing.T) {
	ms := feed(newDet(stove.French), 0, 1, 7)
	if len(ms) != 1 || !strings.Contains(strings.ToLower(ms[0].Title), "allumé") {
		t.Fatalf("got %+v", ms)
	}
}

func TestMQTTNeverConnected(t *testing.T) {
	d := NewDetector(DetectorConfig{DeviceName: "Stove", Lang: stove.English,
		Enabled: map[Family]bool{FamilyUnreachable: true}, UnreachableAfter: 5 * time.Minute}, t0)
	d.OnState(st(7), t0.Add(4*time.Minute)) // the stove is fine, the broker never answered
	ms := d.Tick(t0.Add(5 * time.Minute))
	if len(ms) != 1 || !strings.Contains(ms[0].Title, "MQTT") {
		t.Fatalf("got %+v", ms)
	}
}

func TestAlarmIsNamed(t *testing.T) {
	ms := feed(newDet(stove.French), 7, 12)
	if len(ms) != 1 || ms[0].Priority != 8 || !strings.Contains(ms[0].Title, "Finit pellet") ||
		!strings.Contains(ms[0].Body, "12") || strings.Contains(ms[0].Title, "inconnu") {
		t.Fatalf("fr: %+v", ms)
	}
	ms = feed(newDet(stove.English), 7, 13)
	if len(ms) != 1 || !strings.Contains(ms[0].Title, "Ignition failure") {
		t.Fatalf("en: %+v", ms)
	}
	if ms := feed(newDet(stove.French, FamilyLifecycle), 7, 12); len(ms) != 0 {
		t.Fatalf("alarm with fault disabled: %+v", ms)
	}
}

// The real sequence of 2026-12-01 morning: ignition ran out of pellets (12),
// then failed (13); reset on the display (0), refilled and relit (7).
func TestMorningOfDecember1st(t *testing.T) {
	ms := feed(newDet(stove.French), 0, 1, 2, 3, 5, 12, 13, 0, 1, 3, 5, 6, 7)
	want := []string{"alarme Finit pellet", "alarme Manque allumage", "éteint", "allumé"}
	if len(ms) != len(want) {
		t.Fatalf("got %d messages %+v, want %v", len(ms), ms, want)
	}
	for i, w := range want {
		if !strings.Contains(ms[i].Title, w) {
			t.Errorf("message %d = %q, want it to contain %q", i, ms[i].Title, w)
		}
	}
	if p := prios(ms); p[0] != 8 || p[1] != 8 || p[2] != 2 || p[3] != 2 {
		t.Errorf("priorities %v, want [8 8 2 2]", p)
	}
}

// Brazier cleaning during work (code 8) is routine: no alert, no lifecycle.
func TestCleaningIsSilent(t *testing.T) {
	if ms := feed(newDet(stove.French), 7, 8, 7, 8, 7); len(ms) != 0 {
		t.Fatalf("got %+v", ms)
	}
}

// Switching off goes through final cleaning (9): one "off", at Off.
func TestShutdownThroughFinalCleaning(t *testing.T) {
	ms := feed(newDet(stove.French), 7, 9, 9, 0)
	if len(ms) != 1 || !strings.Contains(ms[0].Title, "éteint") {
		t.Fatalf("got %+v", ms)
	}
}

// Alarm messages say what to do (SM116 §05.1, Botero 2 manual §08.3).
func TestAlarmAdvice(t *testing.T) {
	ms := feed(newDet(stove.French), 7, 12)
	if len(ms) != 1 || !strings.Contains(ms[0].Body, "LOAD PELLET") || !strings.Contains(ms[0].Body, "brasier") ||
		!strings.Contains(ms[0].Body, "Off") {
		t.Fatalf("12 fr: %+v", ms)
	}
	ms = feed(newDet(stove.English), 7, 13)
	if len(ms) != 1 || !strings.Contains(ms[0].Body, "brazier") || !strings.Contains(ms[0].Body, "Off") {
		t.Fatalf("13 en: %+v", ms)
	}
}

func TestPelletAlerts(t *testing.T) {
	d := newDet(stove.French)
	lvl, h := 4.9, 3.9
	ms := d.OnPellets([]pellets.Alert{pellets.AlertLow}, &lvl, &h, t0)
	if len(ms) != 1 || ms[0].Priority != 5 || !strings.Contains(ms[0].Title, "pellets bas") ||
		!strings.Contains(ms[0].Body, "4,9") || !strings.Contains(ms[0].Body, "estim") {
		t.Fatalf("low fr: %+v", ms)
	}
	lvl = 1.9
	ms = d.OnPellets([]pellets.Alert{pellets.AlertCritical}, &lvl, nil, t0)
	if len(ms) != 1 || ms[0].Priority != 8 || !strings.Contains(ms[0].Title, "presque vides") {
		t.Fatalf("critical fr: %+v", ms)
	}
	ms = d.OnPellets([]pellets.Alert{pellets.AlertService}, &lvl, nil, t0)
	if len(ms) != 1 || ms[0].Priority != 5 || !strings.Contains(ms[0].Title, "entretien") {
		t.Fatalf("service fr: %+v", ms)
	}
	e := newDet(stove.English)
	ms = e.OnPellets([]pellets.Alert{pellets.AlertLow, pellets.AlertCritical, pellets.AlertService}, &lvl, nil, t0)
	if len(ms) != 3 || !strings.Contains(ms[0].Title, "low") || !strings.Contains(ms[1].Title, "nearly empty") ||
		!strings.Contains(ms[2].Title, "service") || !strings.Contains(ms[0].Body, "1.9") {
		t.Fatalf("en: %+v", ms)
	}
}

func TestPelletsFamilyDisabled(t *testing.T) {
	lvl := 1.0
	if ms := newDet(stove.English, FamilyFault).OnPellets([]pellets.Alert{pellets.AlertLow}, &lvl, nil, t0); len(ms) != 0 {
		t.Fatalf("got %+v", ms)
	}
}
