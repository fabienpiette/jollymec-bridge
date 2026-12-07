package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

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
