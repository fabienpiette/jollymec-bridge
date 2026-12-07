package web

import (
	"bytes"
	"context"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/fabienpiette/jollymec-bridge/internal/logbook/store"
)

var (
	testJPEG = []byte("\xff\xd8\xff\xe0\x00\x10JFIF\x00\x01\x01\x00\x00\x01\x00\x01\x00\x00")
	testPDF  = []byte("%PDF-1.4\n1 0 obj\n<<>>\nendobj\n")
	testELF  = []byte("\x7fELF\x02\x01\x01\x00\x00\x00\x00\x00\x00\x00\x00\x00")
)

func addTestEntry(t *testing.T, d Deps) int64 {
	t.Helper()
	id, err := d.Store.AddEntry(context.Background(), store.Entry{
		At:     time.Now().UTC(),
		Type:   store.TypeService,
		Title:  "Upload target",
		Source: "manual",
	})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func newAttachmentRequest(t *testing.T, ownerKind string, ownerID int64, filename string, content []byte) *http.Request {
	t.Helper()
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	if err := w.WriteField("owner_kind", ownerKind); err != nil {
		t.Fatal(err)
	}
	if err := w.WriteField("owner_id", strconv.FormatInt(ownerID, 10)); err != nil {
		t.Fatal(err)
	}
	part, err := w.CreateFormFile("file", filename)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write(content); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", "/attachments", &body)
	req.Header.Set("Content-Type", w.FormDataContentType())
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.Header.Set("HX-Request", "true")
	return req
}

func assertNoFilesStored(t *testing.T, d Deps) {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(d.Store.Dir(), "files"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("files were written despite the error: %v", entries)
	}
}

func TestUploadTooLargeShowsError(t *testing.T) {
	d := testDeps(t)
	d.MaxUploadBytes = 100
	handler := New(d)
	entryID := addTestEntry(t, d)

	content := append(append([]byte{}, testJPEG...), bytes.Repeat([]byte("x"), 300)...)
	req := newAttachmentRequest(t, "entry", entryID, "large.jpg", content)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)

	if w.Code != http.StatusRequestEntityTooLarge && w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status = %d, want 413 or 422; body: %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "File too large") {
		t.Errorf("error message missing from body: %s", w.Body.String())
	}
	if list, err := d.Store.Attachments(context.Background(), "entry", entryID); err != nil || len(list) != 0 {
		t.Fatalf("attachments = %v, %v", list, err)
	}
	assertNoFilesStored(t, d)
}

func TestUploadDisguisedTypeShowsError(t *testing.T) {
	d := testDeps(t)
	handler := New(d)
	entryID := addTestEntry(t, d)

	req := newAttachmentRequest(t, "entry", entryID, "evil.jpg", testELF)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)

	if w.Code != http.StatusUnprocessableEntity && w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 422 or 400; body: %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "File type not allowed") {
		t.Errorf("error message missing from body: %s", w.Body.String())
	}
	if list, err := d.Store.Attachments(context.Background(), "entry", entryID); err != nil || len(list) != 0 {
		t.Fatalf("attachments = %v, %v", list, err)
	}
	assertNoFilesStored(t, d)
}

func TestUploadStoresAttachment(t *testing.T) {
	d := testDeps(t)
	handler := New(d)
	entryID := addTestEntry(t, d)

	req := newAttachmentRequest(t, "entry", entryID, "photo.jpg", testJPEG)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body: %s", w.Code, w.Body.String())
	}
	body := w.Body.String()
	if !strings.Contains(body, "photo.jpg") {
		t.Errorf("updated list should contain the filename: %s", body)
	}
	list, err := d.Store.Attachments(context.Background(), "entry", entryID)
	if err != nil || len(list) != 1 || list[0].Filename != "photo.jpg" {
		t.Fatalf("attachments = %v, %v", list, err)
	}
}

func TestServeFileInlineImage(t *testing.T) {
	d := testDeps(t)
	handler := New(d)
	entryID := addTestEntry(t, d)

	a, err := d.Store.AddAttachment(context.Background(), "entry", entryID, "photo.jpg", bytes.NewReader(testJPEG), d.MaxUploadBytes)
	if err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest("GET", "/files/"+strconv.FormatInt(a.ID, 10), nil)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body: %s", w.Code, w.Body.String())
	}
	if ct := w.Header().Get("Content-Type"); ct != "image/jpeg" {
		t.Errorf("Content-Type = %q, want image/jpeg", ct)
	}
	if cd := w.Header().Get("Content-Disposition"); !strings.HasPrefix(cd, "inline;") {
		t.Errorf("Content-Disposition = %q, want inline", cd)
	} else if !strings.Contains(cd, "filename*=UTF-8''photo.jpg") {
		t.Errorf("Content-Disposition = %q, missing RFC 5987 filename", cd)
	}
	if cc := w.Header().Get("Cache-Control"); cc != "private, max-age=31536000, immutable" {
		t.Errorf("Cache-Control = %q", cc)
	}
	if !bytes.Equal(w.Body.Bytes(), testJPEG) {
		t.Error("served bytes do not match the stored file")
	}
}

func TestServeFileUnicodeFilename(t *testing.T) {
	d := testDeps(t)
	handler := New(d)
	entryID := addTestEntry(t, d)

	a, err := d.Store.AddAttachment(context.Background(), "entry", entryID, "facture-été.pdf", bytes.NewReader(testPDF), d.MaxUploadBytes)
	if err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest("GET", "/files/"+strconv.FormatInt(a.ID, 10), nil)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d", w.Code)
	}
	want := "inline; filename*=UTF-8''facture-%C3%A9t%C3%A9.pdf"
	if cd := w.Header().Get("Content-Disposition"); cd != want {
		t.Errorf("Content-Disposition = %q, want %q", cd, want)
	}
	if ct := w.Header().Get("Content-Type"); ct != "application/pdf" {
		t.Errorf("Content-Type = %q, want application/pdf", ct)
	}
}

func TestServeMissingFile404(t *testing.T) {
	d := testDeps(t)
	handler := New(d)

	req := httptest.NewRequest("GET", "/files/9999", nil)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	if w.Code != http.StatusNotFound {
		t.Errorf("missing row status = %d, want 404", w.Code)
	}

	entryID := addTestEntry(t, d)
	a, err := d.Store.AddAttachment(context.Background(), "entry", entryID, "gone.jpg", bytes.NewReader(testJPEG), d.MaxUploadBytes)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(d.Store.Dir(), "files", a.SHA256[:2], a.SHA256)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}

	req = httptest.NewRequest("GET", "/files/"+strconv.FormatInt(a.ID, 10), nil)
	w = httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	if w.Code != http.StatusNotFound {
		t.Errorf("missing blob status = %d, want 404", w.Code)
	}
}

var formTagRE = regexp.MustCompile(`(?i)</?form\b`)

// assertNoNestedForms walks the HTML tags in order and fails as soon as a
// <form> opens while another one is still open.
func assertNoNestedForms(t *testing.T, body string) {
	t.Helper()
	depth := 0
	for _, loc := range formTagRE.FindAllStringIndex(body, -1) {
		tag := strings.ToLower(body[loc[0]:loc[1]])
		if strings.HasPrefix(tag, "</") {
			depth--
			if depth < 0 {
				t.Fatalf("stray closing </form> in HTML")
			}
			continue
		}
		if depth > 0 {
			t.Fatalf("nested <form> found in HTML: %.120s", body[loc[0]:])
		}
		depth++
	}
	if depth != 0 {
		t.Fatalf("unbalanced forms: %d form(s) left open", depth)
	}
}

func TestAttachmentFormsAreNotNested(t *testing.T) {
	d := testDeps(t)
	handler := New(d)
	entryID := addTestEntry(t, d)

	if _, err := d.Store.AddAttachment(context.Background(), "entry", entryID, "photo.jpg",
		bytes.NewReader(testJPEG), d.MaxUploadBytes); err != nil {
		t.Fatal(err)
	}

	idStr := strconv.FormatInt(entryID, 10)
	for _, path := range []string{"/entries/" + idStr, "/entries/" + idStr + "/edit"} {
		req := httptest.NewRequest("GET", path, nil)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d", path, w.Code)
		}
		assertNoNestedForms(t, w.Body.String())
	}
}

func TestDeleteAttachment(t *testing.T) {
	d := testDeps(t)
	handler := New(d)
	entryID := addTestEntry(t, d)

	a, err := d.Store.AddAttachment(context.Background(), "entry", entryID, "photo.jpg", bytes.NewReader(testJPEG), d.MaxUploadBytes)
	if err != nil {
		t.Fatal(err)
	}
	photoID := a.ID
	partID, err := d.Store.AddPart(context.Background(), store.Part{Name: "Igniter", PhotoID: &photoID})
	if err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest("POST", "/attachments/"+strconv.FormatInt(a.ID, 10)+"/delete", nil)
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.Header.Set("HX-Request", "true")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body: %s", w.Code, w.Body.String())
	}
	if _, err := d.Store.Attachment(context.Background(), a.ID); err == nil {
		t.Error("attachment row still exists")
	}
	path := filepath.Join(d.Store.Dir(), "files", a.SHA256[:2], a.SHA256)
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("attachment file still exists: %v", err)
	}
	part, err := d.Store.Part(context.Background(), partID)
	if err != nil {
		t.Fatal(err)
	}
	if part.PhotoID != nil {
		t.Errorf("part photo still references the deleted attachment: %d", *part.PhotoID)
	}
}
