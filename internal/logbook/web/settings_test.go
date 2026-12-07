package web

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestSettingsShowsHoursSource(t *testing.T) {
	d := testDeps(t)
	d.Hours = func() (*float64, string) {
		h := 123.4
		return &h, "local"
	}
	handler := New(d)

	req := httptest.NewRequest("GET", "/settings", nil)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("GET /settings should return 200, got: %d (%s)", w.Code, w.Body.String())
	}
	body := w.Body.String()
	if !strings.Contains(body, "update the bridge") {
		t.Errorf("local hours must tell the user to update the bridge, body:\n%s", body)
	}
	if !strings.Contains(body, "123.4") {
		t.Errorf("settings page should show the burning hours, body:\n%s", body)
	}
	if !strings.Contains(body, "test") {
		t.Errorf("settings page should show the version, body:\n%s", body)
	}
}

func TestSettingsUnknownHours(t *testing.T) {
	d := testDeps(t)
	d.Hours = func() (*float64, string) { return nil, "" }
	handler := New(d)

	req := httptest.NewRequest("GET", "/settings", nil)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("GET /settings should return 200, got: %d (%s)", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "unknown") {
		t.Errorf("settings page should show an unknown hours source, body:\n%s", w.Body.String())
	}
}

func TestBackupDownload(t *testing.T) {
	d := testDeps(t)
	handler := New(d)

	req := httptest.NewRequest("GET", "/backup", nil)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("GET /backup should return 200, got: %d (%s)", w.Code, w.Body.String())
	}
	body := w.Body.Bytes()
	if !bytes.HasPrefix(body, []byte{0x1f, 0x8b}) {
		t.Fatalf("backup must start with the gzip magic bytes, got: %x", body[:min(len(body), 8)])
	}
	want := `attachment; filename="jollymec-logbook-` + time.Now().In(time.UTC).Format("2006-01-02") + `.tar.gz"`
	if got := w.Header().Get("Content-Disposition"); got != want {
		t.Errorf("Content-Disposition = %q, want %q", got, want)
	}
}
