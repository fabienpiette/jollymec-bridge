package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// AddSession records a login and forgets the expired ones.
func (s *Store) AddSession(ctx context.Context, hash, subject, name string, expires time.Time) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM session WHERE expires_at <= ?`, time.Now().Unix()); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO session (hash, subject, name, expires_at) VALUES (?, ?, ?, ?)`,
		hash, subject, name, expires.Unix())
	return err
}

// Session returns the subject and name of a session valid at now, or "".
func (s *Store) Session(ctx context.Context, hash string, now time.Time) (subject, name string, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT subject, name FROM session WHERE hash = ? AND expires_at > ?`,
		hash, now.Unix()).Scan(&subject, &name)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", nil
	}
	return subject, name, err
}

// DeleteSession ends a session.
func (s *Store) DeleteSession(ctx context.Context, hash string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM session WHERE hash = ?`, hash)
	return err
}
