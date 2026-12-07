package store

import (
	"context"
	"testing"
	"time"

	"github.com/fabienpiette/jollymec-bridge/internal/stove"
)

func TestTaskValidate(t *testing.T) {
	h, d := 100.0, 7
	cases := []struct {
		name string
		t    Task
		ok   bool
	}{
		{"no trigger", Task{Name: "x", WarnRatio: 0.1}, false},
		{"month 13", Task{Name: "x", SeasonDeadline: "13-01", WarnRatio: 0.1}, false},
		{"feb 29", Task{Name: "x", SeasonDeadline: "02-29", WarnRatio: 0.1}, false},
		{"ratio 0", Task{Name: "x", EveryDays: &d}, false},
		{"ratio too big", Task{Name: "x", EveryDays: &d, WarnRatio: 0.6}, false},
		{"no name", Task{EveryDays: &d, WarnRatio: 0.1}, false},
		{"hours ok", Task{Name: "x", EveryHours: &h, WarnRatio: 0.1}, true},
		{"days ok", Task{Name: "x", EveryDays: &d, WarnRatio: 0.5}, true},
		{"season ok", Task{Name: "x", SeasonDeadline: "10-01", WarnRatio: 0.1}, true},
	}
	for _, c := range cases {
		if err := c.t.Validate(); (err == nil) != c.ok {
			t.Errorf("%s: err = %v", c.name, err)
		}
	}
}

func newTask(t *testing.T, s *Store) int64 {
	t.Helper()
	d := 7
	id, err := s.AddTask(context.Background(), Task{Name: "Clean", EveryDays: &d, WarnRatio: 0.1, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestMarkDoneSetsLastDoneAndHistory(t *testing.T) {
	s, ctx := openTest(t), context.Background()
	id := newTask(t, s)
	at := time.Date(2026, 3, 1, 8, 0, 0, 0, time.UTC)
	eid, err := s.MarkDone(ctx, id, Entry{At: at, Type: TypeCleaning, Title: "Clean"}, hp(250))
	if err != nil {
		t.Fatal(err)
	}
	tk, _ := s.Task(ctx, id)
	if tk.LastDoneAt == nil || !tk.LastDoneAt.Equal(at) || *tk.LastDoneHours != 250 {
		t.Fatalf("task = %+v", tk)
	}
	// Existing entry is linked, not duplicated.
	pre, _ := s.AddEntry(ctx, Entry{At: at.Add(24 * time.Hour), Type: TypeCleaning, Title: "Other"})
	got, err := s.MarkDone(ctx, id, Entry{ID: pre, At: at.Add(24 * time.Hour)}, hp(260))
	if err != nil || got != pre {
		t.Fatalf("link = %d, %v", got, err)
	}
	hist, _ := s.TaskHistory(ctx, id)
	if len(hist) != 2 || hist[0].ID != pre || hist[1].ID != eid {
		t.Fatalf("history = %+v", hist)
	}
	if _, err := s.MarkDone(ctx, 999, Entry{At: at, Type: TypeNote, Title: "x"}, hp(0)); err != ErrNotFound {
		t.Fatalf("missing task err = %v", err)
	}
}

func TestMarkDoneTwiceWithin60sIsIdempotent(t *testing.T) {
	s, ctx := openTest(t), context.Background()
	id := newTask(t, s)
	at := time.Date(2026, 3, 1, 8, 0, 0, 0, time.UTC)
	first, err := s.MarkDone(ctx, id, Entry{At: at, Type: TypeCleaning, Title: "Clean"}, hp(250))
	if err != nil {
		t.Fatal(err)
	}
	second, err := s.MarkDone(ctx, id, Entry{At: at.Add(5 * time.Second), Type: TypeCleaning, Title: "Clean"}, hp(251))
	if err != nil || second != first {
		t.Fatalf("second = %d, %v (want %d)", second, err, first)
	}
	if n, _ := s.CountEntries(ctx, TypeCleaning, at.Add(-time.Hour), at.Add(time.Hour)); n != 1 {
		t.Fatalf("entries = %d", n)
	}
	if tk, _ := s.Task(ctx, id); *tk.LastDoneHours != 250 {
		t.Fatalf("task changed: %+v", tk)
	}
	// Outside the window it is a new completion.
	third, _ := s.MarkDone(ctx, id, Entry{At: at.Add(2 * time.Minute), Type: TypeCleaning, Title: "Clean"}, hp(252))
	if third == first {
		t.Fatal("expected a new entry after 60 s")
	}
}

func TestSeedStarterTasksOnce(t *testing.T) {
	s, ctx := openTest(t), context.Background()
	if err := s.SeedStarterTasks(ctx, stove.French); err != nil {
		t.Fatal(err)
	}
	tasks, _ := s.Tasks(ctx)
	if len(tasks) != 7 {
		t.Fatalf("seeded %d", len(tasks))
	}
	svc, err := s.TaskByBuiltin(ctx, "ordinary_service")
	if err != nil || svc.EveryHours == nil || *svc.EveryHours != 100 || svc.Name != "Entretien ordinaire" || !svc.Enabled || svc.WarnRatio != 0.1 {
		t.Fatalf("service = %+v, %v", svc, err)
	}
	tech, _ := s.TaskByBuiltin(ctx, "technician_service")
	if tech.SeasonDeadline != "10-01" || tech.Notes == "" {
		t.Fatalf("tech = %+v", tech)
	}
	for _, tk := range tasks {
		if err := tk.Validate(); err != nil {
			t.Errorf("%s invalid: %v", tk.BuiltinKey, err)
		}
	}
	if err := s.SeedStarterTasks(ctx, stove.French); err != nil {
		t.Fatal(err)
	}
	if tasks, _ = s.Tasks(ctx); len(tasks) != 7 {
		t.Fatalf("after second seed: %d", len(tasks))
	}
	if err := s.DeleteTask(ctx, svc.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.SeedStarterTasks(ctx, stove.English); err != nil {
		t.Fatal(err)
	}
	if tasks, _ = s.Tasks(ctx); len(tasks) != 6 {
		t.Fatalf("deleted task re-added: %d", len(tasks))
	}
}

func TestUpdateAndBuiltinUnique(t *testing.T) {
	s, ctx := openTest(t), context.Background()
	id := newTask(t, s)
	tk, _ := s.Task(ctx, id)
	tk.Name, tk.HeatingDaysOnly = "Renamed", true
	if err := s.UpdateTask(ctx, tk); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Task(ctx, id); got.Name != "Renamed" || !got.HeatingDaysOnly {
		t.Fatalf("got = %+v", got)
	}
	d := 3
	a := Task{Name: "a", EveryDays: &d, WarnRatio: 0.1, Enabled: true, BuiltinKey: "k"}
	if _, err := s.AddTask(ctx, a); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddTask(ctx, a); err == nil {
		t.Fatal("duplicate builtin key accepted")
	}
	if _, err := s.TaskByBuiltin(ctx, "nope"); err != ErrNotFound {
		t.Fatalf("err = %v", err)
	}
}

func TestMarkDoneBackdatedKeepsLastDone(t *testing.T) {
	s, ctx := openTest(t), context.Background()
	id := newTask(t, s)
	at := time.Date(2026, 3, 8, 8, 0, 0, 0, time.UTC)
	newer, _ := s.MarkDone(ctx, id, Entry{At: at, Type: TypeCleaning, Title: "Clean"}, hp(300))
	older, err := s.MarkDone(ctx, id, Entry{At: at.AddDate(0, 0, -7), Type: TypeCleaning, Title: "Clean"}, hp(200))
	if err != nil || older == newer {
		t.Fatalf("older = %d, %v", older, err)
	}
	tk, _ := s.Task(ctx, id)
	if !tk.LastDoneAt.Equal(at) || *tk.LastDoneHours != 300 {
		t.Fatalf("task rewound: %+v", tk)
	}
	if hist, _ := s.TaskHistory(ctx, id); len(hist) != 2 {
		t.Fatalf("history = %+v", hist)
	}
	// Idempotent return still points at the entry matching LastDoneAt.
	if again, _ := s.MarkDone(ctx, id, Entry{At: at.Add(time.Second), Type: TypeCleaning, Title: "Clean"}, hp(301)); again != newer {
		t.Fatalf("again = %d, want %d", again, newer)
	}
}

func hp(v float64) *float64 { return &v }

func TestMarkDoneUnknownHoursLeavesHoursUnset(t *testing.T) {
	s, ctx := openTest(t), context.Background()
	id := newTask(t, s)
	at := time.Date(2026, 3, 1, 8, 0, 0, 0, time.UTC)
	if _, err := s.MarkDone(ctx, id, Entry{At: at, Type: TypeCleaning, Title: "Clean"}, hp(250)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.MarkDone(ctx, id, Entry{At: at.Add(time.Hour), Type: TypeCleaning, Title: "Clean"}, nil); err != nil {
		t.Fatal(err)
	}
	tk, _ := s.Task(ctx, id)
	if tk.LastDoneAt == nil || !tk.LastDoneAt.Equal(at.Add(time.Hour)) || tk.LastDoneHours != nil {
		t.Fatalf("task = %+v, hours %v", tk, tk.LastDoneHours)
	}
}
