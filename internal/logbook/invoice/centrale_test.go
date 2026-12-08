package invoice

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"
)

func fixture(t *testing.T, name string) []string {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimRight(string(b), "\n"), "\n")
}

func day(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, time.Local) }

func TestParseCentrale2025(t *testing.T) {
	inv, err := ParseCentrale(fixture(t, "fac-2025-08560.tokens"))
	if err != nil {
		t.Fatal(err)
	}
	if inv.Supplier != SupplierCentrale || inv.Number != "FAC/2025/08560" || inv.OrderRef != "000239886" {
		t.Fatalf("header = %q %q %q", inv.Supplier, inv.Number, inv.OrderRef)
	}
	if !inv.Date.Equal(day(2025, time.July, 3)) {
		t.Fatalf("date = %v", inv.Date)
	}
	if len(inv.Lines) != 2 {
		t.Fatalf("lines = %+v", inv.Lines)
	}
	l0, l1 := inv.Lines[0], inv.Lines[1]
	if l0.Reference != "G/SET/9" || l0.Quantity != 1 || l0.UnitHTCents != 6000 || l0.TaxRateBP != 2000 || l0.UnitTTCCents() != 7200 {
		t.Fatalf("line 0 = %+v ttc %d", l0, l0.UnitTTCCents())
	}
	if l1.Reference != "VITI/149" || l1.UnitHTCents != 75 || l1.UnitTTCCents() != 90 {
		t.Fatalf("line 1 = %+v ttc %d", l1, l1.UnitTTCCents())
	}
	if l1.Name != "Vis pour la fixation des panneaux latéraux Jolly-Mec - ref VITI/149" {
		t.Fatalf("hyphen-wrapped name = %q", l1.Name)
	}
	if inv.ProductsHTCents != 6075 || inv.ShippingHTCents != 725 || inv.ShippingTaxCents != 145 || inv.TaxCents != 1360 || inv.TotalCents != 8160 {
		t.Fatalf("totals = %+v", inv)
	}
	if d := inv.TotalsDiffCents(); d != 0 {
		t.Fatalf("diff = %d", d)
	}
}

func TestParseCentrale2026(t *testing.T) {
	inv, err := ParseCentrale(fixture(t, "fac-2026-13919.tokens"))
	if err != nil {
		t.Fatal(err)
	}
	if inv.Number != "FAC/2026/13919" || !inv.Date.Equal(day(2026, time.October, 22)) {
		t.Fatalf("header = %q %v", inv.Number, inv.Date)
	}
	if len(inv.Lines) != 2 || inv.Lines[0].Reference != "G/602986" || inv.Lines[1].Reference != "G/602950" {
		t.Fatalf("lines = %+v", inv.Lines)
	}
	if inv.Lines[0].Name != "Support de table en aluminium - côté droit - Jolly Mec" {
		t.Fatalf("name = %q", inv.Lines[0].Name)
	}
	if inv.Lines[1].Name != "Support de table en aluminium - côté gauche - Jolly Mec" {
		t.Fatalf("name = %q", inv.Lines[1].Name)
	}
	for _, l := range inv.Lines {
		if l.UnitHTCents != 2100 || l.UnitTTCCents() != 2520 {
			t.Fatalf("line = %+v", l)
		}
	}
	if inv.ShippingHTCents != 955 || inv.ShippingTaxCents != 191 || inv.ShippingTTCCents() != 1146 || inv.TotalCents != 6186 {
		t.Fatalf("totals = %+v", inv)
	}
	if d := inv.TotalsDiffCents(); d != 0 {
		t.Fatalf("diff = %d", d)
	}
}

func TestParseCentraleUnknownLayout(t *testing.T) {
	var toks []string
	for _, tok := range fixture(t, "fac-2026-13919.tokens") {
		if !strings.Contains(tok, "Lunel Viel") {
			toks = append(toks, tok)
		}
	}
	if _, err := ParseCentrale(toks); !errors.Is(err, ErrUnknownLayout) {
		t.Fatalf("err = %v", err)
	}
}

func TestParseCentraleMissingTotals(t *testing.T) {
	all := fixture(t, "fac-2026-13919.tokens")
	var toks []string
	cut := false
	for _, tok := range all {
		if tok == "Total produits" {
			cut = true
		}
		if !cut || strings.Contains(tok, "Lunel Viel") {
			toks = append(toks, tok)
		}
	}
	if _, err := ParseCentrale(toks); !errors.Is(err, ErrUnknownLayout) {
		t.Fatalf("err = %v", err)
	}
}

func TestCheckTotalsReportsCentDrift(t *testing.T) {
	inv := Invoice{Lines: []Line{{UnitHTCents: 334, TaxRateBP: 2000, Quantity: 3}}, TotalCents: 1202}
	if got := inv.Lines[0].UnitTTCCents(); got != 401 {
		t.Fatalf("unit ttc = %d", got)
	}
	if d := inv.TotalsDiffCents(); d != 1 {
		t.Fatalf("diff = %d, want 1", d)
	}
}

func TestParseAmount(t *testing.T) {
	for in, want := range map[string]int64{"60,00 €": 6000, "0,75 €": 75, "1 234,56 €": 123456, "1 234,56 €": 123456} {
		got, err := parseAmount(in)
		if err != nil || got != want {
			t.Errorf("parseAmount(%q) = %d, %v; want %d", in, got, err, want)
		}
	}
	if _, err := parseAmount("abc"); err == nil {
		t.Error("parseAmount(abc) succeeded")
	}
}

func TestCleanName(t *testing.T) {
	cases := []struct{ name, ref, clean, manu string }{
		{"Set complet vermiculite Jolly Mec - ref G/SET/9", "G/SET/9", "Set complet vermiculite", "Jolly Mec"},
		{"Vis pour la fixation des panneaux latéraux Jolly-Mec - ref VITI/149", "VITI/149", "Vis pour la fixation des panneaux latéraux", "Jolly Mec"},
		{"Support de table en aluminium - côté droit - Jolly Mec", "G/602986", "Support de table en aluminium - côté droit", "Jolly Mec"},
		{"Joint de porte", "X/1", "Joint de porte", ""},
	}
	for _, c := range cases {
		clean, manu := CleanName(c.name, c.ref)
		if clean != c.clean || manu != c.manu {
			t.Errorf("CleanName(%q) = %q, %q; want %q, %q", c.name, clean, manu, c.clean, c.manu)
		}
	}
}
