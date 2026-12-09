package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/fabienpiette/jollymec-bridge/internal/logbook/store"
)

func addDaysTask(t *testing.T, d Deps, name string, days int) store.Task {
	t.Helper()
	id, err := d.Store.AddTask(context.Background(), store.Task{
		Name:      name,
		EveryDays: &days,
		WarnRatio: 0.1,
		Enabled:   true,
	})
	if err != nil {
		t.Fatal(err)
	}
	task, err := d.Store.Task(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return task
}

func TestTasksGroupedByState(t *testing.T) {
	d := testDeps(t)
	due := addDaysTask(t, d, "Due cleaning", 30)
	soon := addDaysTask(t, d, "Soon cleaning", 30)
	ok := addDaysTask(t, d, "OK cleaning", 30)

	d.Reminders = func(ctx context.Context) ([]ReminderStatus, error) {
		return []ReminderStatus{
			{Task: due, State: "due", Progress: 1.2},
			{Task: soon, State: "soon", Progress: 0.95},
			{Task: ok, State: "ok", Progress: 0.2},
		}, nil
	}

	req := httptest.NewRequest("GET", "/tasks", nil)
	w := httptest.NewRecorder()
	New(d).ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("GET /tasks = %d (%s)", w.Code, w.Body.String())
	}
	body := w.Body.String()
	if !strings.Contains(body, "<progress") {
		t.Errorf("tasks page should draw a progress bar:\n%s", body)
	}
	duePos := strings.Index(body, "Due cleaning")
	soonPos := strings.Index(body, "Soon cleaning")
	okPos := strings.Index(body, "OK cleaning")
	if duePos < 0 || soonPos < 0 || okPos < 0 {
		t.Fatalf("task names missing: due=%d soon=%d ok=%d", duePos, soonPos, okPos)
	}
	if !(duePos < soonPos && soonPos < okPos) {
		t.Errorf("tasks not grouped due/soon/ok: %d %d %d", duePos, soonPos, okPos)
	}
	for _, label := range []string{">Due<", ">Soon<", ">OK<"} {
		if !strings.Contains(body, label) {
			t.Errorf("tasks page missing group label %q", label)
		}
	}
}

func TestTaskDoneCreatesEntryAndResets(t *testing.T) {
	d := testDeps(t)
	task := addDaysTask(t, d, "Clean glass", 30)

	w := postForm(New(d), "/tasks/"+strconv.FormatInt(task.ID, 10)+"/done", url.Values{
		"note": {"glass cleaned"},
		"cost": {"12,50"},
	})
	if w.Code != http.StatusSeeOther {
		t.Fatalf("POST done = %d (%s)", w.Code, w.Body.String())
	}

	updated, err := d.Store.Task(context.Background(), task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if updated.LastDoneAt == nil || updated.LastDoneHours == nil || *updated.LastDoneHours != 100 {
		t.Errorf("task not marked done: %+v", updated)
	}

	history, err := d.Store.TaskHistory(context.Background(), task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(history) != 1 {
		t.Fatalf("history = %d, want 1", len(history))
	}
	e := history[0]
	if e.Type != store.TypeCleaning || e.Title != task.Name || e.Notes != "glass cleaned" {
		t.Errorf("entry = %+v", e)
	}
	if e.CostCents == nil || *e.CostCents != 1250 {
		t.Errorf("entry cost = %v", e.CostCents)
	}
	if e.BurnHoursAt == nil || *e.BurnHoursAt != 100 {
		t.Errorf("entry burn hours = %v", e.BurnHoursAt)
	}
}

func TestTaskDoneOrdinaryServicePublishes(t *testing.T) {
	d := testDeps(t)
	published := false
	d.PublishServiceDone = func() error { published = true; return nil }

	hours := 100.0
	id, err := d.Store.AddTask(context.Background(), store.Task{
		Name:       "Ordinary service",
		EveryHours: &hours,
		BuiltinKey: "ordinary_service",
		WarnRatio:  0.1,
		Enabled:    true,
	})
	if err != nil {
		t.Fatal(err)
	}

	w := postForm(New(d), "/tasks/"+strconv.FormatInt(id, 10)+"/done", url.Values{})
	if w.Code != http.StatusSeeOther {
		t.Fatalf("POST done = %d (%s)", w.Code, w.Body.String())
	}
	if !published {
		t.Error("PublishServiceDone was not called for ordinary_service")
	}
	history, err := d.Store.TaskHistory(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if len(history) != 1 || history[0].Type != store.TypeService {
		t.Errorf("ordinary service entry = %+v", history)
	}
}

func TestTaskFormRejectsNoTrigger(t *testing.T) {
	d := testDeps(t)
	w := postForm(New(d), "/tasks", url.Values{
		"name":       {"No trigger"},
		"warn_ratio": {"0.1"},
		"enabled":    {"on"},
	})
	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("POST /tasks without trigger = %d, want 422 (%s)", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "trigger") {
		t.Errorf("form should explain the missing trigger:\n%s", w.Body.String())
	}
}

func TestSeasonalTaskFormDeadline(t *testing.T) {
	d := testDeps(t)
	w := postForm(New(d), "/tasks", url.Values{
		"name":            {"Technician service"},
		"season_deadline": {"10-01"},
		"warn_ratio":      {"0.1"},
		"enabled":         {"on"},
	})
	if w.Code != http.StatusSeeOther {
		t.Fatalf("POST seasonal task = %d (%s)", w.Code, w.Body.String())
	}
	tasks, err := d.Store.Tasks(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var created *store.Task
	for i := range tasks {
		if tasks[i].Name == "Technician service" {
			created = &tasks[i]
		}
	}
	if created == nil {
		t.Fatal("seasonal task not created")
	}
	if created.SeasonDeadline != "10-01" {
		t.Errorf("season deadline = %q, want 10-01", created.SeasonDeadline)
	}

	w = postForm(New(d), "/tasks", url.Values{
		"name":            {"Leap day service"},
		"season_deadline": {"02-29"},
		"warn_ratio":      {"0.1"},
		"enabled":         {"on"},
	})
	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("POST 02-29 deadline = %d, want 422 (%s)", w.Code, w.Body.String())
	}
}

func TestSuggestedDailyTaskAdd(t *testing.T) {
	d := testDeps(t)
	handler := New(d)

	req := httptest.NewRequest("GET", "/tasks", nil)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("GET /tasks = %d (%s)", w.Code, w.Body.String())
	}
	for _, want := range []string{"Brazier / firebox cleaning", "Ash pan cleaning", "Glass cleaning"} {
		if !strings.Contains(w.Body.String(), want) {
			t.Errorf("suggested section missing %q:\n%s", want, w.Body.String())
		}
	}

	w = postForm(handler, "/tasks/suggested", url.Values{"key": {"brazier"}})
	if w.Code != http.StatusSeeOther {
		t.Fatalf("POST /tasks/suggested = %d (%s)", w.Code, w.Body.String())
	}

	tasks, err := d.Store.Tasks(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var added *store.Task
	for i := range tasks {
		if tasks[i].Name == "Brazier / firebox cleaning" {
			added = &tasks[i]
		}
	}
	if added == nil {
		t.Fatal("suggested daily task not created")
	}
	if added.EveryDays == nil || *added.EveryDays != 1 || !added.HeatingDaysOnly || !added.Enabled {
		t.Errorf("suggested task = %+v", added)
	}
}

func TestTasksPagesRender(t *testing.T) {
	d := testDeps(t)
	task := addDaysTask(t, d, "Check door", 30)
	idStr := strconv.FormatInt(task.ID, 10)

	for _, path := range []string{"/tasks", "/tasks/new", "/tasks/" + idStr, "/tasks/" + idStr + "/edit"} {
		req := httptest.NewRequest("GET", path, nil)
		w := httptest.NewRecorder()
		New(d).ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Errorf("GET %s = %d (%s)", path, w.Code, w.Body.String())
		}
		if strings.Contains(w.Body.String(), "template:") {
			t.Errorf("GET %s returned a template error:\n%s", path, w.Body.String())
		}
	}
}

func TestTaskDelete(t *testing.T) {
	d := testDeps(t)
	task := addDaysTask(t, d, "Delete me", 30)
	w := postForm(New(d), "/tasks/"+strconv.FormatInt(task.ID, 10)+"/delete", url.Values{})
	if w.Code != http.StatusSeeOther {
		t.Fatalf("POST delete = %d (%s)", w.Code, w.Body.String())
	}
	if _, err := d.Store.Task(context.Background(), task.ID); err != store.ErrNotFound {
		t.Fatalf("task still present: %v", err)
	}
}

func TestTaskDonePastDatesFillHistory(t *testing.T) {
	d := testDeps(t)
	ctx := context.Background()
	task := addDaysTask(t, d, "Entretien annuel", 365)
	path := "/tasks/" + strconv.FormatInt(task.ID, 10) + "/done"
	h := New(d)

	for _, day := range []string{"2025-11-20", "2024-11-15"} {
		w := postForm(h, path, url.Values{"done_on": {day}, "note": {"technicien"}, "cost": {"150"}})
		if w.Code != http.StatusSeeOther {
			t.Fatalf("POST %s = %d (%s)", day, w.Code, w.Body.String())
		}
		if loc := w.Header().Get("Location"); loc != "/tasks/"+strconv.FormatInt(task.ID, 10) {
			t.Errorf("past date redirects to %q, want the task page", loc)
		}
	}
	history, _ := d.Store.TaskHistory(ctx, task.ID)
	if len(history) != 2 {
		t.Fatalf("history = %d, want 2", len(history))
	}
	if got := history[0].At.In(d.Loc).Format("2006-01-02"); got != "2025-11-20" {
		t.Errorf("newest entry on %s", got)
	}
	if history[0].BurnHoursAt != nil {
		t.Errorf("past entry got today's counter: %v", *history[0].BurnHoursAt)
	}
	updated, _ := d.Store.Task(ctx, task.ID)
	if updated.LastDoneAt == nil || updated.LastDoneAt.In(d.Loc).Format("2006-01-02") != "2025-11-20" {
		t.Errorf("last done = %v, want 2025-11-20", updated.LastDoneAt)
	}
	if updated.LastDoneHours != nil {
		t.Errorf("last done hours = %v, want unknown for a past date", *updated.LastDoneHours)
	}

	// Done today, then an old one: last done stays today.
	if w := postForm(h, path, url.Values{}); w.Code != http.StatusSeeOther {
		t.Fatalf("POST today = %d", w.Code)
	}
	postForm(h, path, url.Values{"done_on": {"2023-11-10"}})
	updated, _ = d.Store.Task(ctx, task.ID)
	if updated.LastDoneHours == nil || *updated.LastDoneHours != 100 {
		t.Errorf("an old completion moved last done back: %+v", updated)
	}
}

func TestTaskDoneRejectsFutureDate(t *testing.T) {
	d := testDeps(t)
	task := addDaysTask(t, d, "Entretien annuel", 365)
	tomorrow := time.Now().In(d.Loc).AddDate(0, 0, 1).Format("2006-01-02")
	w := postForm(New(d), "/tasks/"+strconv.FormatInt(task.ID, 10)+"/done", url.Values{"done_on": {tomorrow}})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("future date = %d, want 400", w.Code)
	}
	if h, _ := d.Store.TaskHistory(context.Background(), task.ID); len(h) != 0 {
		t.Errorf("future completion recorded: %+v", h)
	}
}

func TestTaskDonePastServiceDoesNotResetStove(t *testing.T) {
	d := testDeps(t)
	published := false
	d.PublishServiceDone = func() error { published = true; return nil }
	hours := 100.0
	id, _ := d.Store.AddTask(context.Background(), store.Task{Name: "Ordinary service", EveryHours: &hours,
		BuiltinKey: "ordinary_service", WarnRatio: 0.1, Enabled: true})
	w := postForm(New(d), "/tasks/"+strconv.FormatInt(id, 10)+"/done", url.Values{"done_on": {"2025-01-10"}})
	if w.Code != http.StatusSeeOther {
		t.Fatalf("POST = %d", w.Code)
	}
	if published {
		t.Error("a past service reset the stove's service counter")
	}
}

func TestTaskDoneFormsOfferDate(t *testing.T) {
	d := testDeps(t)
	task := addDaysTask(t, d, "Entretien annuel", 365)
	today := time.Now().In(d.Loc).Format("2006-01-02")
	h := New(d)
	for _, p := range []string{"/tasks", "/tasks/" + strconv.FormatInt(task.ID, 10)} {
		_, body := getBody(t, h, p)
		if !strings.Contains(body, `type="date" name="done_on" value="`+today+`" max="`+today+`"`) {
			t.Errorf("%s: no done_on date field defaulting to today", p)
		}
	}
}
