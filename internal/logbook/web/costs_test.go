package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/fabienpiette/jollymec-bridge/internal/logbook/store"
	"github.com/fabienpiette/jollymec-bridge/internal/stove"
)

func TestCostsPage(t *testing.T) {
	d := testDeps(t)
	d.Lang = stove.French
	ctx := context.Background()

	at := time.Date(2026, 3, 12, 10, 0, 0, 0, time.UTC)
	repair := int64(12000)
	if _, err := d.Store.AddEntry(ctx, store.Entry{
		At:        at,
		Type:      store.TypeRepair,
		Title:     "Réparation",
		Source:    "manual",
		CostCents: &repair,
	}); err != nil {
		t.Fatal(err)
	}

	partID, err := d.Store.AddPart(ctx, store.Part{Name: "Allumeur"})
	if err != nil {
		t.Fatal(err)
	}
	price := int64(3800)
	if _, err := d.Store.Install(ctx, store.Installation{
		PartID:      partID,
		InstalledAt: at.AddDate(0, 1, 0),
		PriceCents:  &price,
	}, false, ""); err != nil {
		t.Fatal(err)
	}

	handler := New(d)
	req := httptest.NewRequest("GET", "/costs", nil)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("GET /costs should return 200, got: %d (%s)", w.Code, w.Body.String())
	}
	body := w.Body.String()
	for _, want := range []string{"158,00 €", `role="img"`, `aria-label=`, "2026", "Allumeur", "Réparation"} {
		if !strings.Contains(body, want) {
			t.Errorf("costs page should contain %q, body:\n%s", want, body)
		}
	}
}

func TestCostsEmpty(t *testing.T) {
	d := testDeps(t)
	handler := New(d)

	req := httptest.NewRequest("GET", "/costs", nil)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("GET /costs should return 200, got: %d (%s)", w.Code, w.Body.String())
	}
	body := w.Body.String()
	if strings.Contains(body, "<svg") {
		t.Error("empty costs page must not contain an SVG chart")
	}
	if !strings.Contains(body, "No costs") {
		t.Errorf("empty costs page should show a friendly empty state, body:\n%s", body)
	}
}

func TestCostsPageShowsPurchaseAndShipping(t *testing.T) {
	d := testDeps(t)
	d.Lang = stove.French
	ctx := context.Background()
	if _, err := d.Store.CreatePurchase(ctx, store.NewPurchase{
		At: time.Date(2026, 10, 22, 0, 0, 0, 0, time.Local), Title: "FAC", Supplier: "S", Source: "import",
		ShippingCents: 1146, TotalCents: 6186,
		Lines: []store.NewPurchaseLine{{NewPart: &store.Part{Name: "Support droit"}, Quantity: 2, UnitCents: 2520}},
	}); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	New(d).ServeHTTP(w, httptest.NewRequest("GET", "/costs", nil))
	body := w.Body.String()
	for _, want := range []string{"Achat", "Livraison", "11,46 €", "50,40 €", "61,86 €"} {
		if !strings.Contains(body, want) {
			t.Errorf("costs page should contain %q", want)
		}
	}
}
