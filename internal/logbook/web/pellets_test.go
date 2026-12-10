package web

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/fabienpiette/jollymec-bridge/internal/logbook/store"
	"github.com/fabienpiette/jollymec-bridge/internal/stove"
)

func pelletFields() map[string]string {
	return map[string]string{"date": "2023-08-24", "supplier": "De Sloovere", "brand": "De Sloovere", "bags": "65",
		"bag_kg": "15", "total": "438,75", "number": "1001", "notes": "palette"}
}

func postPellets(t *testing.T, h http.Handler, path string, fields map[string]string, files map[string][]byte) (int, string, string) {
	t.Helper()
	req := newMultipartRequest("POST", path, fields, files)
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	w := httptestRecorder(h, req)
	return w.Code, w.Header().Get("Location"), w.Body.String()
}

func pelletPurchases(t *testing.T, d Deps) []store.PelletPurchase {
	t.Helper()
	ps, err := d.Store.PelletPurchases(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return ps
}

func TestPelletPurchaseWithInvoice(t *testing.T) {
	d := frDeps(t)
	h := New(d)
	code, loc, body := postPellets(t, h, "/pellets/purchases", pelletFields(), map[string][]byte{"file": readFixture(t, "minimal.pdf")})
	if code != http.StatusSeeOther {
		t.Fatalf("POST = %d %s", code, body)
	}
	ps := pelletPurchases(t, d)
	if len(ps) != 1 || ps[0].Kg() != 975 || ps[0].TotalCents != 43875 || ps[0].At.In(d.Loc).Format(time.DateOnly) != "2023-08-24" {
		t.Fatalf("purchases = %+v", ps)
	}
	if loc != "/entries/"+itoa(ps[0].EntryID) {
		t.Errorf("redirect to %q", loc)
	}
	if atts, _ := d.Store.Attachments(context.Background(), "entry", ps[0].EntryID); len(atts) != 1 {
		t.Errorf("attachments = %+v", atts)
	}
	_, body = getBody(t, h, loc)
	for _, want := range []string{"65 sacs de pellets", "Achat de pellets", "975 kg", "0,45 €", "6,75 €", "1001", "/entries/" + itoa(ps[0].EntryID) + "/pellets/edit"} {
		if !strings.Contains(body, want) {
			t.Errorf("entry page lacks %q", want)
		}
	}
	if strings.Contains(body, "/entries/new?from=") {
		t.Error("a pellet purchase offers to be duplicated")
	}
}

func TestPelletPurchaseFormStartsFromTheLastOne(t *testing.T) {
	d := frDeps(t)
	h := New(d)
	_, body := getBody(t, h, "/pellets/purchases/new")
	if v, _ := inputValue(body, "bag_kg"); v != "15" {
		t.Errorf("default bag = %q", v)
	}
	f := pelletFields()
	f["bag_kg"] = "12,5"
	postPellets(t, h, "/pellets/purchases", f, nil)
	_, body = getBody(t, h, "/pellets/purchases/new")
	for name, want := range map[string]string{"supplier": "De Sloovere", "brand": "De Sloovere", "bag_kg": "12,5", "bags": "", "total": "", "number": ""} {
		if v, _ := inputValue(body, name); v != want {
			t.Errorf("%s = %q, want %q", name, v, want)
		}
	}
}

func TestPelletPurchaseRejectsBadInput(t *testing.T) {
	d := frDeps(t)
	h := New(d)
	tomorrow := time.Now().In(d.Loc).AddDate(0, 0, 1).Format(time.DateOnly)
	for name, bad := range map[string]string{"date": tomorrow, "bags": "0", "bag_kg": "abc", "total": ""} {
		f := pelletFields()
		f[name] = bad
		code, _, body := postPellets(t, h, "/pellets/purchases", f, nil)
		if code != http.StatusUnprocessableEntity || !strings.Contains(body, `class="error"`) {
			t.Errorf("%s=%q: %d", name, bad, code)
		}
		if v, _ := inputValue(body, "supplier"); v != "De Sloovere" {
			t.Errorf("%s: typed values lost", name)
		}
	}
	// A refused file saves nothing: the owner fixes the form and sends it again.
	code, _, _ := postPellets(t, h, "/pellets/purchases", pelletFields(), map[string][]byte{"file": []byte("#!/bin/sh\n")})
	if code != http.StatusUnprocessableEntity {
		t.Errorf("bad file = %d", code)
	}
	if ps := pelletPurchases(t, d); len(ps) != 0 {
		t.Errorf("saved anyway: %+v", ps)
	}
	if code, _, _ := postPellets(t, h, "/pellets/purchases", pelletFields(), nil); code != http.StatusSeeOther {
		t.Errorf("after fixing the file = %d", code)
	}
}

func TestPelletPurchaseSavedOnce(t *testing.T) {
	d := frDeps(t)
	h := New(d)
	f := pelletFields()
	f["number"] = ""
	_, body := getBody(t, h, "/pellets/purchases/new")
	f["nonce"], _ = inputValue(body, "nonce")
	_, a, _ := postPellets(t, h, "/pellets/purchases", f, nil)
	_, b, _ := postPellets(t, h, "/pellets/purchases", f, nil)
	if a == "" || a != b || len(pelletPurchases(t, d)) != 1 {
		t.Errorf("double submit: %q %q, %d purchases", a, b, len(pelletPurchases(t, d)))
	}
	postPellets(t, h, "/pellets/purchases", pelletFields(), nil)
	code, _, body := postPellets(t, h, "/pellets/purchases", pelletFields(), nil)
	if code != http.StatusConflict || !strings.Contains(body, "déjà") {
		t.Errorf("same invoice number = %d", code)
	}
}

func TestPelletPurchaseEdit(t *testing.T) {
	d := frDeps(t)
	h := New(d)
	postPellets(t, h, "/pellets/purchases", pelletFields(), nil)
	id := pelletPurchases(t, d)[0].EntryID
	w := httptestRecorder(h, mustGet("/entries/"+itoa(id)+"/edit"))
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/entries/"+itoa(id)+"/pellets/edit" {
		t.Errorf("general edit = %d %q", w.Code, w.Header().Get("Location"))
	}
	_, body := getBody(t, h, "/entries/"+itoa(id)+"/pellets/edit")
	if v, _ := inputValue(body, "bags"); v != "65" {
		t.Fatalf("bags = %q", v)
	}
	f := pelletFields()
	f["bags"], f["total"] = "70", "500"
	if code, _, body := postPellets(t, h, "/entries/"+itoa(id)+"/pellets", f, nil); code != http.StatusSeeOther {
		t.Fatalf("update = %d %s", code, body)
	}
	p := pelletPurchases(t, d)[0]
	if p.Bags != 70 || p.TotalCents != 50000 || !strings.HasPrefix(p.Title, "70 sacs") {
		t.Errorf("purchase = %+v", p)
	}
	note, _ := d.Store.AddEntry(context.Background(), store.Entry{At: time.Now(), Type: store.TypeNote, Title: "x"})
	if code, _ := getBody(t, h, "/entries/"+itoa(note)+"/pellets/edit"); code != http.StatusNotFound {
		t.Errorf("edit pellets of a note = %d", code)
	}
}

func mustGet(path string) *http.Request {
	r, err := http.NewRequest("GET", path, nil)
	if err != nil {
		panic(err)
	}
	return r
}

func TestPelletCounts(t *testing.T) {
	d := frDeps(t)
	ctx := context.Background()
	h := New(d)
	today := time.Now().In(d.Loc)
	day := func(n int) string { return today.AddDate(0, 0, n).Format(time.DateOnly) }
	for _, v := range []url.Values{
		{"day": {day(1)}, "bags": {"10"}, "bag_kg": {"15"}},
		{"day": {day(0)}, "bags": {"-1"}, "bag_kg": {"15"}},
		{"day": {day(0)}, "bags": {""}, "bag_kg": {"15"}},
		{"day": {"x"}, "bags": {"10"}, "bag_kg": {"15"}},
	} {
		if w := postForm(h, "/pellets/counts", v); w.Code != http.StatusUnprocessableEntity {
			t.Errorf("%v = %d", v, w.Code)
		}
	}
	for _, bags := range []string{"12", "0"} { // an empty shed is a count too
		if w := postForm(h, "/pellets/counts", url.Values{"day": {day(0)}, "bags": {bags}, "bag_kg": {"15"}}); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/pellets" {
			t.Fatalf("count = %d", w.Code)
		}
	}
	cs, _ := d.Store.PelletCounts(ctx)
	if len(cs) != 1 || cs[0].Bags != 0 {
		t.Fatalf("counts = %+v", cs)
	}
	if w := postForm(h, "/pellets/counts/"+itoa(cs[0].ID)+"/delete", nil); w.Code != http.StatusSeeOther {
		t.Errorf("delete = %d", w.Code)
	}
	if cs, _ = d.Store.PelletCounts(ctx); len(cs) != 0 {
		t.Errorf("counts = %+v", cs)
	}
}

func TestPelletsPage(t *testing.T) {
	d := frDeps(t)
	ctx := context.Background()
	h := New(d)
	code, body := getBody(t, h, "/pellets")
	if code != http.StatusOK || !strings.Contains(body, `href="/pellets/purchases/new"`) || !strings.Contains(body, `href="/pellets/count"`) {
		t.Fatalf("empty page = %d", code)
	}
	if strings.Contains(body, "<svg class=\"fuel-chart") {
		t.Error("chart without data")
	}

	today := time.Now().In(d.Loc)
	for n := 20; n >= 0; n-- {
		if err := d.Store.AddDayStats(ctx, today.AddDate(0, 0, -n).Format(time.DateOnly), 10, 10); err != nil {
			t.Fatal(err)
		}
	}
	if err := d.Store.SetPelletCount(ctx, store.PelletCount{Day: today.AddDate(0, 0, -15).Format(time.DateOnly), Bags: 40, BagKg: 15}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Store.CreatePelletPurchase(ctx, store.PelletPurchase{At: today.AddDate(0, 0, -30), Title: "x", Bags: 65, BagKg: 15, TotalCents: 43875}); err != nil {
		t.Fatal(err)
	}
	_, body = getBody(t, h, "/pellets")
	// 600 kg − 15 days × 10 kg = 450 kg = 30 bags = 45 days; 10 kg × 0,45 €.
	for _, want := range []string{"30 sacs", "45 jours", "10 kg", "4,50 €", `class="fuel-chart`, `aria-current="page">Pellets<`, "/pellets/counts/"} {
		if !strings.Contains(body, want) {
			t.Errorf("page lacks %q", want)
		}
	}
	if strings.Contains(body, "style=") {
		t.Error("inline style breaks the CSP")
	}
}

func TestPelletsPageShowsMonthlyCost(t *testing.T) {
	d := frDeps(t)
	ctx := context.Background()
	_ = d.Store.AddDayStats(ctx, "2026-10-05", 10, 12)
	_ = d.Store.AddDayStats(ctx, "2026-10-06", 10, 8)
	_, _ = d.Store.CreatePelletPurchase(ctx, store.PelletPurchase{At: time.Date(2026, 9, 1, 12, 0, 0, 0, d.Loc), Title: "x", Bags: 10, BagKg: 15, TotalCents: 7500})
	_, body := getBody(t, New(d), "/pellets")
	row := body[strings.Index(body, "<td>oct. 2026</td>"):]
	row = row[:strings.Index(row, "</tr>")]
	if !strings.Contains(row, "20 kg") || !strings.Contains(row, "10,00 €") {
		t.Errorf("month row = %s", row)
	}
}

func TestPelletsPageReportsCorrection(t *testing.T) {
	d := frDeps(t)
	ctx := context.Background()
	today := time.Now().In(d.Loc)
	day := func(n int) string { return today.AddDate(0, 0, -n).Format(time.DateOnly) }
	for n := 30; n >= 0; n-- {
		_ = d.Store.AddDayStats(ctx, day(n), 10, 10)
	}
	_ = d.Store.SetPelletCount(ctx, store.PelletCount{Day: day(25), Bags: 40, BagKg: 15})
	_ = d.Store.SetPelletCount(ctx, store.PelletCount{Day: day(5), Bags: 24, BagKg: 15})
	_, body := getBody(t, New(d), "/pellets")
	if !strings.Contains(body, "1,20") {
		t.Error("correction not shown")
	}
	_ = d.Store.SetPelletCount(ctx, store.PelletCount{Day: day(2), Bags: 60, BagKg: 15})
	if _, body = getBody(t, New(d), "/pellets"); !strings.Contains(body, "notice-warn") {
		t.Error("a count above the stock is not flagged")
	}
}

func TestCostsShowPelletsApart(t *testing.T) {
	d := frDeps(t)
	ctx := context.Background()
	h := New(d)
	cost := int64(21599)
	_, _ = d.Store.AddEntry(ctx, store.Entry{At: time.Date(2023, 9, 1, 12, 0, 0, 0, d.Loc), Type: store.TypeTechnician, Title: "x", CostCents: &cost})
	_, body := getBody(t, h, "/costs")
	if strings.Contains(body, "Entretien et pièces") {
		t.Error("split shown without any pellets")
	}
	postPellets(t, h, "/pellets/purchases", pelletFields(), nil)
	_, body = getBody(t, h, "/costs")
	for _, want := range []string{"654,74 €", "215,99 €", "438,75 €", "Entretien et pièces", "Pellets"} {
		if !strings.Contains(body, want) {
			t.Errorf("costs page lacks %q", want)
		}
	}
	// The yearly chart follows the upkeep only.
	chart := body[strings.Index(body, "<svg"):strings.Index(body, "</svg>")]
	if !strings.Contains(chart, "215,99") || strings.Contains(chart, "654,74") {
		t.Error("the chart mixes pellets and upkeep")
	}
}

func TestJournalFiltersPelletPurchases(t *testing.T) {
	d := testDeps(t)
	d.Lang = stove.French
	h := New(d)
	postPellets(t, h, "/pellets/purchases", pelletFields(), nil)
	_, _ = d.Store.AddEntry(context.Background(), store.Entry{At: time.Now(), Type: store.TypeNote, Title: "Autre chose"})
	if _, body := getBody(t, h, "/entries?type=pellets"); !strings.Contains(body, "65 sacs") || strings.Contains(body, "Autre chose") {
		t.Error("filter by pellets")
	}
	if _, body := getBody(t, h, "/"); !strings.Contains(body, `value="pellets"`) {
		t.Error("no pellets option in the filter")
	}
}
