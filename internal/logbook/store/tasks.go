package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/fabienpiette/jollymec-bridge/internal/logbook/i18n"
	"github.com/fabienpiette/jollymec-bridge/internal/stove"
)

// doneWindow is how close two completions of a task must be to count as one
// (double tap, slow network retry).
const doneWindow = 60 * time.Second

// Task is a recurring maintenance task.
type Task struct {
	ID              int64
	Name, Notes     string
	EveryHours      *float64
	EveryDays       *int
	HeatingDaysOnly bool
	SeasonDeadline  string // "MM-DD" or ""
	PartID          *int64
	LastDoneAt      *time.Time
	LastDoneHours   *float64
	WarnRatio       float64
	Enabled         bool
	BuiltinKey      string
}

// Validate checks the task definition.
func (t Task) Validate() error {
	if strings.TrimSpace(t.Name) == "" {
		return errors.New("task name is required")
	}
	if t.EveryHours == nil && t.EveryDays == nil && t.SeasonDeadline == "" {
		return errors.New("task needs an interval or a season deadline")
	}
	if t.EveryHours != nil && *t.EveryHours <= 0 {
		return errors.New("every_hours must be positive")
	}
	if t.EveryDays != nil && *t.EveryDays <= 0 {
		return errors.New("every_days must be positive")
	}
	if t.SeasonDeadline != "" {
		if _, err := time.Parse("01-02", t.SeasonDeadline); err != nil || t.SeasonDeadline == "02-29" {
			return fmt.Errorf("invalid season deadline %q (want MM-DD, not 02-29)", t.SeasonDeadline)
		}
	}
	if !(t.WarnRatio > 0 && t.WarnRatio <= 0.5) {
		return errors.New("warn_ratio must be in (0, 0.5]")
	}
	return nil
}

const taskCols = `id, name, notes, every_hours, every_days, heating_days_only, season_deadline, part_id,
	last_done_at, last_done_hours, warn_ratio, enabled, builtin_key`

func scanTask(r rowScanner) (Task, error) {
	var t Task
	var hours, lastHours sql.NullFloat64
	var days, part sql.NullInt64
	var season, lastAt, key sql.NullString
	var heating, enabled int
	if err := r.Scan(&t.ID, &t.Name, &t.Notes, &hours, &days, &heating, &season, &part,
		&lastAt, &lastHours, &t.WarnRatio, &enabled, &key); err != nil {
		return Task{}, err
	}
	if hours.Valid {
		v := hours.Float64
		t.EveryHours = &v
	}
	if days.Valid {
		v := int(days.Int64)
		t.EveryDays = &v
	}
	t.HeatingDaysOnly, t.Enabled = heating != 0, enabled != 0
	t.SeasonDeadline, t.BuiltinKey = season.String, key.String
	t.PartID = nullID(part)
	if lastAt.Valid {
		at, err := parseTS(lastAt.String)
		if err != nil {
			return Task{}, err
		}
		t.LastDoneAt = &at
	}
	if lastHours.Valid {
		v := lastHours.Float64
		t.LastDoneHours = &v
	}
	return t, nil
}

func nullStr(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func nullInt32(p *int) any {
	if p == nil {
		return nil
	}
	return *p
}

func nullTime(p *time.Time) any {
	if p == nil {
		return nil
	}
	return ts(*p)
}

func insertTask(ctx context.Context, x execer, t Task) (int64, error) {
	if err := t.Validate(); err != nil {
		return 0, err
	}
	res, err := x.ExecContext(ctx,
		`INSERT INTO task (name, notes, every_hours, every_days, heating_days_only, season_deadline, part_id,
		 last_done_at, last_done_hours, warn_ratio, enabled, builtin_key) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		t.Name, t.Notes, nullFloat(t.EveryHours), nullInt32(t.EveryDays), boolInt(t.HeatingDaysOnly),
		nullStr(t.SeasonDeadline), nullInt(t.PartID), nullTime(t.LastDoneAt), nullFloat(t.LastDoneHours),
		t.WarnRatio, boolInt(t.Enabled), nullStr(t.BuiltinKey))
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// AddTask validates and inserts a task.
func (s *Store) AddTask(ctx context.Context, t Task) (int64, error) {
	return insertTask(ctx, s.db, t)
}

// UpdateTask validates and saves all fields of an existing task.
func (s *Store) UpdateTask(ctx context.Context, t Task) error {
	if err := t.Validate(); err != nil {
		return err
	}
	res, err := s.db.ExecContext(ctx,
		`UPDATE task SET name = ?, notes = ?, every_hours = ?, every_days = ?, heating_days_only = ?, season_deadline = ?,
		 part_id = ?, last_done_at = ?, last_done_hours = ?, warn_ratio = ?, enabled = ? WHERE id = ?`,
		t.Name, t.Notes, nullFloat(t.EveryHours), nullInt32(t.EveryDays), boolInt(t.HeatingDaysOnly),
		nullStr(t.SeasonDeadline), nullInt(t.PartID), nullTime(t.LastDoneAt), nullFloat(t.LastDoneHours),
		t.WarnRatio, boolInt(t.Enabled), t.ID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) oneTask(ctx context.Context, where string, arg any) (Task, error) {
	t, err := scanTask(s.db.QueryRowContext(ctx, `SELECT `+taskCols+` FROM task WHERE `+where, arg))
	if errors.Is(err, sql.ErrNoRows) {
		return Task{}, ErrNotFound
	}
	return t, err
}

// Task returns one task, or ErrNotFound.
func (s *Store) Task(ctx context.Context, id int64) (Task, error) {
	return s.oneTask(ctx, `id = ?`, id)
}

// TaskByBuiltin returns the starter task with the given key, or ErrNotFound.
func (s *Store) TaskByBuiltin(ctx context.Context, key string) (Task, error) {
	return s.oneTask(ctx, `builtin_key = ?`, key)
}

// Tasks lists all tasks by name.
func (s *Store) Tasks(ctx context.Context) ([]Task, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+taskCols+` FROM task ORDER BY name COLLATE NOCASE, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Task
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// DeleteTask removes a task and its completion links (entries stay).
func (s *Store) DeleteTask(ctx context.Context, id int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM task_done WHERE task_id = ?`, id); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM task WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return tx.Commit()
}

// recordDone links entryID to the task and sets its last-done fields; nil
// hours (unknown) stores LastDoneHours as NULL, never a made-up 0, so the
// hours trigger has no base (reminders skip it) instead of a wrong one.
func recordDone(ctx context.Context, x execer, taskID, entryID int64, at time.Time, hours *float64) error {
	if _, err := x.ExecContext(ctx, `INSERT OR IGNORE INTO task_done (task_id, entry_id) VALUES (?, ?)`, taskID, entryID); err != nil {
		return err
	}
	// A backdated completion is recorded but never moves last-done backwards.
	_, err := x.ExecContext(ctx,
		`UPDATE task SET last_done_at = ?, last_done_hours = ? WHERE id = ? AND (last_done_at IS NULL OR last_done_at <= ?)`,
		ts(at), nullFloat(hours), taskID, ts(at))
	return err
}

// MarkDone adds e (when e.ID == 0) or links the existing entry, records the
// completion and sets LastDoneAt = e.At, LastDoneHours = hours (nil when the
// burning hours are unknown: LastDoneHours becomes nil). A second call
// within 60 s of LastDoneAt returns the previous entry id and changes nothing.
func (s *Store) MarkDone(ctx context.Context, taskID int64, e Entry, hours *float64) (int64, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	t, err := scanTask(tx.QueryRowContext(ctx, `SELECT `+taskCols+` FROM task WHERE id = ?`, taskID))
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	if err != nil {
		return 0, err
	}
	if e.ID != 0 && e.At.IsZero() {
		cur, err := scanEntry(tx.QueryRowContext(ctx,
			`SELECT `+entryCols+` FROM entry WHERE id = ? AND deleted_at IS NULL`, e.ID))
		if errors.Is(err, sql.ErrNoRows) {
			return 0, ErrNotFound
		}
		if err != nil {
			return 0, err
		}
		e.At = cur.At
	}
	if t.LastDoneAt != nil {
		d := e.At.Sub(*t.LastDoneAt)
		if d < 0 {
			d = -d
		}
		if d < doneWindow {
			var prev int64
			err := tx.QueryRowContext(ctx,
				`SELECT d.entry_id FROM task_done d JOIN entry e ON e.id = d.entry_id
				 WHERE d.task_id = ? AND e.deleted_at IS NULL
				 ORDER BY (e.at = ?) DESC, e.at DESC, d.entry_id DESC LIMIT 1`, taskID, ts(*t.LastDoneAt)).Scan(&prev)
			if err == nil {
				return prev, nil
			}
			if !errors.Is(err, sql.ErrNoRows) {
				return 0, err
			}
		}
	}
	id := e.ID
	if id == 0 {
		if id, err = addEntry(ctx, tx, e); err != nil {
			return 0, err
		}
	}
	if err := recordDone(ctx, tx, taskID, id, e.At, hours); err != nil {
		return 0, err
	}
	return id, tx.Commit()
}

// TaskHistory lists the entries that completed the task, newest first.
func (s *Store) TaskHistory(ctx context.Context, taskID int64) ([]Entry, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+entryCols+` FROM entry WHERE deleted_at IS NULL
		 AND id IN (SELECT entry_id FROM task_done WHERE task_id = ?) ORDER BY at DESC, id DESC`, taskID)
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

// starterTasks are the Botero 2 manual's recurring tasks (§08.6, §08.7).
// Names and notes come from i18n keys task.<key>.name / task.<key>.notes.
var starterTasks = []struct {
	key      string
	hours    float64
	days     int
	heating  bool
	deadline string
	hasNotes bool
}{
	{key: "ordinary_service", hours: 100},
	{key: "body_cleaning", days: 7, heating: true},
	{key: "fume_inspection", days: 30, heating: true},
	{key: "pellet_tank", days: 30, heating: true, hasNotes: true},
	{key: "door_gasket", days: 30, heating: true},
	{key: "technician_service", deadline: "10-01", hasNotes: true},
	{key: "chimney_sweep", deadline: "10-01"},
}

// SeedStarterTasks creates the starter tasks once (kv "starter_seeded"),
// named in lang; afterwards they are ordinary user data.
func (s *Store) SeedStarterTasks(ctx context.Context, lang stove.Language) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var v string
	err = tx.QueryRowContext(ctx, `SELECT value FROM kv WHERE key = 'starter_seeded'`).Scan(&v)
	if err == nil {
		return nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	for _, st := range starterTasks {
		t := Task{
			Name:            i18n.T(lang, "task."+st.key+".name"),
			HeatingDaysOnly: st.heating,
			SeasonDeadline:  st.deadline,
			WarnRatio:       0.1,
			Enabled:         true,
			BuiltinKey:      st.key,
		}
		if st.hasNotes {
			t.Notes = i18n.T(lang, "task."+st.key+".notes")
		}
		if st.hours > 0 {
			h := st.hours
			t.EveryHours = &h
		}
		if st.days > 0 {
			d := st.days
			t.EveryDays = &d
		}
		var exists int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM task WHERE builtin_key = ?`, st.key).Scan(&exists); err != nil {
			return err
		}
		if exists > 0 {
			continue
		}
		if _, err := insertTask(ctx, tx, t); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO kv(key, value) VALUES('starter_seeded', ?)`, ts(time.Now())); err != nil {
		return err
	}
	return tx.Commit()
}

// TaskIDsForEntry returns the task IDs that were completed by the given entry.
func (s *Store) TaskIDsForEntry(ctx context.Context, entryID int64) ([]int64, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT task_id FROM task_done WHERE entry_id = ?`, entryID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}
