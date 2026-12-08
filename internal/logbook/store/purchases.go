package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Purchase errors.
var (
	ErrDuplicateInvoice = errors.New("invoice already imported")
	ErrPurchaseLocked   = errors.New("purchase has installed parts")
	ErrNoStock          = errors.New("no stock left on that purchase line")
)

// Purchase is an invoice or receipt. Each has exactly one entry of type
// purchase, whose cost is the total paid.
type Purchase struct {
	ID, EntryID                               int64
	Supplier, InvoiceNumber, OrderRef, Source string // Source: import | manual
	ShippingCents, TotalCents                 int64  // VAT included
	Lines                                     []PurchaseLine
}

// PurchaseLine is a part bought in some quantity. UnitCents includes VAT and
// no share of shipping.
type PurchaseLine struct {
	ID, PurchaseID, PartID int64
	Quantity               int
	UnitCents              int64
	UnitHTCents            *int64
	TaxRateBP              *int
	Used                   int // installations drawn from this line
}

// PurchaseLineView is a line with its purchase date and entry.
type PurchaseLineView struct {
	PurchaseLine
	At       time.Time
	EntryID  int64
	Supplier string
}

// Left is the number of units still on the shelf.
func (l PurchaseLine) Left() int { return l.Quantity - l.Used }

// NewPurchaseLine is a line to record. Exactly one of PartID and NewPart is
// set. InstalledAt records that the part was already fitted on that date.
type NewPurchaseLine struct {
	PartID      *int64
	NewPart     *Part
	Quantity    int
	UnitCents   int64
	UnitHTCents *int64
	TaxRateBP   *int
	InstalledAt *time.Time
	// LinkInstallationID attaches an installation typed by hand earlier to
	// this line: its price then comes from the invoice and counts once.
	LinkInstallationID *int64
}

// NewPurchase is a purchase to record.
type NewPurchase struct {
	At                                        time.Time
	Title, Notes                              string
	Supplier, InvoiceNumber, OrderRef, Source string
	ShippingCents, TotalCents                 int64
	Lines                                     []NewPurchaseLine
}

func (p NewPurchase) validate() error {
	if len(p.Lines) == 0 {
		return errors.New("a purchase needs at least one line")
	}
	if p.Source != "import" && p.Source != "manual" {
		return fmt.Errorf("invalid purchase source %q", p.Source)
	}
	for i, l := range p.Lines {
		if (l.PartID == nil) == (l.NewPart == nil) {
			return fmt.Errorf("line %d: choose one part", i+1)
		}
		if l.NewPart != nil && strings.TrimSpace(l.NewPart.Name) == "" {
			return fmt.Errorf("line %d: part name is required", i+1)
		}
		if l.Quantity < 1 {
			return fmt.Errorf("line %d: quantity must be at least 1", i+1)
		}
		if l.UnitCents < 0 {
			return fmt.Errorf("line %d: negative price", i+1)
		}
		if l.InstalledAt != nil && l.LinkInstallationID != nil {
			return fmt.Errorf("line %d: either a new installation date or an existing installation", i+1)
		}
	}
	return nil
}

// CreatePurchase records the entry, the purchase, new parts, lines, usual
// prices and already-fitted installations in one transaction.
func (s *Store) CreatePurchase(ctx context.Context, p NewPurchase) (int64, error) {
	if err := p.validate(); err != nil {
		return 0, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	if err := checkDuplicate(ctx, tx, p.Supplier, p.InvoiceNumber, 0); err != nil {
		return 0, err
	}
	total := p.TotalCents
	entryID, err := addEntry(ctx, tx, Entry{At: p.At, Type: TypePurchase, Title: p.Title, Notes: p.Notes, CostCents: &total})
	if err != nil {
		return 0, err
	}
	res, err := tx.ExecContext(ctx,
		`INSERT INTO purchase (entry_id, supplier, invoice_number, order_ref, source, shipping_cents, total_cents)
		 VALUES (?, ?, ?, ?, ?, ?, ?)`,
		entryID, p.Supplier, p.InvoiceNumber, p.OrderRef, p.Source, p.ShippingCents, p.TotalCents)
	if err != nil {
		return 0, err
	}
	purchaseID, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}
	if err := insertLines(ctx, tx, purchaseID, entryID, p.At, p.Lines); err != nil {
		return 0, err
	}
	return entryID, tx.Commit()
}

func checkDuplicate(ctx context.Context, x execer, supplier, number string, exceptEntry int64) error {
	if number == "" {
		return nil
	}
	var n int
	if err := x.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM purchase WHERE supplier = ? AND invoice_number = ? AND entry_id <> ?`,
		supplier, number, exceptEntry).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return ErrDuplicateInvoice
	}
	return nil
}

func insertLines(ctx context.Context, tx *sql.Tx, purchaseID, entryID int64, at time.Time, lines []NewPurchaseLine) error {
	created := map[string]int64{} // reference → part created in this call
	for _, l := range lines {
		var partID int64
		switch {
		case l.PartID != nil:
			partID = *l.PartID
		case l.NewPart.Reference != "" && created[l.NewPart.Reference] != 0:
			partID = created[l.NewPart.Reference]
		default:
			np := *l.NewPart
			res, err := tx.ExecContext(ctx,
				`INSERT INTO part (name, reference, manufacturer, supplier, supplier_url, notes) VALUES (?, ?, ?, ?, ?, ?)`,
				np.Name, np.Reference, np.Manufacturer, np.Supplier, np.SupplierURL, np.Notes)
			if err != nil {
				return err
			}
			if partID, err = res.LastInsertId(); err != nil {
				return err
			}
			if np.Reference != "" {
				created[np.Reference] = partID
			}
		}
		res, err := tx.ExecContext(ctx,
			`INSERT INTO purchase_line (purchase_id, part_id, quantity, unit_cents, unit_ht_cents, tax_rate_bp)
			 VALUES (?, ?, ?, ?, ?, ?)`,
			purchaseID, partID, l.Quantity, l.UnitCents, nullInt(l.UnitHTCents), nullInt32(l.TaxRateBP))
		if err != nil {
			return fmt.Errorf("line for part %d: %w", partID, err)
		}
		lineID, err := res.LastInsertId()
		if err != nil {
			return err
		}
		// The usual price is the latest purchase's, whatever the import order.
		if _, err := tx.ExecContext(ctx,
			`UPDATE part SET usual_price_cents = ? WHERE id = ? AND NOT EXISTS (
			   SELECT 1 FROM purchase_line l JOIN purchase p ON p.id = l.purchase_id JOIN entry e ON e.id = p.entry_id
			   WHERE l.part_id = ? AND e.deleted_at IS NULL AND e.at > ?)`,
			l.UnitCents, partID, partID, ts(at)); err != nil {
			return err
		}
		if l.LinkInstallationID != nil {
			res, err := tx.ExecContext(ctx,
				`UPDATE installation SET purchase_line_id = ?, price_cents = ?
				 WHERE id = ? AND part_id = ? AND purchase_line_id IS NULL`,
				lineID, l.UnitCents, *l.LinkInstallationID, partID)
			if err != nil {
				return err
			}
			if n, _ := res.RowsAffected(); n != 1 {
				return fmt.Errorf("installation %d cannot be linked to this line", *l.LinkInstallationID)
			}
		}
		if l.InstalledAt != nil {
			price := l.UnitCents
			in := Installation{PartID: partID, InstalledAt: *l.InstalledAt, PriceCents: &price,
				InstallEntryID: &entryID, PurchaseLineID: &lineID}
			if err := installPast(ctx, tx, in); err != nil {
				return err
			}
		}
	}
	return nil
}

// installPast records an installation on a past date without rewriting later
// history: if the part was installed again after that date, this one is
// closed at the next installation; otherwise it replaces the older open one.
func installPast(ctx context.Context, tx *sql.Tx, in Installation) error {
	var next sql.NullString
	if err := tx.QueryRowContext(ctx,
		`SELECT MIN(installed_at) FROM installation WHERE part_id = ? AND installed_at > ?`,
		in.PartID, ts(in.InstalledAt)).Scan(&next); err != nil {
		return err
	}
	if next.Valid {
		t, err := parseTS(next.String)
		if err != nil {
			return err
		}
		in.RemovedAt, in.RemovalReason = &t, "replaced"
		_, err = installTx(ctx, tx, in, false, false, "")
		return err
	}
	_, err := installTx(ctx, tx, in, false, true, "replaced")
	return err
}

// PurchaseByNumber finds a live purchase by supplier and invoice number.
func (s *Store) PurchaseByNumber(ctx context.Context, supplier, number string) (int64, bool, error) {
	if number == "" {
		return 0, false, nil
	}
	var id int64
	err := s.db.QueryRowContext(ctx,
		`SELECT p.entry_id FROM purchase p JOIN entry e ON e.id = p.entry_id
		 WHERE p.supplier = ? AND p.invoice_number = ? AND e.deleted_at IS NULL`, supplier, number).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	return id, err == nil, err
}

// PurchaseForEntry returns the purchase recorded by an entry, with its lines.
func (s *Store) PurchaseForEntry(ctx context.Context, entryID int64) (Purchase, bool, error) {
	var p Purchase
	err := s.db.QueryRowContext(ctx,
		`SELECT id, entry_id, supplier, invoice_number, order_ref, source, shipping_cents, total_cents
		 FROM purchase WHERE entry_id = ?`, entryID).
		Scan(&p.ID, &p.EntryID, &p.Supplier, &p.InvoiceNumber, &p.OrderRef, &p.Source, &p.ShippingCents, &p.TotalCents)
	if errors.Is(err, sql.ErrNoRows) {
		return p, false, nil
	}
	if err != nil {
		return p, false, err
	}
	views, err := s.queryLines(ctx, `l.purchase_id = ?`, `l.id`, p.ID)
	if err != nil {
		return p, false, err
	}
	for _, v := range views {
		p.Lines = append(p.Lines, v.PurchaseLine)
	}
	return p, true, nil
}

const lineSelect = `SELECT l.id, l.purchase_id, l.part_id, l.quantity, l.unit_cents, l.unit_ht_cents, l.tax_rate_bp,
	(SELECT COUNT(*) FROM installation i WHERE i.purchase_line_id = l.id), e.at, e.id, p.supplier
	FROM purchase_line l JOIN purchase p ON p.id = l.purchase_id JOIN entry e ON e.id = p.entry_id
	WHERE e.deleted_at IS NULL AND `

func (s *Store) queryLines(ctx context.Context, where, order string, args ...any) ([]PurchaseLineView, error) {
	rows, err := s.db.QueryContext(ctx, lineSelect+where+` ORDER BY `+order, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PurchaseLineView
	for rows.Next() {
		var v PurchaseLineView
		var ht, bp sql.NullInt64
		var at string
		if err := rows.Scan(&v.ID, &v.PurchaseID, &v.PartID, &v.Quantity, &v.UnitCents, &ht, &bp, &v.Used,
			&at, &v.EntryID, &v.Supplier); err != nil {
			return nil, err
		}
		v.UnitHTCents = nullID(ht)
		if bp.Valid {
			b := int(bp.Int64)
			v.TaxRateBP = &b
		}
		if v.At, err = parseTS(at); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// PurchaseLinesOfPart lists a part's purchase lines, newest first.
func (s *Store) PurchaseLinesOfPart(ctx context.Context, partID int64) ([]PurchaseLineView, error) {
	return s.queryLines(ctx, `l.part_id = ?`, `e.at DESC, l.id DESC`, partID)
}

// OldestStockLine returns the oldest purchase line of a part with units left
// (first in, first out), bought on or before installedAt: a spare bought
// later cannot have been the one installed.
func (s *Store) OldestStockLine(ctx context.Context, partID int64, installedAt time.Time) (PurchaseLineView, bool, error) {
	// Purchases are dated at local midnight; compare by day.
	y, m, d := installedAt.Date()
	endOfDay := time.Date(y, m, d, 23, 59, 59, 0, installedAt.Location())
	ls, err := s.queryLines(ctx, `l.part_id = ? AND e.at <= ?`, `e.at, l.id`, partID, ts(endOfDay))
	if err != nil {
		return PurchaseLineView{}, false, err
	}
	for _, l := range ls {
		if l.Left() > 0 {
			return l, true, nil
		}
	}
	return PurchaseLineView{}, false, nil
}

// Stock is the number of units of a part bought and not yet installed.
func (s *Store) Stock(ctx context.Context, partID int64) (int, error) {
	m, err := s.stock(ctx, `AND l.part_id = ?`, partID)
	return m[partID], err
}

// StockByPart maps part id → stock, for parts ever bought.
func (s *Store) StockByPart(ctx context.Context) (map[int64]int, error) {
	return s.stock(ctx, ``)
}

func (s *Store) stock(ctx context.Context, where string, args ...any) (map[int64]int, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT l.part_id, SUM(l.quantity - (SELECT COUNT(*) FROM installation i WHERE i.purchase_line_id = l.id))
		 FROM purchase_line l JOIN purchase p ON p.id = l.purchase_id JOIN entry e ON e.id = p.entry_id
		 WHERE e.deleted_at IS NULL `+where+` GROUP BY l.part_id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	m := map[int64]int{}
	for rows.Next() {
		var id int64
		var n int
		if err := rows.Scan(&id, &n); err != nil {
			return nil, err
		}
		m[id] = n
	}
	return m, rows.Err()
}

// InstallationsFromPurchase lists installations drawn from a purchase's lines.
func (s *Store) InstallationsFromPurchase(ctx context.Context, entryID int64) ([]Installation, error) {
	return installationsFromPurchase(ctx, s.db, entryID)
}

func installationsFromPurchase(ctx context.Context, x execer, entryID int64) ([]Installation, error) {
	rows, err := x.QueryContext(ctx,
		`SELECT `+installCols+` FROM installation WHERE purchase_line_id IN
		 (SELECT l.id FROM purchase_line l JOIN purchase p ON p.id = l.purchase_id WHERE p.entry_id = ?)
		 ORDER BY installed_at, id`, entryID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Installation
	for rows.Next() {
		in, err := scanInstallation(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, in)
	}
	return out, rows.Err()
}

// ReplacePurchase rewrites a purchase's header, entry date, title, total and
// lines. Refused once any of its lines has been installed.
func (s *Store) ReplacePurchase(ctx context.Context, entryID int64, p NewPurchase) error {
	if err := p.validate(); err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var purchaseID int64
	if err := tx.QueryRowContext(ctx, `SELECT id FROM purchase WHERE entry_id = ?`, entryID).Scan(&purchaseID); err != nil {
		return err
	}
	if used, err := installationsFromPurchase(ctx, tx, entryID); err != nil {
		return err
	} else if len(used) > 0 {
		return ErrPurchaseLocked
	}
	if err := checkDuplicate(ctx, tx, p.Supplier, p.InvoiceNumber, entryID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE purchase SET supplier = ?, invoice_number = ?, order_ref = ?, shipping_cents = ?, total_cents = ? WHERE id = ?`,
		p.Supplier, p.InvoiceNumber, p.OrderRef, p.ShippingCents, p.TotalCents, purchaseID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE entry SET at = ?, title = ?, notes = ?, cost_cents = ?, updated_at = ? WHERE id = ?`,
		ts(p.At), p.Title, p.Notes, p.TotalCents, ts(time.Now()), entryID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM purchase_line WHERE purchase_id = ?`, purchaseID); err != nil {
		return err
	}
	if err := insertLines(ctx, tx, purchaseID, entryID, p.At, p.Lines); err != nil {
		return err
	}
	return tx.Commit()
}

// deletePurchase removes the purchase behind an entry being deleted, unless
// parts from it are installed. Called inside DeleteEntry's transaction.
func deletePurchase(ctx context.Context, tx *sql.Tx, entryID int64) error {
	used, err := installationsFromPurchase(ctx, tx, entryID)
	if err != nil {
		return err
	}
	if len(used) > 0 {
		return ErrPurchaseLocked
	}
	_, err = tx.ExecContext(ctx, `DELETE FROM purchase WHERE entry_id = ?`, entryID)
	return err
}

// ManualInstallations lists a part's installations typed by hand (not drawn
// from a purchase), newest first: candidates to link to an invoice line.
func (s *Store) ManualInstallations(ctx context.Context, partID int64) ([]Installation, error) {
	return s.queryInstallations(ctx, `part_id = ? AND ? = part_id AND purchase_line_id IS NULL`, partID)
}
