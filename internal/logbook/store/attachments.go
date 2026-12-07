package store

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"
)

// Attachment is an uploaded file attached to an entry, part or installation.
type Attachment struct {
	ID        int64
	OwnerKind string // entry | part | installation
	OwnerID   int64
	Filename  string
	Mime      string
	Size      int64
	SHA256    string
	CreatedAt time.Time
}

var (
	ErrTooLarge = errors.New("file too large")
	ErrFileType = errors.New("file type not allowed")
)

const maxFilenameRunes = 200

var heicBrands = map[string]bool{"heic": true, "heix": true, "mif1": true, "msf1": true, "hevc": true}

// detectMime sniffs head (the first bytes of a file) and returns an allowed
// mime type, or "" when the type is not allowed.
func detectMime(head []byte) string {
	if len(head) >= 12 && string(head[4:8]) == "ftyp" && heicBrands[string(head[8:12])] {
		return "image/heic"
	}
	switch m := http.DetectContentType(head); m {
	case "image/jpeg", "image/png", "image/webp", "application/pdf":
		return m
	}
	return ""
}

// isBidiControl reports whether r is a Unicode bidi formatting control that
// could be used to spoof a filename in the browser.
func isBidiControl(r rune) bool {
	return (r >= 0x202A && r <= 0x202E) || (r >= 0x2066 && r <= 0x2069)
}

func sanitizeFilename(name string) string {
	if i := strings.LastIndexAny(name, `/\`); i >= 0 {
		name = name[i+1:]
	}
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || isBidiControl(r) {
			return -1
		}
		return r
	}, name)
	if r := []rune(name); len(r) > maxFilenameRunes {
		name = string(r[:maxFilenameRunes])
	}
	name = strings.TrimSpace(name)
	if name == "" || name == "." || name == ".." {
		return "file"
	}
	return name
}

const attachmentCols = `id, owner_kind, owner_id, filename, mime, size, sha256, created_at`

func scanAttachment(r rowScanner) (Attachment, error) {
	var a Attachment
	var created string
	if err := r.Scan(&a.ID, &a.OwnerKind, &a.OwnerID, &a.Filename, &a.Mime, &a.Size, &a.SHA256, &created); err != nil {
		return Attachment{}, err
	}
	t, err := parseTS(created)
	if err != nil {
		return Attachment{}, err
	}
	a.CreatedAt = t
	return a, nil
}

// validSHA256 accepts only the lowercase hex digests this store writes. It
// also makes the path helper safe against traversal through a corrupt row.
func validSHA256(sha string) bool {
	if len(sha) != 64 {
		return false
	}
	for i := 0; i < len(sha); i++ {
		c := sha[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

func (s *Store) filePath(sha string) (rel, abs string) {
	if !validSHA256(sha) {
		return "", ""
	}
	rel = filepath.Join("files", sha[:2], sha)
	return rel, filepath.Join(s.dir, rel)
}

// AddAttachment validates and stores r (at most maxBytes) under files/<sha[:2]>/<sha>
// and records a row. Nothing is left on disk on error.
func (s *Store) AddAttachment(ctx context.Context, ownerKind string, ownerID int64, filename string, r io.Reader, maxBytes int64) (Attachment, error) {
	lr := io.LimitReader(r, maxBytes+1)
	head := make([]byte, 512)
	n, err := io.ReadFull(lr, head)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return Attachment{}, err
	}
	head = head[:n]
	if int64(n) > maxBytes {
		return Attachment{}, ErrTooLarge
	}
	mime := detectMime(head)
	if mime == "" {
		return Attachment{}, ErrFileType
	}

	tmp, err := os.CreateTemp(filepath.Join(s.dir, "files"), ".upload-*")
	if err != nil {
		return Attachment{}, err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName) // no-op after a successful rename
	h := sha256.New()
	size, err := io.Copy(io.MultiWriter(tmp, h), io.MultiReader(bytes.NewReader(head), lr))
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return Attachment{}, err
	}
	if size > maxBytes {
		return Attachment{}, ErrTooLarge
	}
	sha := hex.EncodeToString(h.Sum(nil))
	rel, abs := s.filePath(sha)

	s.fileMu.Lock()
	defer s.fileMu.Unlock()
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		return Attachment{}, err
	}
	if err := os.Chmod(tmpName, 0o644); err != nil {
		return Attachment{}, err
	}
	if err := os.Rename(tmpName, abs); err != nil {
		return Attachment{}, err
	}
	now := time.Now().UTC()
	filename = sanitizeFilename(filename)
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO attachment(owner_kind, owner_id, filename, mime, size, sha256, stored_name, created_at)
		 VALUES(?, ?, ?, ?, ?, ?, ?, ?)`,
		ownerKind, ownerID, filename, mime, size, sha, rel, ts(now))
	if err != nil {
		s.removeIfUnreferenced(ctx, sha)
		return Attachment{}, fmt.Errorf("insert attachment: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return Attachment{}, err
	}
	return Attachment{ID: id, OwnerKind: ownerKind, OwnerID: ownerID, Filename: filename,
		Mime: mime, Size: size, SHA256: sha, CreatedAt: parseOrZero(ts(now))}, nil
}

func parseOrZero(v string) time.Time { t, _ := parseTS(v); return t }

// removeIfUnreferenced deletes the blob for sha when no row uses it. Caller holds fileMu.
func (s *Store) removeIfUnreferenced(ctx context.Context, sha string) error {
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM attachment WHERE sha256 = ?`, sha).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return nil
	}
	rel, abs := s.filePath(sha)
	if rel == "" {
		return nil
	}
	if err := os.Remove(abs); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// Attachments lists the attachments of an owner, oldest first.
func (s *Store) Attachments(ctx context.Context, ownerKind string, ownerID int64) ([]Attachment, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+attachmentCols+` FROM attachment WHERE owner_kind = ? AND owner_id = ? ORDER BY id`, ownerKind, ownerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Attachment
	for rows.Next() {
		a, err := scanAttachment(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// Attachment returns one attachment or ErrNotFound.
func (s *Store) Attachment(ctx context.Context, id int64) (Attachment, error) {
	a, err := scanAttachment(s.db.QueryRowContext(ctx, `SELECT `+attachmentCols+` FROM attachment WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Attachment{}, ErrNotFound
	}
	return a, err
}

// OpenAttachment opens the stored file for reading.
func (s *Store) OpenAttachment(a Attachment) (*os.File, error) {
	rel, abs := s.filePath(a.SHA256)
	if rel == "" {
		return nil, ErrNotFound
	}
	return os.Open(abs)
}

// DeleteAttachment removes the row, and the file when no other row shares its hash.
func (s *Store) DeleteAttachment(ctx context.Context, id int64) error {
	s.fileMu.Lock()
	defer s.fileMu.Unlock()
	var sha string
	err := s.db.QueryRowContext(ctx, `SELECT sha256 FROM attachment WHERE id = ?`, id).Scan(&sha)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if _, err := s.db.ExecContext(ctx, `DELETE FROM attachment WHERE id = ?`, id); err != nil {
		return err
	}
	return s.removeIfUnreferenced(ctx, sha)
}
