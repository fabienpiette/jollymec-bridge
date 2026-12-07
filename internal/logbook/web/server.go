// Package web provides the logbook's HTTP server, templates, and handlers.
package web

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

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
	Store              *store.Store
	Lang               stove.Language
	Loc                *time.Location
	Currency           string
	UserHeader         string
	BasePath           string
	Version            string
	MaxUploadBytes     int64
	Hours              func() (*float64, string) // ingest.Hours
	PublishServiceDone func() error              // ingest.PublishServiceDone
	Reminders          func(ctx context.Context) ([]ReminderStatus, error)
	Status             func() StatusInfo // MQTT/Gotify/bridge status for settings
}

// userKey is the context key for the user name.
type userKey struct{}

// contextUser returns the user from the request context, or "".
func contextUser(r *http.Request) string {
	if u, ok := r.Context().Value(userKey{}).(string); ok {
		return u
	}
	return ""
}

// sameOriginCheck validates the same-origin policy.
func sameOriginCheck(r *http.Request) bool {
	// Sec-Fetch-Site header
	if sf := r.Header.Get("Sec-Fetch-Site"); sf == "same-origin" || sf == "none" {
		return true
	}
	// Fallback: Origin header must match request host
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true // Same-origin requests may omit Origin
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

	// Static assets
	mux.Handle("GET /static/", http.StripPrefix("/static/", http.FileServer(http.FS(staticFS))))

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

	// User middleware
	handler = userMiddleware(d.UserHeader, handler)

	// Same-origin check middleware
	handler = sameOriginMiddleware(handler)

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

	// Round to cents
	cents := int64(f*100 + 0.5)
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
func parseDateTime(s string, loc *time.Location) (time.Time, error) {
	if s == "" {
		return time.Time{}, errors.New("empty date")
	}
	// Try to parse with and without timezone
	formats := []string{
		"2006-01-02T15:04",
		"2006-01-02T15:04:05",
		"2006-01-02 15:04",
		"2006-01-02",
	}
	for _, layout := range formats {
		if t, err := time.Parse(layout, s); err == nil {
			if loc != nil {
				return t.In(loc), nil
			}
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
