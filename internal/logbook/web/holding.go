package web

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// holding keeps uploaded invoices between the upload and the confirmation,
// outside the database. Files are named <32 hex>.pdf; anything abandoned is
// swept after a day.
type holding struct{ dir string }

var holdTokenRe = regexp.MustCompile(`^[0-9a-f]{32}$`)

var (
	errBadHoldToken = errors.New("invalid upload token")
	errTooLarge     = errors.New("upload too large")
)

func holdingFor(dataDir string) holding { return holding{dir: filepath.Join(dataDir, "import")} }

func (h holding) path(token string) (string, error) {
	if !holdTokenRe.MatchString(token) {
		return "", errBadHoldToken
	}
	return filepath.Join(h.dir, token+".pdf"), nil
}

// Put stores r (at most max bytes) and returns its token.
func (h holding) Put(r io.Reader, max int64) (string, error) {
	if err := os.MkdirAll(h.dir, 0o755); err != nil {
		return "", err
	}
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	token := hex.EncodeToString(b)
	p, _ := h.path(token)
	f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	n, err := io.Copy(f, io.LimitReader(r, max+1))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil && n > max {
		err = errTooLarge
	}
	if err != nil {
		os.Remove(p)
		return "", err
	}
	return token, nil
}

// Open opens a held file.
func (h holding) Open(token string) (*os.File, error) {
	p, err := h.path(token)
	if err != nil {
		return nil, err
	}
	return os.Open(p)
}

// Remove deletes a held file.
func (h holding) Remove(token string) error {
	p, err := h.path(token)
	if err != nil {
		return err
	}
	return os.Remove(p)
}

// Sweep deletes held files older than olderThan and returns how many.
func (h holding) Sweep(olderThan time.Duration) (int, error) {
	entries, err := os.ReadDir(h.dir)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	cutoff := time.Now().Add(-olderThan)
	n := 0
	for _, e := range entries {
		if !holdTokenRe.MatchString(strings.TrimSuffix(e.Name(), ".pdf")) {
			continue
		}
		info, err := e.Info()
		if err != nil || info.ModTime().After(cutoff) {
			continue
		}
		if os.Remove(filepath.Join(h.dir, e.Name())) == nil {
			n++
		}
	}
	return n, nil
}

// SweepImports removes abandoned invoice uploads under dataDir.
func SweepImports(dataDir string, olderThan time.Duration) (int, error) {
	return holdingFor(dataDir).Sweep(olderThan)
}
