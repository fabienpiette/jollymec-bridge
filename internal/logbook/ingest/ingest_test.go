package ingest

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fabienpiette/jollymec-bridge/internal/logbook/store"
	"github.com/fabienpiette/jollymec-bridge/internal/stove"
)

const id = "aabbccddeeff"

var paris = func() *time.Location {
	l, err := time.LoadLocation("Europe/Paris")
	if err != nil {
		panic(err)
	}
	return l
}()

type recorder struct {
	mu   sync.Mutex
	msgs []string
}

func (r *recorder) publish(topic string, payload []byte) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.msgs = append(r.msgs, topic+" "+string(payload))
	return nil
}

func openStore(t *testing.T) *store.Store {
	t.Helper()
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	if err := s.SeedStarterTasks(context.Background(), stove.English); err != nil {
		t.Fatal(err)
	}
	return s
}

func newIngest(s *store.Store, r *recorder) *Ingest {
	return New(s, Config{ModuleID: id, Lang: stove.English, Loc: paris}, r.publish)
}

func at(y int, m time.Month, d, h, min, sec int) time.Time {
	return time.Date(y, m, d, h, min, sec, 0, paris)
}

func handle(t *testing.T, i *Ingest, suffix, payload string, now time.Time) {
	t.Helper()
	topic := "jollymec/" + id + "/" + suffix
	if suffix == "bridge" {
		topic = "jollymec/bridge/status"
	}
	if err := i.Handle(context.Background(), topic, []byte(payload), now); err != nil {
		t.Fatalf("Handle %s %s: %v", suffix, payload, err)
	}
}

func state(code int) string { return fmt.Sprintf(`{"code":%d,"power":3,"text":"x"}`, code) }

func countersMsg(h, kg, bag float64) string {
	return fmt.Sprintf(`{"burn_hours_total":%g,"kg_total":%g,"bag_kg":%g,"updated":"2026-12-02T10:00:00Z"}`, h, kg, bag)
}

func entries(t *testing.T, s *store.Store, typ store.EntryType) []store.Entry {
	t.Helper()
	es, err := s.Entries(context.Background(), store.EntryFilter{Types: []store.EntryType{typ}, IncludeHidden: true, Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	return es
}

func dayStat(t *testing.T, s *store.Store, day string) store.DayStat {
	t.Helper()
	d, err := s.DayStat(context.Background(), day)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestTopics(t *testing.T) {
	i := newIngest(openStore(t), &recorder{})
	got := strings.Join(i.Topics(), " ")
	for _, want := range []string{"jollymec/" + id + "/state", "jollymec/" + id + "/counters", "jollymec/" + id + "/pellets",
		"jollymec/" + id + "/set/pellets", "jollymec/" + id + "/set/service", "jollymec/bridge/status"} {
		if !strings.Contains(got, want) {
			t.Errorf("topics %q missing %q", got, want)
		}
	}
}

func TestIngestAlarmOpenAndClear(t *testing.T) {
	s := openStore(t)
	i := newIngest(s, &recorder{})
	handle(t, i, "state", state(7), at(2026, 12, 2, 10, 0, 0))
	handle(t, i, "state", state(12), at(2026, 12, 2, 10, 1, 0))
	handle(t, i, "state", state(12), at(2026, 12, 2, 10, 2, 0))
	handle(t, i, "state", state(0), at(2026, 12, 2, 10, 5, 0))
	es := entries(t, s, store.TypeAlarm)
	if len(es) != 1 {
		t.Fatalf("alarm entries = %d", len(es))
	}
	e := es[0]
	if e.Title != "Out of pellets" || e.Source != "auto" {
		t.Errorf("entry = %+v", e)
	}
	if !strings.Contains(e.Notes, "Refill the hopper") {
		t.Errorf("notes lack advice: %q", e.Notes)
	}
	if !strings.HasSuffix(e.Notes, "cleared at 10:05") {
		t.Errorf("notes = %q", e.Notes)
	}
}

func TestIngestRestartDuringAlarmNoDuplicate(t *testing.T) {
	s := openStore(t)
	handle(t, newIngest(s, &recorder{}), "state", state(12), at(2026, 12, 2, 10, 0, 0))
	i := newIngest(s, &recorder{})
	handle(t, i, "state", state(12), at(2026, 12, 2, 10, 30, 0))
	if n := len(entries(t, s, store.TypeAlarm)); n != 1 {
		t.Fatalf("alarm entries = %d", n)
	}
	// Clearing after the restart still finds the open entry.
	handle(t, i, "state", state(0), at(2026, 12, 2, 10, 40, 0))
	if es := entries(t, s, store.TypeAlarm); !strings.HasSuffix(es[0].Notes, "cleared at 10:40") {
		t.Errorf("notes = %q", es[0].Notes)
	}
}

func TestIngestUnknownCodeIsAlarm(t *testing.T) {
	s := openStore(t)
	i := newIngest(s, &recorder{})
	handle(t, i, "state", state(0), at(2026, 12, 2, 10, 0, 0))
	handle(t, i, "state", state(21), at(2026, 12, 2, 10, 1, 0))
	es := entries(t, s, store.TypeAlarm)
	if len(es) != 1 || es[0].Title != "Code 21" {
		t.Fatalf("entries = %+v", es)
	}
}

func TestIngestCleaningCodesNotLogged(t *testing.T) {
	s := openStore(t)
	i := newIngest(s, &recorder{})
	for n, c := range []int{0, 1, 7, 8, 7, 9, 11, 0} {
		handle(t, i, "state", state(c), at(2026, 12, 2, 10, n, 0))
	}
	es, _ := s.Entries(context.Background(), store.EntryFilter{IncludeHidden: true})
	if len(es) != 0 {
		t.Fatalf("entries = %+v", es)
	}
}

func TestIngestRefillEntries(t *testing.T) {
	s := openStore(t)
	i := newIngest(s, &recorder{})
	now := at(2026, 12, 2, 10, 0, 0)
	handle(t, i, "set/pellets", "full", now)
	handle(t, i, "set/pellets", "bag", now.Add(time.Minute))
	handle(t, i, "counters", countersMsg(100, 50, 15), now.Add(2*time.Minute))
	handle(t, i, "set/pellets", "bag", now.Add(3*time.Minute))
	handle(t, i, "set/pellets", "7.5", now.Add(4*time.Minute))
	es := entries(t, s, store.TypeRefill)
	if len(es) != 4 {
		t.Fatalf("refill entries = %d", len(es))
	}
	// Newest first.
	want := []string{"Level set to 7.5 kg", "+1 bag (15 kg)", "+1 bag", "Hopper filled"}
	for n, e := range es {
		if e.Title != want[n] || e.Source != "auto" {
			t.Errorf("entry %d = %q (%s), want %q", n, e.Title, e.Source, want[n])
		}
	}
	if es[0].BurnHoursAt == nil || *es[0].BurnHoursAt != 100 {
		t.Errorf("burn hours = %v", es[0].BurnHoursAt)
	}
	if err := i.Handle(context.Background(), "jollymec/"+id+"/set/pellets", []byte("lots"), now); err == nil {
		t.Error("invalid payload accepted")
	}
}

func TestIngestServiceFromHA(t *testing.T) {
	s, ctx := openStore(t), context.Background()
	i := newIngest(s, &recorder{})
	now := at(2026, 12, 2, 10, 0, 0)
	handle(t, i, "counters", countersMsg(300, 0, 15), now)
	handle(t, i, "set/service", "done", now.Add(time.Minute))
	es := entries(t, s, store.TypeService)
	if len(es) != 1 || es[0].Title != "Ordinary service" || es[0].Source != "auto" {
		t.Fatalf("entries = %+v", es)
	}
	tk, err := s.TaskByBuiltin(ctx, "ordinary_service")
	if err != nil {
		t.Fatal(err)
	}
	if tk.LastDoneAt == nil || !tk.LastDoneAt.Equal(now.Add(time.Minute)) || tk.LastDoneHours == nil || *tk.LastDoneHours != 300 {
		t.Fatalf("task = %+v", tk)
	}
}

func TestIngestServiceUnknownHours(t *testing.T) {
	s, ctx := openStore(t), context.Background()
	i := newIngest(s, &recorder{})
	handle(t, i, "set/service", "done", at(2026, 12, 2, 10, 0, 0))
	es := entries(t, s, store.TypeService)
	if len(es) != 1 || es[0].BurnHoursAt != nil {
		t.Fatalf("entries = %+v", es)
	}
	tk, _ := s.TaskByBuiltin(ctx, "ordinary_service")
	if tk.LastDoneAt == nil || tk.LastDoneHours != nil {
		t.Fatalf("task = %+v", tk)
	}
}

func TestIngestServiceEchoIgnored(t *testing.T) {
	s := openStore(t)
	r := &recorder{}
	i := newIngest(s, r)
	pub := at(2026, 12, 2, 10, 0, 0)
	i.clock = func() time.Time { return pub }
	if err := i.PublishServiceDone(); err != nil {
		t.Fatal(err)
	}
	if len(r.msgs) != 1 || r.msgs[0] != "jollymec/"+id+"/set/service done" {
		t.Fatalf("published %q", r.msgs)
	}
	handle(t, i, "set/service", "done", pub.Add(2*time.Second))
	if n := len(entries(t, s, store.TypeService)); n != 0 {
		t.Fatalf("echo logged: %d", n)
	}
	handle(t, i, "set/service", "done", pub.Add(11*time.Second))
	if n := len(entries(t, s, store.TypeService)); n != 1 {
		t.Fatalf("service entries = %d", n)
	}
}

func TestIngestCountersReplayNoDoubleCount(t *testing.T) {
	s := openStore(t)
	now := at(2026, 12, 2, 10, 0, 0)
	i := newIngest(s, &recorder{})
	handle(t, i, "counters", countersMsg(8, 4, 15), now)
	handle(t, i, "counters", countersMsg(10, 5.5, 15), now.Add(time.Hour))
	before := dayStat(t, s, "2026-12-02")
	if before.BurnHours != 2 || before.Kg != 1.5 {
		t.Fatalf("stats = %+v", before)
	}
	i = newIngest(s, &recorder{})
	handle(t, i, "counters", countersMsg(10, 5.5, 15), now.Add(2*time.Hour))
	if after := dayStat(t, s, "2026-12-02"); after != before {
		t.Fatalf("stats changed %+v -> %+v", before, after)
	}
	if h, src := i.Hours(); h == nil || *h != 10 || src != "bridge" {
		t.Fatalf("hours = %v %q", h, src)
	}
}

func TestIngestFirstCountersOnlyCheckpoints(t *testing.T) {
	s := openStore(t)
	i := newIngest(s, &recorder{})
	handle(t, i, "counters", countersMsg(1234, 900, 15), at(2026, 12, 2, 10, 0, 0))
	if d := dayStat(t, s, "2026-12-02"); d.BurnHours != 0 {
		t.Fatalf("stats = %+v", d)
	}
	if h := i.FirstRunHours(); h == nil || *h != 1234 {
		t.Fatalf("first run hours = %v", h)
	}
	handle(t, i, "counters", countersMsg(1240, 905, 15), at(2026, 12, 2, 16, 0, 0))
	if h := newIngest(s, &recorder{}).FirstRunHours(); h == nil || *h != 1234 {
		t.Fatalf("first run hours overwritten: %v", h)
	}
}

func TestIngestCounterResetKeepsMonotonic(t *testing.T) {
	s := openStore(t)
	i := newIngest(s, &recorder{})
	now := at(2026, 12, 2, 10, 0, 0)
	changed := 0
	i.OnHoursChanged(func() { changed++ })
	handle(t, i, "counters", countersMsg(100, 0, 15), now)
	handle(t, i, "counters", countersMsg(101, 0, 15), now.Add(time.Hour))
	handle(t, i, "counters", countersMsg(0.5, 0, 15), now.Add(2*time.Hour))
	h, src := i.Hours()
	if h == nil || *h != 101.5 || src != "bridge" {
		t.Fatalf("hours = %v %q", h, src)
	}
	if d := dayStat(t, s, "2026-12-02"); d.BurnHours != 1.5 {
		t.Fatalf("stats = %+v", d)
	}
	if changed != 3 {
		t.Errorf("hours changed callbacks = %d", changed)
	}
}

func TestIngestSeedsServiceTask(t *testing.T) {
	s, ctx := openStore(t), context.Background()
	i := newIngest(s, &recorder{})
	now := at(2026, 12, 2, 10, 0, 0)
	// Retained pellets may arrive before counters.
	handle(t, i, "pellets", `{"level_kg":10,"hours_left":5,"service_hours":40,"updated":"2026-12-02T09:00:00Z"}`, now)
	handle(t, i, "counters", countersMsg(250, 0, 15), now)
	tk, _ := s.TaskByBuiltin(ctx, "ordinary_service")
	if tk.LastDoneHours == nil || *tk.LastDoneHours != 210 || tk.LastDoneAt != nil {
		t.Fatalf("task = %+v", tk)
	}
	handle(t, i, "pellets", `{"level_kg":10,"service_hours":1,"updated":"2026-12-02T09:00:00Z"}`, now.Add(time.Hour))
	tk, _ = s.TaskByBuiltin(ctx, "ordinary_service")
	if *tk.LastDoneHours != 210 {
		t.Fatalf("reseeded: %+v", tk)
	}
}

func TestIngestPelletsWithoutServiceHoursNoSeed(t *testing.T) {
	s, ctx := openStore(t), context.Background()
	i := newIngest(s, &recorder{})
	now := at(2026, 12, 2, 10, 0, 0)
	handle(t, i, "counters", countersMsg(250, 0, 15), now)
	handle(t, i, "pellets", `{"level_kg":10}`, now)
	tk, _ := s.TaskByBuiltin(ctx, "ordinary_service")
	if tk.LastDoneHours != nil {
		t.Fatalf("task = %+v", tk)
	}
}

func TestIngestLocalHoursWithoutCounters(t *testing.T) {
	s := openStore(t)
	i := newIngest(s, &recorder{})
	if h, src := i.Hours(); h != nil || src != "" {
		t.Fatalf("hours before = %v %q", h, src)
	}
	now := at(2026, 12, 2, 10, 0, 0)
	handle(t, i, "state", state(7), now)
	handle(t, i, "state", state(7), now.Add(10*time.Minute))
	handle(t, i, "state", state(7), now.Add(20*time.Minute))
	handle(t, i, "state", state(7), now.Add(60*time.Minute)) // gap > 15 min: not integrated
	handle(t, i, "state", state(11), now.Add(66*time.Minute))
	handle(t, i, "state", state(0), now.Add(72*time.Minute)) // stand-by is not burning
	h, src := i.Hours()
	if h == nil || src != "local" {
		t.Fatalf("hours = %v %q", h, src)
	}
	const want = 26.0 / 60 // 10 + 10 + 6 min
	if d := *h - want; d > 1e-9 || d < -1e-9 {
		t.Fatalf("hours = %v, want %v", *h, want)
	}
	if d := dayStat(t, s, "2026-12-02").BurnHours - want; d > 1e-9 || d < -1e-9 {
		t.Fatalf("day stats hours off by %v", d)
	}
	if fr := i.FirstRunHours(); fr == nil || *fr != 0 {
		t.Fatalf("first run hours = %v", fr)
	}
	// Counters take over once known, with offset to keep hours monotonic.
	handle(t, i, "counters", countersMsg(500, 0, 15), now.Add(80*time.Minute))
	// Hours should continue from local value (26/60) with offset = local - raw
	// So Hours() = raw + offset = 500 + (26/60 - 500) = 26/60
	h, src = i.Hours()
	if h == nil || src != "bridge" {
		t.Fatalf("hours = %v %q", h, src)
	}
	const wantAfterCounters = 26.0 / 60
	if d := *h - wantAfterCounters; d > 0.001 || d < -0.001 {
		t.Fatalf("hours after counters = %v, want ≈ %v (monotonic)", *h, wantAfterCounters)
	}
	// FirstRunHours should still be 0 (from local)
	if fr := i.FirstRunHours(); fr == nil || *fr != 0 {
		t.Fatalf("first run hours = %v, want 0", fr)
	}
}

func TestIngestStatus(t *testing.T) {
	i := newIngest(openStore(t), &recorder{})
	now := at(2026, 12, 2, 10, 0, 0)
	handle(t, i, "bridge", "online", now)
	if st := i.Status(); !st.BridgeOnline || !st.LastMessage.Equal(now) {
		t.Fatalf("status = %+v", st)
	}
	handle(t, i, "bridge", "offline", now.Add(time.Minute))
	if st := i.Status(); st.BridgeOnline {
		t.Fatalf("status = %+v", st)
	}
}

func tick(t *testing.T, i *Ingest, now time.Time) {
	t.Helper()
	if err := i.Tick(context.Background(), now); err != nil {
		t.Fatal(err)
	}
}

func TestDailySummaryOncePerDayAcrossRestart(t *testing.T) {
	s, ctx := openStore(t), context.Background()
	if err := s.AddDayStats(ctx, "2026-12-01", 5.25, 7.5); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddEntry(ctx, store.Entry{At: at(2026, 12, 1, 9, 0, 0), Type: store.TypeAlarm, Title: "Out of pellets", Source: "auto"}); err != nil {
		t.Fatal(err)
	}
	// An alarm on another day is not counted.
	if _, err := s.AddEntry(ctx, store.Entry{At: at(2026, 12, 2, 0, 0, 10), Type: store.TypeAlarm, Title: "Out of pellets", Source: "auto"}); err != nil {
		t.Fatal(err)
	}
	i := newIngest(s, &recorder{})
	tick(t, i, at(2026, 12, 2, 0, 0, 30))
	tick(t, i, at(2026, 12, 2, 0, 0, 30))
	tick(t, newIngest(s, &recorder{}), at(2026, 12, 2, 0, 1, 0))
	es := entries(t, s, store.TypeSummary)
	if len(es) != 1 {
		t.Fatalf("summaries = %d", len(es))
	}
	if es[0].Title != "5.2 h · 7.5 kg · 1 alarm(s)" && es[0].Title != "5.3 h · 7.5 kg · 1 alarm(s)" {
		t.Errorf("title = %q", es[0].Title)
	}
	if want := at(2026, 12, 1, 23, 59, 0); !es[0].At.Equal(want) || es[0].Source != "auto" {
		t.Errorf("entry = %+v, want at %v", es[0], want)
	}
}

func TestDailySummaryNoKg(t *testing.T) {
	s, ctx := openStore(t), context.Background()
	s.AddDayStats(ctx, "2026-12-01", 3, 0)
	tick(t, newIngest(s, &recorder{}), at(2026, 12, 2, 0, 0, 30))
	es := entries(t, s, store.TypeSummary)
	if len(es) != 1 || es[0].Title != "3.0 h · 0 alarm(s)" {
		t.Fatalf("entries = %+v", es)
	}
}

func TestDailySummaryDST(t *testing.T) {
	s, ctx := openStore(t), context.Background()
	// 2026-10-25 is a 25 h day in Paris.
	s.AddDayStats(ctx, "2026-10-25", 20, 30)
	s.AddEntry(ctx, store.Entry{At: at(2026, 10, 25, 23, 30, 0), Type: store.TypeAlarm, Title: "x", Source: "auto"})
	i := newIngest(s, &recorder{})
	tick(t, i, at(2026, 10, 25, 23, 59, 59))
	tick(t, i, at(2026, 10, 26, 0, 0, 30))
	tick(t, i, at(2026, 10, 26, 12, 0, 0))
	tick(t, newIngest(s, &recorder{}), at(2026, 10, 26, 23, 0, 0))
	es := entries(t, s, store.TypeSummary)
	if len(es) != 1 {
		t.Fatalf("summaries = %d", len(es))
	}
	if want := at(2026, 10, 25, 23, 59, 0); !es[0].At.Equal(want) {
		t.Errorf("at = %v, want %v", es[0].At.In(paris), want)
	}
	if es[0].Title != "20.0 h · 30.0 kg · 1 alarm(s)" {
		t.Errorf("title = %q", es[0].Title)
	}
}

func TestDailySummarySkipsIdleDays(t *testing.T) {
	s, ctx := openStore(t), context.Background()
	i := newIngest(s, &recorder{})
	tick(t, i, at(2026, 11, 20, 0, 1, 0)) // sets the checkpoint to 2026-11-19
	s.AddDayStats(ctx, "2026-11-21", 4, 0)
	s.AddDayStats(ctx, "2026-11-23", 0, 0)
	s.AddDayStats(ctx, "2026-11-26", 2, 0)
	// Down for days: missed days are caught up, idle ones skipped.
	tick(t, i, at(2026, 11, 27, 8, 0, 0))
	es := entries(t, s, store.TypeSummary)
	if len(es) != 2 {
		t.Fatalf("summaries = %+v", es)
	}
	if !es[0].At.Equal(at(2026, 11, 26, 23, 59, 0)) || !es[1].At.Equal(at(2026, 11, 21, 23, 59, 0)) {
		t.Errorf("at = %v, %v", es[0].At, es[1].At)
	}
}

func TestDailySummaryCatchUpCappedAt7Days(t *testing.T) {
	s, ctx := openStore(t), context.Background()
	i := newIngest(s, &recorder{})
	tick(t, i, at(2026, 11, 1, 0, 1, 0))
	s.AddDayStats(ctx, "2026-11-05", 4, 0) // older than 7 days before 11-20: skipped
	s.AddDayStats(ctx, "2026-11-13", 4, 0)
	s.AddDayStats(ctx, "2026-11-19", 4, 0)
	tick(t, i, at(2026, 11, 20, 0, 1, 0))
	es := entries(t, s, store.TypeSummary)
	if len(es) != 2 {
		t.Fatalf("summaries = %d", len(es))
	}
}

func TestHandleConcurrent(t *testing.T) {
	s := openStore(t)
	i := newIngest(s, &recorder{})
	now := at(2026, 12, 2, 10, 0, 0)
	var wg sync.WaitGroup
	for n := 0; n < 4; n++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			for k := 0; k < 10; k++ {
				ts := now.Add(time.Duration(n*10+k) * time.Second)
				i.Handle(context.Background(), "jollymec/"+id+"/state", []byte(state(7)), ts)
				i.Handle(context.Background(), "jollymec/"+id+"/counters", []byte(countersMsg(float64(k), 0, 15)), ts)
				i.Tick(context.Background(), ts)
				i.Hours()
				i.Status()
			}
		}(n)
	}
	wg.Wait()
}

func TestIngestLocalToBridgeHoursContinues(t *testing.T) {
	s := openStore(t)
	i := newIngest(s, &recorder{})
	now := at(2026, 12, 2, 10, 0, 0)
	handle(t, i, "state", state(7), now)
	handle(t, i, "state", state(7), now.Add(10*time.Minute))
	handle(t, i, "state", state(7), now.Add(20*time.Minute))
	handle(t, i, "state", state(7), now.Add(60*time.Minute))
	handle(t, i, "state", state(11), now.Add(66*time.Minute))
	handle(t, i, "counters", countersMsg(500, 0, 15), now.Add(80*time.Minute))
	h, src := i.Hours()
	if h == nil || src != "bridge" {
		t.Fatalf("hours = %v %q", h, src)
	}
	const want = 26.0 / 60
	if d := *h - want; d > 0.001 || d < -0.001 {
		t.Fatalf("hours = %v, want ≈ %v (local continued)", *h, want)
	}
	if fr := i.FirstRunHours(); fr == nil || *fr != 0 {
		t.Fatalf("first run hours = %v, want 0", fr)
	}
	handle(t, i, "counters", countersMsg(501, 0, 15), now.Add(90*time.Minute))
	h, src = i.Hours()
	if h == nil || src != "bridge" {
		t.Fatalf("hours = %v %q", h, src)
	}
	const want2 = 1 + 26.0/60
	if d := *h - want2; d > 0.001 || d < -0.001 {
		t.Fatalf("hours = %v, want ≈ %v", *h, want2)
	}
	if fr := i.FirstRunHours(); fr == nil || *fr != 0 {
		t.Fatalf("first run hours = %v, want 0", fr)
	}
}

func TestIngestEchoWindowExpiry(t *testing.T) {
	s := openStore(t)
	r := &recorder{}
	i := newIngest(s, r)
	pub := at(2026, 12, 2, 10, 0, 0)
	i.clock = func() time.Time { return pub }
	if err := i.PublishServiceDone(); err != nil {
		t.Fatal(err)
	}
	if len(r.msgs) != 1 || r.msgs[0] != "jollymec/"+id+"/set/service done" {
		t.Fatalf("published %q", r.msgs)
	}
	handle(t, i, "set/service", "done", pub.Add(11*time.Second))
	if n := len(entries(t, s, store.TypeService)); n != 1 {
		t.Fatalf("service entries after +11s = %d, want 1", n)
	}
	r.msgs = nil
	i2 := newIngest(s, r)
	i2.clock = func() time.Time { return pub.Add(100 * time.Second) }
	if err := i2.PublishServiceDone(); err != nil {
		t.Fatal(err)
	}
	if len(r.msgs) != 1 {
		t.Fatalf("published %q", r.msgs)
	}
	handle(t, i2, "set/service", "done", pub.Add(100*time.Second).Add(9*time.Second))
	if n := len(entries(t, s, store.TypeService)); n != 1 {
		t.Fatalf("service entries after +9s echo = %d, want 1", n)
	}
}

func TestDailySummaryFrenchDecimalComma(t *testing.T) {
	s, ctx := openStore(t), context.Background()
	r := &recorder{}
	frIngest := New(s, Config{ModuleID: id, Lang: stove.French, Loc: paris}, r.publish)
	if err := s.AddDayStats(ctx, "2026-12-01", 5.2, 8.4); err != nil {
		t.Fatal(err)
	}
	tick(t, frIngest, at(2026, 12, 2, 0, 0, 30))
	es := entries(t, s, store.TypeSummary)
	if len(es) != 1 {
		t.Fatalf("summaries = %d", len(es))
	}
	title := es[0].Title
	if !strings.Contains(title, "5,2") || !strings.Contains(title, "8,4") {
		t.Errorf("title = %q, want to contain '5,2' and '8,4'", title)
	}
	if strings.Contains(title, ".") {
		t.Errorf("title = %q, should not contain '.' for French", title)
	}
}
