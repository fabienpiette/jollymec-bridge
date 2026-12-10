package web

import (
	"math"
	"strings"
	"time"

	"github.com/fabienpiette/jollymec-bridge/internal/logbook/fuel"
	"github.com/fabienpiette/jollymec-bridge/internal/logbook/i18n"
	"github.com/fabienpiette/jollymec-bridge/internal/stove"
)

// fuelChart is a server-rendered SVG bar chart of kilograms. It is drawn in a
// narrow viewBox so its labels stay readable on a phone, and uses only
// presentation attributes: the CSP allows no inline style.
type fuelChart struct {
	Width, Height, BaseY int
	Aria                 string
	Bars                 []fuelBar
}

// fuelBar is one bar. Title is its tooltip; Value and Tick are "" when the
// bar carries no label.
type fuelBar struct {
	X, Y, W, H         int
	SlotX, SlotW, Mid  int
	ValueY, TickY      int
	Title, Value, Tick string
}

const (
	fuelWidth  = 360
	fuelTop    = 18
	fuelPlot   = 110
	fuelBottom = 20
	fuelDays   = 30
	fuelMonths = 12
)

type fuelPoint struct {
	kg                 float64
	title, value, tick string
}

func newFuelChart(pts []fuelPoint, slots, gap int, aria string) *fuelChart {
	top := 0.0
	for _, p := range pts {
		top = math.Max(top, p.kg)
	}
	if top <= 0 {
		return nil
	}
	slot := fuelWidth / slots
	c := &fuelChart{Width: fuelWidth, Height: fuelTop + fuelPlot + fuelBottom, BaseY: fuelTop + fuelPlot, Aria: aria}
	for i, p := range pts {
		h := int(math.Round(p.kg / top * fuelPlot))
		if p.kg > 0 {
			h = max(h, 2)
		}
		c.Bars = append(c.Bars, fuelBar{X: i*slot + gap/2, Y: c.BaseY - h, W: slot - gap, H: h,
			SlotX: i * slot, SlotW: slot, Mid: i*slot + slot/2, ValueY: c.BaseY - h - 5, TickY: c.BaseY + 15,
			Title: p.title, Value: p.value, Tick: p.tick})
	}
	return c
}

// dailyChart shows the last 30 days. Only the highest day carries its value;
// the others have a tooltip.
func dailyChart(days []fuel.Day, today time.Time, lang stove.Language) *fuelChart {
	byDay := map[string]float64{}
	for _, d := range days {
		byDay[d.Day] = d.Kg
	}
	pts := make([]fuelPoint, fuelDays)
	best := 0
	for i := range pts {
		day := time.Date(today.Year(), today.Month(), today.Day()-(fuelDays-1-i), 12, 0, 0, 0, today.Location())
		kg := byDay[day.Format(time.DateOnly)]
		pts[i] = fuelPoint{kg: kg, title: longDate(day, lang, today.Location()) + " : " + formatCompact(lang, kg) + " kg"}
		if (fuelDays-1-i)%7 == 2 {
			pts[i].tick = day.Format("02/01")
		}
		if kg > pts[best].kg {
			best = i
		}
	}
	pts[best].value = formatCompact(lang, pts[best].kg) + " kg"
	return newFuelChart(pts, fuelDays, 3, i18n.T(lang, "pellets.chart_days"))
}

// monthLabel formats "2026-10" as "Oct 2026" or "oct. 2026".
func monthLabel(month string, lang stove.Language) string {
	tm, err := time.Parse("2006-01", month)
	if err != nil {
		return month
	}
	if lang == stove.French {
		return monthsFR[tm.Month()-1] + tm.Format(" 2006")
	}
	return tm.Format("Jan 2006")
}

// monthlyChart shows the last 12 months with their values.
func monthlyChart(months []fuel.Month, lang stove.Language) *fuelChart {
	if len(months) > fuelMonths {
		months = months[len(months)-fuelMonths:]
	}
	pts := make([]fuelPoint, 0, len(months))
	for _, m := range months {
		label := monthLabel(m.Month, lang)
		name, _, _ := strings.Cut(label, " ")
		kg := formatCompact(lang, math.Round(m.Kg))
		pts = append(pts, fuelPoint{kg: m.Kg, value: kg, tick: name, title: label + " : " + kg + " kg"})
	}
	return newFuelChart(pts, fuelMonths, 8, i18n.T(lang, "pellets.chart_months"))
}
