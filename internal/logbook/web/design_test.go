package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/fabienpiette/jollymec-bridge/internal/logbook/store"
	"github.com/fabienpiette/jollymec-bridge/internal/stove"
)

func getPage(t *testing.T, d Deps, path string) string {
	t.Helper()
	w := httptest.NewRecorder()
	New(d).ServeHTTP(w, httptest.NewRequest("GET", path, nil))
	if w.Code != http.StatusOK {
		t.Fatalf("GET %s = %d (%s)", path, w.Code, w.Body.String())
	}
	return w.Body.String()
}

var currentNav = regexp.MustCompile(`<a href="([^"]*)" class="nav-item" aria-current="page">`)

func TestNavMarksTheCurrentSection(t *testing.T) {
	d := testDeps(t)
	for path, want := range map[string]string{
		"/":            "/",
		"/entries/new": "/",
		"/tasks":       "/tasks",
		"/tasks/new":   "/tasks",
		"/parts":       "/parts",
		"/costs":       "/costs",
		"/pellets":     "/pellets",
		"/settings":    "/settings",
	} {
		m := currentNav.FindAllStringSubmatch(getPage(t, d, path), -1)
		if len(m) != 1 || m[0][1] != want {
			t.Errorf("GET %s: current nav = %v, want exactly %q", path, m, want)
		}
	}
}

func TestSectionOfHonoursBasePath(t *testing.T) {
	for _, c := range []struct{ path, base, want string }{
		{"/logbook/tasks/3", "/logbook/", "tasks"},
		{"/logbook/", "/logbook/", "journal"},
		{"/logbook/entries/2", "/logbook", "journal"},
		{"/settings", "/", "settings"},
	} {
		if got := sectionOf(c.path, c.base); got != c.want {
			t.Errorf("sectionOf(%q, %q) = %q, want %q", c.path, c.base, got, c.want)
		}
	}
}

func TestFrenchJournalIsTranslated(t *testing.T) {
	d := testDeps(t)
	d.Lang = stove.French
	at := time.Date(time.Now().Year(), time.December, 8, 9, 0, 0, 0, time.UTC)
	if _, err := d.Store.AddEntry(context.Background(), store.Entry{
		At: at, Type: store.TypeService, Title: "Entretien ordinaire",
	}); err != nil {
		t.Fatal(err)
	}
	body := getPage(t, d, "/")
	for _, want := range []string{"Carnet du poêle", ">Technicien<", ">Alarme<", ">Modifier<", ">Masquer<", `<span class="stamp-day">08</span>`, `<span class="stamp-month">déc.</span>`} {
		if !strings.Contains(body, want) {
			t.Errorf("French journal should contain %q", want)
		}
	}
	for _, unwanted := range []string{">Technician<", ">Edit<", ">Hide<", "JollyMec Logbook"} {
		if strings.Contains(body, unwanted) {
			t.Errorf("French journal should not contain %q", unwanted)
		}
	}
}

func TestStampShowsPastYearOnItsOwnLine(t *testing.T) {
	tp := &templater{lang: stove.French, loc: time.UTC}
	last := time.Date(time.Now().Year()-1, time.February, 3, 12, 0, 0, 0, time.UTC)
	if got := tp.month(last); got != "févr." {
		t.Errorf("month(%v) = %q, want the month alone", last, got)
	}
	if got := tp.year(last); got != last.Format("2006") {
		t.Errorf("year(%v) = %q", last, got)
	}
	now := time.Date(time.Now().Year(), time.March, 1, 0, 0, 0, 0, time.UTC)
	if got := tp.year(now); got != "" {
		t.Errorf("year of this year = %q, want empty", got)
	}
	tp.lang = stove.English
	if got := tp.month(now); got != "Mar" {
		t.Errorf("English month = %q, want Mar", got)
	}
}
