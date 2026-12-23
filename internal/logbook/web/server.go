// Package web provides the logbook's HTTP server, templates, and handlers.
package web

import (
	"bytes"
	"context"
	"embed"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/fabienpiette/jollymec-bridge/internal/logbook/auth"
	"github.com/fabienpiette/jollymec-bridge/internal/logbook/i18n"
	"github.com/fabienpiette/jollymec-bridge/internal/logbook/store"
	"github.com/fabienpiette/jollymec-bridge/internal/stove"
)

// StatusInfo reports the logbook's external service status.
type StatusInfo struct {
	MQTTConnected bool
	BridgeOnline  bool
	GotifyEnabled bool
	LastMessage   time.Time
}

// ReminderStatus holds the reminder status for a task (copied from reminders package to avoid circular deps).
type ReminderStatus struct {
	Task      store.Task
	State     string
	HoursLeft *float64
	DaysLeft  *int
	Deadline  *time.Time
	Progress  float64
}

// Deps holds the web package's dependencies.
type Deps struct {
	Store      *store.Store
	Lang       stove.Language
	Loc        *time.Location
	Currency   string
	UserHeader string
	// Auth, when set, requires a login; UserHeader is then ignored.
	Auth               *auth.OIDC
	BasePath           string
	Version            string
	MaxUploadBytes     int64
	Hours              func() (*float64, string) // ingest.Hours
	PublishServiceDone func() error              // ingest.PublishServiceDone
	Reminders          func(ctx context.Context) ([]ReminderStatus, error)
	Status             func() StatusInfo // MQTT/Gotify/bridge status for settings
	// ExtractInvoice reads a PDF into text tokens; nil means invoice.Extract.
	ExtractInvoice func(r io.ReaderAt, size int64) ([]string, error)
}

// userKey is the context key for the user name.
type userKey struct{}

// contextUser returns the user from the request context, or "".
func contextUser(r *http.Request) string {
	if u := auth.User(r.Context()); u != "" {
		return u
	}
	if u, ok := r.Context().Value(userKey{}).(string); ok {
		return u
	}
	return ""
}

// sameOriginCheck validates the same-origin policy.
// If Sec-Fetch-Site is present, only "same-origin" or "none" are accepted.
// If Sec-Fetch-Site is absent, Origin must be present and match r.Host.
func sameOriginCheck(r *http.Request) bool {
	// Sec-Fetch-Site header
	if sf := r.Header.Get("Sec-Fetch-Site"); sf != "" {
		// If Sec-Fetch-Site is present, only accept "same-origin" or "none"
		// Do NOT fall through to Origin check
		return sf == "same-origin" || sf == "none"
	}
	// Sec-Fetch-Site not present: require Origin to be present and match
	origin := r.Header.Get("Origin")
	if origin == "" {
		return false // Missing Origin is rejected
	}
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	return u.Host == r.Host
}

// securityHeaders adds the required security headers to w.
func securityHeaders(w http.ResponseWriter) {
	w.Header().Set("Content-Security-Policy", "default-src 'self'; img-src 'self' blob:; style-src 'self'; script-src 'self'; frame-ancestors 'none'")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "same-origin")
}

// userMiddleware extracts the user from UserHeader and puts it in the context.
func userMiddleware(userHeader string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user := ""
		if userHeader != "" {
			if h := r.Header.Get(userHeader); h != "" {
				user = strings.TrimSpace(h)
				// Limit to 100 runes
				runes := []rune(user)
				if len(runes) > 100 {
					user = string(runes[:100])
				}
			}
		}
		ctx := context.WithValue(r.Context(), userKey{}, user)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// sameOriginMiddleware rejects POST requests that are not same-origin.
func sameOriginMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost || r.Method == http.MethodPut || r.Method == http.MethodPatch || r.Method == http.MethodDelete {
			if !sameOriginCheck(r) {
				securityHeaders(w)
				http.Error(w, "forbidden: not same-origin", http.StatusForbidden)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// maxBytesMiddleware limits the request body size to prevent DoS attacks.
// It wraps r.Body with http.MaxBytesReader and handles *http.MaxBytesError.
func maxBytesMiddleware(maxBytes int64, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Only limit POST/PUT/PATCH requests which have bodies. Attachment
		// uploads size their own body because they may carry several files.
		if (r.Method == http.MethodPost || r.Method == http.MethodPut || r.Method == http.MethodPatch) &&
			r.URL.Path != "/attachments" {
			// Create a MaxBytesReader that limits total body size.
			// We pass nil for the ResponseWriter so it doesn't write automatically,
			// allowing handlers to customize the error response.
			r.Body = http.MaxBytesReader(nil, r.Body, maxBytes+1)
		}
		next.ServeHTTP(w, r)
	})
}

// New returns the logbook's HTTP handler.
func New(d Deps) http.Handler {
	if d.Loc == nil {
		d.Loc = time.Local
	}

	// Create the templater
	t := newTemplater(d.Lang, d.Currency, d.Loc, d.BasePath, d.Version, templateFS)

	mux := http.NewServeMux()

	// Routes under BasePath
	base := d.BasePath

	// GET / - Journal page
	mux.Handle("GET /", withDeps(d, t, handleJournal))

	// GET /entries - Full page or partial for HX-Request
	mux.Handle("GET /entries", withDeps(d, t, handleEntries))

	// GET /entries/new - New entry form
	mux.Handle("GET /entries/new", withDeps(d, t, handleNewEntry))

	// POST /entries - Create entry
	mux.Handle("POST /entries", withDeps(d, t, handleCreateEntry))

	// GET /entries/{id} - View single entry
	mux.Handle("GET /entries/{id}", withDeps(d, t, handleViewEntry))

	// GET /entries/{id}/edit - Edit entry form
	mux.Handle("GET /entries/{id}/edit", withDeps(d, t, handleEditEntry))

	// POST /entries/{id} - Update entry
	mux.Handle("POST /entries/{id}", withDeps(d, t, handleUpdateEntry))

	// POST /entries/{id}/delete - Delete entry
	mux.Handle("POST /entries/{id}/delete", withDeps(d, t, handleDeleteEntry))

	// POST /entries/{id}/hide - Hide/Unhide entry
	mux.Handle("POST /entries/{id}/hide", withDeps(d, t, handleHideEntry))

	// Parts
	mux.Handle("GET /parts", withDeps(d, t, handleParts))
	mux.Handle("GET /parts/new", withDeps(d, t, handleNewPart))
	mux.Handle("POST /parts", withDeps(d, t, handleCreatePart))
	mux.Handle("GET /parts/{id}", withDeps(d, t, handleViewPart))
	mux.Handle("GET /parts/{id}/edit", withDeps(d, t, handleEditPart))
	mux.Handle("POST /parts/{id}", withDeps(d, t, handleUpdatePart))
	mux.Handle("POST /parts/{id}/archive", withDeps(d, t, handleArchivePart))
	mux.Handle("GET /parts/{id}/install", withDeps(d, t, handleInstallPartForm))
	mux.Handle("POST /parts/{id}/install", withDeps(d, t, handleInstallPart))

	// Maintenance tasks
	mux.Handle("GET /pellets", withDeps(d, t, handlePellets))
	mux.Handle("GET /pellets/count", withDeps(d, t, handlePelletCountForm))
	mux.Handle("POST /pellets/counts", withDeps(d, t, handleCreatePelletCount))
	mux.Handle("POST /pellets/counts/{id}/delete", withDeps(d, t, handleDeletePelletCount))
	mux.Handle("GET /pellets/purchases/new", withDeps(d, t, handleNewPelletPurchase))
	mux.Handle("POST /pellets/purchases", withDeps(d, t, handleCreatePelletPurchase))
	mux.Handle("GET /entries/{id}/pellets/edit", withDeps(d, t, handleEditPelletPurchase))
	mux.Handle("POST /entries/{id}/pellets", withDeps(d, t, handleUpdatePelletPurchase))
	mux.Handle("GET /purchases/import", withDeps(d, t, handleImportForm))
	mux.Handle("POST /purchases/import", withDeps(d, t, handleImportUpload))
	mux.Handle("POST /purchases", withDeps(d, t, handleCreatePurchase))
	mux.Handle("GET /purchases/new", withDeps(d, t, handleNewPurchase))
	mux.Handle("GET /purchases/line-row", withDeps(d, t, handleLineRow))
	mux.Handle("GET /entries/{id}/purchase/edit", withDeps(d, t, handleEditPurchase))
	mux.Handle("POST /entries/{id}/purchase", withDeps(d, t, handleUpdatePurchase))

	mux.Handle("GET /tasks", withDeps(d, t, handleTasks))
	mux.Handle("GET /tasks/new", withDeps(d, t, handleNewTask))
	mux.Handle("POST /tasks", withDeps(d, t, handleCreateTask))
	mux.Handle("POST /tasks/suggested", withDeps(d, t, handleAddSuggestedTask))
	mux.Handle("GET /tasks/{id}", withDeps(d, t, handleViewTask))
	mux.Handle("GET /tasks/{id}/edit", withDeps(d, t, handleEditTask))
	mux.Handle("POST /tasks/{id}", withDeps(d, t, handleUpdateTask))
	mux.Handle("POST /tasks/{id}/done", withDeps(d, t, handleTaskDone))
	mux.Handle("POST /tasks/{id}/invoice", withDeps(d, t, handleServiceInvoice))
	mux.Handle("POST /tasks/{id}/invoice/attach", withDeps(d, t, handleServiceInvoiceAttach))
	mux.Handle("POST /tasks/{id}/delete", withDeps(d, t, handleDeleteTask))

	// GET /costs - Cost report
	mux.Handle("GET /costs", withDeps(d, t, handleCosts))

	// GET /settings - Status and information
	mux.Handle("GET /settings", withDeps(d, t, handleSettings))

	// GET /backup - Streamed tar.gz of the database and attachments
	mux.Handle("GET /backup", withDeps(d, t, handleBackup))

	// POST /attachments - Upload files for an entry, part or installation
	mux.Handle("POST /attachments", withDeps(d, t, handleUploadAttachment))

	// POST /attachments/{id}/delete - Delete an attachment
	mux.Handle("POST /attachments/{id}/delete", withDeps(d, t, handleDeleteAttachment))

	// GET /files/{id} - Serve an attachment's content
	mux.Handle("GET /files/{id}", withDeps(d, t, handleServeFile))

	// Static assets - use fs.Sub to strip the "static" prefix from the embedded FS
	// and return 404 for directories
	staticFSSub, err := fs.Sub(staticFS, "static")
	if err != nil {
		panic(fmt.Sprintf("failed to create sub filesystem: %v", err))
	}
	staticHandler := http.FileServer(http.FS(staticFSSub))
	mux.Handle("GET /static/", http.StripPrefix("/static/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Check if the path is a directory or empty (after StripPrefix)
		path := r.URL.Path
		if path == "" || strings.HasSuffix(path, "/") {
			http.NotFound(w, r)
			return
		}
		staticHandler.ServeHTTP(w, r)
	})))

	// Manifest
	mux.Handle("GET /manifest.webmanifest", withDeps(d, t, handleManifest))

	// Health check
	mux.Handle("GET /healthz", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("ok"))
	}))

	// Apply middleware - build the final handler
	var handler http.Handler = mux

	// Security headers middleware
	handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		securityHeaders(w)
		mux.ServeHTTP(w, r)
	})

	if d.Auth != nil {
		// The login replaces the header: a client could forge it.
		handler = d.Auth.Wrap(handler, loginPage(t, d), "/static/", "/healthz", "/manifest.webmanifest")
	} else {
		handler = userMiddleware(d.UserHeader, handler)
	}

	// Same-origin check middleware
	handler = sameOriginMiddleware(handler)

	// Max bytes middleware (must be after security headers but before request processing)
	// Use a total cap: max upload bytes * 4 to allow multiple files, plus some overhead
	handler = maxBytesMiddleware(d.MaxUploadBytes*4+1, handler)

	// Strip base path if not empty
	// Normalize base path: remove trailing slash for StripPrefix to work correctly
	// (StripPrefix with "/logbook/" on "/logbook/entries" gives "entries" without leading slash,
	//  which doesn't match mux patterns. Using "/logbook" gives "/entries" which works.)
	if base != "/" {
		stripBase := strings.TrimRight(base, "/")
		handler = http.StripPrefix(stripBase, handler)
	}

	return handler
}

// withDeps wraps a handler that needs the Deps and Templater.
func withDeps(d Deps, t *templater, h handlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h(w, r, d, t)
	})
}

// handlerFunc is the signature for handlers that need Deps and Templater.
type handlerFunc func(w http.ResponseWriter, r *http.Request, d Deps, t *templater)

// parseID parses an int64 ID from the URL path parameter.
func parseID(name string, r *http.Request) (int64, error) {
	idStr := r.PathValue(name)
	if idStr == "" {
		return 0, errors.New("missing id")
	}
	return strconv.ParseInt(idStr, 10, 64)
}

// parseCost parses a cost string (with , or . decimal separator) to cents.
// It rejects negative, NaN, and Inf values, and rounds using math.Round.
func parseCost(s string, lang stove.Language) (*int64, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, nil
	}

	// Replace comma with dot for parsing (only first occurrence)
	s = strings.Replace(s, ",", ".", 1)

	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return nil, fmt.Errorf("invalid cost: %w", err)
	}

	// Reject NaN and Inf
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return nil, errors.New("invalid cost: not a valid number")
	}

	// Reject negative
	if f < 0 {
		return nil, errors.New("invalid cost: cannot be negative")
	}

	// Round to cents using math.Round
	cents := int64(math.Round(f * 100))
	return &cents, nil
}

// formatCost formats cents to a string based on language.
func formatCost(cents *int64, lang stove.Language, currency string) string {
	if cents == nil {
		return ""
	}
	// Get currency symbol
	symbol := currency
	switch currency {
	case "EUR":
		symbol = "\u20ac"
	}
	// Format with 2 decimals
	f := float64(*cents) / 100.0
	var formatted string
	if lang == stove.French {
		formatted = strings.ReplaceAll(fmt.Sprintf("%.2f", f), ".", ",")
		return formatted + " " + symbol
	}
	formatted = fmt.Sprintf("%.2f", f)
	return symbol + formatted
}

// parseDateTime parses a date/time string in the format used by the form (YYYY-MM-DDTHH:MM).
// It uses ParseInLocation to correctly interpret the time in the given location.
func parseDateTime(s string, loc *time.Location) (time.Time, error) {
	if s == "" {
		return time.Time{}, errors.New("empty date")
	}
	// Try to parse with and without timezone, using ParseInLocation
	formats := []string{
		"2006-01-02T15:04",
		"2006-01-02T15:04:05",
		"2006-01-02 15:04",
		"2006-01-02",
	}
	var parseLoc *time.Location
	if loc != nil {
		parseLoc = loc
	} else {
		parseLoc = time.Local
	}
	for _, layout := range formats {
		if t, err := time.ParseInLocation(layout, s, parseLoc); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("invalid date format: %s", s)
}

// Manual entry types that can be created via the form.
var manualEntryTypes = []store.EntryType{
	store.TypeService,
	store.TypeCleaning,
	store.TypeRepair,
	store.TypeTechnician,
	store.TypeChimneySweep,
	store.TypeRefill,
	store.TypeNote,
}

//go:embed static
var staticFS embed.FS

//go:embed templates
var templateFS embed.FS

// loginPage renders the login page: alone, without the menu, whose links
// would only lead back to it.
func loginPage(t *templater, d Deps) auth.LoginFunc {
	return func(w http.ResponseWriter, r *http.Request, status int, problem, denied, start string) {
		securityHeaders(w)
		data := struct {
			templateData
			Problem, Denied, Start string
		}{templateData: newTemplateData(r, d), Denied: denied, Start: start}
		if problem != "" {
			data.Problem = i18n.T(d.Lang, "login."+problem)
		}
		var buf bytes.Buffer
		if err := t.render(&buf, "login.html", data); err != nil {
			renderFailure(w, err)
			return
		}
		if err := writeHTML(w, status, &buf); err != nil {
			slog.Warn("login page", "err", err)
		}
	}
}
