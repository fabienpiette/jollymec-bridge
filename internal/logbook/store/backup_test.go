package store

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestBackupContainsDBAndFiles(t *testing.T) {
	s, ctx := openTest(t), context.Background()
	if _, err := s.AddEntry(ctx, Entry{At: time.Now(), Type: TypeNote, Source: "manual", Title: "hello"}); err != nil {
		t.Fatal(err)
	}
	a, err := s.AddAttachment(ctx, "entry", 1, "a.pdf", bytes.NewReader(samplePDF), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	junk := filepath.Join(s.Dir(), "files", ".upload-123")
	if err := os.WriteFile(junk, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := s.WriteBackup(ctx, &buf); err != nil {
		t.Fatal(err)
	}
	out := t.TempDir()
	zr, err := gzip.NewReader(&buf)
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(zr)
	var names []string
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		names = append(names, h.Name)
		if h.Typeflag != tar.TypeReg {
			continue
		}
		dst := filepath.Join(out, h.Name)
		os.MkdirAll(filepath.Dir(dst), 0o755)
		f, _ := os.Create(dst)
		io.Copy(f, tr)
		f.Close()
	}
	for _, n := range names {
		if strings.Contains(n, ".upload-") {
			t.Fatalf("temp file archived: %s", n)
		}
	}
	rel := filepath.ToSlash(filepath.Join("files", a.SHA256[:2], a.SHA256))
	if _, err := os.Stat(filepath.Join(out, rel)); err != nil {
		t.Fatalf("attachment missing from %v: %v", names, err)
	}
	s2, err := Open(out)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	es, err := s2.Entries(ctx, EntryFilter{})
	if err != nil || len(es) != 1 || es[0].Title != "hello" {
		t.Fatalf("entries %+v, %v", es, err)
	}
	if left, _ := os.ReadDir(filepath.Join(s.Dir(), "tmp")); len(left) != 0 {
		t.Fatalf("tmp not empty: %v", left)
	}
}
