package store

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var (
	samplePDF  = []byte("%PDF-1.4\n1 0 obj\n<<>>\nendobj\n")
	sampleJPEG = []byte("\xff\xd8\xff\xe0\x00\x10JFIF\x00\x01\x01\x00\x00\x01\x00\x01\x00\x00")
	sampleELF  = []byte("\x7fELF\x02\x01\x01\x00\x00\x00\x00\x00\x00\x00\x00\x00")
	sampleHEIC = []byte("\x00\x00\x00\x18ftypheic\x00\x00\x00\x00mif1heic")
	sampleWebP = []byte("RIFF\x24\x00\x00\x00WEBPVP8 \x18\x00\x00\x00")
)

func filesIn(t *testing.T, s *Store) []string {
	t.Helper()
	var out []string
	filepath.Walk(filepath.Join(s.Dir(), "files"), func(p string, fi os.FileInfo, err error) error {
		if err == nil && !fi.IsDir() {
			out = append(out, p)
		}
		return nil
	})
	return out
}

func TestAddAttachmentStoresByHash(t *testing.T) {
	s, ctx := openTest(t), context.Background()
	a, err := s.AddAttachment(ctx, "entry", 7, "invoice.pdf", bytes.NewReader(samplePDF), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(samplePDF)
	h := hex.EncodeToString(sum[:])
	if a.SHA256 != h || a.Mime != "application/pdf" || a.Size != int64(len(samplePDF)) ||
		a.OwnerKind != "entry" || a.OwnerID != 7 || a.Filename != "invoice.pdf" || a.ID == 0 || a.CreatedAt.IsZero() {
		t.Fatalf("attachment = %+v", a)
	}
	want := filepath.Join(s.Dir(), "files", h[:2], h)
	if _, err := os.Stat(want); err != nil {
		t.Fatal(err)
	}
	f, err := s.OpenAttachment(a)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	got := new(bytes.Buffer)
	got.ReadFrom(f)
	if !bytes.Equal(got.Bytes(), samplePDF) {
		t.Fatal("content mismatch")
	}
	list, err := s.Attachments(ctx, "entry", 7)
	if err != nil || len(list) != 1 || list[0].ID != a.ID {
		t.Fatalf("list = %v %v", list, err)
	}
	g, err := s.Attachment(ctx, a.ID)
	if err != nil || g.SHA256 != h {
		t.Fatalf("get = %+v %v", g, err)
	}
	if _, err := s.Attachment(ctx, 999); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
}

func TestAddAttachmentDedup(t *testing.T) {
	s, ctx := openTest(t), context.Background()
	a, err := s.AddAttachment(ctx, "entry", 1, "a.pdf", bytes.NewReader(samplePDF), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.AddAttachment(ctx, "part", 2, "b.pdf", bytes.NewReader(samplePDF), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if a.ID == b.ID {
		t.Fatal("same row")
	}
	if n := len(filesIn(t, s)); n != 1 {
		t.Fatalf("files = %d", n)
	}
	if err := s.DeleteAttachment(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	if n := len(filesIn(t, s)); n != 1 {
		t.Fatalf("files after first delete = %d", n)
	}
	if err := s.DeleteAttachment(ctx, b.ID); err != nil {
		t.Fatal(err)
	}
	if n := len(filesIn(t, s)); n != 0 {
		t.Fatalf("files after second delete = %d", n)
	}
	if err := s.DeleteAttachment(ctx, b.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
}

func TestAddAttachmentTooLarge(t *testing.T) {
	s, ctx := openTest(t), context.Background()
	big := append(append([]byte{}, samplePDF...), bytes.Repeat([]byte("x"), 2000)...)
	for _, max := range []int64{10, 1000} {
		_, err := s.AddAttachment(ctx, "entry", 1, "a.pdf", bytes.NewReader(big), max)
		if !errors.Is(err, ErrTooLarge) {
			t.Fatalf("max %d: err = %v", max, err)
		}
	}
	if n := len(filesIn(t, s)); n != 0 {
		t.Fatalf("files = %v", filesIn(t, s))
	}
	// exactly at the limit is fine
	if _, err := s.AddAttachment(ctx, "entry", 1, "a.pdf", bytes.NewReader(samplePDF), int64(len(samplePDF))); err != nil {
		t.Fatal(err)
	}
}

func TestAddAttachmentRejectsDisguisedType(t *testing.T) {
	s, ctx := openTest(t), context.Background()
	_, err := s.AddAttachment(ctx, "entry", 1, "fake.jpg", bytes.NewReader(sampleELF), 1<<20)
	if !errors.Is(err, ErrFileType) {
		t.Fatalf("err = %v", err)
	}
	if n := len(filesIn(t, s)); n != 0 {
		t.Fatalf("files = %v", filesIn(t, s))
	}
	if list, _ := s.Attachments(ctx, "entry", 1); len(list) != 0 {
		t.Fatal("row created")
	}
}

func TestAddAttachmentMimes(t *testing.T) {
	s, ctx := openTest(t), context.Background()
	for _, c := range []struct {
		data []byte
		mime string
	}{
		{sampleHEIC, "image/heic"},
		{sampleJPEG, "image/jpeg"},
		{sampleWebP, "image/webp"},
		{[]byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR"), "image/png"},
	} {
		a, err := s.AddAttachment(ctx, "entry", 1, "x", bytes.NewReader(c.data), 1<<20)
		if err != nil || a.Mime != c.mime {
			t.Fatalf("%s: %+v %v", c.mime, a, err)
		}
	}
	bad := []byte("\x00\x00\x00\x18ftypmp42\x00\x00\x00\x00")
	if _, err := s.AddAttachment(ctx, "entry", 1, "x.heic", bytes.NewReader(bad), 1<<20); !errors.Is(err, ErrFileType) {
		t.Fatalf("err = %v", err)
	}
	if _, err := s.AddAttachment(ctx, "entry", 1, "x", strings.NewReader(""), 1<<20); !errors.Is(err, ErrFileType) {
		t.Fatalf("empty err = %v", err)
	}
}

func TestAddAttachmentHEIC(t *testing.T) {
	s, ctx := openTest(t), context.Background()
	a, err := s.AddAttachment(ctx, "installation", 3, "IMG_1.HEIC", bytes.NewReader(sampleHEIC), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if a.Mime != "image/heic" {
		t.Fatalf("mime = %q", a.Mime)
	}
}

func TestAttachmentFilenameSanitized(t *testing.T) {
	s, ctx := openTest(t), context.Background()
	a, err := s.AddAttachment(ctx, "entry", 1, "../../a\x00b.pdf", bytes.NewReader(samplePDF), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if a.Filename != "ab.pdf" {
		t.Fatalf("filename = %q", a.Filename)
	}
	long := strings.Repeat("é", 300) + ".pdf"
	b, _ := s.AddAttachment(ctx, "entry", 1, `C:\dir\`+long, bytes.NewReader(samplePDF), 1<<20)
	if n := len([]rune(b.Filename)); n != 200 {
		t.Fatalf("runes = %d", n)
	}
	// Unicode bidi controls must not survive in a displayed filename.
	c, err := s.AddAttachment(ctx, "entry", 1, "fa\u202Eke\u2066.pdf", bytes.NewReader(samplePDF), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if c.Filename != "fake.pdf" {
		t.Fatalf("bidi filename = %q", c.Filename)
	}
}

func TestOpenAttachmentRejectsInvalidHash(t *testing.T) {
	s := openTest(t)
	for _, sha := range []string{
		"",
		strings.Repeat("a", 63),
		strings.Repeat("a", 65),
		strings.Repeat("A", 64),        // uppercase is not a stored hash
		strings.Repeat("g", 64),        // not hex
		strings.Repeat("a", 62) + "/x", // path separator
		strings.Repeat("a", 62) + "..", // dot segment
		strings.Repeat("../", 16),      // traversal
	} {
		if _, err := s.OpenAttachment(Attachment{SHA256: sha}); !errors.Is(err, ErrNotFound) {
			t.Fatalf("sha %q: err = %v, want ErrNotFound", sha, err)
		}
	}
}
