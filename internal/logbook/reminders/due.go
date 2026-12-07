// Package reminders decides which maintenance tasks are coming up or due and
// sends one notification per state per task cycle.
package reminders

import (
	"context"
	"math"
	"time"

	"github.com/fabienpiette/jollymec-bridge/internal/logbook/store"
)

// State is a task's reminder state.
type State string

// Reminder states, from best to worst.
const (
	OK   State = "ok"
	Soon State = "soon"
	Due  State = "due"
)

func (s State) rank() int {
	switch s {
	case Soon:
		return 1
	case Due:
		return 2
	}
	return 0
}

func worst(a, b State) State {
	if b.rank() > a.rank() {
		return b
	}
	return a
}

// seasonSoonDays is how long before a seasonal deadline the task turns soon.
const seasonSoonDays = 30

// Clock is everything Evaluate needs besides the task. The caller fills it
// (HeatingDaysSince usually closes over the store); Evaluate itself is pure.
type Clock struct {
	Now              time.Time
	Hours            *float64 // total burn hours; nil: unknown, the hours trigger is ignored
	FirstRunHours    *float64 // burn hours at the logbook's first run; nil: unknown
	Loc              *time.Location
	FirstRun         time.Time           // start of history, for tasks never done
	HeatingDaysSince func(time.Time) int // days burned since the given time; nil: heating-days trigger ignored
}

// Status is the evaluation of one task.
type Status struct {
	Task      store.Task
	State     State
	HoursLeft *float64   // hours trigger only; negative when overdue
	DaysLeft  *int       // days trigger or seasonal deadline; negative when overdue
	Deadline  *time.Time // calendar-days due date or seasonal deadline
	Progress  float64    // max over triggers of used/interval; above 1 when overdue
}

// Evaluate computes the task's state at c.Now. Disabled tasks are always OK.
// Seasonal tasks (SeasonDeadline set) ignore the interval triggers.
func Evaluate(t store.Task, c Clock) Status {
	st := Status{Task: t, State: OK}
	if !t.Enabled {
		return st
	}
	loc := c.Loc
	if loc == nil {
		loc = time.Local
	}
	if t.SeasonDeadline != "" {
		evalSeason(&st, t, c, loc)
		return st
	}
	if base, ok := hoursBase(t, c); ok && t.EveryHours != nil && c.Hours != nil {
		used := math.Max(*c.Hours-base, 0)
		left := *t.EveryHours - used
		st.HoursLeft = &left
		st.Progress = math.Max(st.Progress, used / *t.EveryHours)
		st.State = worst(st.State, grade(left, t.WarnRatio**t.EveryHours))
	}
	if t.EveryDays != nil {
		since := c.FirstRun
		if t.LastDoneAt != nil {
			since = *t.LastDoneAt
		}
		used, ok := 0, !since.IsZero()
		if ok && t.HeatingDaysOnly {
			if ok = c.HeatingDaysSince != nil; ok {
				used = c.HeatingDaysSince(since)
			}
		} else if ok {
			used = civilDays(since, c.Now, loc)
			d := midnight(since, loc).AddDate(0, 0, *t.EveryDays)
			st.Deadline = &d
		}
		if ok {
			every := *t.EveryDays
			left := every - used
			st.DaysLeft = &left
			st.Progress = math.Max(st.Progress, float64(used)/float64(every))
			// The epsilon keeps 0.1*30 = 3.0000000000000004 from rounding up to 4.
			warn := math.Ceil(t.WarnRatio*float64(every) - 1e-9)
			st.State = worst(st.State, grade(float64(left), warn))
		}
	}
	return st
}

// hoursBase is the counter value the hours trigger counts from: the hours at
// the last completion, or at the logbook's first run for a task never done.
// A task done with unknown hours, or never done with unknown first-run hours,
// has no base: its hours trigger is skipped rather than shown falsely due.
func hoursBase(t store.Task, c Clock) (float64, bool) {
	switch {
	case t.LastDoneHours != nil:
		return *t.LastDoneHours, true
	case t.LastDoneAt != nil || c.FirstRunHours == nil:
		return 0, false
	}
	return *c.FirstRunHours, true
}

func grade(left, warn float64) State {
	switch {
	case left <= 0:
		return Due
	case left <= warn:
		return Soon
	}
	return OK
}

// evalSeason applies the seasonal rule. The heating season starting at a
// deadline D needs one visit: on time in (D-1y, D], or late in the first half
// of the season (D, D+6mo]. A visit later than that prepares the next season.
// The task is due from D until such a visit exists (unless the logbook started
// after the first half of that season: nothing to blame then), and soon from
// 30 days before the next deadline until a visit covers it.
func evalSeason(st *Status, t store.Task, c Clock, loc *time.Location) {
	prev, next := SeasonWindow(t.SeasonDeadline, c.Now, loc)
	if next.IsZero() {
		return // invalid deadline: never nag
	}
	var covers time.Time
	if t.LastDoneAt != nil {
		covers = coveredDeadline(t.SeasonDeadline, *t.LastDoneAt, loc)
	}
	set := func(s State, deadline time.Time, progress float64) {
		st.State, st.Progress = s, progress
		st.Deadline = &deadline
		left := civilDays(c.Now, deadline, loc)
		st.DaysLeft = &left
	}
	if !covers.IsZero() && !covers.Before(next) {
		set(OK, next, 0)
		return
	}
	covered := !covers.IsZero() && !covers.Before(prev)
	blame := c.FirstRun.IsZero() || !c.FirstRun.After(halfSeason(prev))
	if !covered && blame {
		set(Due, prev, 1)
		return
	}
	progress := float64(c.Now.Sub(prev)) / float64(next.Sub(prev))
	if !c.Now.Before(next.AddDate(0, 0, -seasonSoonDays)) {
		set(Soon, next, progress)
		return
	}
	set(OK, next, progress)
}

func halfSeason(deadline time.Time) time.Time { return deadline.AddDate(0, 6, 0) }

// coveredDeadline returns the deadline whose season a visit at v counts for.
func coveredDeadline(deadline string, v time.Time, loc *time.Location) time.Time {
	prev, next := SeasonWindow(deadline, v, loc)
	if v.Equal(prev) { // exactly on a deadline: the window is (prev-1y, prev]
		next = prev
		prev = prev.AddDate(-1, 0, 0)
	}
	if !v.After(halfSeason(prev)) {
		return prev // late visit for the season that started at prev
	}
	return next
}

// SeasonWindow returns the current season window (start, end] for a "MM-DD"
// deadline: end is the first deadline (local 00:00) after now, start the one a
// year before. A visit up to the day before end's date counts for end. An
// invalid deadline gives zero times.
func SeasonWindow(deadline string, now time.Time, loc *time.Location) (start, end time.Time) {
	if loc == nil {
		loc = time.Local
	}
	md, err := time.Parse("01-02", deadline)
	if err != nil {
		return time.Time{}, time.Time{}
	}
	at := func(year int) time.Time { return time.Date(year, md.Month(), md.Day(), 0, 0, 0, 0, loc) }
	year := now.In(loc).Year()
	end = at(year)
	if !end.After(now) {
		end = at(year + 1)
	}
	return at(end.Year() - 1), end
}

func midnight(t time.Time, loc *time.Location) time.Time {
	y, m, d := t.In(loc).Date()
	return time.Date(y, m, d, 0, 0, 0, 0, loc)
}

// civilDays counts calendar days from a's local date to b's (DST-proof).
func civilDays(a, b time.Time, loc *time.Location) int {
	ay, am, ad := a.In(loc).Date()
	by, bm, bd := b.In(loc).Date()
	da := time.Date(ay, am, ad, 0, 0, 0, 0, time.UTC)
	db := time.Date(by, bm, bd, 0, 0, 0, 0, time.UTC)
	return int(db.Sub(da).Hours() / 24)
}

// EvaluateAll evaluates all tasks and returns their statuses.
// It extracts the "build reminders.Clock + Evaluate every task" logic so it can
// be reused by both the notifier check and the web handler.
func EvaluateAll(ctx context.Context, s *store.Store, hours, firstRunHours *float64, loc *time.Location, firstRun time.Time, heatingDaysSince func(time.Time) int) ([]Status, error) {
	clock := Clock{
		Now:           time.Now(),
		Hours:         hours,
		FirstRunHours: firstRunHours,
		Loc:           loc,
		FirstRun:      firstRun,
		HeatingDaysSince: func(t time.Time) int {
			return heatingDaysSince(t)
		},
	}

	tasks, err := s.Tasks(ctx)
	if err != nil {
		return nil, err
	}

	var statuses []Status
	for _, task := range tasks {
		statuses = append(statuses, Evaluate(task, clock))
	}

	return statuses, nil
}
