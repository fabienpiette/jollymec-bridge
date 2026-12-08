package web

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestHoldingRoundTrip(t *testing.T) {
	h := holding{dir: t.TempDir()}
	tok, err := h.Put(strings.NewReader("%PDF-1.4 x"), 100)
	if err != nil {
		t.Fatal(err)
	}
	f, err := h.Open(tok)
	if err != nil {
		t.Fatal(err)
	}
	f.Close()
	if err := h.Remove(tok); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Open(tok); err == nil {
		t.Fatal("open after remove")
	}
}

func TestHoldingRejectsTooLarge(t *testing.T) {
	h := holding{dir: t.TempDir()}
	if _, err := h.Put(strings.NewReader(strings.Repeat("x", 101)), 100); err == nil {
		t.Fatal("accepted 101 bytes with max 100")
	}
	left, _ := os.ReadDir(h.dir)
	if len(left) != 0 {
		t.Fatalf("partial file left: %v", left)
	}
}

func TestHoldingRejectsPathTokens(t *testing.T) {
	h := holding{dir: t.TempDir()}
	for _, tok := range []string{"../x", "ABC", "", strings.Repeat("g", 32), strings.Repeat("a", 31) + "/"} {
		if _, err := h.Open(tok); err == nil {
			t.Errorf("Open(%q) accepted", tok)
		}
		if err := h.Remove(tok); err == nil {
			t.Errorf("Remove(%q) accepted", tok)
		}
	}
}

func TestHoldingSweepRemovesOldFiles(t *testing.T) {
	h := holding{dir: t.TempDir()}
	oldTok, _ := h.Put(strings.NewReader("a"), 10)
	newTok, _ := h.Put(strings.NewReader("b"), 10)
	past := time.Now().Add(-25 * time.Hour)
	if err := os.Chtimes(filepath.Join(h.dir, oldTok+".pdf"), past, past); err != nil {
		t.Fatal(err)
	}
	n, err := h.Sweep(24 * time.Hour)
	if err != nil || n != 1 {
		t.Fatalf("swept %d, %v", n, err)
	}
	if _, err := h.Open(newTok); err != nil {
		t.Fatal("fresh file swept")
	}
	if _, err := h.Open(oldTok); err == nil {
		t.Fatal("old file kept")
	}
}

func TestSweepImportsOnMissingDir(t *testing.T) {
	if n, err := SweepImports(filepath.Join(t.TempDir(), "nope"), time.Hour); err != nil || n != 0 {
		t.Fatalf("%d %v", n, err)
	}
}
