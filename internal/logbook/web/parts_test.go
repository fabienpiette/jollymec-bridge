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

// postForm sends an URL-encoded same-origin POST through handler.
func postForm(handler http.Handler, path string, values url.Values) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", path, strings.NewReader(values.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	return w
}

func TestPartsListShowsAge(t *testing.T) {
	d := testDeps(t)
	ctx := context.Background()

	partID, err := d.Store.AddPart(ctx, store.Part{Name: "Igniter", Reference: "IGN-1"})
	if err != nil {
		t.Fatal(err)
	}
	installed := time.Now().UTC().Add(-48 * time.Hour)
	if _, err := d.Store.Install(ctx, store.Installation{
		PartID:         partID,
		InstalledAt:    installed,
		InstalledHours: 100,
	}, false, ""); err != nil {
		t.Fatal(err)
	}
	d.Hours = func() (*float64, string) { h := 160.0; return &h, "bridge" }

	req := httptest.NewRequest("GET", "/parts", nil)
	w := httptest.NewRecorder()
	New(d).ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("GET /parts = %d (%s)", w.Code, w.Body.String())
	}
	body := w.Body.String()
	for _, want := range []string{"Igniter", "IGN-1", "In place since", "2 days", "60 h"} {
		if !strings.Contains(body, want) {
			t.Errorf("parts list missing %q:\n%s", want, body)
		}
	}
}

func TestPartPageLifespans(t *testing.T) {
	d := testDeps(t)
	ctx := context.Background()

	partID, err := d.Store.AddPart(ctx, store.Part{Name: "Igniter"})
	if err != nil {
		t.Fatal(err)
	}
	t1 := time.Date(2024, 10, 2, 0, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 11, 14, 0, 0, 0, 0, time.UTC)
	if _, err := d.Store.Install(ctx, store.Installation{
		PartID: partID, InstalledAt: t1, InstalledHours: 100,
	}, false, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Store.Install(ctx, store.Installation{
		PartID: partID, InstalledAt: t2, InstalledHours: 1440,
	}, true, "worn"); err != nil {
		t.Fatal(err)
	}
	d.Hours = func() (*float64, string) { h := 1500.0; return &h, "bridge" }

	req := httptest.NewRequest("GET", "/parts/"+strconv.FormatInt(partID, 10), nil)
	w := httptest.NewRecorder()
	New(d).ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("GET part page = %d (%s)", w.Code, w.Body.String())
	}
	body := w.Body.String()
	if !strings.Contains(body, "1340 h") {
		t.Errorf("part page should show the removed piece's 1340 h lifespan:\n%s", body)
	}
	if !strings.Contains(body, "Average lifespan of removed pieces") {
		t.Errorf("part page should show the average lifespan section:\n%s", body)
	}
	if !strings.Contains(body, "60 h") {
		t.Errorf("part page should show the current piece's age (60 h):\n%s", body)
	}
}

func TestInstallReplacesAndLogs(t *testing.T) {
	d := testDeps(t)
	ctx := context.Background()

	partID, err := d.Store.AddPart(ctx, store.Part{Name: "Igniter"})
	if err != nil {
		t.Fatal(err)
	}
	oldAt := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	if _, err := d.Store.Install(ctx, store.Installation{
		PartID: partID, InstalledAt: oldAt, InstalledHours: 100,
	}, false, ""); err != nil {
		t.Fatal(err)
	}

	w := postForm(New(d), "/parts/"+strconv.FormatInt(partID, 10)+"/install", url.Values{
		"installed_at":    {"2026-06-01T12:00"},
		"installed_hours": {"1440"},
		"price":           {"38,00"},
		"supplier":        {"Stove Shop"},
		"notes":           {"new igniter"},
		"replace_current": {"on"},
	})
	if w.Code != http.StatusSeeOther {
		t.Fatalf("POST install = %d (%s)", w.Code, w.Body.String())
	}
	if loc := w.Header().Get("Location"); loc != "/parts/"+strconv.FormatInt(partID, 10) {
		t.Errorf("redirect = %q", loc)
	}

	cur, err := d.Store.CurrentInstallation(ctx, partID)
	if err != nil || cur == nil {
		t.Fatalf("current installation = %+v, %v", cur, err)
	}
	if cur.InstalledHours != 1440 || cur.PriceCents == nil || *cur.PriceCents != 3800 || cur.Supplier != "Stove Shop" {
		t.Errorf("new installation = %+v", cur)
	}
	if cur.InstallEntryID == nil {
		t.Fatal("install entry id not set")
	}

	installations, err := d.Store.Installations(ctx, partID)
	if err != nil {
		t.Fatal(err)
	}
	if len(installations) != 2 {
		t.Fatalf("installations = %d, want 2", len(installations))
	}
	old := installations[1]
	if old.ID == cur.ID || old.RemovedAt == nil || *old.RemovedHours != 1440 {
		t.Errorf("old installation not closed: %+v", old)
	}

	entry, err := d.Store.Entry(ctx, *cur.InstallEntryID)
	if err != nil {
		t.Fatal(err)
	}
	if entry.Type != store.TypeRepair || !strings.Contains(entry.Title, "Igniter") || !strings.Contains(entry.Title, "installed") {
		t.Errorf("install entry = %+v", entry)
	}
}

func TestPartsPagesRender(t *testing.T) {
	d := testDeps(t)
	ctx := context.Background()

	partID, err := d.Store.AddPart(ctx, store.Part{Name: "Door gasket"})
	if err != nil {
		t.Fatal(err)
	}
	partIDStr := strconv.FormatInt(partID, 10)

	for _, path := range []string{"/parts", "/parts/new", "/parts/" + partIDStr, "/parts/" + partIDStr + "/edit", "/parts/" + partIDStr + "/install"} {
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
