package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

func sloovere() PelletPurchase {
	return PelletPurchase{At: date(2023, time.August, 24), Title: "65 sacs", Supplier: "De Sloovere", Brand: "De Sloovere",
		Bags: 65, BagKg: 15, InvoiceNumber: "1001", TotalCents: 43875, Notes: "palette"}
}

func TestPelletPurchaseRoundTrip(t *testing.T) {
	s, ctx := openTest(t), context.Background()
	id, err := s.CreatePelletPurchase(ctx, sloovere())
	if err != nil {
		t.Fatal(err)
	}
	e, _ := s.Entry(ctx, id)
	if e.Type != TypePellets || e.CostCents == nil || *e.CostCents != 43875 || e.Source != "manual" {
		t.Fatalf("entry = %+v", e)
	}
	p, err := s.PelletPurchase(ctx, id)
	if err != nil || p.EntryID != id || p.Kg() != 975 || p.Notes != "palette" || !p.At.Equal(sloovere().At) {
		t.Fatalf("purchase = %+v, %v", p, err)
	}

	p.Bags, p.TotalCents, p.Title = 70, 50000, "70 sacs"
	if err := s.UpdatePelletPurchase(ctx, p); err != nil {
		t.Fatal(err)
	}
	e, _ = s.Entry(ctx, id)
	if got, _ := s.PelletPurchase(ctx, id); got.Bags != 70 || *e.CostCents != 50000 || e.Title != "70 sacs" {
		t.Fatalf("after update: %+v %+v", got, e)
	}
}

func TestPelletPurchaseOwnsTypeAndCost(t *testing.T) {
	s, ctx := openTest(t), context.Background()
	id, _ := s.CreatePelletPurchase(ctx, sloovere())
	e, _ := s.Entry(ctx, id)
	e.Type, e.CostCents = TypeNote, i64(1)
	if err := s.UpdateEntry(ctx, e); err != nil {
		t.Fatal(err)
	}
	if e, _ = s.Entry(ctx, id); e.Type != TypePellets || *e.CostCents != 43875 {
		t.Fatalf("entry = %+v", e)
	}
	if _, err := s.AddEntry(ctx, Entry{At: time.Now(), Type: TypePellets, Title: "x"}); err == nil {
		t.Error("pellets entry created without its purchase")
	}
	n, _ := s.AddEntry(ctx, Entry{At: time.Now(), Type: TypeNote, Title: "x"})
	if err := s.UpdateEntry(ctx, Entry{ID: n, At: time.Now(), Type: TypePellets, Title: "x"}); err == nil {
		t.Error("a note became a pellet purchase")
	}
}

func TestPelletPurchaseDuplicateInvoiceAndDelete(t *testing.T) {
	s, ctx := openTest(t), context.Background()
	id, _ := s.CreatePelletPurchase(ctx, sloovere())
	if _, err := s.CreatePelletPurchase(ctx, sloovere()); !errors.Is(err, ErrDuplicateInvoice) {
		t.Fatalf("err = %v, want ErrDuplicateInvoice", err)
	}
	if dup, ok, _ := s.PelletPurchaseByNumber(ctx, "De Sloovere", "1001"); !ok || dup != id {
		t.Fatalf("by number = %d %v", dup, ok)
	}
	other := sloovere()
	other.InvoiceNumber = ""
	for range 2 { // no number: nothing to compare
		if _, err := s.CreatePelletPurchase(ctx, other); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.DeleteEntry(ctx, id); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PelletPurchase(ctx, id); !errors.Is(err, ErrNotFound) {
		t.Errorf("deleted purchase: %v", err)
	}
	if ps, _ := s.PelletPurchases(ctx); len(ps) != 2 {
		t.Errorf("purchases = %d, want 2", len(ps))
	}
	if _, err := s.CreatePelletPurchase(ctx, sloovere()); err != nil {
		t.Errorf("the number is not free after deletion: %v", err)
	}
}

func TestPelletPurchaseRejectsBadValues(t *testing.T) {
	s, ctx := openTest(t), context.Background()
	for name, f := range map[string]func(*PelletPurchase){
		"bags":  func(p *PelletPurchase) { p.Bags = 0 },
		"bagkg": func(p *PelletPurchase) { p.BagKg = 0 },
		"total": func(p *PelletPurchase) { p.TotalCents = -1 },
	} {
		p := sloovere()
		f(&p)
		if _, err := s.CreatePelletPurchase(ctx, p); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	if es, _ := s.Entries(ctx, EntryFilter{}); len(es) != 0 {
		t.Errorf("%d entries left behind", len(es))
	}
}

func TestPelletCountsReplaceSameDay(t *testing.T) {
	s, ctx := openTest(t), context.Background()
	for _, c := range []PelletCount{{Day: "2026-12-20", Bags: 40, BagKg: 15}, {Day: "2026-12-10", Bags: 50, BagKg: 15}, {Day: "2026-12-10", Bags: 48, BagKg: 15}} {
		if err := s.SetPelletCount(ctx, c); err != nil {
			t.Fatal(err)
		}
	}
	cs, _ := s.PelletCounts(ctx)
	if len(cs) != 2 || cs[0].Day != "2026-12-10" || cs[0].Bags != 48 || cs[0].Kg() != 720 {
		t.Fatalf("counts = %+v", cs)
	}
	if err := s.DeletePelletCount(ctx, cs[0].ID); err != nil {
		t.Fatal(err)
	}
	if cs, _ = s.PelletCounts(ctx); len(cs) != 1 {
		t.Errorf("counts = %+v", cs)
	}
	if err := s.DeletePelletCount(ctx, 999); !errors.Is(err, ErrNotFound) {
		t.Errorf("err = %v", err)
	}
}

func TestCostsKeepPelletsApart(t *testing.T) {
	s, ctx := openTest(t), context.Background()
	if _, err := s.CreatePelletPurchase(ctx, sloovere()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddEntry(ctx, Entry{At: date(2023, 9, 1), Type: TypeRepair, Title: "x", CostCents: i64(1000)}); err != nil {
		t.Fatal(err)
	}
	r, err := s.Costs(ctx, time.Local)
	if err != nil {
		t.Fatal(err)
	}
	if r.Total != 44875 || r.PelletsCents != 43875 || len(r.PelletsByYear) != 1 || r.PelletsByYear[0] != (CostLine{"2023", 43875}) {
		t.Fatalf("report = %+v", r)
	}
}
