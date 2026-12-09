package invoice

import (
	"errors"
	"testing"
	"time"
)

func TestParseKalorio(t *testing.T) {
	s, err := ParseKalorio(fixture(t, "kalorio-2025-07.tokens"))
	if err != nil {
		t.Fatal(err)
	}
	if s.Supplier != SupplierKalorio {
		t.Errorf("supplier = %q", s.Supplier)
	}
	// The intervention (18 July) precedes the invoice (5 August): the earliest date wins.
	if !s.Date.Equal(day(2025, time.July, 18)) {
		t.Errorf("date = %v, want 2025-07-18", s.Date)
	}
	if s.TotalCents != 21599 {
		t.Errorf("total = %d, want 21599", s.TotalCents)
	}
}

func TestParseKalorioRejectsOtherInvoices(t *testing.T) {
	if _, err := ParseKalorio(fixture(t, "fac-2025-08560.tokens")); !errors.Is(err, ErrUnknownLayout) {
		t.Errorf("La Centrale invoice: err = %v, want ErrUnknownLayout", err)
	}
	if _, err := ParseKalorio([]string{"N°SIRET 903443356000", "Facture"}); !errors.Is(err, ErrUnknownLayout) {
		t.Errorf("no total: err = %v, want ErrUnknownLayout", err)
	}
}

func TestParseKalorioDates(t *testing.T) {
	for _, c := range []struct {
		toks []string
		want time.Time
	}{
		{[]string{"N°SIRET 903443356000", "1er", " mars", " 2026", "Total TTC 1 234,50 EUR"}, day(2026, time.March, 1)},
		{[]string{"N°SIRET 903443356000", "03 déc.", "2025", "Total TTC 99,00 EUR", "12 janvier 2026"}, day(2025, time.December, 3)},
	} {
		s, err := ParseKalorio(c.toks)
		if err != nil {
			t.Fatalf("%q: %v", c.toks, err)
		}
		if !s.Date.Equal(c.want) {
			t.Errorf("%q: date = %v, want %v", c.toks, s.Date, c.want)
		}
	}
	s, _ := ParseKalorio([]string{"N°SIRET 903443356000", "1er", " mars", " 2026", "Total TTC 1 234,50 EUR"})
	if s.TotalCents != 123450 {
		t.Errorf("total with thousands = %d", s.TotalCents)
	}
}
