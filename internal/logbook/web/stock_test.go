package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/fabienpiette/jollymec-bridge/internal/logbook/store"
	"github.com/fabienpiette/jollymec-bridge/internal/stove"
)

func frDeps(t *testing.T) Deps {
	d := testDeps(t)
	d.Lang = stove.French
	return d
}

// buy records a purchase of one unit of part on day at unit cents.
func buy(t *testing.T, s *store.Store, part int64, day time.Time, unit int64) int64 {
	t.Helper()
	id, err := s.CreatePurchase(context.Background(), store.NewPurchase{At: day, Title: "achat", Supplier: "S", Source: "manual",
		TotalCents: unit, Lines: []store.NewPurchaseLine{{PartID: &part, Quantity: 1, UnitCents: unit}}})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestPartsListShowsStock(t *testing.T) {
	d := frDeps(t)
	ctx := context.Background()
	bought, _ := d.Store.AddPart(ctx, store.Part{Name: "Support droit"})
	d.Store.AddPart(ctx, store.Part{Name: "Jamais acheté"})
	buy(t, d.Store, bought, time.Date(2026, 10, 22, 0, 0, 0, 0, time.UTC), 2520)
	_, body := getBody(t, New(d), "/parts")
	card := func(name string) string {
		i := strings.Index(body, name)
		if i < 0 {
			t.Fatalf("no %s", name)
		}
		return body[i : i+strings.Index(body[i:], "</li>")]
	}
	if !strings.Contains(card("Support droit"), "1 en stock") {
		t.Errorf("bought part row lacks stock: %s", card("Support droit"))
	}
	if strings.Contains(card("Jamais acheté"), "en stock") {
		t.Error("never-bought part shows a stock")
	}
}

func TestPartPageShowsPurchaseHistory(t *testing.T) {
	d := frDeps(t)
	part, _ := d.Store.AddPart(context.Background(), store.Part{Name: "Support droit"})
	entry := buy(t, d.Store, part, time.Date(2026, 10, 22, 0, 0, 0, 0, time.UTC), 2520)
	_, body := getBody(t, New(d), "/parts/"+itoa(part))
	for _, want := range []string{"1 en stock", "25,20 €", `href="/entries/` + itoa(entry) + `"`, "22 oct."} {
		if !strings.Contains(body, want) {
			t.Errorf("part page lacks %q", want)
		}
	}
}

func TestInstallFromStockUsesOldestLineAndPrice(t *testing.T) {
	d := frDeps(t)
	ctx := context.Background()
	part, _ := d.Store.AddPart(ctx, store.Part{Name: "Vermiculite", UsualPriceCents: i64p(9900)})
	buy(t, d.Store, part, time.Date(2026, 10, 22, 0, 0, 0, 0, time.UTC), 7500)
	buy(t, d.Store, part, time.Date(2025, 7, 3, 0, 0, 0, 0, time.UTC), 7200)
	h := New(d)
	_, body := getBody(t, h, "/parts/"+itoa(part)+"/install")
	if !strings.Contains(body, "Pris du stock (achat du 3 juil. 2025)") {
		t.Errorf("install form lacks the stock line: %s", body)
	}
	if v, _ := inputValue(body, "price"); v != "72,00" {
		t.Errorf("price = %q", v)
	}
	w := postForm(h, "/parts/"+itoa(part)+"/install", url.Values{"installed_at": {"2026-11-01T10:00"}, "price": {"72,00"},
		"from_stock": {"on"}, "replace_current": {"on"}})
	if w.Code != http.StatusSeeOther {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	cur, _ := d.Store.CurrentInstallation(ctx, part)
	lines, _ := d.Store.PurchaseLinesOfPart(ctx, part)
	old := lines[len(lines)-1] // newest first
	if cur == nil || cur.PurchaseLineID == nil || *cur.PurchaseLineID != old.ID || *cur.PriceCents != 7200 {
		t.Fatalf("installation = %+v (2025 line %d)", cur, old.ID)
	}
	rep, _ := d.Store.Costs(ctx, time.UTC)
	if rep.Total != 7500+7200 {
		t.Fatalf("costs total = %d (installation counted twice?)", rep.Total)
	}
}

func TestInstallWithoutStockIsManual(t *testing.T) {
	d := frDeps(t)
	ctx := context.Background()
	part, _ := d.Store.AddPart(ctx, store.Part{Name: "Joint"})
	h := New(d)
	_, body := getBody(t, h, "/parts/"+itoa(part)+"/install")
	if strings.Contains(body, "from_stock") {
		t.Error("from-stock offered without stock")
	}
	w := postForm(h, "/parts/"+itoa(part)+"/install", url.Values{"installed_at": {"2026-11-01T10:00"}, "price": {"15,00"},
		"from_stock": {"on"}, "replace_current": {"on"}})
	if w.Code != http.StatusSeeOther {
		t.Fatalf("status %d", w.Code)
	}
	cur, _ := d.Store.CurrentInstallation(ctx, part)
	if cur == nil || cur.PurchaseLineID != nil || *cur.PriceCents != 1500 {
		t.Fatalf("installation = %+v", cur)
	}
	if rep, _ := d.Store.Costs(ctx, time.UTC); rep.Total != 1500 {
		t.Fatalf("costs = %d", rep.Total)
	}
}

func TestInstallUncheckedFromStockIsManual(t *testing.T) {
	d := frDeps(t)
	ctx := context.Background()
	part, _ := d.Store.AddPart(ctx, store.Part{Name: "Joint"})
	buy(t, d.Store, part, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), 1000)
	postForm(New(d), "/parts/"+itoa(part)+"/install", url.Values{"installed_at": {"2026-11-01T10:00"}, "price": {"15,00"}})
	if n, _ := d.Store.Stock(ctx, part); n != 1 {
		t.Fatalf("stock = %d, want untouched", n)
	}
}

func TestEntryFormInstallsFromStock(t *testing.T) {
	d := frDeps(t)
	ctx := context.Background()
	part, _ := d.Store.AddPart(ctx, store.Part{Name: "Joint de porte", Reference: "JP"})
	buy(t, d.Store, part, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), 1800)
	h := New(d)
	_, body := getBody(t, h, "/entries/new")
	if !strings.Contains(body, "Joint de porte (JP) — 1 en stock") {
		t.Errorf("part select lacks stock: %s", body)
	}
	req := newMultipartRequest("POST", "/entries", map[string]string{"at": "2026-11-02T10:00", "type": "repair", "title": "Joint",
		"part_id": itoa(part), "part_price": "", "from_stock": "on", "replace_current": "on"}, nil)
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	w := httptestRecorder(h, req)
	if w.Code >= 400 {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	cur, _ := d.Store.CurrentInstallation(ctx, part)
	if cur == nil || cur.PurchaseLineID == nil || *cur.PriceCents != 1800 {
		t.Fatalf("installation = %+v", cur)
	}
	if n, _ := d.Store.Stock(ctx, part); n != 0 {
		t.Fatalf("stock = %d", n)
	}
}

func TestTaskPageShowsStock(t *testing.T) {
	d := frDeps(t)
	ctx := context.Background()
	part, _ := d.Store.AddPart(ctx, store.Part{Name: "Joint de porte"})
	tid, err := d.Store.AddTask(ctx, store.Task{Name: "Changer le joint", EveryDays: intp(365), PartID: &part, WarnRatio: 0.1, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	h := New(d)
	if _, body := getBody(t, h, "/tasks/"+itoa(tid)); !strings.Contains(body, "Aucun en stock : à commander") {
		t.Errorf("no-stock line missing")
	}
	buy(t, d.Store, part, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), 1800)
	if _, body := getBody(t, h, "/tasks/"+itoa(tid)); !strings.Contains(body, "1 en stock") {
		t.Errorf("stock line missing")
	}
}

func i64p(v int64) *int64 { return &v }
func intp(v int) *int     { return &v }

func httptestRecorder(h http.Handler, req *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}
