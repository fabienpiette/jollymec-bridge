package fuel

import (
	"fmt"
	"math"
	"testing"
	"time"

	"github.com/fabienpiette/jollymec-bridge/internal/logbook/store"
)

// burn returns n days of kg from day on.
func burn(day string, n int, kg float64) []store.DayStat {
	d, _ := time.Parse(time.DateOnly, day)
	var out []store.DayStat
	for i := range n {
		out = append(out, store.DayStat{Day: d.AddDate(0, 0, i).Format(time.DateOnly), BurnHours: 10, Kg: kg})
	}
	return out
}

func count(day string, bags int) store.PelletCount {
	return store.PelletCount{Day: day, Bags: bags, BagKg: 15}
}

func delivery(day string, bags int, cents int64) Delivery {
	return Delivery{Day: day, Kg: float64(bags) * 15, BagKg: 15, Cents: cents}
}

func near(t *testing.T, what string, got *float64, want float64) {
	t.Helper()
	if got == nil || math.Abs(*got-want) > 0.01 {
		s := "nil"
		if got != nil {
			s = fmt.Sprint(*got)
		}
		t.Errorf("%s = %s, want %v", what, s, want)
	}
}

func TestStockFromCountWithoutCorrection(t *testing.T) {
	r := Compute(Input{Today: "2026-12-20", Stats: burn("2026-12-07", 14, 10),
		Counts: []store.PelletCount{count("2026-12-10", 40)}})
	// 600 kg counted, ten days at 10 kg since (11th to 20th).
	near(t, "stock", r.StockKg, 500)
	near(t, "pace", r.PerDay, 10)
	near(t, "days left", r.DaysLeft, 50)
	if r.Calibrated || r.Factor != 1 {
		t.Errorf("factor = %v calibrated %v", r.Factor, r.Calibrated)
	}
}

func TestDeliveryOnCountDayIsAlreadyCounted(t *testing.T) {
	in := Input{Today: "2026-12-10", Stats: burn("2026-12-07", 4, 10), Counts: []store.PelletCount{count("2026-12-10", 40)}}
	in.Deliveries = []Delivery{delivery("2026-12-10", 65, 0)}
	near(t, "same day", Compute(in).StockKg, 600)
	in.Deliveries, in.Today = []Delivery{delivery("2026-12-11", 65, 0)}, "2026-12-11"
	near(t, "day after", Compute(in).StockKg, 600+975)
}

func TestStockNeverNegativeAndUnknownWithoutCount(t *testing.T) {
	in := Input{Today: "2026-12-30", Stats: burn("2026-12-07", 24, 10), Deliveries: []Delivery{delivery("2026-08-01", 65, 30000)}}
	if r := Compute(in); r.StockKg != nil || r.DaysLeft != nil {
		t.Error("stock known without any count")
	}
	in.Counts = []store.PelletCount{count("2026-12-10", 1)}
	near(t, "stock", Compute(in).StockKg, 0)
}

func TestCorrectionBetweenCounts(t *testing.T) {
	// 20 days at 10 kg estimated (200); 16 bags gone (240 kg): ratio 1.2.
	r := Compute(Input{Today: "2027-01-04", Stats: burn("2026-12-07", 29, 10),
		Counts: []store.PelletCount{count("2026-12-10", 40), count("2026-12-30", 24)}})
	if !r.Calibrated || math.Abs(r.Factor-1.2) > 1e-9 {
		t.Fatalf("factor = %v", r.Factor)
	}
	for _, i := range []int{0, 3} { // 7 and 10 Dec: up to the first count, its day included
		if r.Days[i].Kg != 10 {
			t.Errorf("%s corrected: %v", r.Days[i].Day, r.Days[i].Kg)
		}
	}
	if got := r.Days[4].Kg; math.Abs(got-12) > 1e-9 { // 11 Dec
		t.Errorf("day between counts = %v, want 12", got)
	}
	near(t, "stock", r.StockKg, 360-5*12) // days after use the correction too
}

func TestCorrectionCountsDeliveries(t *testing.T) {
	r := Compute(Input{Today: "2026-12-30", Stats: burn("2026-12-07", 24, 10),
		Counts:     []store.PelletCount{count("2026-12-10", 10), count("2026-12-30", 61)},
		Deliveries: []Delivery{delivery("2026-12-15", 65, 0)}})
	if len(r.Checks) != 1 || r.Checks[0].RealKg != 210 || r.Checks[0].Status != StatusUsed {
		t.Fatalf("checks = %+v", r.Checks)
	}
}

func TestShortIntervalWaitsForTheNextCount(t *testing.T) {
	stats := burn("2026-12-07", 40, 10)
	// 6 bags, then 8 more: neither reaches 10, together they do.
	r := Compute(Input{Today: "2027-01-01", Stats: stats,
		Counts: []store.PelletCount{count("2026-12-10", 40), count("2026-12-18", 34)}})
	if r.Calibrated || len(r.Checks) != 1 || r.Checks[0].Status != StatusShort {
		t.Fatalf("short interval used: %+v", r.Checks)
	}
	r = Compute(Input{Today: "2027-01-01", Stats: stats,
		Counts: []store.PelletCount{count("2026-12-10", 40), count("2026-12-18", 34), count("2026-12-31", 26)}})
	if !r.Calibrated || len(r.Checks) != 1 || r.Checks[0].From != "2026-12-10" || r.Checks[0].RealKg != 210 || math.Abs(r.Factor-1) > 1e-9 {
		t.Fatalf("checks = %+v factor %v", r.Checks, r.Factor)
	}
}

func TestImplausibleIntervalsAreFlaggedNotUsed(t *testing.T) {
	stats := burn("2026-12-07", 40, 10)
	for name, last := range map[string]int{"more bags than before": 60, "ratio above 2": 5} {
		r := Compute(Input{Today: "2027-01-01", Stats: stats,
			Counts: []store.PelletCount{count("2026-12-10", 50), count("2026-12-20", last)}})
		if r.Calibrated || len(r.Checks) != 1 || r.Checks[0].Status != StatusOdd {
			t.Errorf("%s: %+v", name, r.Checks)
		}
		near(t, name, r.StockKg, math.Max(0, float64(last)*15-120)) // the latest count still rules
	}
}

func TestIntervalStartingBeforeTheLogbookIsNotUsed(t *testing.T) {
	r := Compute(Input{Today: "2026-12-30", Stats: burn("2026-12-07", 24, 10),
		Counts: []store.PelletCount{count("2026-11-01", 60), count("2026-12-30", 20)}})
	if r.Calibrated || len(r.Checks) != 1 || r.Checks[0].Status != StatusBefore {
		t.Fatalf("checks = %+v", r.Checks)
	}
}

func TestCountBeforeTheLogbookDoesNotHoldTheNextOnes(t *testing.T) {
	// 5 bags from a count before the logbook, then 14 from one inside it.
	r := Compute(Input{Today: "2027-01-01", Stats: burn("2026-12-07", 40, 10),
		Counts: []store.PelletCount{count("2026-12-01", 45), count("2026-12-10", 40), count("2026-12-31", 26)}})
	if !r.Calibrated || len(r.Checks) != 2 || r.Checks[1].From != "2026-12-10" || r.Factor != 1 {
		t.Fatalf("checks = %+v", r.Checks)
	}
}

func TestPaceUsesFullDaysAndIdleDays(t *testing.T) {
	stats := burn("2026-12-01", 20, 10)
	stats[19].Kg = 1                             // today, unfinished
	stats = append(stats[:12:12], stats[14:]...) // two days without a fire
	r := Compute(Input{Today: "2026-12-20", Stats: stats, Counts: []store.PelletCount{count("2026-12-20", 12)}})
	near(t, "pace", r.PerDay, 120.0/14)
	if r := Compute(Input{Today: "2026-12-03", Stats: burn("2026-12-01", 3, 10), Counts: []store.PelletCount{count("2026-12-03", 12)}}); r.PerDay != nil || r.DaysLeft != nil {
		t.Error("pace given from a single full day")
	}
}

func TestDayCostUsesTheLatestDelivery(t *testing.T) {
	r := Compute(Input{Today: "2026-12-20", Stats: burn("2026-12-07", 14, 10),
		Deliveries: []Delivery{delivery("2026-12-08", 10, 6000), delivery("2026-12-10", 10, 7500)}})
	for day, want := range map[int]float64{0: 400, 1: 400, 2: 400, 3: 500, 13: 500} {
		if got := r.Days[day].Cents; math.Abs(got-want) > 0.01 {
			t.Errorf("%s = %v cents, want %v", r.Days[day].Day, got, want)
		}
	}
	if len(r.Months) != 1 || r.Months[0].Month != "2026-12" || math.Abs(r.Months[0].Kg-140) > 1e-9 || math.Abs(r.Months[0].Cents-(1200+11*500)) > 0.01 {
		t.Errorf("months = %+v", r.Months)
	}
}

func TestSeasons(t *testing.T) {
	in := Input{Today: "2026-12-20", Stats: burn("2026-12-07", 14, 10), Deliveries: []Delivery{
		delivery("2023-08-24", 65, 43875), delivery("2025-06-30", 65, 40000), delivery("2025-07-01", 70, 42000)}}
	r := Compute(in)
	if len(r.Seasons) != 4 || r.Seasons[0].Start != 2026 || r.Seasons[3].Start != 2023 {
		t.Fatalf("seasons = %+v", r.Seasons)
	}
	cur, s25, s24, s23 := r.Seasons[0], r.Seasons[1], r.Seasons[2], r.Seasons[3]
	near(t, "current", cur.Kg, 140)
	if cur.Since != "2026-12-07" {
		t.Errorf("the partial season does not say since when: %+v", cur)
	}
	if s23.Kg != nil || s23.BoughtKg != 975 || s23.BoughtCents != 43875 {
		t.Errorf("2023 = %+v", s23)
	}
	if s24.BoughtKg != 975 || s25.BoughtKg != 1050 { // 30 June and 1 July
		t.Errorf("season bounds: %v %v", s24.BoughtKg, s25.BoughtKg)
	}

	// Counts in both summers give the real figure, even before the logbook.
	in.Counts = []store.PelletCount{count("2023-08-30", 70), count("2024-06-10", 12)}
	in.Deliveries = append(in.Deliveries, delivery("2024-01-05", 10, 7000))
	for _, s := range Compute(in).Seasons {
		if s.Start == 2023 {
			near(t, "measured 2023", s.Kg, 68*15)
			if !s.Measured {
				t.Error("not marked as measured")
			}
		}
	}
}

func TestSeasonFullyCoveredByTheLogbook(t *testing.T) {
	r := Compute(Input{Today: "2027-12-01", Stats: burn("2026-12-07", 350, 2)})
	if len(r.Seasons) != 2 || r.Seasons[0].Since != "" {
		t.Fatalf("seasons = %+v", r.Seasons)
	}
}

func TestEmpty(t *testing.T) {
	if r := Compute(Input{Today: "2026-12-10"}); len(r.Seasons) != 0 || r.Factor != 1 || r.StockKg != nil {
		t.Errorf("report = %+v", r)
	}
}
