package invoice

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// SupplierCentrale is the display name of lacentraledupoele.com.
const SupplierCentrale = "La Centrale du Poêle"

// ErrUnknownLayout reports tokens that are not a La Centrale du Poêle
// invoice, or whose layout changed. The wrapped message says what is missing.
var ErrUnknownLayout = errors.New("invoice: unknown layout")

// Invoice is one parsed supplier invoice. Amounts are in cents.
type Invoice struct {
	Supplier, Number, OrderRef string
	Date                       time.Time // date only, local midnight
	Lines                      []Line
	ProductsHTCents            int64
	ShippingHTCents            int64
	ShippingTaxCents           int64
	TaxCents                   int64
	TotalCents                 int64 // paid, VAT included
}

// Line is one product line.
type Line struct {
	Reference, Name string
	TaxRateBP       int // basis points: 20 % = 2000
	UnitHTCents     int64
	Quantity        int
}

// UnitTTCCents is the unit price with VAT, rounded half up to the cent.
func (l Line) UnitTTCCents() int64 {
	return (l.UnitHTCents*int64(10000+l.TaxRateBP) + 5000) / 10000
}

// ShippingTTCCents is shipping with its VAT.
func (inv Invoice) ShippingTTCCents() int64 { return inv.ShippingHTCents + inv.ShippingTaxCents }

// TotalsDiffCents compares what the logbook will record (lines and shipping
// with VAT) with the total paid. Zero means they agree.
func (inv Invoice) TotalsDiffCents() int64 {
	sum := inv.ShippingTTCCents()
	for _, l := range inv.Lines {
		sum += int64(l.Quantity) * l.UnitTTCCents()
	}
	return sum - inv.TotalCents
}

var (
	refRe    = regexp.MustCompile(`^[A-Z0-9]+(/[A-Z0-9]+)+$`)
	rateRe   = regexp.MustCompile(`^(\d+)(?:[,.](\d{1,3}))? ?%$`)
	amountRe = regexp.MustCompile(`^(\d+),(\d{2})€$`)
)

func layoutErr(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrUnknownLayout, fmt.Sprintf(format, a...))
}

// ParseCentrale reads the token stream of a La Centrale du Poêle invoice
// (TCPDF layout as of 2025–2026).
func ParseCentrale(tokens []string) (Invoice, error) {
	inv := Invoice{Supplier: SupplierCentrale}
	footer := false
	for _, t := range tokens {
		if strings.Contains(t, "La Centrale du Poêle - 2 route de Lunel Viel") {
			footer = true
			break
		}
	}
	if !footer {
		return inv, layoutErr("supplier footer not found")
	}

	i := index(tokens, "Date de commande", 0)
	if i < 0 || i+4 >= len(tokens) {
		return inv, layoutErr("invoice header not found")
	}
	inv.Number, inv.OrderRef = tokens[i+1], tokens[i+3]
	d, err := time.ParseInLocation("02/01/2006", tokens[i+2], time.Local)
	if err != nil {
		return inv, layoutErr("invoice date %q", tokens[i+2])
	}
	inv.Date = d

	// The line table starts after the header's second "(HT)".
	ht := index(tokens, "(HT)", i)
	if ht >= 0 {
		ht = index(tokens, "(HT)", ht+1)
	}
	end := index(tokens, "Détail des taxes", i)
	if ht < 0 || end < 0 {
		return inv, layoutErr("line table not found")
	}
	for j := ht + 1; j < end; {
		ref := tokens[j]
		if !refRe.MatchString(ref) {
			return inv, layoutErr("reference expected, got %q", ref)
		}
		j++
		var name string
		for j < end && !rateRe.MatchString(tokens[j]) {
			name = joinWrapped(name, tokens[j])
			j++
		}
		if j+3 >= end || name == "" {
			return inv, layoutErr("line %s incomplete", ref)
		}
		bp, _ := parseRate(tokens[j])
		unit, err1 := parseAmount(tokens[j+1])
		qty, err2 := strconv.Atoi(tokens[j+2])
		_, err3 := parseAmount(tokens[j+3])
		if err1 != nil || err2 != nil || err3 != nil || qty < 1 {
			return inv, layoutErr("line %s: price or quantity unreadable", ref)
		}
		inv.Lines = append(inv.Lines, Line{Reference: ref, Name: name, TaxRateBP: bp, UnitHTCents: unit, Quantity: qty})
		j += 4
	}
	if len(inv.Lines) == 0 {
		return inv, layoutErr("no product lines")
	}

	// Shipping VAT: "Livraison", rate, amount inside the tax detail.
	if k := index(tokens, "Livraison", end); k >= 0 && k+2 < len(tokens) {
		if v, err := parseAmount(tokens[k+2]); err == nil {
			inv.ShippingTaxCents = v
		}
	}
	for _, f := range []struct {
		label string
		dst   *int64
	}{
		{"Total produits", &inv.ProductsHTCents},
		{"Frais de livraison", &inv.ShippingHTCents},
		{"Taxe totale", &inv.TaxCents},
		{"Total", &inv.TotalCents},
	} {
		v, ok := lastAmountAfter(tokens, f.label, end)
		if !ok {
			return inv, layoutErr("%q not found", f.label)
		}
		*f.dst = v
	}
	return inv, nil
}

// index returns the first exact match of s at or after from, or -1.
func index(tokens []string, s string, from int) int {
	for i := max(from, 0); i < len(tokens); i++ {
		if tokens[i] == s {
			return i
		}
	}
	return -1
}

// lastAmountAfter finds the last token equal to label (after from) that is
// followed by an amount.
func lastAmountAfter(tokens []string, label string, from int) (int64, bool) {
	for i := len(tokens) - 2; i >= from; i-- {
		if tokens[i] == label {
			if v, err := parseAmount(tokens[i+1]); err == nil {
				return v, true
			}
		}
	}
	return 0, false
}

// joinWrapped joins a name wrapped over several tokens: "Jolly-" + "Mec"
// joins without a space, everything else with one.
func joinWrapped(name, next string) string {
	switch {
	case name == "":
		return next
	case strings.HasSuffix(name, "-") && !strings.HasSuffix(name, " -"):
		return name + next
	default:
		return name + " " + next
	}
}

func parseRate(s string) (int, error) {
	m := rateRe.FindStringSubmatch(s)
	if m == nil {
		return 0, fmt.Errorf("rate %q", s)
	}
	whole, _ := strconv.Atoi(m[1])
	frac := 0
	if m[2] != "" {
		f := (m[2] + "00")[:2] // basis points keep two decimals
		frac, _ = strconv.Atoi(f)
	}
	return whole*100 + frac, nil
}

// parseAmount reads "1 234,56 €" into cents.
func parseAmount(s string) (int64, error) {
	s = strings.NewReplacer(" ", "", " ", "", " ", "").Replace(s)
	m := amountRe.FindStringSubmatch(s)
	if m == nil {
		return 0, fmt.Errorf("amount %q", s)
	}
	euros, err := strconv.ParseInt(m[1], 10, 64)
	if err != nil {
		return 0, err
	}
	cents, _ := strconv.ParseInt(m[2], 10, 64)
	return euros*100 + cents, nil
}

var (
	refSuffixRe = regexp.MustCompile(`(?i)\s*-\s*ref\s+\S+\s*$`)
	makerRe     = regexp.MustCompile(`(?i)(\s+-)?\s+jolly[- ]mec\s*$`)
	makerAnyRe  = regexp.MustCompile(`(?i)jolly[- ]mec`)
)

// CleanName removes the " - ref <ref>" suffix and a trailing manufacturer
// from a product name. manufacturer is "Jolly Mec" when the name mentions it.
func CleanName(name, ref string) (clean, manufacturer string) {
	if makerAnyRe.MatchString(name) {
		manufacturer = "Jolly Mec"
	}
	clean = refSuffixRe.ReplaceAllString(name, "")
	clean = makerRe.ReplaceAllString(clean, "")
	return strings.TrimSpace(clean), manufacturer
}
