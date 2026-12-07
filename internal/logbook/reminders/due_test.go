package reminders

import (
	"testing"
	"time"

	"github.com/fabienpiette/jollymec-bridge/internal/logbook/store"
)

func fptr(v float64) *float64 { return &v }
func iptr(v int) *int         { return &v }

func paris(t *testing.T) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation("Europe/Paris")
	if err != nil {
		t.Fatalf("load Europe/Paris: %v", err)
	}
	return loc
}

func TestEvaluate(t *testing.T) {
	loc := paris(t)
	day := func(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 12, 0, 0, 0, loc) }
	tp := func(v time.Time) *time.Time { return &v }
	heating := func(n int) func(time.Time) int { return func(time.Time) int { return n } }

	hours100 := store.Task{ID: 1, Name: "Ordinary service", EveryHours: fptr(100), WarnRatio: 0.1, Enabled: true}
	heat7 := store.Task{ID: 2, Name: "Body", EveryDays: iptr(7), HeatingDaysOnly: true, WarnRatio: 0.1, Enabled: true}
	cal30 := store.Task{ID: 3, Name: "Gasket", EveryDays: iptr(30), WarnRatio: 0.1, Enabled: true,
		LastDoneAt: tp(day(2026, 11, 1))}
	both := store.Task{ID: 4, Name: "Both", EveryHours: fptr(100), EveryDays: iptr(30), WarnRatio: 0.1, Enabled: true,
		LastDoneAt: tp(day(2026, 11, 1)), LastDoneHours: fptr(0)}
	season := store.Task{ID: 5, Name: "Technician", SeasonDeadline: "10-01", WarnRatio: 0.1, Enabled: true}
	withDone := func(task store.Task, at time.Time) store.Task { task.LastDoneAt = &at; return task }
	disabled := hours100
	disabled.Enabled = false

	cases := []struct {
		name      string
		task      store.Task
		clock     Clock
		want      State
		hoursLeft *float64
		daysLeft  *int
	}{
		{"hours 89 ok", hours100, Clock{Now: day(2026, 12, 2), Hours: fptr(89), FirstRunHours: fptr(0), Loc: loc}, OK, fptr(11), nil},
		{"hours 91 soon", hours100, Clock{Now: day(2026, 12, 2), Hours: fptr(91), FirstRunHours: fptr(0), Loc: loc}, Soon, fptr(9), nil},
		{"hours 100 due", hours100, Clock{Now: day(2026, 12, 2), Hours: fptr(100), FirstRunHours: fptr(0), Loc: loc}, Due, fptr(0), nil},
		{"hours unknown ok", hours100, Clock{Now: day(2026, 12, 2), FirstRunHours: fptr(0), Loc: loc}, OK, nil, nil},
		{"hours since last done", func() store.Task { x := hours100; x.LastDoneHours = fptr(250); return x }(),
			Clock{Now: day(2026, 12, 2), Hours: fptr(345), Loc: loc}, Soon, fptr(5), nil},
		{"disabled is ok", disabled, Clock{Now: day(2026, 12, 2), Hours: fptr(500), Loc: loc}, OK, nil, nil},
		{"heating days 6 of 7 soon", heat7, Clock{Now: day(2026, 12, 2), Loc: loc, FirstRun: day(2026, 11, 1),
			HeatingDaysSince: heating(6)}, Soon, nil, iptr(1)},
		{"heating days 7 of 7 due", heat7, Clock{Now: day(2026, 12, 2), Loc: loc, FirstRun: day(2026, 11, 1),
			HeatingDaysSince: heating(7)}, Due, nil, iptr(0)},
		{"heating days 5 of 7 ok", heat7, Clock{Now: day(2026, 12, 2), Loc: loc, FirstRun: day(2026, 11, 1),
			HeatingDaysSince: heating(5)}, OK, nil, iptr(2)},
		{"calendar 30 days ok at 26", cal30, Clock{Now: day(2026, 11, 27), Loc: loc}, OK, nil, iptr(4)},
		{"calendar 30 days soon at 27", cal30, Clock{Now: day(2026, 11, 28), Loc: loc}, Soon, nil, iptr(3)},
		{"calendar 30 days due at 30", cal30, Clock{Now: day(2026, 12, 1), Loc: loc}, Due, nil, iptr(0)},
		{"calendar from first run", func() store.Task { x := cal30; x.LastDoneAt = nil; return x }(),
			Clock{Now: day(2026, 12, 2), Loc: loc, FirstRun: day(2026, 11, 1)}, Due, nil, iptr(-1)},
		{"both: hours ok, days due -> due", both, Clock{Now: day(2026, 12, 2), Hours: fptr(10), Loc: loc}, Due, fptr(90), iptr(-1)},
		{"both: hours soon, days ok -> soon", both, Clock{Now: day(2026, 11, 10), Hours: fptr(95), Loc: loc}, Soon, fptr(5), iptr(21)},
		{"season visit 2026-08-20 now 2026-09-15 ok", withDone(season, day(2026, 8, 20)),
			Clock{Now: day(2026, 9, 15), Loc: loc, FirstRun: day(2026, 1, 1)}, OK, nil, iptr(16)},
		{"season no visit now 2026-09-05 soon", season,
			Clock{Now: day(2026, 9, 5), Loc: loc, FirstRun: day(2026, 9, 1)}, Soon, nil, iptr(26)},
		{"season no visit now 2026-10-02 due", season,
			Clock{Now: day(2026, 10, 2), Loc: loc, FirstRun: day(2026, 9, 1)}, Due, nil, iptr(-1)},
		{"season visit 2026-10-05 now 2027-09-05 soon", withDone(season, day(2026, 10, 5)),
			Clock{Now: day(2027, 9, 5), Loc: loc, FirstRun: day(2026, 9, 1)}, Soon, nil, iptr(26)},
		{"season visit 2026-10-05 now 2027-03-01 ok", withDone(season, day(2026, 10, 5)),
			Clock{Now: day(2027, 3, 1), Loc: loc, FirstRun: day(2026, 9, 1)}, OK, nil, iptr(214)},
		{"season first run 2026-12-02 no history due", season,
			Clock{Now: day(2026, 12, 2), Loc: loc, FirstRun: day(2026, 12, 2)}, Due, nil, iptr(-62)},
		{"season late visit clears due", withDone(season, day(2026, 12, 3)),
			Clock{Now: day(2026, 12, 4), Loc: loc, FirstRun: day(2026, 12, 2)}, OK, nil, iptr(301)},
		{"season missed last year stays due", withDone(season, day(2024, 8, 1)),
			Clock{Now: day(2026, 6, 1), Loc: loc, FirstRun: day(2024, 7, 1)}, Due, nil, iptr(-243)},
		{"season ignores hours", func() store.Task { x := season; x.EveryHours = fptr(1); return withDone(x, day(2026, 8, 20)) }(),
			Clock{Now: day(2026, 9, 15), Hours: fptr(1000), Loc: loc}, OK, nil, iptr(16)},
		{"season deadline day itself is past", withDone(season, day(2025, 9, 1)),
			Clock{Now: time.Date(2026, 10, 1, 0, 30, 0, 0, loc), Loc: loc, FirstRun: day(2025, 1, 1)}, Due, nil, iptr(0)},
		{"season visit on deadline eve counts", withDone(season, time.Date(2026, 9, 30, 23, 0, 0, 0, loc)),
			Clock{Now: time.Date(2026, 10, 1, 0, 30, 0, 0, loc), Loc: loc, FirstRun: day(2025, 1, 1)}, OK, nil, iptr(365)},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := Evaluate(c.task, c.clock)
			if got.State != c.want {
				t.Errorf("state = %q, want %q (status %+v)", got.State, c.want, got)
			}
			if got.Task.ID != c.task.ID {
				t.Errorf("task id = %d, want %d", got.Task.ID, c.task.ID)
			}
			if c.hoursLeft != nil && (got.HoursLeft == nil || *got.HoursLeft != *c.hoursLeft) {
				t.Errorf("hours left = %v, want %v", deref(got.HoursLeft), *c.hoursLeft)
			}
			if c.daysLeft != nil && (got.DaysLeft == nil || *got.DaysLeft != *c.daysLeft) {
				t.Errorf("days left = %v, want %v", deref(got.DaysLeft), *c.daysLeft)
			}
		})
	}
}

func deref[T any](p *T) any {
	if p == nil {
		return nil
	}
	return *p
}

func TestEvaluateProgress(t *testing.T) {
	loc := paris(t)
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, loc)
	done := now.AddDate(0, 0, -15)
	task := store.Task{ID: 1, EveryHours: fptr(100), EveryDays: iptr(30), WarnRatio: 0.1, Enabled: true,
		LastDoneAt: &done, LastDoneHours: fptr(100)}
	got := Evaluate(task, Clock{Now: now, Hours: fptr(120), Loc: loc})
	if got.Progress != 0.5 { // days 15/30 beats hours 20/100
		t.Errorf("progress = %v, want 0.5", got.Progress)
	}
	got = Evaluate(task, Clock{Now: now, Hours: fptr(250), Loc: loc})
	if got.Progress != 1.5 { // overdue: not clamped
		t.Errorf("progress = %v, want 1.5", got.Progress)
	}
}

func TestEvaluateDeadline(t *testing.T) {
	loc := paris(t)
	season := store.Task{ID: 1, SeasonDeadline: "10-01", WarnRatio: 0.1, Enabled: true}
	got := Evaluate(season, Clock{Now: time.Date(2026, 9, 5, 12, 0, 0, 0, loc), Loc: loc, FirstRun: time.Date(2026, 9, 1, 0, 0, 0, 0, loc)})
	want := time.Date(2026, 10, 1, 0, 0, 0, 0, loc)
	if got.Deadline == nil || !got.Deadline.Equal(want) {
		t.Errorf("deadline = %v, want %v", deref(got.Deadline), want)
	}
	done := time.Date(2026, 11, 1, 18, 0, 0, 0, loc)
	cal := store.Task{ID: 2, EveryDays: iptr(30), WarnRatio: 0.1, Enabled: true, LastDoneAt: &done}
	got = Evaluate(cal, Clock{Now: time.Date(2026, 11, 5, 12, 0, 0, 0, loc), Loc: loc})
	want = time.Date(2026, 12, 1, 0, 0, 0, 0, loc)
	if got.Deadline == nil || !got.Deadline.Equal(want) {
		t.Errorf("calendar deadline = %v, want %v", deref(got.Deadline), want)
	}
}

func TestSeasonWindowDSTAndYearEdges(t *testing.T) {
	loc := paris(t)
	at := func(y int, m time.Month, d, h, min int) time.Time { return time.Date(y, m, d, h, min, 0, 0, loc) }
	cases := []struct {
		name, deadline string
		now            time.Time
		start, end     time.Time
	}{
		{"before deadline", "10-01", at(2026, 9, 15, 12, 0), at(2025, 10, 1, 0, 0), at(2026, 10, 1, 0, 0)},
		{"on deadline day", "10-01", at(2026, 10, 1, 0, 0), at(2026, 10, 1, 0, 0), at(2027, 10, 1, 0, 0)},
		{"last minute before deadline", "10-01", at(2026, 9, 30, 23, 59), at(2025, 10, 1, 0, 0), at(2026, 10, 1, 0, 0)},
		{"utc now already local deadline day", "10-01", time.Date(2026, 9, 30, 22, 30, 0, 0, time.UTC),
			at(2026, 10, 1, 0, 0), at(2027, 10, 1, 0, 0)},
		{"new year eve", "01-01", at(2026, 12, 31, 23, 30), at(2026, 1, 1, 0, 0), at(2027, 1, 1, 0, 0)},
		{"new year day", "01-01", at(2027, 1, 1, 0, 30), at(2027, 1, 1, 0, 0), at(2028, 1, 1, 0, 0)},
		{"deadline 12-31", "12-31", at(2027, 1, 2, 12, 0), at(2026, 12, 31, 0, 0), at(2027, 12, 31, 0, 0)},
		{"spring-forward day", "03-29", at(2026, 3, 29, 3, 30), at(2026, 3, 29, 0, 0), at(2027, 3, 29, 0, 0)},
		{"fall-back day", "10-25", at(2026, 10, 25, 2, 30), at(2026, 10, 25, 0, 0), at(2027, 10, 25, 0, 0)},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			start, end := SeasonWindow(c.deadline, c.now, loc)
			if !start.Equal(c.start) || !end.Equal(c.end) {
				t.Errorf("window = (%v, %v], want (%v, %v]", start, end, c.start, c.end)
			}
			if h, m, _ := start.In(loc).Clock(); h != 0 || m != 0 {
				t.Errorf("start %v not local midnight", start)
			}
			if h, m, _ := end.In(loc).Clock(); h != 0 || m != 0 {
				t.Errorf("end %v not local midnight", end)
			}
		})
	}
}

func TestHoursNeverDoneCountsFromFirstRun(t *testing.T) {
	task := store.Task{ID: 1, EveryHours: fptr(100), WarnRatio: 0.1, Enabled: true}
	for _, c := range []struct {
		hours float64
		want  State
		left  float64
	}{{2050, OK, 50}, {2095, Soon, 5}, {2100, Due, 0}} {
		got := Evaluate(task, Clock{Now: time.Now(), Hours: fptr(c.hours), FirstRunHours: fptr(2000)})
		if got.State != c.want || got.HoursLeft == nil || *got.HoursLeft != c.left {
			t.Errorf("hours %v: state %q left %v, want %q %v", c.hours, got.State, deref(got.HoursLeft), c.want, c.left)
		}
	}
}

func TestHoursDoneWithoutHoursSkipped(t *testing.T) {
	done := time.Now().Add(-time.Hour)
	task := store.Task{ID: 1, EveryHours: fptr(100), WarnRatio: 0.1, Enabled: true, LastDoneAt: &done}
	got := Evaluate(task, Clock{Now: time.Now(), Hours: fptr(5000), FirstRunHours: fptr(0)})
	if got.State != OK || got.HoursLeft != nil || got.Progress != 0 {
		t.Errorf("status = %+v, want OK with hours trigger skipped", got)
	}
}

func TestHoursNeverDoneUnknownFirstRunSkipped(t *testing.T) {
	task := store.Task{ID: 1, EveryHours: fptr(100), WarnRatio: 0.1, Enabled: true}
	got := Evaluate(task, Clock{Now: time.Now(), Hours: fptr(5000)})
	if got.State != OK || got.HoursLeft != nil || got.Progress != 0 {
		t.Errorf("status = %+v, want OK with hours trigger skipped", got)
	}
}
