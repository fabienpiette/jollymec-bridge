package web

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/fabienpiette/jollymec-bridge/internal/logbook/auth"
	"github.com/fabienpiette/jollymec-bridge/internal/logbook/store"
	"github.com/fabienpiette/jollymec-bridge/internal/stove"
)

func authDeps(t *testing.T, base string) Deps {
	t.Helper()
	d := testDeps(t)
	d.Lang, d.BasePath = stove.French, base
	a, err := auth.New(auth.Settings{Issuer: "http://127.0.0.1:1", ClientID: "c", ClientSecret: "s",
		RedirectURL: "https://poele.test" + strings.TrimSuffix(base, "/") + auth.CallbackPath, Allowed: []string{"me"}, BasePath: base},
		d.Store, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	d.Auth = a
	return d
}

func TestAuthClosesTheLogbook(t *testing.T) {
	d := authDeps(t, "/logbook/")
	h := New(d)
	for _, p := range []string{"/logbook/", "/logbook/pellets", "/logbook/backup", "/logbook/files/1"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", p, nil))
		if w.Code != http.StatusSeeOther || !strings.HasPrefix(w.Header().Get("Location"), "/logbook/login?next=") {
			t.Errorf("GET %s = %d %q", p, w.Code, w.Header().Get("Location"))
		}
	}
	for _, p := range []string{"/logbook/healthz", "/logbook/static/style.css", "/logbook/manifest.webmanifest"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", p, nil))
		if w.Code != http.StatusOK {
			t.Errorf("GET %s = %d", p, w.Code)
		}
	}
	// A forged header no longer names the author.
	req := httptest.NewRequest("POST", "/logbook/entries", strings.NewReader(url.Values{"type": {"note"}, "title": {"x"}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.Header.Set("Remote-User", "intruder")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusSeeOther || !strings.HasPrefix(w.Header().Get("Location"), "/logbook/login") {
		t.Errorf("POST without session = %d %q", w.Code, w.Header().Get("Location"))
	}
}

func TestLoginPage(t *testing.T) {
	d := authDeps(t, "/")
	w := httptest.NewRecorder()
	New(d).ServeHTTP(w, httptest.NewRequest("GET", "/login?next=%2Fpellets", nil))
	b := w.Body.String()
	for _, want := range []string{"Se connecter", `href="/auth/oidc/login?next=%2Fpellets"`, `href="/static/style.css"`} {
		if !strings.Contains(b, want) {
			t.Errorf("login page lacks %q", want)
		}
	}
	if strings.Contains(b, `class="nav"`) || w.Header().Get("Content-Security-Policy") == "" || strings.Contains(b, "style=") {
		t.Error("login page shows the menu, or lacks the CSP")
	}
	// The provider is down: the page says so and offers to retry.
	w = httptest.NewRecorder()
	New(d).ServeHTTP(w, httptest.NewRequest("GET", "/auth/oidc/login", nil))
	if w.Code != http.StatusBadGateway || !strings.Contains(w.Body.String(), "ne répond pas") {
		t.Errorf("provider down: %d %s", w.Code, w.Body.String())
	}
}

func TestLoginPageShowsTheRefusedID(t *testing.T) {
	d := authDeps(t, "/")
	w := httptest.NewRecorder()
	loginPage(newTemplater(d.Lang, d.Currency, d.Loc, d.BasePath, d.Version, templateFS), d)(
		w, httptest.NewRequest("GET", "/auth/oidc/callback", nil), http.StatusForbidden, "", "1234-abcd", "/auth/oidc/login")
	if b := w.Body.String(); w.Code != http.StatusForbidden || !strings.Contains(b, "1234-abcd") || !strings.Contains(b, "OIDC_ALLOWED_SUBS") {
		t.Errorf("%d %s", w.Code, b)
	}
}

func TestSessionNamesTheAuthor(t *testing.T) {
	d := authDeps(t, "/")
	sum := sha256.Sum256([]byte("tok"))
	if err := d.Store.AddSession(context.Background(), hex.EncodeToString(sum[:]), "me", "Fabien", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	h := New(d)
	session := &http.Cookie{Name: "__Host-session", Value: "tok"}
	req := httptest.NewRequest("POST", "/entries", strings.NewReader(url.Values{"at": {"2026-12-01T10:00"}, "type": {"note"}, "title": {"x"}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.Header.Set("Remote-User", "intruder")
	req.AddCookie(session)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("POST = %d %s", w.Code, w.Body.String())
	}
	es, _ := d.Store.Entries(context.Background(), store.EntryFilter{})
	if len(es) != 1 || es[0].By != "Fabien" {
		t.Fatalf("entries = %+v", es)
	}
	req = httptest.NewRequest("GET", "/settings", nil)
	req.AddCookie(session)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if b := w.Body.String(); !strings.Contains(b, "Fabien") || !strings.Contains(b, `action="/logout"`) {
		t.Error("settings: no user or no logout")
	}
}

func TestNoLogoutWithoutAuth(t *testing.T) {
	if b := getPage(t, testDeps(t), "/settings"); strings.Contains(b, `action="/logout"`) {
		t.Error("logout offered without login")
	}
}
