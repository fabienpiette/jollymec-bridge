package web

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/fabienpiette/jollymec-bridge/internal/logbook/store"
	"github.com/fabienpiette/jollymec-bridge/internal/stove"
)

func TestDuplicateEntryPrefillsNewForm(t *testing.T) {
	d := testDeps(t)
	d.Lang = stove.French
	ctx := context.Background()
	task := addDaysTask(t, d, "Nettoyage vitre", 30)
	part, _ := d.Store.AddPart(ctx, store.Part{Name: "Joint"})
	cost := int64(1250)
	id, err := d.Store.AddEntry(ctx, store.Entry{At: time.Date(2025, 3, 2, 9, 30, 0, 0, d.Loc), Type: store.TypeCleaning,
		Title: "Vitre & joint", Notes: "Produit \"spécial\"", CostCents: &cost, Source: "manual"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Store.MarkDone(ctx, task.ID, store.Entry{ID: id}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Store.Install(ctx, store.Installation{PartID: part, InstalledAt: time.Date(2025, 3, 2, 9, 30, 0, 0, d.Loc), InstallEntryID: &id}, true, ""); err != nil {
		t.Fatal(err)
	}

	code, body := getBody(t, New(d), "/entries/new?from="+itoa(id))
	if code != http.StatusOK {
		t.Fatalf("GET = %d", code)
	}
	for name, want := range map[string]string{"title": "Vitre &amp; joint", "cost": "12,50", "type": "cleaning", "part_id": ""} {
		if got, _ := inputValue(body, name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	if !strings.Contains(body, "Produit &#34;spécial&#34;</textarea>") {
		t.Error("notes not copied")
	}
	if !strings.Contains(body, `name="task_`+itoa(task.ID)+`" checked`) {
		t.Error("completed task not ticked")
	}
	if at, _ := inputValue(body, "at"); strings.HasPrefix(at, "2025-03-02") {
		t.Errorf("date copied (%s), want now", at)
	}
	if !strings.Contains(body, `action="/entries"`) {
		t.Error("the copy must post a new entry")
	}
}

func TestDuplicateButtonOnlyForManualEntries(t *testing.T) {
	d := testDeps(t)
	ctx := context.Background()
	h := New(d)
	manual, _ := d.Store.AddEntry(ctx, store.Entry{At: time.Now(), Type: store.TypeNote, Title: "x", Source: "manual"})
	auto, _ := d.Store.AddEntry(ctx, store.Entry{At: time.Now(), Type: store.TypeAlarm, Title: "A01", Source: "auto"})
	purchase, err := d.Store.CreatePurchase(ctx, store.NewPurchase{At: time.Now(), Title: "Achat", Supplier: "S", Source: "manual",
		Lines: []store.NewPurchaseLine{{NewPart: &store.Part{Name: "Vis"}, Quantity: 1, UnitCents: 100}}})
	if err != nil {
		t.Fatal(err)
	}
	link := func(id int64) string { return `href="/entries/new?from=` + itoa(id) + `"` }
	if _, body := getBody(t, h, "/entries/"+itoa(manual)); !strings.Contains(body, link(manual)) {
		t.Error("no duplicate button on a manual entry")
	}
	for _, id := range []int64{auto, purchase} {
		if _, body := getBody(t, h, "/entries/"+itoa(id)); strings.Contains(body, link(id)) {
			t.Errorf("duplicate offered on entry %d", id)
		}
		if code, _ := getBody(t, h, "/entries/new?from="+itoa(id)); code != http.StatusBadRequest {
			t.Errorf("duplicating entry %d = %d, want 400", id, code)
		}
	}
	if code, _ := getBody(t, h, "/entries/new?from=99999"); code != http.StatusNotFound {
		t.Errorf("unknown entry = %d, want 404", code)
	}
}
