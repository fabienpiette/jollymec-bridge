package web

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/fabienpiette/jollymec-bridge/internal/logbook/i18n"
	"github.com/fabienpiette/jollymec-bridge/internal/logbook/store"
	"github.com/fabienpiette/jollymec-bridge/internal/stove"
)

// stockText is "N en stock", or "Aucun en stock : à commander" for zero.
func stockText(lang stove.Language, n int) string {
	if n <= 0 {
		return i18n.T(lang, "stock.none")
	}
	return i18n.T(lang, "stock.count", n)
}

// longDate formats a day as "3 juil. 2025" / "3 Jul 2025".
func longDate(tm time.Time, lang stove.Language, loc *time.Location) string {
	if loc == nil {
		loc = time.Local
	}
	lt := tm.In(loc)
	if lang == stove.French {
		return fmt.Sprintf("%d %s %d", lt.Day(), monthsFR[lt.Month()-1], lt.Year())
	}
	return lt.Format("2 Jan 2006")
}

// stockLine describes the purchase line an installation would draw from.
type stockLine struct {
	Text      string // "Pris du stock (achat du 3 juil. 2025)"
	UnitCents int64
}

func oldestStock(ctx context.Context, d Deps, partID int64, at time.Time) (*stockLine, error) {
	l, ok, err := d.Store.OldestStockLine(ctx, partID, at)
	if err != nil || !ok {
		return nil, err
	}
	return &stockLine{Text: i18n.T(d.Lang, "stock.from", longDate(l.At, d.Lang, d.Loc)), UnitCents: l.UnitCents}, nil
}

// installMaybeFromStock installs in, drawing from the part's oldest stock
// line when fromStock and stock exists: the price is then the purchase's.
// The line is chosen here, at save time, never trusted from the form. If the
// last unit went meanwhile, the installation is saved as a manual one.
func installMaybeFromStock(ctx context.Context, d Deps, in store.Installation, fromStock, replace bool, reason string) (int64, error) {
	if fromStock {
		l, ok, err := d.Store.OldestStockLine(ctx, in.PartID, in.InstalledAt)
		if err != nil {
			return 0, err
		}
		if ok {
			drawn := in
			lineID, price := l.ID, l.UnitCents
			drawn.PurchaseLineID, drawn.PriceCents = &lineID, &price
			id, err := d.Store.Install(ctx, drawn, replace, reason)
			if !errors.Is(err, store.ErrNoStock) {
				return id, err
			}
		}
	}
	return d.Store.Install(ctx, in, replace, reason)
}

// entryPartOptions lists parts for the entry form's install select, with
// their stock.
func entryPartOptions(ctx context.Context, d Deps, parts []store.Part) ([]partDisplay, error) {
	stock, err := d.Store.StockByPart(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]partDisplay, 0, len(parts))
	for _, p := range parts {
		pd := partDisplay{ID: p.ID, Name: p.Name, Reference: p.Reference}
		if n, ok := stock[p.ID]; ok && n > 0 {
			pd.Stock = i18n.T(d.Lang, "stock.count", n)
		}
		out = append(out, pd)
	}
	return out, nil
}
