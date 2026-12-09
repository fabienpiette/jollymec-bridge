package web

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/fabienpiette/jollymec-bridge/internal/logbook/i18n"
	"github.com/fabienpiette/jollymec-bridge/internal/logbook/store"
)

// suggestedDaily is one manual daily task offered on the tasks page.
type suggestedDaily struct {
	Key  string
	Name string
}

// suggestedDailies lists the manual's daily cleanings (Botero 2 manual).
func suggestedDailies(d Deps) []suggestedDaily {
	return []suggestedDaily{
		{Key: "brazier", Name: i18n.T(d.Lang, "task.suggested.brazier.name")},
		{Key: "ash_pan", Name: i18n.T(d.Lang, "task.suggested.ash_pan.name")},
		{Key: "glass", Name: i18n.T(d.Lang, "task.suggested.glass.name")},
	}
}

// suggestedDisplay is one suggested task row.
type suggestedDisplay struct {
	Key   string
	Name  string
	Added bool
}

// taskRow is one task rendered on the tasks list or task page.
type taskRow struct {
	ID            int64
	Name          string
	Notes         string
	State         string
	StateLabel    string
	Progress      int
	ProgressLabel string
	EveryText     string
	LastDoneText  string
	DueText       string
}

// taskGroup groups tasks by reminder state, in display order.
type taskGroup struct {
	State string
	Label string
	Tasks []taskRow
}

type tasksPageData struct {
	templateData
	Groups    []taskGroup
	Suggested []suggestedDisplay
}

type taskPageData struct {
	templateData
	Task    taskRow
	History []entryDisplay
	Stock   string // for a task linked to a part
	Prefill *servicePrefill
}

type taskFormFields struct {
	ID              int64
	Name            string
	Notes           string
	EveryHours      string
	EveryDays       string
	SeasonDeadline  string
	HeatingDaysOnly bool
	PartID          int64
	LastDoneAt      string
	LastDoneHours   string
	WarnRatio       string
	Enabled         bool
}

type taskFormData struct {
	templateData
	Task   taskFormFields
	Parts  []partDisplay
	IsEdit bool
	Errors map[string]string
}

// statusesByTask indexes reminder statuses by task ID.
func statusesByTask(ctx context.Context, d Deps) (map[int64]ReminderStatus, error) {
	out := make(map[int64]ReminderStatus)
	if d.Reminders == nil {
		return out, nil
	}
	statuses, err := d.Reminders(ctx)
	if err != nil {
		return nil, err
	}
	for _, st := range statuses {
		out[st.Task.ID] = st
	}
	return out, nil
}

func taskEveryText(t store.Task, d Deps) string {
	if t.SeasonDeadline != "" {
		return i18n.T(d.Lang, "tasks.before_deadline", t.SeasonDeadline)
	}
	if t.EveryHours != nil {
		return i18n.T(d.Lang, "tasks.every_hours", formatCompact(d.Lang, *t.EveryHours))
	}
	if t.EveryDays != nil {
		if t.HeatingDaysOnly {
			return i18n.T(d.Lang, "tasks.every_heating_days", strconv.Itoa(*t.EveryDays))
		}
		return i18n.T(d.Lang, "tasks.every_days", strconv.Itoa(*t.EveryDays))
	}
	return ""
}

func taskLastDoneText(t store.Task, d Deps) string {
	if t.LastDoneAt == nil {
		return i18n.T(d.Lang, "tasks.never_done")
	}
	s := dateOnly(t.LastDoneAt, d.Loc)
	if t.LastDoneHours != nil {
		s += " · " + formatCompact(d.Lang, *t.LastDoneHours) + " h"
	}
	return i18n.T(d.Lang, "tasks.last_done", s)
}

func taskDueText(st ReminderStatus, ok bool, d Deps) string {
	if !ok || (st.State != "due" && st.State != "soon") {
		return ""
	}
	if st.DaysLeft != nil {
		n := float64(*st.DaysLeft)
		if n < 0 {
			return i18n.T(d.Lang, "tasks.overdue_days", formatCompact(d.Lang, -n))
		}
		return i18n.T(d.Lang, "tasks.days_left", formatCompact(d.Lang, n))
	}
	if st.HoursLeft != nil {
		v := *st.HoursLeft
		if v < 0 {
			return i18n.T(d.Lang, "tasks.overdue_hours", formatCompact(d.Lang, -v))
		}
		return i18n.T(d.Lang, "tasks.hours_left", formatCompact(d.Lang, v))
	}
	return ""
}

func taskToRow(t store.Task, st ReminderStatus, hasStatus bool, d Deps) taskRow {
	state := "ok"
	if hasStatus && st.State != "" {
		state = st.State
	}
	progress := 0
	if hasStatus {
		progress = progressPercent(st.Progress)
	}
	return taskRow{
		ID:            t.ID,
		Name:          t.Name,
		Notes:         t.Notes,
		State:         state,
		StateLabel:    i18n.T(d.Lang, "tasks."+state),
		Progress:      progress,
		ProgressLabel: i18n.T(d.Lang, "tasks.progress", progress),
		EveryText:     taskEveryText(t, d),
		LastDoneText:  taskLastDoneText(t, d),
		DueText:       taskDueText(st, hasStatus, d),
	}
}

func taskRows(ctx context.Context, d Deps) ([]taskRow, []store.Task, error) {
	tasks, err := d.Store.Tasks(ctx)
	if err != nil {
		return nil, nil, err
	}
	statuses, err := statusesByTask(ctx, d)
	if err != nil {
		return nil, nil, err
	}
	rows := make([]taskRow, 0, len(tasks))
	for _, t := range tasks {
		st, ok := statuses[t.ID]
		rows = append(rows, taskToRow(t, st, ok, d))
	}
	return rows, tasks, nil
}

// handleTasks renders the tasks overview (GET /tasks).
func handleTasks(w http.ResponseWriter, r *http.Request, d Deps, t *templater) {
	ctx := r.Context()
	rows, tasks, err := taskRows(ctx, d)
	if err != nil {
		http.Error(w, "failed to get tasks", http.StatusInternalServerError)
		return
	}

	specs := []struct{ state, key string }{
		{state: "due", key: "tasks.due"},
		{state: "soon", key: "tasks.soon"},
		{state: "ok", key: "tasks.ok"},
	}
	var groups []taskGroup
	for _, spec := range specs {
		var members []taskRow
		for _, row := range rows {
			if row.State == spec.state {
				members = append(members, row)
			}
		}
		if len(members) > 0 {
			groups = append(groups, taskGroup{State: spec.state, Label: i18n.T(d.Lang, spec.key), Tasks: members})
		}
	}

	existing := make(map[string]bool, len(tasks))
	for _, task := range tasks {
		existing[task.Name] = true
	}
	var suggested []suggestedDisplay
	for _, s := range suggestedDailies(d) {
		suggested = append(suggested, suggestedDisplay{Key: s.Key, Name: s.Name, Added: existing[s.Name]})
	}

	data := tasksPageData{
		templateData: newTemplateData(r, d),
		Groups:       groups,
		Suggested:    suggested,
	}
	data.PageTitle = i18n.T(d.Lang, "nav.tasks")
	if err := t.renderPage(w, "tasks.html", data); err != nil {
		renderFailure(w, err)
	}
}

// handleNewTask renders the task creation form (GET /tasks/new).
func handleNewTask(w http.ResponseWriter, r *http.Request, d Deps, t *templater) {
	renderTaskFormStatus(w, r, d, t, taskFormFields{WarnRatio: "0.1", Enabled: true}, false, nil, http.StatusOK)
}

// handleCreateTask creates a task (POST /tasks).
func handleCreateTask(w http.ResponseWriter, r *http.Request, d Deps, t *templater) {
	values, err := parseFormValues(r, d.MaxUploadBytes*2)
	if err != nil {
		http.Error(w, "invalid form data", http.StatusBadRequest)
		return
	}
	task, fields, errs := taskFromForm(values, d)
	if len(errs) > 0 {
		renderTaskFormStatus(w, r, d, t, fields, false, errs, http.StatusUnprocessableEntity)
		return
	}
	id, err := d.Store.AddTask(r.Context(), task)
	if err != nil {
		http.Error(w, "failed to create task", http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, joinBase(d.BasePath, "tasks", strconv.FormatInt(id, 10)), http.StatusSeeOther)
}

// handleViewTask renders one task (GET /tasks/{id}).
func handleViewTask(w http.ResponseWriter, r *http.Request, d Deps, t *templater) {
	id, err := parseID("id", r)
	if err != nil {
		http.Error(w, "invalid task id", http.StatusBadRequest)
		return
	}
	renderTaskPage(w, r, d, t, id, http.StatusOK, nil)
}

// renderTaskPage renders a task with its history; prefill, when set, fills
// the "Mark done" form from an uploaded invoice.
func renderTaskPage(w http.ResponseWriter, r *http.Request, d Deps, t *templater, id int64, status int, prefill *servicePrefill) {
	ctx := r.Context()
	task, err := d.Store.Task(ctx, id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			http.Error(w, "task not found", http.StatusNotFound)
			return
		}
		http.Error(w, "failed to get task", http.StatusInternalServerError)
		return
	}
	statuses, err := statusesByTask(ctx, d)
	if err != nil {
		http.Error(w, "failed to get reminders", http.StatusInternalServerError)
		return
	}
	history, err := d.Store.TaskHistory(ctx, id)
	if err != nil {
		http.Error(w, "failed to get task history", http.StatusInternalServerError)
		return
	}
	var historyDisplay []entryDisplay
	for _, e := range history {
		historyDisplay = append(historyDisplay, entryToDisplay(e, d.Loc, d.Lang, d.Currency, d.BasePath))
	}
	st, ok := statuses[id]
	data := taskPageData{
		templateData: newTemplateData(r, d),
		Task:         taskToRow(task, st, ok, d),
		History:      historyDisplay,
		Prefill:      prefill,
	}
	if task.PartID != nil {
		n, err := d.Store.Stock(ctx, *task.PartID)
		if err != nil {
			http.Error(w, "failed to get stock", http.StatusInternalServerError)
			return
		}
		data.Stock = stockText(d.Lang, n)
	}
	data.PageTitle = task.Name
	if err := t.renderPageStatus(w, status, "task.html", data); err != nil {
		renderFailure(w, err)
	}
}

// handleEditTask renders the task edit form (GET /tasks/{id}/edit).
func handleEditTask(w http.ResponseWriter, r *http.Request, d Deps, t *templater) {
	id, err := parseID("id", r)
	if err != nil {
		http.Error(w, "invalid task id", http.StatusBadRequest)
		return
	}
	task, err := d.Store.Task(r.Context(), id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			http.Error(w, "task not found", http.StatusNotFound)
			return
		}
		http.Error(w, "failed to get task", http.StatusInternalServerError)
		return
	}
	renderTaskFormStatus(w, r, d, t, taskToFormFields(task, d), true, nil, http.StatusOK)
}

// handleUpdateTask saves a task (POST /tasks/{id}).
func handleUpdateTask(w http.ResponseWriter, r *http.Request, d Deps, t *templater) {
	id, err := parseID("id", r)
	if err != nil {
		http.Error(w, "invalid task id", http.StatusBadRequest)
		return
	}
	values, err := parseFormValues(r, d.MaxUploadBytes*2)
	if err != nil {
		http.Error(w, "invalid form data", http.StatusBadRequest)
		return
	}
	task, fields, errs := taskFromForm(values, d)
	fields.ID = id
	if len(errs) > 0 {
		renderTaskFormStatus(w, r, d, t, fields, true, errs, http.StatusUnprocessableEntity)
		return
	}
	task.ID = id
	if err := d.Store.UpdateTask(r.Context(), task); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			http.Error(w, "task not found", http.StatusNotFound)
			return
		}
		http.Error(w, "failed to update task", http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, joinBase(d.BasePath, "tasks", strconv.FormatInt(id, 10)), http.StatusSeeOther)
}

// doneEntryType maps a task to the entry type recorded when it is completed.
func doneEntryType(task store.Task) store.EntryType {
	switch task.BuiltinKey {
	case "technician_service":
		return store.TypeTechnician
	case "chimney_sweep":
		return store.TypeChimneySweep
	case "ordinary_service":
		return store.TypeService
	}
	return store.TypeCleaning
}

// handleTaskDone marks a task done (POST /tasks/{id}/done).
func handleTaskDone(w http.ResponseWriter, r *http.Request, d Deps, t *templater) {
	ctx := r.Context()
	id, err := parseID("id", r)
	if err != nil {
		http.Error(w, "invalid task id", http.StatusBadRequest)
		return
	}
	values, err := parseFormValues(r, d.MaxUploadBytes*2)
	if err != nil {
		http.Error(w, "invalid form data", http.StatusBadRequest)
		return
	}
	task, err := d.Store.Task(ctx, id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			http.Error(w, "task not found", http.StatusNotFound)
			return
		}
		http.Error(w, "failed to get task", http.StatusInternalServerError)
		return
	}
	cost, err := parseCost(values["cost"], d.Lang)
	if err != nil {
		http.Error(w, "invalid cost", http.StatusBadRequest)
		return
	}
	// "done_on" backdates the completion, to fill in past ones. A past day
	// has no known counter reading, is dated at noon, and never touches the
	// stove.
	at, past := time.Now().In(d.Loc), false
	if s := strings.TrimSpace(values["done_on"]); s != "" && s != at.Format("2006-01-02") {
		day, err := time.ParseInLocation("2006-01-02", s, d.Loc)
		if err != nil || day.After(at) {
			http.Error(w, "invalid date", http.StatusBadRequest)
			return
		}
		at, past = day.Add(12*time.Hour), true
	}
	hours := currentHours(d)
	if past {
		hours = nil
	}
	entry := store.Entry{
		At:        at,
		Type:      doneEntryType(task),
		Title:     task.Name,
		Notes:     values["note"],
		CostCents: cost,
		By:        contextUser(r),
		Source:    "manual",
	}
	if hours != nil {
		entry.BurnHoursAt = hours
	}
	// An invoice uploaded with the form waits in the holding area; once it
	// is gone (already saved, or swept) the form cannot be saved again.
	hold, heldToken := holdingFor(d.Store.Dir()), strings.TrimSpace(values["hold"])
	if heldToken != "" {
		f, err := hold.Open(heldToken)
		if err != nil {
			http.Error(w, i18n.T(d.Lang, "service.expired"), http.StatusGone)
			return
		}
		f.Close()
	}
	entryID, err := d.Store.MarkDone(ctx, id, entry, hours)
	if err == nil && heldToken != "" {
		attachHeld(ctx, d, hold, heldToken, cleanFileName(values["hold_name"]), "", entryID)
	}
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			http.Error(w, "task not found", http.StatusNotFound)
			return
		}
		http.Error(w, "failed to mark task done", http.StatusInternalServerError)
		return
	}
	if task.BuiltinKey == "ordinary_service" && d.PublishServiceDone != nil && !past {
		if err := d.PublishServiceDone(); err != nil {
			slog.Warn("failed to publish service done", "err", err)
		}
	}
	target := joinBase(d.BasePath, "tasks")
	if past {
		// Back to the task, where its history shows and more can be added.
		target = joinBase(d.BasePath, "tasks", strconv.FormatInt(id, 10))
	}
	if r.Header.Get("HX-Request") == "true" {
		w.Header().Set("HX-Redirect", target)
		w.WriteHeader(http.StatusOK)
		return
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

// handleDeleteTask removes a task (POST /tasks/{id}/delete).
func handleDeleteTask(w http.ResponseWriter, r *http.Request, d Deps, t *templater) {
	id, err := parseID("id", r)
	if err != nil {
		http.Error(w, "invalid task id", http.StatusBadRequest)
		return
	}
	if err := d.Store.DeleteTask(r.Context(), id); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			http.Error(w, "task not found", http.StatusNotFound)
			return
		}
		http.Error(w, "failed to delete task", http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, joinBase(d.BasePath, "tasks"), http.StatusSeeOther)
}

// handleAddSuggestedTask adds one of the manual's suggested daily tasks
// (POST /tasks/suggested).
func handleAddSuggestedTask(w http.ResponseWriter, r *http.Request, d Deps, t *templater) {
	values, err := parseFormValues(r, d.MaxUploadBytes*2)
	if err != nil {
		http.Error(w, "invalid form data", http.StatusBadRequest)
		return
	}
	key := strings.TrimSpace(values["key"])
	var chosen *suggestedDaily
	for _, s := range suggestedDailies(d) {
		if s.Key == key {
			copy := s
			chosen = &copy
			break
		}
	}
	if chosen == nil {
		http.Error(w, "unknown suggested task", http.StatusBadRequest)
		return
	}
	ctx := r.Context()
	tasks, err := d.Store.Tasks(ctx)
	if err != nil {
		http.Error(w, "failed to get tasks", http.StatusInternalServerError)
		return
	}
	for _, task := range tasks {
		if task.Name == chosen.Name {
			http.Redirect(w, r, joinBase(d.BasePath, "tasks"), http.StatusSeeOther)
			return
		}
	}
	days := 1
	task := store.Task{
		Name:            chosen.Name,
		EveryDays:       &days,
		HeatingDaysOnly: true,
		WarnRatio:       0.1,
		Enabled:         true,
	}
	if _, err := d.Store.AddTask(ctx, task); err != nil {
		http.Error(w, "failed to create task", http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, joinBase(d.BasePath, "tasks"), http.StatusSeeOther)
}

// taskToFormFields fills the task form from an existing task.
func taskToFormFields(task store.Task, d Deps) taskFormFields {
	fields := taskFormFields{
		ID:              task.ID,
		Name:            task.Name,
		Notes:           task.Notes,
		SeasonDeadline:  task.SeasonDeadline,
		HeatingDaysOnly: task.HeatingDaysOnly,
		WarnRatio:       formatCompact(d.Lang, task.WarnRatio),
		Enabled:         task.Enabled,
	}
	if task.EveryHours != nil {
		fields.EveryHours = formatCompact(d.Lang, *task.EveryHours)
	}
	if task.EveryDays != nil {
		fields.EveryDays = strconv.Itoa(*task.EveryDays)
	}
	if task.PartID != nil {
		fields.PartID = *task.PartID
	}
	if task.LastDoneAt != nil {
		fields.LastDoneAt = task.LastDoneAt.In(d.Loc).Format("2006-01-02T15:04")
	}
	if task.LastDoneHours != nil {
		fields.LastDoneHours = formatCompact(d.Lang, *task.LastDoneHours)
	}
	return fields
}

// taskFromForm validates the task form and builds the store.Task.
func taskFromForm(values map[string]string, d Deps) (store.Task, taskFormFields, map[string]string) {
	fields := taskFormFields{
		Name:            strings.TrimSpace(values["name"]),
		Notes:           values["notes"],
		EveryHours:      strings.TrimSpace(values["every_hours"]),
		EveryDays:       strings.TrimSpace(values["every_days"]),
		SeasonDeadline:  strings.TrimSpace(values["season_deadline"]),
		HeatingDaysOnly: values["heating_days_only"] == "on",
		LastDoneAt:      strings.TrimSpace(values["last_done_at"]),
		LastDoneHours:   strings.TrimSpace(values["last_done_hours"]),
		WarnRatio:       strings.TrimSpace(values["warn_ratio"]),
		Enabled:         values["enabled"] == "on",
	}
	if s := strings.TrimSpace(values["part_id"]); s != "" {
		if id, err := strconv.ParseInt(s, 10, 64); err == nil && id > 0 {
			fields.PartID = id
		}
	}

	errs := map[string]string{}
	task := store.Task{
		Name:            fields.Name,
		Notes:           fields.Notes,
		SeasonDeadline:  fields.SeasonDeadline,
		HeatingDaysOnly: fields.HeatingDaysOnly,
		Enabled:         fields.Enabled,
	}
	if fields.EveryHours != "" {
		if v, err := parseDecimal(fields.EveryHours); err != nil || v <= 0 {
			errs["every_hours"] = i18n.T(d.Lang, "tasks.positive_number")
		} else {
			task.EveryHours = &v
		}
	}
	if fields.EveryDays != "" {
		if v, err := strconv.Atoi(fields.EveryDays); err != nil || v <= 0 {
			errs["every_days"] = i18n.T(d.Lang, "tasks.positive_number")
		} else {
			task.EveryDays = &v
		}
	}
	if fields.WarnRatio == "" {
		task.WarnRatio = 0.1
	} else if v, err := parseDecimal(fields.WarnRatio); err != nil || v <= 0 || v > 0.5 {
		errs["warn_ratio"] = i18n.T(d.Lang, "tasks.warn_ratio_error")
	} else {
		task.WarnRatio = v
	}
	if fields.LastDoneAt != "" {
		if at, err := parseDateTime(fields.LastDoneAt, d.Loc); err != nil {
			errs["last_done_at"] = i18n.T(d.Lang, "required")
		} else {
			task.LastDoneAt = &at
		}
	}
	if fields.LastDoneHours != "" {
		if v, err := parseDecimal(fields.LastDoneHours); err != nil || v < 0 {
			errs["last_done_hours"] = i18n.T(d.Lang, "tasks.positive_number")
		} else {
			task.LastDoneHours = &v
		}
	}
	if fields.PartID > 0 {
		partID := fields.PartID
		task.PartID = &partID
	}
	if task.Name == "" {
		errs["name"] = i18n.T(d.Lang, "required")
	}
	if task.EveryHours == nil && task.EveryDays == nil && task.SeasonDeadline == "" {
		errs["trigger"] = i18n.T(d.Lang, "tasks.form_trigger_error")
	}
	if task.SeasonDeadline != "" {
		if _, err := time.Parse("01-02", task.SeasonDeadline); err != nil || task.SeasonDeadline == "02-29" {
			errs["season_deadline"] = i18n.T(d.Lang, "tasks.season_deadline_error")
		}
	}
	if len(errs) == 0 {
		if err := task.Validate(); err != nil {
			errs["form"] = err.Error()
		}
	}
	return task, fields, errs
}

// partDisplays lists the parts for a select field.
func partDisplays(ctx context.Context, d Deps) ([]partDisplay, error) {
	parts, err := d.Store.Parts(ctx, false)
	if err != nil {
		return nil, err
	}
	out := make([]partDisplay, 0, len(parts))
	for _, p := range parts {
		out = append(out, partDisplay{ID: p.ID, Name: p.Name, Reference: p.Reference})
	}
	return out, nil
}

// renderTaskFormStatus renders the task form with the given status.
func renderTaskFormStatus(w http.ResponseWriter, r *http.Request, d Deps, t *templater, fields taskFormFields, isEdit bool, errs map[string]string, status int) {
	parts, err := partDisplays(r.Context(), d)
	if err != nil {
		http.Error(w, "failed to get parts", http.StatusInternalServerError)
		return
	}
	data := taskFormData{
		templateData: newTemplateData(r, d),
		Task:         fields,
		Parts:        parts,
		IsEdit:       isEdit,
		Errors:       errs,
	}
	if isEdit {
		data.PageTitle = fields.Name
	} else {
		data.PageTitle = i18n.T(d.Lang, "tasks.new")
	}
	if err := t.renderPageStatus(w, status, "task_form.html", data); err != nil {
		renderFailure(w, err)
	}
}
