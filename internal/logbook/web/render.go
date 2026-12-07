package web

import (
	"embed"
	"fmt"
	"html/template"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/fabienpiette/jollymec-bridge/internal/logbook/i18n"
	"github.com/fabienpiette/jollymec-bridge/internal/logbook/store"
	"github.com/fabienpiette/jollymec-bridge/internal/stove"
)

// htmxSHA256 is the SHA-256 hash of htmx.min.js 2.0.4
// Downloaded from https://unpkg.com/htmx.org@2.0.4/dist/htmx.min.js
// SHA-256: e209dda5c8235479f3166defc7750e1dbcd5a5c1808b7792fc2e6733768fb447
const htmxSHA256 = "e209dda5c8235479f3166defc7750e1dbcd5a5c1808b7792fc2e6733768fb447"

// templater holds the parsed templates and configuration.
type templater struct {
	lang      stove.Language
	currency  string
	loc       *time.Location
	basePath  string
	version   string
	templates *template.Template
}

// newTemplater creates a templater with the given configuration.
func newTemplater(lang stove.Language, currency string, loc *time.Location, basePath, version string, templateFS embed.FS) *templater {
	t := &templater{
		lang:     lang,
		currency: currency,
		loc:      loc,
		basePath: basePath,
		version:  version,
	}

	// Parse templates
	t.templates = template.New("").Funcs(template.FuncMap{
		"t":     t.translate,
		"url":   t.url,
		"money": t.money,
		"date":  t.date,
		"hours": t.hours,
		"add":   func(a, b int) int { return a + b },
		"contains": func(slice []int64, val int64) bool {
			for _, v := range slice {
				if v == val {
					return true
				}
			}
			return false
		},
	})

	// Parse templates from the embedded filesystem
	// Parse layout.html first; page templates are parsed on-demand
	entries, err := templateFS.ReadDir("templates")
	if err != nil {
		panic(err)
	}
	for _, e := range entries {
		if !e.IsDir() && filepath.Ext(e.Name()) == ".html" {
			content, err := templateFS.ReadFile("templates/" + e.Name())
			if err != nil {
				panic(err)
			}
			// Only parse layout.html initially; other templates are parsed on-demand
			if e.Name() == "layout.html" {
				_, err = t.templates.New(e.Name()).Parse(string(content))
				if err != nil {
					panic(err)
				}
			}
		}
	}
	// Build a map of template name to content
	templateContents := make(map[string]string)
	for _, e := range entries {
		if !e.IsDir() && filepath.Ext(e.Name()) == ".html" {
			content, err := templateFS.ReadFile("templates/" + e.Name())
			if err != nil {
				panic(err)
			}
			templateContents[e.Name()] = string(content)
		}
	}
	// Parse layout first
	if content, ok := templateContents["layout.html"]; ok {
		_, err = t.templates.New("layout.html").Parse(content)
		if err != nil {
			panic(err)
		}
	}
	// Then parse other templates - they will be associated with the layout
	for name, content := range templateContents {
		if name != "layout.html" {
			_, err = t.templates.New(name).Parse(content)
			if err != nil {
				panic(err)
			}
		}
	}

	return t
}

// translate returns the i18n translation for the given key.
func (t *templater) translate(key string, args ...any) string {
	return i18n.T(t.lang, key, args...)
}

// url joins the base path with the given path segments.
func (t *templater) url(paths ...string) string {
	var parts []string
	for _, p := range paths {
		p = strings.Trim(p, "/")
		if p != "" {
			parts = append(parts, p)
		}
	}
	full := strings.Join(parts, "/")
	if t.basePath == "/" {
		return "/" + full
	}
	return t.basePath + full
}

// money formats cents as currency.
func (t *templater) money(cents *int64) string {
	return formatCost(cents, t.lang, t.currency)
}

// date formats a time in local timezone.
func (t *templater) date(tm *time.Time) string {
	if tm == nil {
		return ""
	}
	loc := t.loc
	if loc == nil {
		loc = time.Local
	}
	return tm.In(loc).Format("2006-01-02 15:04")
}

// hours formats hours as a float with one decimal.
func (t *templater) hours(h *float64) string {
	if h == nil {
		return ""
	}
	return formatFloat(t.lang, *h)
}

// formatFloat formats a float with one decimal, using comma for French.
func formatFloat(lang stove.Language, v float64) string {
	formatted := fmt.Sprintf("%.1f", v)
	if lang == stove.French {
		formatted = strings.ReplaceAll(formatted, ".", ",")
	}
	return formatted
}

// dateOnly formats a time as YYYY-MM-DD.
func dateOnly(tm *time.Time, loc *time.Location) string {
	if tm == nil {
		return ""
	}
	l := loc
	if l == nil {
		l = time.Local
	}
	return tm.In(l).Format("2006-01-02")
}

// timeOnly formats a time as HH:MM.
func timeOnly(tm *time.Time, loc *time.Location) string {
	if tm == nil {
		return ""
	}
	l := loc
	if l == nil {
		l = time.Local
	}
	return tm.In(l).Format("15:04")
}

// render renders a template with the given data.
func (t *templater) render(w io.Writer, name string, data any) error {
	return t.templates.ExecuteTemplate(w, name, data)
}

// executeTemplate executes a specific template and writes to w.
func (t *templater) executeTemplate(w io.Writer, name string, data any) error {
	return t.templates.ExecuteTemplate(w, name, data)
}

// renderPage renders a full page with the layout template.
// tmpl is the name of the page template (e.g., "entry_form.html")
// which should have a {{ define "content" }}...{{ end }} section.
func (t *templater) renderPage(w http.ResponseWriter, tmpl string, data any) error {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	// Clone the layout template
	layoutTmpl := t.templates.Lookup("layout.html")
	if layoutTmpl == nil {
		return fmt.Errorf("layout.html not found")
	}
	// Clone and parse the page template into it
	clone, err := layoutTmpl.Clone()
	if err != nil {
		return err
	}
	// Parse the page template content into the clone
	pageContent, err := templateFS.ReadFile("templates/" + tmpl)
	if err != nil {
		return err
	}
	_, err = clone.Parse(string(pageContent))
	if err != nil {
		return err
	}
	// Execute the layout template, which will use the page's "content" definition
	return clone.Execute(w, data)
}

// renderPartial renders a partial template (for HTMX requests).
func (t *templater) renderPartial(w http.ResponseWriter, tmpl string, data any) error {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	return t.render(w, tmpl, data)
}

// templateData holds common data for all templates.
type templateData struct {
	Lang      stove.Language
	Currency  string
	BasePath  string
	Version   string
	User      string
	IsHX      bool
	Title     string
	CSRFToken string
}

// newTemplateData creates a new templateData with common values.
func newTemplateData(r *http.Request, d Deps) templateData {
	return templateData{
		Lang:      d.Lang,
		Currency:  d.Currency,
		BasePath:  d.BasePath,
		Version:   d.Version,
		User:      contextUser(r),
		IsHX:      r.Header.Get("HX-Request") == "true",
		Title:     "JollyMec Logbook",
		CSRFToken: "", // Will be implemented if needed
	}
}

// journalData holds data for the journal page.
type journalData struct {
	templateData
	Entries    []entryDisplay
	Reminders  []reminderDisplay
	HasMore    bool
	NextCursor string
	Query      string
	Type       string
	Year       int
}

type reminderDisplay struct {
	TaskName string
	State    string
	Message  string
}

// entryDisplay holds data for displaying an entry.
type entryDisplay struct {
	ID          int64
	At          time.Time
	Type        store.EntryType
	Title       string
	Notes       string
	Cost        string
	CostCents   *int64
	By          string
	Source      string
	BurnHours   string
	BurnHoursAt *float64
	Hidden      bool
	CreatedAt   time.Time
	UpdatedAt   time.Time
	Attachments []attachmentDisplay
	TypeLabel   string
}

type attachmentDisplay struct {
	ID       int64
	Filename string
	Mime     string
	Size     int64
	URL      string
}

// entryFormData holds data for the entry form.
type entryFormData struct {
	templateData
	Entry  entryFormFields
	Parts  []partDisplay
	Tasks  []taskDisplay
	IsEdit bool
	Errors map[string]string
}

type entryFormFields struct {
	ID               int64
	At               string
	Type             store.EntryType
	Title            string
	Notes            string
	Cost             string
	PartID           int64
	PartPrice        string
	ReplaceCurrent   bool
	CompletedTaskIDs []int64
}

type partDisplay struct {
	ID        int64
	Name      string
	Reference string
}

type taskDisplay struct {
	ID         int64
	Name       string
	BuiltinKey string
}

// partsData holds data for the parts page.
type partsData struct {
	templateData
	Parts []partDisplay
}

// tasksData holds data for the tasks page.
type tasksData struct {
	templateData
	Tasks []taskDisplay
}

// costsData holds data for the costs page.
type costsData struct {
	templateData
	// Will be added later
}

// Convert entry to display format.
func entryToDisplay(e store.Entry, loc *time.Location, lang stove.Language, currency string, basePath string) entryDisplay {
	burnHours := ""
	if e.BurnHoursAt != nil {
		burnHours = formatFloat(lang, *e.BurnHoursAt)
	}
	return entryDisplay{
		ID:          e.ID,
		At:          e.At,
		Type:        e.Type,
		Title:       e.Title,
		Notes:       e.Notes,
		Cost:        formatCost(e.CostCents, lang, currency),
		CostCents:   e.CostCents,
		By:          e.By,
		Source:      e.Source,
		BurnHours:   burnHours,
		BurnHoursAt: e.BurnHoursAt,
		Hidden:      e.Hidden,
		CreatedAt:   e.CreatedAt,
		UpdatedAt:   e.UpdatedAt,
		TypeLabel:   entryTypeLabel(e.Type, lang),
	}
}

// entryTypeLabel returns the label for an entry type.
func entryTypeLabel(t store.EntryType, lang stove.Language) string {
	// Map entry types to i18n keys
	keys := map[store.EntryType]string{
		store.TypeService:      "type.service",
		store.TypeCleaning:     "type.cleaning",
		store.TypeRepair:       "type.repair",
		store.TypeTechnician:   "type.technician",
		store.TypeChimneySweep: "type.chimney_sweep",
		store.TypeRefill:       "type.refill",
		store.TypeAlarm:        "type.alarm",
		store.TypeSummary:      "type.summary",
		store.TypeNote:         "type.note",
	}
	if key, ok := keys[t]; ok {
		return i18n.T(lang, key)
	}
	return string(t)
}

// This file contains the htmx SHA-256: e209dda5c8235479f3166defc7750e1dbcd5a5c1808b7792fc2e6733768fb447
