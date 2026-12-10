package web

import (
	"fmt"
	"math"
	"net/http"
	"strings"

	"github.com/fabienpiette/jollymec-bridge/internal/logbook/i18n"
	"github.com/fabienpiette/jollymec-bridge/internal/logbook/store"
	"github.com/fabienpiette/jollymec-bridge/internal/stove"
)

// costLineDisplay is one row of a cost table.
type costLineDisplay struct {
	Label string
	Cents int64
	Money string
	// Upkeep and Pellets split Money, when pellets were bought.
	Upkeep, Pellets string
}

// costBar is one server-rendered SVG bar.
type costBar struct {
	Year   string
	Money  string
	X      int
	Y      int
	Width  int
	Height int
	LabelX int
	ValueY int
	YearY  int
}

// handleCosts renders the cost report (GET /costs).
func handleCosts(w http.ResponseWriter, r *http.Request, d Deps, t *templater) {
	rep, err := d.Store.Costs(r.Context(), d.Loc)
	if err != nil {
		http.Error(w, "failed to get costs", http.StatusInternalServerError)
		return
	}

	data := costsData{templateData: newTemplateData(r, d)}
	data.PageTitle = i18n.T(d.Lang, "nav.costs")
	data.Total = formatCost(&rep.Total, d.Lang, d.Currency)
	data.Empty = len(rep.ByYear) == 0 && len(rep.ByType) == 0 && len(rep.ByPart) == 0
	if rep.ShippingCents > 0 {
		data.Shipping = formatCost(&rep.ShippingCents, d.Lang, d.Currency)
	}

	pellets := map[string]int64{}
	for _, line := range rep.PelletsByYear {
		pellets[line.Key] = line.Cents
	}
	upkeep := rep.Total - rep.PelletsCents
	if rep.PelletsCents > 0 {
		data.Upkeep = formatCost(&upkeep, d.Lang, d.Currency)
		data.Pellets = formatCost(&rep.PelletsCents, d.Lang, d.Currency)
	}

	if !data.Empty {
		var upkeepByYear []store.CostLine
		for _, line := range rep.ByYear {
			p := pellets[line.Key]
			u := line.Cents - p
			upkeepByYear = append(upkeepByYear, store.CostLine{Key: line.Key, Cents: u})
			data.ByYear = append(data.ByYear, costLineDisplay{
				Label:   line.Key,
				Cents:   line.Cents,
				Money:   formatCost(&line.Cents, d.Lang, d.Currency),
				Upkeep:  formatCost(&u, d.Lang, d.Currency),
				Pellets: formatCost(&p, d.Lang, d.Currency),
			})
		}
		for _, line := range rep.ByType {
			data.ByType = append(data.ByType, costLineDisplay{
				Label: entryTypeLabel(store.EntryType(line.Key), d.Lang),
				Cents: line.Cents,
				Money: formatCost(&line.Cents, d.Lang, d.Currency),
			})
		}
		for _, line := range rep.ByPart {
			data.ByPart = append(data.ByPart, costLineDisplay{
				Label: line.Key,
				Cents: line.Cents,
				Money: formatCost(&line.Cents, d.Lang, d.Currency),
			})
		}
		if upkeep > 0 {
			data.Bars, data.ChartWidth, data.ChartHeight = costChart(upkeepByYear, d.Lang, d.Currency)
			data.AriaLabel = costAriaLabel(upkeep, upkeepByYear, d.Lang, d.Currency)
		}
	}

	if err := t.renderPage(w, "costs.html", data); err != nil {
		renderFailure(w, err)
	}
}

// Chart geometry. Bars use SVG presentation attributes, never inline styles,
// so the strict CSP needs no exception.
const (
	costSlotWidth  = 76
	costBarWidth   = 44
	costChartTop   = 28
	costPlotHeight = 150
	costChartMinW  = 320
)

// costChart builds one bar per year. Bars are scaled against the largest year.
func costChart(lines []store.CostLine, lang stove.Language, currency string) ([]costBar, int, int) {
	var maxCents int64
	for _, line := range lines {
		if line.Cents > maxCents {
			maxCents = line.Cents
		}
	}
	if maxCents <= 0 {
		maxCents = 1
	}

	bars := make([]costBar, 0, len(lines))
	for i, line := range lines {
		slotX := i * costSlotWidth
		height := int(math.Round(float64(line.Cents) / float64(maxCents) * costPlotHeight))
		if line.Cents > 0 && height < 2 {
			height = 2
		}
		if height > costPlotHeight {
			height = costPlotHeight
		}
		y := costChartTop + costPlotHeight - height
		valueY := y - 6
		if valueY < 12 {
			valueY = 12
		}
		bars = append(bars, costBar{
			Year:   line.Key,
			Money:  formatCost(&line.Cents, lang, currency),
			X:      slotX + (costSlotWidth-costBarWidth)/2,
			Y:      y,
			Width:  costBarWidth,
			Height: height,
			LabelX: slotX + costSlotWidth/2,
			ValueY: valueY,
			YearY:  costChartTop + costPlotHeight + 22,
		})
	}

	width := len(lines) * costSlotWidth
	if width < costChartMinW {
		width = costChartMinW
	}
	return bars, width, costChartTop + costPlotHeight + 34
}

// costAriaLabel gives the SVG chart an accessible summary of the totals.
func costAriaLabel(total int64, byYear []store.CostLine, lang stove.Language, currency string) string {
	parts := []string{i18n.T(lang, "costs.aria", formatCost(&total, lang, currency))}
	for _, line := range byYear {
		parts = append(parts, fmt.Sprintf("%s: %s", line.Key, formatCost(&line.Cents, lang, currency)))
	}
	return strings.Join(parts, " · ")
}
