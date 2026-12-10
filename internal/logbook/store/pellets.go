package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// PelletPurchase is a delivery of pellets. It is stored with one entry of
// type TypePellets, which owns the date, title and notes; the purchase owns
// the entry's type and cost.
type PelletPurchase struct {
	EntryID         int64
	At              time.Time // delivery
	Title, Notes    string
	Supplier, Brand string
	Bags            int
	BagKg           float64
	InvoiceNumber   string
	TotalCents      int64 // paid, VAT and delivery included
}

// Kg is the weight delivered.
func (p PelletPurchase) Kg() float64 { return float64(p.Bags) * p.BagKg }

func (p PelletPurchase) validate() error {
	switch {
	case p.Bags < 1:
		return errors.New("at least one bag is required")
	case !(p.BagKg > 0):
		return errors.New("the bag weight must be positive")
	case p.TotalCents < 0:
		return errors.New("negative total")
	}
	return nil
}

// PelletCount is the number of unopened bags left at the end of a local day.
type PelletCount struct {
	ID    int64
	Day   string // YYYY-MM-DD
	Bags  int
	BagKg float64
}

// Kg is the weight counted.
func (c PelletCount) Kg() float64 { return float64(c.Bags) * c.BagKg }

// CreatePelletPurchase records the purchase and its entry, and returns the
// entry id. ErrDuplicateInvoice when the supplier's number is already there.
func (s *Store) CreatePelletPurchase(ctx context.Context, p PelletPurchase) (int64, error) {
	if err := p.validate(); err != nil {
		return 0, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	if err := checkPelletDuplicate(ctx, tx, p); err != nil {
		return 0, err
	}
	id, err := addEntry(ctx, tx, Entry{At: p.At, Type: TypePellets, Title: p.Title, Notes: p.Notes, CostCents: &p.TotalCents})
	if err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO pellet_purchase (entry_id, supplier, brand, bags, bag_kg, invoice_number, total_cents) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		id, p.Supplier, p.Brand, p.Bags, p.BagKg, p.InvoiceNumber, p.TotalCents); err != nil {
		return 0, err
	}
	return id, tx.Commit()
}

// UpdatePelletPurchase replaces the purchase of p.EntryID and its entry's
// date, title, notes and cost.
func (s *Store) UpdatePelletPurchase(ctx context.Context, p PelletPurchase) error {
	if err := p.validate(); err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := checkPelletDuplicate(ctx, tx, p); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx,
		`UPDATE pellet_purchase SET supplier = ?, brand = ?, bags = ?, bag_kg = ?, invoice_number = ?, total_cents = ? WHERE entry_id = ?`,
		p.Supplier, p.Brand, p.Bags, p.BagKg, p.InvoiceNumber, p.TotalCents, p.EntryID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE entry SET at = ?, title = ?, notes = ?, cost_cents = ?, updated_at = ? WHERE id = ?`,
		ts(p.At), p.Title, p.Notes, p.TotalCents, ts(time.Now()), p.EntryID); err != nil {
		return err
	}
	return tx.Commit()
}

func checkPelletDuplicate(ctx context.Context, x execer, p PelletPurchase) error {
	if p.InvoiceNumber == "" {
		return nil
	}
	var n int
	if err := x.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM pellet_purchase WHERE supplier = ? AND invoice_number = ? AND entry_id <> ?`,
		p.Supplier, p.InvoiceNumber, p.EntryID).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return ErrDuplicateInvoice
	}
	return nil
}

// PelletPurchaseByNumber returns the entry of a supplier's invoice.
func (s *Store) PelletPurchaseByNumber(ctx context.Context, supplier, number string) (int64, bool, error) {
	var id int64
	err := s.db.QueryRowContext(ctx,
		`SELECT entry_id FROM pellet_purchase WHERE supplier = ? AND invoice_number = ? AND invoice_number <> ''`,
		supplier, number).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	return id, err == nil, err
}

const pelletCols = `SELECT e.id, e.at, e.title, e.notes, p.supplier, p.brand, p.bags, p.bag_kg, p.invoice_number, p.total_cents
	FROM pellet_purchase p JOIN entry e ON e.id = p.entry_id WHERE e.deleted_at IS NULL`

func scanPelletPurchase(r rowScanner) (PelletPurchase, error) {
	var p PelletPurchase
	var at string
	err := r.Scan(&p.EntryID, &at, &p.Title, &p.Notes, &p.Supplier, &p.Brand, &p.Bags, &p.BagKg, &p.InvoiceNumber, &p.TotalCents)
	if err != nil {
		return p, err
	}
	p.At, err = parseTS(at)
	return p, err
}

// PelletPurchase returns the purchase of an entry, or ErrNotFound.
func (s *Store) PelletPurchase(ctx context.Context, entryID int64) (PelletPurchase, error) {
	p, err := scanPelletPurchase(s.db.QueryRowContext(ctx, pelletCols+` AND e.id = ?`, entryID))
	if errors.Is(err, sql.ErrNoRows) {
		return p, ErrNotFound
	}
	return p, err
}

// PelletPurchases lists the purchases, oldest first.
func (s *Store) PelletPurchases(ctx context.Context) ([]PelletPurchase, error) {
	rows, err := s.db.QueryContext(ctx, pelletCols+` ORDER BY e.at, e.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PelletPurchase
	for rows.Next() {
		p, err := scanPelletPurchase(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// SetPelletCount records a count; a second one on the same day replaces it.
func (s *Store) SetPelletCount(ctx context.Context, c PelletCount) error {
	if _, err := time.Parse(time.DateOnly, c.Day); err != nil {
		return fmt.Errorf("count day: %w", err)
	}
	if c.Bags < 0 || !(c.BagKg > 0) {
		return errors.New("invalid count")
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO pellet_count (day, bags, bag_kg) VALUES (?, ?, ?)
		 ON CONFLICT(day) DO UPDATE SET bags = excluded.bags, bag_kg = excluded.bag_kg`, c.Day, c.Bags, c.BagKg)
	return err
}

// PelletCounts lists the counts, oldest first.
func (s *Store) PelletCounts(ctx context.Context) ([]PelletCount, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, day, bags, bag_kg FROM pellet_count ORDER BY day`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PelletCount
	for rows.Next() {
		var c PelletCount
		if err := rows.Scan(&c.ID, &c.Day, &c.Bags, &c.BagKg); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// DeletePelletCount removes a count, or returns ErrNotFound.
func (s *Store) DeletePelletCount(ctx context.Context, id int64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM pellet_count WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// AllDayStats lists every recorded day, oldest first.
func (s *Store) AllDayStats(ctx context.Context) ([]DayStat, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT day, burn_hours, kg FROM day_stats ORDER BY day`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []DayStat
	for rows.Next() {
		var d DayStat
		if err := rows.Scan(&d.Day, &d.BurnHours, &d.Kg); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}
