package store

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"strings"
	"time"

	"modernc.org/sqlite"
)

func init() {
	// SQLite's lower() folds ASCII only; the search needs full Unicode.
	err := sqlite.RegisterDeterministicScalarFunction("go_lower", 1,
		func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
			if s, ok := args[0].(string); ok {
				return strings.ToLower(s), nil
			}
			return args[0], nil
		})
	if err != nil {
		panic(err)
	}
}

// EntryType classifies a timeline entry.
type EntryType string

// Entry types.
const (
	TypeService      EntryType = "service"
	TypeCleaning     EntryType = "cleaning"
	TypeRepair       EntryType = "repair"
	TypeTechnician   EntryType = "technician"
	TypeChimneySweep EntryType = "chimney_sweep"
	TypeRefill       EntryType = "refill"
	TypeAlarm        EntryType = "alarm"
	TypeSummary      EntryType = "summary"
	TypeNote         EntryType = "note"
	TypePurchase     EntryType = "purchase"
	TypePellets      EntryType = "pellets"
)

// Valid reports whether t is a known entry type.
func (t EntryType) Valid() bool {
	switch t {
	case TypeService, TypeCleaning, TypeRepair, TypeTechnician, TypeChimneySweep,
		TypeRefill, TypeAlarm, TypeSummary, TypeNote, TypePurchase, TypePellets:
		return true
	}
	return false
}

// Purchased reports whether entries of type t belong to a purchase record
// (parts or pellets), which owns their type and cost.
func (t EntryType) Purchased() bool { return t == TypePurchase || t == TypePellets }

// Entry is one event on the timeline. By is "" when unknown.
type Entry struct {
	ID          int64
	At          time.Time
	Type        EntryType
	Title       string
	Notes       string
	CostCents   *int64
	By          string
	Source      string // "manual" | "auto"
	BurnHoursAt *float64
	Hidden      bool
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// ErrAutoEntry is returned when deleting an automatic entry.
var ErrAutoEntry = errors.New("automatic entries cannot be deleted")

// EntryFilter selects entries. Year is bucketed in Loc (nil = time.Local).
// The keyset cursor (BeforeAt, BeforeID) returns entries strictly older than
// that position; Limit defaults to 50.
type EntryFilter struct {
	Types         []EntryType
	Year          int
	Loc           *time.Location
	PartID        int64
	Query         string
	IncludeHidden bool
	BeforeAt      time.Time
	BeforeID      int64
	Limit         int
}

func ts(t time.Time) string { return t.UTC().Format(time.RFC3339) }

func parseTS(s string) (time.Time, error) { return time.Parse(time.RFC3339, s) }

const entryCols = `id, at, type, title, notes, cost_cents, by, source, burn_hours_at, hidden, created_at, updated_at`

type rowScanner interface{ Scan(dest ...any) error }

func scanEntry(r rowScanner) (Entry, error) {
	var e Entry
	var at, typ, created, updated string
	var cost sql.NullInt64
	var burn sql.NullFloat64
	var hidden int
	if err := r.Scan(&e.ID, &at, &typ, &e.Title, &e.Notes, &cost, &e.By, &e.Source, &burn, &hidden, &created, &updated); err != nil {
		return Entry{}, err
	}
	var err error
	if e.At, err = parseTS(at); err != nil {
		return Entry{}, err
	}
	if e.CreatedAt, err = parseTS(created); err != nil {
		return Entry{}, err
	}
	if e.UpdatedAt, err = parseTS(updated); err != nil {
		return Entry{}, err
	}
	e.Type = EntryType(typ)
	if cost.Valid {
		v := cost.Int64
		e.CostCents = &v
	}
	if burn.Valid {
		v := burn.Float64
		e.BurnHoursAt = &v
	}
	e.Hidden = hidden != 0
	return e, nil
}

func nullInt(p *int64) any {
	if p == nil {
		return nil
	}
	return *p
}

func nullFloat(p *float64) any {
	if p == nil {
		return nil
	}
	return *p
}

// execer is satisfied by *sql.DB and *sql.Tx.
type execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// AddEntry inserts an entry and returns its id. Source defaults to "manual".
// Purchase entries are created only by CreatePurchase and CreatePelletPurchase.
func (s *Store) AddEntry(ctx context.Context, e Entry) (int64, error) {
	if e.Type.Purchased() {
		return 0, errors.New("purchase entries are created with their purchase")
	}
	return addEntry(ctx, s.db, e)
}

func addEntry(ctx context.Context, x execer, e Entry) (int64, error) {
	if !e.Type.Valid() {
		return 0, fmt.Errorf("invalid entry type %q", e.Type)
	}
	if strings.TrimSpace(e.Title) == "" {
		return 0, errors.New("entry title is required")
	}
	if e.Source == "" {
		e.Source = "manual"
	}
	if e.Source != "manual" && e.Source != "auto" {
		return 0, fmt.Errorf("invalid entry source %q", e.Source)
	}
	now := time.Now().UTC()
	res, err := x.ExecContext(ctx,
		`INSERT INTO entry (at, type, title, notes, cost_cents, by, source, burn_hours_at, hidden, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		ts(e.At), string(e.Type), e.Title, e.Notes, nullInt(e.CostCents), e.By, e.Source,
		nullFloat(e.BurnHoursAt), boolInt(e.Hidden), ts(now), ts(now))
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// UpdateEntry saves changes. For automatic entries only Notes, CostCents and
// Hidden change; a purchase entry keeps its type and total (the purchase owns
// them), and no entry can become a purchase.
func (s *Store) UpdateEntry(ctx context.Context, e Entry) error {
	cur, err := s.Entry(ctx, e.ID)
	if err != nil {
		return err
	}
	now := ts(time.Now())
	if cur.Source == "auto" {
		_, err = s.db.ExecContext(ctx,
			`UPDATE entry SET notes = ?, cost_cents = ?, hidden = ?, updated_at = ? WHERE id = ? AND deleted_at IS NULL`,
			e.Notes, nullInt(e.CostCents), boolInt(e.Hidden), now, e.ID)
		return err
	}
	switch {
	case cur.Type.Purchased():
		// The purchase owns the type and the total paid.
		e.Type, e.CostCents = cur.Type, cur.CostCents
	case e.Type.Purchased():
		return errors.New("an entry cannot become a purchase")
	}
	if !e.Type.Valid() {
		return fmt.Errorf("invalid entry type %q", e.Type)
	}
	if strings.TrimSpace(e.Title) == "" {
		return errors.New("entry title is required")
	}
	_, err = s.db.ExecContext(ctx,
		`UPDATE entry SET at = ?, type = ?, title = ?, notes = ?, cost_cents = ?, by = ?, burn_hours_at = ?, hidden = ?, updated_at = ?
		 WHERE id = ? AND deleted_at IS NULL`,
		ts(e.At), string(e.Type), e.Title, e.Notes, nullInt(e.CostCents), e.By, nullFloat(e.BurnHoursAt),
		boolInt(e.Hidden), now, e.ID)
	return err
}

// Entry returns a non-deleted entry, or ErrNotFound.
func (s *Store) Entry(ctx context.Context, id int64) (Entry, error) {
	e, err := scanEntry(s.db.QueryRowContext(ctx,
		`SELECT `+entryCols+` FROM entry WHERE id = ? AND deleted_at IS NULL`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Entry{}, ErrNotFound
	}
	return e, err
}

// DeleteEntry soft-deletes a manual entry; automatic ones return ErrAutoEntry.
func (s *Store) DeleteEntry(ctx context.Context, id int64) error {
	e, err := s.Entry(ctx, id)
	if err != nil {
		return err
	}
	if e.Source == "auto" {
		return ErrAutoEntry
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if e.Type == TypePurchase {
		// Removing the purchase frees its invoice number and its stock.
		if err := deletePurchase(ctx, tx, id); err != nil {
			return err
		}
	}
	if e.Type == TypePellets {
		if _, err := tx.ExecContext(ctx, `DELETE FROM pellet_purchase WHERE entry_id = ?`, id); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE entry SET deleted_at = ? WHERE id = ?`, ts(time.Now()), id); err != nil {
		return err
	}
	return tx.Commit()
}

// SetHidden hides or shows an entry.
func (s *Store) SetHidden(ctx context.Context, id int64, hidden bool) error {
	res, err := s.db.ExecContext(ctx,
		`UPDATE entry SET hidden = ?, updated_at = ? WHERE id = ? AND deleted_at IS NULL`,
		boolInt(hidden), ts(time.Now()), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// Entries lists entries newest first by (at, id).
func (s *Store) Entries(ctx context.Context, f EntryFilter) ([]Entry, error) {
	where := []string{"deleted_at IS NULL"}
	var args []any
	if len(f.Types) > 0 {
		ph := make([]string, len(f.Types))
		for i, t := range f.Types {
			ph[i] = "?"
			args = append(args, string(t))
		}
		where = append(where, "type IN ("+strings.Join(ph, ",")+")")
	}
	if f.Year != 0 {
		loc := f.Loc
		if loc == nil {
			loc = time.Local
		}
		from := time.Date(f.Year, 1, 1, 0, 0, 0, 0, loc)
		to := time.Date(f.Year+1, 1, 1, 0, 0, 0, 0, loc)
		where = append(where, "at >= ? AND at < ?")
		args = append(args, ts(from), ts(to))
	}
	if f.PartID != 0 {
		where = append(where, `id IN (SELECT install_entry_id FROM installation WHERE part_id = ? AND install_entry_id IS NOT NULL
			UNION SELECT removal_entry_id FROM installation WHERE part_id = ? AND removal_entry_id IS NOT NULL)`)
		args = append(args, f.PartID, f.PartID)
	}
	if q := strings.TrimSpace(f.Query); q != "" {
		// SQLite lower() only folds ASCII, so fold both sides in Go.
		where = append(where, "go_lower(title || ' ' || notes) LIKE ? ESCAPE '\\'")
		args = append(args, "%"+likeEscape(strings.ToLower(q))+"%")
	}
	if !f.IncludeHidden {
		where = append(where, "hidden = 0")
	}
	if !f.BeforeAt.IsZero() {
		where = append(where, "(at < ? OR (at = ? AND id < ?))")
		args = append(args, ts(f.BeforeAt), ts(f.BeforeAt), f.BeforeID)
	}
	limit := f.Limit
	if limit <= 0 {
		limit = 50
	}
	args = append(args, limit)
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+entryCols+` FROM entry WHERE `+strings.Join(where, " AND ")+` ORDER BY at DESC, id DESC LIMIT ?`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Entry
	for rows.Next() {
		e, err := scanEntry(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func likeEscape(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

// LastEntryOfType returns the most recent non-deleted entry of type t, or ErrNotFound.
func (s *Store) LastEntryOfType(ctx context.Context, t EntryType) (Entry, error) {
	e, err := scanEntry(s.db.QueryRowContext(ctx,
		`SELECT `+entryCols+` FROM entry WHERE type = ? AND deleted_at IS NULL ORDER BY at DESC, id DESC LIMIT 1`, string(t)))
	if errors.Is(err, sql.ErrNoRows) {
		return Entry{}, ErrNotFound
	}
	return e, err
}

// CountEntries counts non-deleted entries of type t with from <= at < to.
func (s *Store) CountEntries(ctx context.Context, t EntryType, from, to time.Time) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM entry WHERE type = ? AND deleted_at IS NULL AND at >= ? AND at < ?`,
		string(t), ts(from), ts(to)).Scan(&n)
	return n, err
}
