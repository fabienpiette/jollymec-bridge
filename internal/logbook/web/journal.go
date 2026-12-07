package web

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/fabienpiette/jollymec-bridge/internal/logbook/store"
)

// handleJournal renders the journal page (GET /).
func handleJournal(w http.ResponseWriter, r *http.Request, d Deps, t *templater) {
	ctx := r.Context()

	// Get reminders
	var reminders []ReminderStatus
	if d.Reminders != nil {
		var err error
		reminders, err = d.Reminders(ctx)
		if err != nil {
			http.Error(w, "failed to get reminders", http.StatusInternalServerError)
			return
		}
	}

	// Build filter from query parameters
	f := store.EntryFilter{
		Types:         nil, // All types for journal
		Year:          0,
		Loc:           d.Loc,
		PartID:        0,
		Query:         r.URL.Query().Get("q"),
		IncludeHidden: false,
		Limit:         50,
	}

	// Parse year filter
	if yearStr := r.URL.Query().Get("year"); yearStr != "" {
		var year int
		if _, err := fmt.Sscanf(yearStr, "%d", &year); err == nil {
			f.Year = year
		}
	}

	// Parse type filter
	if types := r.URL.Query().Get("type"); types != "" {
		// types is comma-separated
		for _, typ := range strings.Split(types, ",") {
			f.Types = append(f.Types, store.EntryType(typ))
		}
	}

	// Parse part filter
	if partID := r.URL.Query().Get("part"); partID != "" {
		var id int64
		if _, err := fmt.Sscanf(partID, "%d", &id); err == nil {
			f.PartID = id
		}
	}

	// Get entries
	entries, err := d.Store.Entries(ctx, f)
	if err != nil {
		http.Error(w, "failed to get entries", http.StatusInternalServerError)
		return
	}

	// Convert to display format
	var entriesDisplay []entryDisplay
	for _, e := range entries {
		entriesDisplay = append(entriesDisplay, entryToDisplay(e, d.Loc, d.Lang, d.Currency, d.BasePath))
	}

	// Check if there are more entries
	hasMore := len(entries) >= f.Limit
	if hasMore && len(entries) > 0 {
		last := entries[len(entries)-1]
		f.BeforeAt = last.At
		f.BeforeID = last.ID
		more, err := d.Store.Entries(ctx, f)
		if err == nil {
			hasMore = len(more) > 0
		}
	}

	// Convert reminders to display format
	var remindersDisplay []reminderDisplay
	for _, rem := range reminders {
		var stateLabel string
		switch rem.State {
		case "soon":
			stateLabel = "remind.soon"
		case "due":
			stateLabel = "remind.due"
		default:
			stateLabel = ""
		}
		if stateLabel != "" {
			remindersDisplay = append(remindersDisplay, reminderDisplay{
				TaskName: rem.Task.Name,
				State:    rem.State,
				Message:  "", // Will use i18n in template
			})
		}
	}

	// Build page data
	data := journalData{
		templateData: newTemplateData(r, d),
		Entries:      entriesDisplay,
		Reminders:    remindersDisplay,
		Query:        r.URL.Query().Get("q"),
		Type:         r.URL.Query().Get("type"),
		Year:         0,
		HasMore:      hasMore,
	}

	if err := t.renderPage(w, "journal.html", data); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

// handleEntries renders the entries list (GET /entries).
func handleEntries(w http.ResponseWriter, r *http.Request, d Deps, t *templater) {
	ctx := r.Context()

	// Build filter from query parameters
	f := store.EntryFilter{
		Types:         nil,
		Year:          0,
		Loc:           d.Loc,
		PartID:        0,
		Query:         r.URL.Query().Get("q"),
		IncludeHidden: false,
		Limit:         50,
	}

	// Parse cursor for pagination
	if cursor := r.URL.Query().Get("cursor"); cursor != "" {
		// cursor format: at|id
		parts := strings.Split(cursor, "|")
		if len(parts) == 2 {
			if at, err := time.Parse(time.RFC3339, parts[0]); err == nil {
				if id, err := strconv.ParseInt(parts[1], 10, 64); err == nil {
					f.BeforeAt = at
					f.BeforeID = id
				}
			}
		}
	}

	// Parse year filter
	if yearStr := r.URL.Query().Get("year"); yearStr != "" {
		var year int
		if _, err := fmt.Sscanf(yearStr, "%d", &year); err == nil {
			f.Year = year
		}
	}

	// Parse type filter
	if types := r.URL.Query().Get("type"); types != "" {
		for _, typ := range strings.Split(types, ",") {
			f.Types = append(f.Types, store.EntryType(typ))
		}
	}

	// Parse part filter
	if partID := r.URL.Query().Get("part"); partID != "" {
		var id int64
		if _, err := fmt.Sscanf(partID, "%d", &id); err == nil {
			f.PartID = id
		}
	}

	// Get entries
	entries, err := d.Store.Entries(ctx, f)
	if err != nil {
		http.Error(w, "failed to get entries", http.StatusInternalServerError)
		return
	}

	// Convert to display format
	var entriesDisplay []entryDisplay
	for _, e := range entries {
		entriesDisplay = append(entriesDisplay, entryToDisplay(e, d.Loc, d.Lang, d.Currency, d.BasePath))
	}

	// Check if there are more entries
	hasMore := len(entries) >= f.Limit
	nextCursor := ""
	if hasMore && len(entries) > 0 {
		last := entries[len(entries)-1]
		nextCursor = last.At.Format(time.RFC3339) + "|" + strconv.FormatInt(last.ID, 10)
	}

	// Build data
	data := struct {
		Entries    []entryDisplay
		HasMore    bool
		NextCursor string
		IsHX       bool
	}{
		Entries:    entriesDisplay,
		HasMore:    hasMore,
		NextCursor: nextCursor,
		IsHX:       true,
	}

	// Check if this is an HX request
	isHX := r.Header.Get("HX-Request") == "true"

	if isHX {
		if err := t.renderPartial(w, "entry_list.html", data); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
		return
	}

	// Full page render
	pageData := journalData{
		templateData: newTemplateData(r, d),
		Query:        r.URL.Query().Get("q"),
		Type:         r.URL.Query().Get("type"),
		Year:         0,
		Entries:      entriesDisplay,
		HasMore:      hasMore,
		NextCursor:   nextCursor,
	}
	if err := t.renderPage(w, "journal.html", pageData); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

// handleManifest serves the manifest.webmanifest.
func handleManifest(w http.ResponseWriter, r *http.Request, d Deps, t *templater) {
	w.Header().Set("Content-Type", "application/manifest+json")
	w.Write([]byte(`{
		"name": "JollyMec Logbook",
		"short_name": "Logbook",
		"start_url": "` + d.BasePath + `",
		"display": "standalone",
		"theme_color": "#1a1a2e",
		"background_color": "#1a1a2e",
		"icons": [{
			"src": "` + d.BasePath + `static/icon.svg",
			"sizes": "any",
			"type": "image/svg+xml"
		}]
	}`))
}
