// Package fuel works out how many pellets the stove burns, what they cost and
// how long the bags left will last. The bridge's daily estimate gives the
// shape; pellet purchases and counts of the bags left correct its level.
package fuel

import (
	"context"
	"math"
	"sort"
	"strconv"
	"time"

	"github.com/fabienpiette/jollymec-bridge/internal/logbook/store"
)

const (
	// minBags is how much must be burnt between two counts for the rounding
	// to whole bags not to dominate the correction.
	minBags = 10
	// Outside this range a correction is a miscount or a missing purchase,
	// not a feed rate.
	minFactor, maxFactor = 0.5, 2
	// The pace averages the last paceDays full days, at least paceMinDays.
	paceDays, paceMinDays = 14, 3
)

// Status says what became of the comparison between two counts.
type Status string

// Statuses of a Check.
const (
	StatusUsed   Status = "used"   // corrects the estimate
	StatusShort  Status = "short"  // too little burnt yet: waits for the next count
	StatusBefore Status = "before" // starts before the logbook's first day
	StatusOdd    Status = "odd"    // miscount or missing purchase
)

// Check compares two counts with the estimate between them.
type Check struct {
	From, To      string // days, From excluded
	RealKg, EstKg float64
	Factor        float64 // RealKg / EstKg, 0 when there is no estimate
	Status        Status
}

// Delivery is pellets bought.
type Delivery struct {
	Day   string
	Kg    float64
	BagKg float64
	Cents int64
}

// Day is one day's corrected consumption and its cost.
type Day struct {
	Day   string
	Kg    float64
	Cents float64 // 0 when no price is known
}

// Month sums the days of one month ("2006-01").
type Month struct {
	Month     string
	Kg, Cents float64
}

// Season runs from 1 July of Start to 30 June.
type Season struct {
	Start       int
	Kg          *float64 // nil: unknown
	Cents       float64
	Since       string // set when Kg only covers the season from this day
	Measured    bool   // Kg comes from counts, not from the estimate
	BoughtKg    float64
	BoughtCents int64
}

// Input is what the report is computed from. Every list is sorted by day,
// except Deliveries.
type Input struct {
	Today      string // YYYY-MM-DD
	Stats      []store.DayStat
	Counts     []store.PelletCount
	Deliveries []Delivery
}

// Report is the state of the pellets on Input.Today.
type Report struct {
	BagKg      float64 // size of the latest bags, 0 when unknown
	CentsPerKg float64 // price of the latest delivery, 0 when unknown
	Factor     float64 // correction now applied (1: none)
	Calibrated bool
	Checks     []Check // oldest first
	Days       []Day
	Months     []Month
	Seasons    []Season // newest first
	LastCount  *store.PelletCount
	StockKg    *float64 // nil without any count
	PerDay     *float64
	DaysLeft   *float64
}

// Load computes the report from the store.
func Load(ctx context.Context, s *store.Store, now time.Time, loc *time.Location) (Report, error) {
	in := Input{Today: now.In(loc).Format(time.DateOnly)}
	var err error
	if in.Stats, err = s.AllDayStats(ctx); err != nil {
		return Report{}, err
	}
	if in.Counts, err = s.PelletCounts(ctx); err != nil {
		return Report{}, err
	}
	ps, err := s.PelletPurchases(ctx)
	if err != nil {
		return Report{}, err
	}
	for _, p := range ps {
		in.Deliveries = append(in.Deliveries, Delivery{Day: p.At.In(loc).Format(time.DateOnly), Kg: p.Kg(), BagKg: p.BagKg, Cents: p.TotalCents})
	}
	return Compute(in), nil
}

// Compute applies the rules of docs/superpowers/specs/2026-12-10-pellets-design.md.
// Days are compared as YYYY-MM-DD strings, which sort by date.
func Compute(in Input) Report {
	ds := append([]Delivery(nil), in.Deliveries...)
	sort.SliceStable(ds, func(i, j int) bool { return ds[i].Day < ds[j].Day })
	in.Deliveries = ds

	r := Report{Factor: 1, CentsPerKg: in.centsPerKg(in.Today)}
	if n := len(ds); n > 0 {
		r.BagKg = ds[n-1].BagKg
	}
	if n := len(in.Counts); n > 0 {
		c := in.Counts[n-1]
		r.LastCount = &c
		if r.BagKg == 0 {
			r.BagKg = c.BagKg
		}
	}
	r.Checks = in.checks()
	for _, c := range r.Checks {
		if c.Status == StatusUsed {
			r.Factor, r.Calibrated = c.Factor, true
		}
	}
	r.Days = in.days(r.Checks)
	r.Months = months(r.Days)
	r.Seasons = in.seasons(r.Days)
	if r.LastCount != nil {
		left := r.LastCount.Kg() + in.delivered(r.LastCount.Day, in.Today) - burnt(r.Days, r.LastCount.Day, in.Today)
		left = math.Max(0, left)
		r.StockKg = &left
	}
	r.PerDay = in.pace(r.Days)
	if r.StockKg != nil && r.PerDay != nil && *r.PerDay > 0 {
		d := *r.StockKg / *r.PerDay
		r.DaysLeft = &d
	}
	return r
}

// delivered sums the deliveries after from, up to and including to.
func (in Input) delivered(from, to string) float64 {
	var kg float64
	for _, d := range in.Deliveries {
		if d.Day > from && d.Day <= to {
			kg += d.Kg
		}
	}
	return kg
}

// estimated sums the raw estimate after from, up to and including to.
func (in Input) estimated(from, to string) float64 {
	var kg float64
	for _, s := range in.Stats {
		if s.Day > from && s.Day <= to {
			kg += s.Kg
		}
	}
	return kg
}

func burnt(days []Day, from, to string) float64 {
	var kg float64
	for _, d := range days {
		if d.Day > from && d.Day <= to {
			kg += d.Kg
		}
	}
	return kg
}

// checks walks the counts. An interval with too little burnt stays open and
// is extended to the next count.
func (in Input) checks() []Check {
	var out []Check
	var open *Check
	for i := 1; i < len(in.Counts); i++ {
		prev, cur := in.Counts[i-1], in.Counts[i]
		from := prev
		if open != nil {
			for _, c := range in.Counts {
				if c.Day == open.From {
					from = c
				}
			}
		}
		real := from.Kg() + in.delivered(from.Day, cur.Day) - cur.Kg()
		c := Check{From: from.Day, To: cur.Day, RealKg: real, EstKg: in.estimated(from.Day, cur.Day)}
		if c.EstKg > 0 {
			c.Factor = real / c.EstKg
		}
		open = nil
		switch step := prev.Kg() + in.delivered(prev.Day, cur.Day) - cur.Kg(); {
		case real < 0 || step < 0:
			c.Status = StatusOdd
		case len(in.Stats) == 0 || from.Day < in.Stats[0].Day:
			c.Status = StatusBefore
		case real < minBags*cur.BagKg:
			c.Status = StatusShort
			open = &c
			continue
		case c.Factor < minFactor || c.Factor > maxFactor:
			c.Status = StatusOdd
		default:
			c.Status = StatusUsed
		}
		out = append(out, c)
	}
	if open != nil {
		out = append(out, *open)
	}
	return out
}

// days corrects each day and prices it.
func (in Input) days(checks []Check) []Day {
	out := make([]Day, 0, len(in.Stats))
	for _, s := range in.Stats {
		f := 1.0
		for _, c := range checks {
			if c.Status == StatusUsed && s.Day > c.From {
				f = c.Factor
			}
		}
		kg := s.Kg * f
		out = append(out, Day{Day: s.Day, Kg: kg, Cents: kg * in.centsPerKg(s.Day)})
	}
	return out
}

// centsPerKg is the price of the latest delivery on or before day, else of
// the first one, else 0.
func (in Input) centsPerKg(day string) float64 {
	var price float64
	for i, d := range in.Deliveries {
		if i > 0 && d.Day > day {
			break
		}
		if d.Kg > 0 {
			price = float64(d.Cents) / d.Kg
		}
	}
	return price
}

func months(days []Day) []Month {
	var out []Month
	for _, d := range days {
		m := d.Day[:7]
		if len(out) == 0 || out[len(out)-1].Month != m {
			out = append(out, Month{Month: m})
		}
		out[len(out)-1].Kg += d.Kg
		out[len(out)-1].Cents += d.Cents
	}
	return out
}

// seasonOf returns the start year of the season of day.
func seasonOf(day string) int {
	y, _ := strconv.Atoi(day[:4])
	if day[5:7] < "07" {
		y--
	}
	return y
}

func (in Input) seasons(days []Day) []Season {
	first := ""
	for _, d := range in.Deliveries {
		if first == "" || d.Day < first {
			first = d.Day
		}
	}
	if len(days) > 0 && (first == "" || days[0].Day < first) {
		first = days[0].Day
	}
	if first == "" {
		return nil
	}
	var out []Season
	for y := seasonOf(in.Today); y >= seasonOf(first); y-- {
		s := Season{Start: y}
		for _, d := range in.Deliveries {
			if seasonOf(d.Day) == y {
				s.BoughtKg += d.Kg
				s.BoughtCents += d.Cents
			}
		}
		start := strconv.Itoa(y) + "-07-01"
		var sum, cents float64
		any := false
		for _, d := range days {
			if seasonOf(d.Day) == y {
				sum, cents, any = sum+d.Kg, cents+d.Cents, true
			}
		}
		covered := len(days) > 0 && days[0].Day <= start
		if kg, ok := in.measured(y); !covered && ok {
			s.Kg, s.Measured = &kg, true
			s.Cents = kg * in.centsPerKg(strconv.Itoa(y+1)+"-06-30")
		} else if covered || any {
			s.Kg, s.Cents = &sum, cents
			if !covered {
				s.Since = days[0].Day
			}
		}
		out = append(out, s)
	}
	return out
}

// measured is the real consumption of a season, when bags were counted while
// the stove was idle (May to September) at both ends.
func (in Input) measured(y int) (float64, bool) {
	a, okA := in.summerCount(y)
	b, okB := in.summerCount(y + 1)
	if !okA || !okB {
		return 0, false
	}
	kg := a.Kg() + in.delivered(a.Day, b.Day) - b.Kg()
	return kg, kg >= 0
}

// summerCount is the count from May to September of year y closest to 1 July.
func (in Input) summerCount(y int) (store.PelletCount, bool) {
	mid := time.Date(y, time.July, 1, 0, 0, 0, 0, time.UTC)
	var best store.PelletCount
	gap := time.Duration(-1)
	for _, c := range in.Counts {
		d, err := time.Parse(time.DateOnly, c.Day)
		if err != nil || d.Year() != y || d.Month() < time.May || d.Month() > time.September {
			continue
		}
		if g := d.Sub(mid).Abs(); gap < 0 || g < gap {
			best, gap = c, g
		}
	}
	return best, gap >= 0
}

// pace is the average of the last full days, idle ones included. The
// logbook's first day is never full.
func (in Input) pace(days []Day) *float64 {
	today, err := time.Parse(time.DateOnly, in.Today)
	if err != nil || len(days) == 0 {
		return nil
	}
	first, err := time.Parse(time.DateOnly, days[0].Day)
	if err != nil {
		return nil
	}
	n := min(paceDays, int(today.Sub(first).Hours()/24)-1)
	if n < paceMinDays {
		return nil
	}
	yesterday := today.AddDate(0, 0, -1)
	kg := burnt(days, yesterday.AddDate(0, 0, -n).Format(time.DateOnly), yesterday.Format(time.DateOnly)) / float64(n)
	return &kg
}
