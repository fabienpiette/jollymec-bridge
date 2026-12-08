package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

// Part is a replaceable component of the stove.
type Part struct {
	ID                                                          int64
	Name, Reference, Manufacturer, Supplier, SupplierURL, Notes string
	UsualPriceCents                                             *int64
	PhotoID                                                     *int64
	Archived                                                    bool
}

const partCols = `id, name, reference, manufacturer, supplier, supplier_url, notes, usual_price_cents, photo_attachment_id, archived`

func scanPart(r rowScanner) (Part, error) {
	var p Part
	var price, photo sql.NullInt64
	var archived int
	if err := r.Scan(&p.ID, &p.Name, &p.Reference, &p.Manufacturer, &p.Supplier, &p.SupplierURL, &p.Notes,
		&price, &photo, &archived); err != nil {
		return Part{}, err
	}
	if price.Valid {
		v := price.Int64
		p.UsualPriceCents = &v
	}
	if photo.Valid {
		v := photo.Int64
		p.PhotoID = &v
	}
	p.Archived = archived != 0
	return p, nil
}

// AddPart inserts a part; Name is required.
func (s *Store) AddPart(ctx context.Context, p Part) (int64, error) {
	if strings.TrimSpace(p.Name) == "" {
		return 0, errors.New("part name is required")
	}
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO part (name, reference, manufacturer, supplier, supplier_url, notes, usual_price_cents, photo_attachment_id, archived)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		p.Name, p.Reference, p.Manufacturer, p.Supplier, p.SupplierURL, p.Notes,
		nullInt(p.UsualPriceCents), nullInt(p.PhotoID), boolInt(p.Archived))
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// UpdatePart saves all fields of an existing part.
func (s *Store) UpdatePart(ctx context.Context, p Part) error {
	if strings.TrimSpace(p.Name) == "" {
		return errors.New("part name is required")
	}
	res, err := s.db.ExecContext(ctx,
		`UPDATE part SET name = ?, reference = ?, manufacturer = ?, supplier = ?, supplier_url = ?, notes = ?,
		 usual_price_cents = ?, photo_attachment_id = ?, archived = ? WHERE id = ?`,
		p.Name, p.Reference, p.Manufacturer, p.Supplier, p.SupplierURL, p.Notes,
		nullInt(p.UsualPriceCents), nullInt(p.PhotoID), boolInt(p.Archived), p.ID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// ClearPartPhoto removes any part photo reference to attachmentID. It is used
// before deleting an attachment so the foreign key does not block the delete.
func (s *Store) ClearPartPhoto(ctx context.Context, attachmentID int64) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE part SET photo_attachment_id = NULL WHERE photo_attachment_id = ?`, attachmentID)
	return err
}

// Part returns one part, or ErrNotFound.
func (s *Store) Part(ctx context.Context, id int64) (Part, error) {
	p, err := scanPart(s.db.QueryRowContext(ctx, `SELECT `+partCols+` FROM part WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Part{}, ErrNotFound
	}
	return p, err
}

// Parts lists parts by name; archived ones only when includeArchived.
func (s *Store) Parts(ctx context.Context, includeArchived bool) ([]Part, error) {
	q := `SELECT ` + partCols + ` FROM part`
	if !includeArchived {
		q += ` WHERE archived = 0`
	}
	rows, err := s.db.QueryContext(ctx, q+` ORDER BY name COLLATE NOCASE, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Part
	for rows.Next() {
		p, err := scanPart(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// Installation records one part being fitted, and possibly removed.
type Installation struct {
	ID, PartID                     int64
	InstalledAt                    time.Time
	RemovedAt                      *time.Time
	InstalledHours                 float64
	RemovedHours                   *float64
	PriceCents                     *int64
	Supplier, RemovalReason, Notes string
	InstallEntryID, RemovalEntryID *int64
	// PurchaseLineID is set when the part came from stock; its price is then
	// already counted by the purchase.
	PurchaseLineID *int64
}

// Lifespan is how long an installation lasted (or has lasted so far).
type Lifespan struct {
	Days, Hours float64
	InPlace     bool
}

// Lifespan measures the installation up to RemovedAt, or now/hoursNow while in place.
func (in Installation) Lifespan(now time.Time, hoursNow float64) Lifespan {
	end, endHours := now, hoursNow
	inPlace := in.RemovedAt == nil
	if !inPlace {
		end = *in.RemovedAt
		if in.RemovedHours != nil {
			endHours = *in.RemovedHours
		} else {
			endHours = in.InstalledHours
		}
	}
	return Lifespan{Days: end.Sub(in.InstalledAt).Hours() / 24, Hours: endHours - in.InstalledHours, InPlace: inPlace}
}

const installCols = `id, part_id, installed_at, removed_at, installed_hours, removed_hours, price_cents, supplier,
	removal_reason, notes, install_entry_id, removal_entry_id, purchase_line_id`

func nullID(v sql.NullInt64) *int64 {
	if !v.Valid {
		return nil
	}
	x := v.Int64
	return &x
}

func scanInstallation(r rowScanner) (Installation, error) {
	var in Installation
	var installed string
	var removed sql.NullString
	var remHours sql.NullFloat64
	var price, instEntry, remEntry, line sql.NullInt64
	if err := r.Scan(&in.ID, &in.PartID, &installed, &removed, &in.InstalledHours, &remHours, &price,
		&in.Supplier, &in.RemovalReason, &in.Notes, &instEntry, &remEntry, &line); err != nil {
		return Installation{}, err
	}
	var err error
	if in.InstalledAt, err = parseTS(installed); err != nil {
		return Installation{}, err
	}
	if removed.Valid {
		t, err := parseTS(removed.String)
		if err != nil {
			return Installation{}, err
		}
		in.RemovedAt = &t
	}
	if remHours.Valid {
		v := remHours.Float64
		in.RemovedHours = &v
	}
	in.PriceCents, in.InstallEntryID, in.RemovalEntryID = nullID(price), nullID(instEntry), nullID(remEntry)
	in.PurchaseLineID = nullID(line)
	return in, nil
}

// Install adds in; when replaceCurrent, open installations of the same part
// are closed at in.InstalledAt with the given reason. Tasks linked to the part
// are marked done with the install entry when InstallEntryID is set and the
// installation is open. With PurchaseLineID set, the line must belong to the
// part and have a unit left, or ErrNoStock. One transaction.
func (s *Store) Install(ctx context.Context, in Installation, replaceCurrent bool, reason string) (int64, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	id, err := installTx(ctx, tx, in, true, replaceCurrent, reason)
	if err != nil {
		return 0, err
	}
	return id, tx.Commit()
}

// installTx inserts in. hoursKnown false means in.InstalledHours is not a
// real counter reading (a past date): closed installations then get no
// removal hours and linked tasks no last-done hours, never a made-up 0.
func installTx(ctx context.Context, tx *sql.Tx, in Installation, hoursKnown, replaceCurrent bool, reason string) (int64, error) {
	var hours *float64
	if hoursKnown {
		h := in.InstalledHours
		hours = &h
	}
	if in.PurchaseLineID != nil {
		var left int
		err := tx.QueryRowContext(ctx,
			`SELECT l.quantity - (SELECT COUNT(*) FROM installation i WHERE i.purchase_line_id = l.id)
			 FROM purchase_line l JOIN purchase p ON p.id = l.purchase_id JOIN entry e ON e.id = p.entry_id
			 WHERE l.id = ? AND l.part_id = ? AND e.deleted_at IS NULL`, *in.PurchaseLineID, in.PartID).Scan(&left)
		if errors.Is(err, sql.ErrNoRows) || (err == nil && left <= 0) {
			return 0, ErrNoStock
		}
		if err != nil {
			return 0, err
		}
	}
	if replaceCurrent {
		if _, err := tx.ExecContext(ctx,
			`UPDATE installation SET removed_at = ?, removed_hours = ?, removal_reason = ?, removal_entry_id = ?
			 WHERE part_id = ? AND removed_at IS NULL`,
			ts(in.InstalledAt), nullFloat(hours), reason, nullInt(in.InstallEntryID), in.PartID); err != nil {
			return 0, err
		}
	}
	var removedAt any
	if in.RemovedAt != nil {
		removedAt = ts(*in.RemovedAt)
	}
	res, err := tx.ExecContext(ctx,
		`INSERT INTO installation (part_id, installed_at, removed_at, installed_hours, removed_hours, price_cents, supplier,
		 removal_reason, notes, install_entry_id, removal_entry_id, purchase_line_id) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		in.PartID, ts(in.InstalledAt), removedAt, in.InstalledHours, nullFloat(in.RemovedHours), nullInt(in.PriceCents),
		in.Supplier, in.RemovalReason, in.Notes, nullInt(in.InstallEntryID), nullInt(in.RemovalEntryID), nullInt(in.PurchaseLineID))
	if err != nil {
		return 0, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}
	if in.InstallEntryID != nil && in.RemovedAt == nil {
		taskIDs, err := taskIDsForPart(ctx, tx, in.PartID)
		if err != nil {
			return 0, err
		}
		for _, tid := range taskIDs {
			if err := recordDone(ctx, tx, tid, *in.InstallEntryID, in.InstalledAt, hours); err != nil {
				return 0, err
			}
		}
	}
	return id, nil
}

func taskIDsForPart(ctx context.Context, x execer, partID int64) ([]int64, error) {
	rows, err := x.QueryContext(ctx, `SELECT id FROM task WHERE part_id = ?`, partID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (s *Store) queryInstallations(ctx context.Context, where string, arg int64) ([]Installation, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+installCols+` FROM installation WHERE `+where+` ORDER BY installed_at DESC, id DESC`, arg, arg)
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

// Installations lists a part's installations, newest first.
func (s *Store) Installations(ctx context.Context, partID int64) ([]Installation, error) {
	return s.queryInstallations(ctx, `part_id = ? AND ? = part_id`, partID)
}

// InstallationsForEntry lists installations whose install or removal entry is entryID.
func (s *Store) InstallationsForEntry(ctx context.Context, entryID int64) ([]Installation, error) {
	return s.queryInstallations(ctx, `(install_entry_id = ? OR removal_entry_id = ?)`, entryID)
}

// CurrentInstallation returns the open installation of a part, or nil.
func (s *Store) CurrentInstallation(ctx context.Context, partID int64) (*Installation, error) {
	in, err := scanInstallation(s.db.QueryRowContext(ctx,
		`SELECT `+installCols+` FROM installation WHERE part_id = ? AND removed_at IS NULL
		 ORDER BY installed_at DESC, id DESC LIMIT 1`, partID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &in, nil
}
