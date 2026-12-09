package invoice

import (
	"regexp"
	"strconv"
	"strings"
	"time"
)

// SupplierKalorio is the stove servicing company (kalorio.fr).
const SupplierKalorio = "Kalorio"

// kalorioSIRET identifies Kalorio's invoices (SIREN 903 443 356).
const kalorioSIRET = "903443356"

// Service is what a servicing invoice reliably gives: who, when the work
// was done, and what was paid.
type Service struct {
	Supplier   string
	Date       time.Time // local midnight of the intervention
	TotalCents int64     // total paid, VAT included
}

var (
	kalorioTotalRe = regexp.MustCompile(`Total[\s\x{00a0}]*T[\s\x{00a0}]*TC[\s\x{00a0}]*([\d\s\x{00a0}\x{202f}]*\d,\d{2})[\s\x{00a0}]*EUR`)
	frDateRe       = regexp.MustCompile(`(?i)(\d{1,2})(?:er)?\s*(janvier|janv|février|févr|fevrier|mars|avril|avr|mai|juin|juillet|juil|août|aout|septembre|sept|octobre|oct|novembre|nov|décembre|déc|decembre)\.?\s*(\d{4})`)
	frMonths       = map[string]time.Month{
		"janvier": time.January, "janv": time.January,
		"février": time.February, "févr": time.February, "fevrier": time.February,
		"mars": time.March, "avril": time.April, "avr": time.April, "mai": time.May, "juin": time.June,
		"juillet": time.July, "juil": time.July, "août": time.August, "aout": time.August,
		"septembre": time.September, "sept": time.September, "octobre": time.October, "oct": time.October,
		"novembre": time.November, "nov": time.November,
		"décembre": time.December, "déc": time.December, "decembre": time.December,
	}
)

// ParseKalorio reads a Kalorio servicing invoice. Its PDF text comes out in
// fragments, so it works on the tokens joined without separators and keeps
// only what survives that: the total paid and the earliest date (the
// intervention, which precedes the invoice date). ErrUnknownLayout when the
// tokens are not a Kalorio invoice or lack a total or a date.
func ParseKalorio(tokens []string) (Service, error) {
	text := strings.Join(tokens, "")
	// The name and web address come out in scrambled fragments; the SIRET
	// number survives whole.
	if !strings.Contains(strings.NewReplacer(" ", "", "\u00a0", "").Replace(text), kalorioSIRET) {
		return Service{}, ErrUnknownLayout
	}
	m := kalorioTotalRe.FindStringSubmatch(text)
	if m == nil {
		return Service{}, ErrUnknownLayout
	}
	total, err := parseAmount(m[1] + "€")
	if err != nil {
		return Service{}, ErrUnknownLayout
	}
	var earliest time.Time
	for _, d := range frDateRe.FindAllStringSubmatch(text, -1) {
		dd, _ := strconv.Atoi(d[1])
		y, _ := strconv.Atoi(d[3])
		mo := frMonths[strings.ToLower(d[2])]
		if dd < 1 || dd > 31 || mo == 0 {
			continue
		}
		t := time.Date(y, mo, dd, 0, 0, 0, 0, time.Local)
		if t.Day() != dd {
			continue // 31 June and the like
		}
		if earliest.IsZero() || t.Before(earliest) {
			earliest = t
		}
	}
	if earliest.IsZero() {
		return Service{}, ErrUnknownLayout
	}
	return Service{Supplier: SupplierKalorio, Date: earliest, TotalCents: total}, nil
}
