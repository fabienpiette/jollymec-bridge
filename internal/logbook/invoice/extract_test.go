package invoice

import (
	"bytes"
	"errors"
	"os"
	"reflect"
	"testing"
)

func TestExtractMinimalPDF(t *testing.T) {
	b, err := os.ReadFile("testdata/minimal.pdf")
	if err != nil {
		t.Fatal(err)
	}
	got, err := Extract(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"Hello", "World"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("tokens = %q, want %q", got, want)
	}
}

func TestExtractRejectsNonPDF(t *testing.T) {
	b := []byte("hello")
	if _, err := Extract(bytes.NewReader(b), int64(len(b))); !errors.Is(err, ErrNotPDF) {
		t.Fatalf("err = %v, want ErrNotPDF", err)
	}
}

func TestExtractRejectsBrokenPDF(t *testing.T) {
	b := []byte("%PDF-1.4\ngarbage that is not a pdf body")
	if _, err := Extract(bytes.NewReader(b), int64(len(b))); !errors.Is(err, ErrNotPDF) {
		t.Fatalf("err = %v, want ErrNotPDF", err)
	}
}
