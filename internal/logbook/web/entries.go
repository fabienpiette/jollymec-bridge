package web

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/fabienpiette/jollymec-bridge/internal/logbook/i18n"
	"github.com/fabienpiette/jollymec-bridge/internal/logbook/store"
)

// handleEntryExtras handles part installation and task completion for an entry.
// It returns an error if any operation fails (except for silent failures like task not found).
func handleEntryExtras(ctx context.Context, d Deps, entryID int64, entryAt time.Time,
	install *store.Installation, replaceCurrent, fromStock bool, completedTaskIDs []int64) error {
	var firstErr error

	// Handle part installation
	if install != nil {
		install.InstallEntryID = &entryID
		// Get hours
		var hours *float64
		if d.Hours != nil {
			hours, _ = d.Hours()
		}
		if hours != nil {
			install.InstalledHours = *hours
		}
		if _, err := installMaybeFromStock(ctx, d, *install, fromStock, replaceCurrent, "replaced"); err != nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("failed to install part: %w", err)
			}
			slog.Warn("failed to install part", "entry_id", entryID, "err", err)
		}
	}

	// Handle task completions
	for _, taskID := range completedTaskIDs {
		task, err := d.Store.Task(ctx, taskID)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				continue // Task doesn't exist, skip silently
			}
			if firstErr == nil {
				firstErr = fmt.Errorf("failed to get task %d: %w", taskID, err)
			}
			slog.Warn("failed to get task", "task_id", taskID, "err", err)
			continue
		}

		// Get hours
		var hours *float64
		if d.Hours != nil {
			hours, _ = d.Hours()
		}

		// Check if this is the ordinary_service task
		if task.BuiltinKey == "ordinary_service" {
			if d.PublishServiceDone != nil {
				if err := d.PublishServiceDone(); err != nil {
					if firstErr == nil {
						firstErr = fmt.Errorf("failed to publish service done: %w", err)
					}
					slog.Warn("failed to publish service done", "err", err)
				}
			}
		}

		// Get the entry for MarkDone
		entryForDone, err := d.Store.Entry(ctx, entryID)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				continue // Entry doesn't exist, skip silently
			}
			if firstErr == nil {
				firstErr = fmt.Errorf("failed to get entry %d for MarkDone: %w", entryID, err)
			}
			slog.Warn("failed to get entry for MarkDone", "entry_id", entryID, "err", err)
			continue
		}

		// Mark task as done (returns entry ID, not entry)
		var entryID int64
		if hours != nil {
			entryID, err = d.Store.MarkDone(ctx, taskID, entryForDone, hours)
		} else {
			// When hours are unknown, pass nil to MarkDone and show a note
			entryID, err = d.Store.MarkDone(ctx, taskID, entryForDone, nil)
		}
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				continue // Task doesn't exist, skip silently
			}
			if firstErr == nil {
				firstErr = fmt.Errorf("failed to mark task %d done: %w", taskID, err)
			}
			slog.Warn("failed to mark task done", "task_id", taskID, "err", err)
			continue
		}
		// entryID is the ID of the entry created/updated by MarkDone
		_ = entryID
	}

	return firstErr
}

// handleNewEntry renders the new entry form (GET /entries/new).
func handleNewEntry(w http.ResponseWriter, r *http.Request, d Deps, t *templater) {
	ctx := r.Context()

	// Get parts for the part select
	parts, err := d.Store.Parts(ctx, false)
	if err != nil {
		http.Error(w, "failed to get parts", http.StatusInternalServerError)
		return
	}

	partsDisplay, err := entryPartOptions(ctx, d, parts)
	if err != nil {
		http.Error(w, "failed to get stock", http.StatusInternalServerError)
		return
	}

	// Get tasks that can be marked done
	tasks, err := d.Store.Tasks(ctx)
	if err != nil {
		http.Error(w, "failed to get tasks", http.StatusInternalServerError)
		return
	}

	var tasksDisplay []taskDisplay
	for _, task := range tasks {
		tasksDisplay = append(tasksDisplay, taskDisplay{
			ID:         task.ID,
			Name:       task.Name,
			BuiltinKey: task.BuiltinKey,
		})
	}

	// Default time is now in local timezone
	now := time.Now().In(d.Loc)
	defaultAt := now.Format("2006-01-02T15:04")

	data := entryFormData{
		templateData: newTemplateData(r, d),
		Entry: entryFormFields{
			At:             defaultAt,
			Type:           store.TypeService,
			ReplaceCurrent: true,
		},
		Parts:       partsDisplay,
		Tasks:       tasksDisplay,
		Attachments: attachmentListData{BasePath: d.BasePath, OwnerKind: "entry"},
		IsEdit:      false,
		Errors:      nil,
	}

	// ?from=<id> duplicates an entry: same type, title, notes, cost and
	// completed tasks, dated now. Parts installed and attachments are not
	// copied (an install would draw stock); nothing is saved until posted.
	if from := r.URL.Query().Get("from"); from != "" {
		srcID, err := strconv.ParseInt(from, 10, 64)
		if err != nil {
			http.Error(w, "invalid entry id", http.StatusBadRequest)
			return
		}
		src, err := d.Store.Entry(ctx, srcID)
		if errors.Is(err, store.ErrNotFound) {
			http.Error(w, "entry not found", http.StatusNotFound)
			return
		}
		if err != nil {
			http.Error(w, "failed to get entry", http.StatusInternalServerError)
			return
		}
		if !duplicable(src) {
			http.Error(w, "this entry cannot be duplicated", http.StatusBadRequest)
			return
		}
		taskIDs, err := d.Store.TaskIDsForEntry(ctx, srcID)
		if err != nil {
			http.Error(w, "failed to get task completions", http.StatusInternalServerError)
			return
		}
		data.Entry.Type, data.Entry.Title, data.Entry.Notes = src.Type, src.Title, src.Notes
		data.Entry.CompletedTaskIDs = taskIDs
		if src.CostCents != nil {
			data.Entry.Cost = formatDecimal(*src.CostCents, d.Lang)
		}
	}

	if err := t.renderPage(w, "entry_form.html", data); err != nil {
		renderFailure(w, err)
	}
}

// handleViewEntry renders a single entry (GET /entries/{id}).
func handleViewEntry(w http.ResponseWriter, r *http.Request, d Deps, t *templater) {
	ctx := r.Context()

	id, err := parseID("id", r)
	if err != nil {
		http.Error(w, "invalid entry id", http.StatusBadRequest)
		return
	}

	entry, err := d.Store.Entry(ctx, id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			http.Error(w, "entry not found", http.StatusNotFound)
			return
		}
		http.Error(w, "failed to get entry", http.StatusInternalServerError)
		return
	}

	// Get attachments
	attachmentList, err := buildAttachmentList(ctx, d, "entry", id, true)
	if err != nil {
		http.Error(w, "failed to get attachments", http.StatusInternalServerError)
		return
	}

	ed := entryToDisplay(entry, d.Loc, d.Lang, d.Currency, d.BasePath)
	ed.Attachments = attachmentList.Attachments
	ed.AttachmentList = attachmentList

	// Embed both templateData and entryDisplay so their fields are accessible
	// directly from the template (e.g. .At, .Title, .BasePath).
	var pv *purchaseView
	if entry.Type == store.TypePurchase {
		if pv, err = buildPurchaseView(ctx, d, id); err != nil {
			http.Error(w, "failed to get purchase", http.StatusInternalServerError)
			return
		}
	}
	var pellets *pelletPurchaseView
	if entry.Type == store.TypePellets {
		p, err := d.Store.PelletPurchase(ctx, id)
		if err != nil {
			http.Error(w, "failed to get purchase", http.StatusInternalServerError)
			return
		}
		pellets = d.pelletPurchaseView(p)
	}
	data := struct {
		templateData
		entryDisplay
		Purchase *purchaseView
		Pellets  *pelletPurchaseView
	}{
		templateData: newTemplateData(r, d),
		entryDisplay: ed,
		Purchase:     pv,
		Pellets:      pellets,
	}
	data.PageTitle = ed.Title

	if r.Header.Get("HX-Request") == "true" {
		if err := t.renderPartial(w, "entry.html", data); err != nil {
			renderFailure(w, err)
		}
		return
	}

	if err := t.renderPage(w, "entry.html", data); err != nil {
		renderFailure(w, err)
	}
}

// handleEditEntry renders the edit form (GET /entries/{id}/edit).
func handleEditEntry(w http.ResponseWriter, r *http.Request, d Deps, t *templater) {
	ctx := r.Context()

	id, err := parseID("id", r)
	if err != nil {
		http.Error(w, "invalid entry id", http.StatusBadRequest)
		return
	}

	entry, err := d.Store.Entry(ctx, id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			http.Error(w, "entry not found", http.StatusNotFound)
			return
		}
		http.Error(w, "failed to get entry", http.StatusInternalServerError)
		return
	}

	// Auto entries can only have notes, cost, and hidden changed
	if entry.Source == "auto" {
		http.Error(w, "automatic entries cannot be edited", http.StatusBadRequest)
		return
	}

	if entry.Type == store.TypePellets {
		http.Redirect(w, r, joinBase(d.BasePath, "entries", strconv.FormatInt(id, 10), "pellets", "edit"), http.StatusSeeOther)
		return
	}

	// Get parts
	parts, err := d.Store.Parts(ctx, false)
	if err != nil {
		http.Error(w, "failed to get parts", http.StatusInternalServerError)
		return
	}

	partsDisplay, err := entryPartOptions(ctx, d, parts)
	if err != nil {
		http.Error(w, "failed to get stock", http.StatusInternalServerError)
		return
	}

	// Get tasks
	tasks, err := d.Store.Tasks(ctx)
	if err != nil {
		http.Error(w, "failed to get tasks", http.StatusInternalServerError)
		return
	}

	var tasksDisplay []taskDisplay
	for _, task := range tasks {
		tasksDisplay = append(tasksDisplay, taskDisplay{
			ID:         task.ID,
			Name:       task.Name,
			BuiltinKey: task.BuiltinKey,
		})
	}

	// Convert cost to string
	costStr := ""
	if entry.CostCents != nil {
		costStr = formatCost(entry.CostCents, d.Lang, d.Currency)
	}

	// Get installations for this entry
	installations, err := d.Store.InstallationsForEntry(ctx, id)
	if err != nil {
		http.Error(w, "failed to get installations", http.StatusInternalServerError)
		return
	}

	// Find part ID and price if this entry has an installation
	var partID int64
	var partPrice string
	for _, inst := range installations {
		if inst.InstallEntryID != nil && *inst.InstallEntryID == id {
			partID = inst.PartID
			if inst.PriceCents != nil {
				partPrice = formatDecimal(*inst.PriceCents, d.Lang)
			}
			break
		}
	}

	// Get task completions for this entry
	taskIDs, err := d.Store.TaskIDsForEntry(ctx, id)
	if err != nil {
		http.Error(w, "failed to get task completions", http.StatusInternalServerError)
		return
	}

	attachmentList, err := buildAttachmentList(ctx, d, "entry", id, true)
	if err != nil {
		http.Error(w, "failed to get attachments", http.StatusInternalServerError)
		return
	}

	data := entryFormData{
		templateData: newTemplateData(r, d),
		Entry: entryFormFields{
			ID:               id,
			At:               entry.At.In(d.Loc).Format("2006-01-02T15:04"),
			Type:             entry.Type,
			Title:            entry.Title,
			Notes:            entry.Notes,
			Cost:             costStr,
			PartID:           partID,
			PartPrice:        partPrice,
			ReplaceCurrent:   true,
			CompletedTaskIDs: taskIDs,
		},
		Parts:       partsDisplay,
		Tasks:       tasksDisplay,
		Attachments: attachmentList,
		IsEdit:      true,
	}

	if err := t.renderPage(w, "entry_form.html", data); err != nil {
		renderFailure(w, err)
	}
}

// parseFormValues parses form values from either multipart or urlencoded form
// data. It returns a map of field names to their first value. Using one helper
// for both create and update keeps multipart handling consistent.
func parseFormValues(r *http.Request, maxFormSize int64) (map[string]string, error) {
	if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
		if err := r.ParseMultipartForm(maxFormSize); err != nil {
			return nil, err
		}
		values := make(map[string]string, len(r.MultipartForm.Value))
		for k, v := range r.MultipartForm.Value {
			if len(v) > 0 {
				values[k] = v[0]
			}
		}
		return values, nil
	}

	if err := r.ParseForm(); err != nil {
		return nil, err
	}
	values := make(map[string]string, len(r.PostForm))
	for k, v := range r.PostForm {
		if len(v) > 0 {
			values[k] = v[0]
		}
	}
	return values, nil
}

// taskIDsFromForm extracts the completed-task IDs from the task_<id> fields.
func taskIDsFromForm(values map[string]string) []int64 {
	var ids []int64
	for key := range values {
		if strings.HasPrefix(key, "task_") {
			if taskID, err := strconv.ParseInt(strings.TrimPrefix(key, "task_"), 10, 64); err == nil {
				ids = append(ids, taskID)
			}
		}
	}
	return ids
}

// handleUpdateEntry updates an entry (POST /entries/{id}).
func handleUpdateEntry(w http.ResponseWriter, r *http.Request, d Deps, t *templater) {
	ctx := r.Context()

	id, err := parseID("id", r)
	if err != nil {
		http.Error(w, "invalid entry id", http.StatusBadRequest)
		return
	}

	// Check if entry exists and get its source
	entry, err := d.Store.Entry(ctx, id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			http.Error(w, "entry not found", http.StatusNotFound)
			return
		}
		http.Error(w, "failed to get entry", http.StatusInternalServerError)
		return
	}

	// Auto entries can only have notes, cost, and hidden changed
	if entry.Source == "auto" {
		http.Error(w, "automatic entries cannot be edited", http.StatusBadRequest)
		return
	}

	// Parse form data. The edit form is multipart, so this must happen before
	// any field is read from the request.
	maxFormSize := d.MaxUploadBytes * 2
	formValues, err := parseFormValues(r, maxFormSize)
	if err != nil {
		// Check for MaxBytesError - return 413
		if _, ok := err.(*http.MaxBytesError); ok {
			http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "invalid form data: "+err.Error(), http.StatusBadRequest)
		return
	}

	// Parse date/time
	at, err := parseDateTime(formValues["at"], d.Loc)
	if err != nil {
		http.Error(w, "invalid date: "+err.Error(), http.StatusBadRequest)
		return
	}

	// Parse type
	entryType := store.EntryType(formValues["type"])
	if !entryType.Valid() {
		http.Error(w, "invalid entry type", http.StatusBadRequest)
		return
	}

	// Parse cost
	costCents, err := parseCost(formValues["cost"], d.Lang)
	if err != nil {
		http.Error(w, "invalid cost: "+err.Error(), http.StatusBadRequest)
		return
	}

	// Validate title
	title := strings.TrimSpace(formValues["title"])
	if title == "" {
		// Re-render form with errors
		handleCreateEntryWithErrors(w, r, d, t, true, entryFormFields{
			ID:    id,
			At:    formValues["at"],
			Type:  entryType,
			Title: title,
			Notes: formValues["notes"],
			Cost:  formValues["cost"],
		}, map[string]string{"title": "title is required"})
		return
	}

	// Parse part installation
	var install *store.Installation
	var replaceCurrent bool
	if partIDStr := formValues["part_id"]; partIDStr != "" {
		partID, err := strconv.ParseInt(partIDStr, 10, 64)
		if err == nil && partID > 0 {
			partPriceCents, err := parseCost(formValues["part_price"], d.Lang)
			if err != nil {
				http.Error(w, "invalid part price: "+err.Error(), http.StatusBadRequest)
				return
			}
			replaceCurrent = formValues["replace_current"] == "on"
			install = &store.Installation{
				PartID:      partID,
				InstalledAt: at,
				PriceCents:  partPriceCents,
			}
		}
	}

	// Parse completed tasks
	completedTaskIDs := taskIDsFromForm(formValues)
	if entry.Type.Purchased() {
		// An Achat's general form edits text only: no install, no tasks.
		install, completedTaskIDs = nil, nil
	}
	if install != nil {
		// The edit form pre-selects the part this entry already installed:
		// saving again must not install (and draw from stock) a second time.
		existing, err := d.Store.InstallationsForEntry(ctx, id)
		if err != nil {
			http.Error(w, "failed to get installations", http.StatusInternalServerError)
			return
		}
		for _, in := range existing {
			if in.PartID == install.PartID && in.InstallEntryID != nil && *in.InstallEntryID == id {
				install = nil
				break
			}
		}
	}

	// Update the entry
	entry.At = at
	entry.Type = entryType
	entry.Title = title
	entry.Notes = formValues["notes"]
	entry.CostCents = costCents
	entry.By = contextUser(r)

	if err := d.Store.UpdateEntry(ctx, entry); err != nil {
		http.Error(w, "failed to update entry: "+err.Error(), http.StatusInternalServerError)
		return
	}

	// Handle part installation and task completions
	// Note: we use the entry's At time for installation
	if err := handleEntryExtras(ctx, d, id, entry.At, install, replaceCurrent, formValues["from_stock"] == "on", completedTaskIDs); err != nil {
		// Don't fail the update, but log the error
		slog.Warn("failed to process entry extras", "entry_id", id, "err", err)
	}

	// Redirect to the entry
	location := strings.TrimRight(d.BasePath, "/") + "/entries/" + strconv.FormatInt(id, 10)
	http.Redirect(w, r, location, http.StatusSeeOther)
}

// handleCreateEntry creates a new entry (POST /entries).
func handleCreateEntry(w http.ResponseWriter, r *http.Request, d Deps, t *templater) {
	ctx := r.Context()

	// Parse form data (multipart or urlencoded) through the shared helper.
	maxFormSize := d.MaxUploadBytes * 2
	formValues, err := parseFormValues(r, maxFormSize)
	if err != nil {
		if _, ok := err.(*http.MaxBytesError); ok {
			http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "invalid form data: "+err.Error(), http.StatusBadRequest)
		return
	}

	// Parse date/time
	at, err := parseDateTime(formValues["at"], d.Loc)
	if err != nil {
		at = time.Now().In(d.Loc)
	}

	// Parse type
	entryType := store.EntryType(formValues["type"])
	if !entryType.Valid() {
		entryType = store.TypeService
	}

	// Parse cost
	costCents, err := parseCost(formValues["cost"], d.Lang)
	if err != nil {
		// Will show validation error
	}

	// Validate title
	title := strings.TrimSpace(formValues["title"])
	// Parse part installation
	var install *store.Installation
	var replaceCurrent bool
	if partIDStr := formValues["part_id"]; partIDStr != "" {
		partID, err := strconv.ParseInt(partIDStr, 10, 64)
		if err == nil && partID > 0 {
			partPriceCents, err := parseCost(formValues["part_price"], d.Lang)
			if err == nil {
				replaceCurrent = formValues["replace_current"] == "on"
				install = &store.Installation{
					PartID:      partID,
					InstalledAt: at,
					PriceCents:  partPriceCents,
				}
			}
		}
	}

	// Validate title is required
	if title == "" {
		handleCreateEntryWithErrors(w, r, d, t, false, entryFormFields{
			At:             formValues["at"],
			Type:           entryType,
			Title:          title,
			Notes:          formValues["notes"],
			Cost:           formValues["cost"],
			ReplaceCurrent: replaceCurrent,
		}, map[string]string{"title": "title is required"})
		return
	}

	// Create the entry
	entry := store.Entry{
		At:        at,
		Type:      entryType,
		Title:     title,
		Notes:     formValues["notes"],
		CostCents: costCents,
		By:        contextUser(r),
		Source:    "manual",
	}

	// Get hours
	var hours *float64
	if d.Hours != nil {
		hours, _ = d.Hours()
	}
	if hours != nil {
		entry.BurnHoursAt = hours
	}

	id, err := d.Store.AddEntry(ctx, entry)
	if err != nil {
		http.Error(w, "failed to create entry: "+err.Error(), http.StatusInternalServerError)
		return
	}

	// Collect task completions first
	completedTaskIDs := taskIDsFromForm(formValues)

	// Handle part installation and task completions
	// Note: we use the entry's At time for installation
	if err := handleEntryExtras(ctx, d, id, at, install, replaceCurrent, formValues["from_stock"] == "on", completedTaskIDs); err != nil {
		// Don't fail the creation, but log the error
		slog.Warn("failed to process entry extras", "entry_id", id, "err", err)
	}

	// Handle file uploads
	if r.MultipartForm != nil && r.MultipartForm.File != nil {
		for _, files := range r.MultipartForm.File["files"] {
			file, err := files.Open()
			if err != nil {
				continue
			}
			defer file.Close()

			// Validate file size
			if files.Size > d.MaxUploadBytes {
				continue
			}

			// Read file header to detect MIME type
			head := make([]byte, 512)
			_, err = io.ReadFull(file, head)
			if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
				continue
			}
			file.Seek(0, io.SeekStart)

			// Validate file type - done by AddAttachment
			_, err = d.Store.AddAttachment(ctx, "entry", id, files.Filename, file, d.MaxUploadBytes)
			if err != nil {
				// Handle specific error types
				if errors.Is(err, store.ErrTooLarge) {
					handleCreateEntryWithErrors(w, r, d, t, false, entryFormFields{
						At:    formValues["at"],
						Type:  entryType,
						Title: title,
						Notes: formValues["notes"],
						Cost:  formValues["cost"],
					}, map[string]string{"files": "file too large"})
					return
				} else if errors.Is(err, store.ErrFileType) {
					handleCreateEntryWithErrors(w, r, d, t, false, entryFormFields{
						At:    formValues["at"],
						Type:  entryType,
						Title: title,
						Notes: formValues["notes"],
						Cost:  formValues["cost"],
					}, map[string]string{"files": "file type not allowed"})
					return
				}
			}
		}
	}

	// Redirect to the new entry
	location := strings.TrimRight(d.BasePath, "/") + "/entries/" + strconv.FormatInt(id, 10)
	http.Redirect(w, r, location, http.StatusSeeOther)
}

// handleCreateEntryWithErrors re-renders the form with validation errors.
func handleCreateEntryWithErrors(w http.ResponseWriter, r *http.Request, d Deps, t *templater, isEdit bool, fields entryFormFields, errors map[string]string) {
	ctx := r.Context()

	// Get parts and tasks
	parts, err := d.Store.Parts(ctx, false)
	if err != nil {
		http.Error(w, "failed to get parts", http.StatusInternalServerError)
		return
	}

	tasks, err := d.Store.Tasks(ctx)
	if err != nil {
		http.Error(w, "failed to get tasks", http.StatusInternalServerError)
		return
	}

	partsDisplay, err := entryPartOptions(ctx, d, parts)
	if err != nil {
		http.Error(w, "failed to get stock", http.StatusInternalServerError)
		return
	}

	var tasksDisplay []taskDisplay
	for _, task := range tasks {
		tasksDisplay = append(tasksDisplay, taskDisplay{ID: task.ID, Name: task.Name, BuiltinKey: task.BuiltinKey})
	}

	attachmentList := attachmentListData{BasePath: d.BasePath, OwnerKind: "entry"}
	if isEdit && fields.ID > 0 {
		attachmentList, err = buildAttachmentList(ctx, d, "entry", fields.ID, true)
		if err != nil {
			http.Error(w, "failed to get attachments", http.StatusInternalServerError)
			return
		}
	}

	data := entryFormData{
		templateData: newTemplateData(r, d),
		Entry:        fields,
		Parts:        partsDisplay,
		Tasks:        tasksDisplay,
		Attachments:  attachmentList,
		IsEdit:       isEdit,
		Errors:       errors,
	}

	if err := t.renderPageStatus(w, http.StatusUnprocessableEntity, "entry_form.html", data); err != nil {
		renderFailure(w, err)
	}
}

// handleDeleteEntry deletes an entry (POST /entries/{id}/delete).
func handleDeleteEntry(w http.ResponseWriter, r *http.Request, d Deps, t *templater) {
	ctx := r.Context()

	id, err := parseID("id", r)
	if err != nil {
		http.Error(w, "invalid entry id", http.StatusBadRequest)
		return
	}

	// Check if auto entry
	entry, err := d.Store.Entry(ctx, id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			http.Error(w, "entry not found", http.StatusNotFound)
			return
		}
		http.Error(w, "failed to get entry", http.StatusInternalServerError)
		return
	}

	if entry.Source == "auto" {
		// Auto entries cannot be deleted, but can be hidden
		http.Error(w, "automatic entries cannot be deleted, use hide instead", http.StatusBadRequest)
		return
	}

	if err := d.Store.DeleteEntry(ctx, id); err != nil {
		if errors.Is(err, store.ErrPurchaseLocked) {
			http.Error(w, i18n.T(d.Lang, "purchase.locked"), http.StatusConflict)
			return
		}
		http.Error(w, "failed to delete entry: "+err.Error(), http.StatusInternalServerError)
		return
	}

	// Redirect back to journal
	location := strings.TrimRight(d.BasePath, "/") + "/"
	http.Redirect(w, r, location, http.StatusSeeOther)
}

// handleHideEntry toggles the hidden state (POST /entries/{id}/hide).
func handleHideEntry(w http.ResponseWriter, r *http.Request, d Deps, t *templater) {
	ctx := r.Context()

	id, err := parseID("id", r)
	if err != nil {
		http.Error(w, "invalid entry id", http.StatusBadRequest)
		return
	}

	// Get current state
	entry, err := d.Store.Entry(ctx, id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			http.Error(w, "entry not found", http.StatusNotFound)
			return
		}
		http.Error(w, "failed to get entry", http.StatusInternalServerError)
		return
	}

	// Toggle hidden state
	if err := d.Store.SetHidden(ctx, id, !entry.Hidden); err != nil {
		http.Error(w, "failed to update entry: "+err.Error(), http.StatusInternalServerError)
		return
	}

	// Return empty 200 for HTMX
	w.WriteHeader(http.StatusOK)
}

// duplicable reports whether an entry can be copied into a new one: entries
// typed by hand, except purchases (they own stock and an invoice).
func duplicable(e store.Entry) bool {
	return e.Source != "auto" && !e.Type.Purchased()
}
