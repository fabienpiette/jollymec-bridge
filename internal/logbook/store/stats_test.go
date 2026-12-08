package store

import (
	"context"
	"testing"
	"time"
)

func TestDayStatsAccumulate(t *testing.T) {
	s, ctx := openTest(t), context.Background()
	if d, err := s.DayStat(ctx, "2026-01-01"); err != nil || d != (DayStat{}) {
		t.Fatalf("absent = %+v, %v", d, err)
	}
	for i := 0; i < 2; i++ {
		if err := s.AddDayStats(ctx, "2026-01-01", 1.5, 2); err != nil {
			t.Fatal(err)
		}
	}
	d, err := s.DayStat(ctx, "2026-01-01")
	if err != nil || d.Day != "2026-01-01" || d.BurnHours != 3 || d.Kg != 4 {
		t.Fatalf("got %+v, %v", d, err)
	}
}

func TestHeatingDaysSince(t *testing.T) {
	s, ctx := openTest(t), context.Background()
	loc := time.FixedZone("x", 3600)
	for day, h := range map[string]float64{
		"2026-03-01": 5, "2026-03-02": 0.5, "2026-03-03": 1, "2026-03-04": 8,
	} {
		if err := s.AddDayStats(ctx, day, h, 0); err != nil {
			t.Fatal(err)
		}
	}
	since := time.Date(2026, 3, 1, 12, 0, 0, 0, loc)
	n, err := s.HeatingDaysSince(ctx, since, loc)
	if err != nil || n != 2 {
		t.Fatalf("got %d, %v; want 2", n, err)
	}
}

func TestCostsTotals(t *testing.T) {
	s, ctx := openTest(t), context.Background()
	c := func(v int64) *int64 { return &v }
	at := time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC)
	if _, err := s.AddEntry(ctx, Entry{At: at, Type: TypeRepair, Source: "manual", Title: "fix", CostCents: c(12000)}); err != nil {
		t.Fatal(err)
	}
	id, err := s.AddEntry(ctx, Entry{At: at, Type: TypeRepair, Source: "manual", Title: "fix", CostCents: c(5000)})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteEntry(ctx, id); err != nil {
		t.Fatal(err)
	}
	pid, err := s.AddPart(ctx, Part{Name: "Igniter"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Install(ctx, Installation{PartID: pid, InstalledAt: at, PriceCents: c(3800)}, false, ""); err != nil {
		t.Fatal(err)
	}
	r, err := s.Costs(ctx, time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	if r.Total != 15800 {
		t.Fatalf("total %d", r.Total)
	}
	if len(r.ByPart) != 1 || r.ByPart[0] != (CostLine{"Igniter", 3800}) {
		t.Fatalf("ByPart %+v", r.ByPart)
	}
	if len(r.ByType) != 1 || r.ByType[0] != (CostLine{"repair", 12000}) {
		t.Fatalf("ByType %+v", r.ByType)
	}
	if len(r.ByYear) != 1 || r.ByYear[0] != (CostLine{"2026", 15800}) {
		t.Fatalf("ByYear %+v", r.ByYear)
	}
}

func costLine(lines []CostLine, key string) int64 {
	for _, l := range lines {
		if l.Key == key {
			return l.Cents
		}
	}
	return -1
}

func TestCostsCountPurchaseOnceWhenInstalledFromStock(t *testing.T) {
	s, ctx := openTest(t), context.Background()
	_, err := s.CreatePurchase(ctx, NewPurchase{At: date(2026, 10, 22), Title: "FAC/2026/13919", Supplier: "S", InvoiceNumber: "FAC/2026/13919",
		Source: "import", ShippingCents: 1146, TotalCents: 6186,
		Lines: []NewPurchaseLine{
			{NewPart: &Part{Name: "Support droit", Reference: "G/602986"}, Quantity: 1, UnitCents: 2520},
			{NewPart: &Part{Name: "Support gauche", Reference: "G/602950"}, Quantity: 1, UnitCents: 2520},
		}})
	if err != nil {
		t.Fatal(err)
	}
	installFromStock(t, s, partByRef(t, s, "G/602986").ID)
	r, err := s.Costs(ctx, time.Local)
	if err != nil {
		t.Fatal(err)
	}
	if r.Total != 6186 {
		t.Fatalf("total = %d, want 6186 (counted once)", r.Total)
	}
	if got := costLine(r.ByType, "purchase"); got != 6186 {
		t.Fatalf("by type purchase = %d", got)
	}
	if got := costLine(r.ByPart, "Support droit"); got != 2520 {
		t.Fatalf("by part = %d (%+v)", got, r.ByPart)
	}
	if got := costLine(r.ByYear, "2026"); got != 6186 {
		t.Fatalf("by year = %d", got)
	}
	if r.ShippingCents != 1146 {
		t.Fatalf("shipping = %d", r.ShippingCents)
	}
}

func TestCostsStillCountManualInstallations(t *testing.T) {
	s, ctx := openTest(t), context.Background()
	pid, _ := s.AddPart(ctx, Part{Name: "Joint"})
	if _, err := s.Install(ctx, Installation{PartID: pid, InstalledAt: date(2026, 2, 1), PriceCents: i64(1500)}, true, ""); err != nil {
		t.Fatal(err)
	}
	r, _ := s.Costs(ctx, time.Local)
	if r.Total != 1500 || costLine(r.ByPart, "Joint") != 1500 || r.ShippingCents != 0 {
		t.Fatalf("report = %+v", r)
	}
}
