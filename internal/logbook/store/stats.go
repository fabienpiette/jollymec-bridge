package store

import (
	"context"
	"database/sql"
	"errors"
	"sort"
	"strconv"
	"time"
)

// DayStat is the burn hours and pellet kilograms of one local day.
type DayStat struct {
	Day       string // YYYY-MM-DD
	BurnHours float64
	Kg        float64
}

// AddDayStats adds hours and kg to the day's totals, creating the row if needed.
func (s *Store) AddDayStats(ctx context.Context, day string, hours, kg float64) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO day_stats(day, burn_hours, kg) VALUES(?, ?, ?)
		 ON CONFLICT(day) DO UPDATE SET burn_hours = burn_hours + excluded.burn_hours, kg = kg + excluded.kg`,
		day, hours, kg)
	return err
}

// DayStat returns the totals of day, or the zero value when absent.
func (s *Store) DayStat(ctx context.Context, day string) (DayStat, error) {
	d := DayStat{Day: day}
	err := s.db.QueryRowContext(ctx, `SELECT burn_hours, kg FROM day_stats WHERE day = ?`, day).Scan(&d.BurnHours, &d.Kg)
	if errors.Is(err, sql.ErrNoRows) {
		return DayStat{}, nil
	}
	if err != nil {
		return DayStat{}, err
	}
	return d, nil
}

// HeatingDaysSince counts the days after since's local day (in loc) that burned
// at least one hour.
func (s *Store) HeatingDaysSince(ctx context.Context, since time.Time, loc *time.Location) (int, error) {
	if loc == nil {
		loc = time.Local
	}
	var n int
	err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM day_stats WHERE day > ? AND burn_hours >= 1`,
		since.In(loc).Format("2006-01-02")).Scan(&n)
	return n, err
}

// CostLine is one aggregated cost bucket.
type CostLine struct {
	Key   string
	Cents int64
}

// CostReport aggregates spending. ByType sums entry costs only; installation
// prices count in ByPart, ByYear and Total.
type CostReport struct {
	ByYear, ByType, ByPart []CostLine
	Total                  int64
	// ShippingCents is the purchases' shipping (VAT included). It is part of
	// the purchase entries' cost, shown apart from the per-part lines.
	ShippingCents int64
	// PelletsCents is the pellet purchases' share of Total.
	PelletsCents  int64
	PelletsByYear []CostLine
}

// Costs sums entry costs (deleted entries excluded, hidden included) and the
// prices of installations not drawn from stock, bucketing years in loc. A
// purchase counts once, through its entry; ByPart also lists purchase lines.
func (s *Store) Costs(ctx context.Context, loc *time.Location) (CostReport, error) {
	if loc == nil {
		loc = time.Local
	}
	var rep CostReport
	years, types, parts := map[string]int64{}, map[string]int64{}, map[string]int64{}
	pellets := map[string]int64{}
	year := func(at string) (string, error) {
		t, err := parseTS(at)
		if err != nil {
			return "", err
		}
		return strconv.Itoa(t.In(loc).Year()), nil
	}

	rows, err := s.db.QueryContext(ctx,
		`SELECT at, type, cost_cents FROM entry WHERE deleted_at IS NULL AND cost_cents IS NOT NULL`)
	if err != nil {
		return rep, err
	}
	for rows.Next() {
		var at, typ string
		var c int64
		if err := rows.Scan(&at, &typ, &c); err != nil {
			rows.Close()
			return rep, err
		}
		y, err := year(at)
		if err != nil {
			rows.Close()
			return rep, err
		}
		years[y] += c
		types[typ] += c
		if EntryType(typ) == TypePellets {
			pellets[y] += c
			rep.PelletsCents += c
		}
		rep.Total += c
	}
	if err := rows.Close(); err != nil {
		return rep, err
	}
	if err := rows.Err(); err != nil {
		return rep, err
	}

	rows, err = s.db.QueryContext(ctx,
		`SELECT i.installed_at, p.name, i.price_cents FROM installation i JOIN part p ON p.id = i.part_id
		 WHERE i.price_cents IS NOT NULL AND i.purchase_line_id IS NULL`)
	if err != nil {
		return rep, err
	}
	for rows.Next() {
		var at, name string
		var c int64
		if err := rows.Scan(&at, &name, &c); err != nil {
			rows.Close()
			return rep, err
		}
		y, err := year(at)
		if err != nil {
			rows.Close()
			return rep, err
		}
		years[y] += c
		parts[name] += c
		rep.Total += c
	}
	if err := rows.Close(); err != nil {
		return rep, err
	}
	if err := rows.Err(); err != nil {
		return rep, err
	}

	rows, err = s.db.QueryContext(ctx,
		`SELECT p.name, SUM(l.quantity * l.unit_cents) FROM purchase_line l
		 JOIN part p ON p.id = l.part_id JOIN purchase pu ON pu.id = l.purchase_id JOIN entry e ON e.id = pu.entry_id
		 WHERE e.deleted_at IS NULL GROUP BY p.id`)
	if err != nil {
		return rep, err
	}
	for rows.Next() {
		var name string
		var c int64
		if err := rows.Scan(&name, &c); err != nil {
			rows.Close()
			return rep, err
		}
		parts[name] += c
	}
	if err := rows.Close(); err != nil {
		return rep, err
	}
	if err := s.db.QueryRowContext(ctx,
		`SELECT COALESCE(SUM(pu.shipping_cents), 0) FROM purchase pu JOIN entry e ON e.id = pu.entry_id
		 WHERE e.deleted_at IS NULL`).Scan(&rep.ShippingCents); err != nil {
		return rep, err
	}

	rep.PelletsByYear = lines(pellets)
	rep.ByYear, rep.ByType, rep.ByPart = lines(years), lines(types), lines(parts)
	return rep, nil
}

func lines(m map[string]int64) []CostLine {
	out := make([]CostLine, 0, len(m))
	for k, v := range m {
		out = append(out, CostLine{k, v})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}
