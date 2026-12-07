package store

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOpenCreatesSchemaIdempotent(t *testing.T) {
	dir := t.TempDir()
	for i := 0; i < 2; i++ {
		s, err := Open(dir)
		if err != nil {
			t.Fatalf("open #%d: %v", i, err)
		}
		v, ok, err := s.GetKV(context.Background(), "schema_version")
		if err != nil || !ok || v != "1" {
			t.Fatalf("schema_version = %q, %v, %v", v, ok, err)
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
	}
	if fi, err := os.Stat(filepath.Join(dir, "files")); err != nil || !fi.IsDir() {
		t.Fatalf("files dir missing: %v", err)
	}
}

func TestKVRoundTrip(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	if err := s.SetKV(ctx, "a", "1"); err != nil {
		t.Fatal(err)
	}
	if v, ok, err := s.GetKV(ctx, "a"); err != nil || !ok || v != "1" {
		t.Fatalf("got %q %v %v", v, ok, err)
	}
	if err := s.SetKV(ctx, "a", "2"); err != nil {
		t.Fatal(err)
	}
	if v, _, _ := s.GetKV(ctx, "a"); v != "2" {
		t.Fatalf("overwrite got %q", v)
	}
	if v, ok, err := s.GetKV(ctx, "missing"); err != nil || ok || v != "" {
		t.Fatalf("missing got %q %v %v", v, ok, err)
	}
}

func TestFirstRunStable(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	a, err := s.FirstRun(context.Background())
	if err != nil || a.IsZero() {
		t.Fatalf("first: %v %v", a, err)
	}
	s.Close()
	s, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	b, err := s.FirstRun(context.Background())
	if err != nil || !a.Equal(b) {
		t.Fatalf("second %v != %v (%v)", b, a, err)
	}
}

func TestOpenFailsOnReadOnlyDir(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory modes")
	}
	dir := filepath.Join(t.TempDir(), "ro")
	if err := os.Mkdir(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	_, err := Open(dir)
	if err == nil || !strings.Contains(err.Error(), dir) {
		t.Fatalf("err = %v, want mention of %s", err, dir)
	}
}
