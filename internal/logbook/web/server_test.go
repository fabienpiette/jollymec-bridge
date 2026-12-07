package web

import (
	"bytes"
	"context"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/fabienpiette/jollymec-bridge/internal/logbook/store"
	"github.com/fabienpiette/jollymec-bridge/internal/stove"
)

func TestMain(m *testing.M) {
	os.Setenv("TZ", "UTC")
	os.Exit(m.Run())
}

// newMultipartRequest creates a multipart/form-data request with the given fields and files.
func newMultipartRequest(method, url string, fields map[string]string, files map[string][]byte) *http.Request {
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	for name, value := range fields {
		if err := writer.WriteField(name, value); err != nil {
			panic(err)
		}
	}
	for name, content := range files {
		part, err := writer.CreateFormFile(name, name)
		if err != nil {
			panic(err)
		}
		if _, err := part.Write(content); err != nil {
			panic(err)
		}
	}
	if err := writer.Close(); err != nil {
		panic(err)
	}
	req := httptest.NewRequest(method, url, &body)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	return req
}

func newTestStore(t *testing.T) *store.Store {
	tmpDir, err := os.MkdirTemp("", "logbook-test-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		os.RemoveAll(tmpDir)
	})

	s, err := store.Open(tmpDir)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func testDeps(t *testing.T) Deps {
	s := newTestStore(t)
	return Deps{
		Store:          s,
		Lang:           stove.English,
		Loc:            time.UTC,
		Currency:       "EUR",
		UserHeader:     "Remote-User",
		BasePath:       "/",
		Version:        "test",
		MaxUploadBytes: 20 * 1024 * 1024, // 20 MB
		Hours: func() (*float64, string) {
			h := 100.0
			return &h, "bridge"
		},
		PublishServiceDone: func() error { return nil },
		Reminders: func(ctx context.Context) ([]ReminderStatus, error) {
			return nil, nil
		},
		Status: func() StatusInfo {
			return StatusInfo{
				MQTTConnected: true,
				BridgeOnline:  true,
				GotifyEnabled: false,
				LastMessage:   time.Now(),
			}
		},
	}
}

func TestSecurityHeaders(t *testing.T) {
	d := testDeps(t)
	handler := New(d)

	req := httptest.NewRequest("GET", "/", nil)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)

	// Check security headers
	csp := w.Header().Get("Content-Security-Policy")
	if csp == "" {
		t.Error("missing Content-Security-Policy header")
	} else if !strings.Contains(csp, "default-src 'self'") {
		t.Errorf("Content-Security-Policy should contain default-src 'self', got: %s", csp)
	}

	xcto := w.Header().Get("X-Content-Type-Options")
	if xcto != "nosniff" {
		t.Errorf("X-Content-Type-Options should be 'nosniff', got: %s", xcto)
	}

	rp := w.Header().Get("Referrer-Policy")
	if rp != "same-origin" {
		t.Errorf("Referrer-Policy should be 'same-origin', got: %s", rp)
	}
}

func TestPostWithoutSameOriginRejected(t *testing.T) {
	d := testDeps(t)
	handler := New(d)

	// Test with Origin header mismatch
	req := httptest.NewRequest("POST", "/entries", strings.NewReader("title=Test"))
	req.Header.Set("Origin", "http://evil.example")
	req.Host = "localhost:8080"
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)

	if w.Code != http.StatusForbidden {
		t.Errorf("POST with mismatched Origin should return 403, got: %d", w.Code)
	}

	// Test with Sec-Fetch-Site: same-origin
	req = httptest.NewRequest("POST", "/entries", strings.NewReader("title=Test"))
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	w = httptest.NewRecorder()
	handler.ServeHTTP(w, req)

	if w.Code == http.StatusForbidden {
		t.Error("POST with Sec-Fetch-Site: same-origin should not return 403")
	}
}

func TestUserHeaderRecorded(t *testing.T) {
	d := testDeps(t)
	d.UserHeader = "Remote-User"
	handler := New(d)

	// Create an entry with user header
	req := httptest.NewRequest("POST", "/entries", strings.NewReader("title=Test&type=service&at=2024-01-01T12:00"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Remote-User", "Marie")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)

	// The entry should be created with user = Marie
	ctx := context.Background()
	entries, err := d.Store.Entries(ctx, store.EntryFilter{})
	if err != nil {
		t.Fatal(err)
	}

	if len(entries) == 0 {
		t.Fatal("expected at least one entry")
	}

	// The last entry should have By = "Marie"
	last := entries[0]
	if last.By != "Marie" {
		t.Errorf("expected By = 'Marie', got: %s", last.By)
	}
}

func TestUserHeaderEmpty(t *testing.T) {
	d := testDeps(t)
	d.UserHeader = "" // Empty disables user header
	handler := New(d)

	req := httptest.NewRequest("POST", "/entries", strings.NewReader("title=Test2&type=service&at=2024-01-01T12:00"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)

	ctx := context.Background()
	entries, err := d.Store.Entries(ctx, store.EntryFilter{})
	if err != nil {
		t.Fatal(err)
	}

	if len(entries) > 0 {
		last := entries[0]
		if last.By != "" {
			t.Errorf("expected empty By when UserHeader is empty, got: %s", last.By)
		}
	}
}

func TestBasePath(t *testing.T) {
	// Test with custom base path
	tmpDir, err := os.MkdirTemp("", "logbook-test-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tmpDir)

	s, err := store.Open(tmpDir)
	if err != nil {
		t.Fatal(err)
	}

	d := Deps{
		Store:              s,
		Lang:               stove.English,
		Loc:                time.UTC,
		Currency:           "EUR",
		UserHeader:         "Remote-User",
		BasePath:           "/logbook/",
		Version:            "test",
		MaxUploadBytes:     20 * 1024 * 1024,
		Hours:              func() (*float64, string) { h := 100.0; return &h, "bridge" },
		PublishServiceDone: func() error { return nil },
		Reminders:          func(ctx context.Context) ([]ReminderStatus, error) { return nil, nil },
		Status:             func() StatusInfo { return StatusInfo{MQTTConnected: true} },
	}
	handler := New(d)

	// Test that /logbook/entries is served
	req := httptest.NewRequest("GET", "/logbook/entries", nil)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("GET /logbook/entries should return 200, got: %d", w.Code)
	}

	// Check that links in HTML contain /logbook/ exactly once
	body := w.Body.String()
	if !strings.Contains(body, "/logbook/") {
		t.Error("HTML should contain /logbook/ base path in links")
	}
	if strings.Contains(body, "/logbook/logbook") {
		t.Error("base path must appear once, found /logbook/logbook in HTML")
	}
	// The stylesheet link must resolve under the base path.
	if !strings.Contains(body, `href="/logbook/static/style.css"`) {
		t.Error("stylesheet link should be /logbook/static/style.css")
	}
}

func TestHealthz(t *testing.T) {
	d := testDeps(t)
	handler := New(d)

	req := httptest.NewRequest("GET", "/healthz", nil)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("GET /healthz should return 200, got: %d", w.Code)
	}

	if w.Body.String() != "ok" {
		t.Errorf("GET /healthz should return 'ok', got: %s", w.Body.String())
	}
}

func TestJournalRenders(t *testing.T) {
	d := testDeps(t)
	handler := New(d)

	// Add a test entry
	ctx := context.Background()
	entryID, err := d.Store.AddEntry(ctx, store.Entry{
		At:     time.Now().In(time.UTC),
		Type:   store.TypeService,
		Title:  "Test Entry",
		Notes:  "Test notes",
		Source: "manual",
	})
	if err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest("GET", "/", nil)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	_ = entryID

	if w.Code != http.StatusOK {
		t.Errorf("GET / should return 200, got: %d", w.Code)
	}

	body := w.Body.String()

	// Check for Journal label (English)
	if !strings.Contains(body, "Journal") {
		t.Error("HTML should contain 'Journal' label")
	}
}

func TestEntriesPartialForHX(t *testing.T) {
	d := testDeps(t)
	handler := New(d)

	ctx := context.Background()
	if _, err := d.Store.AddEntry(ctx, store.Entry{
		At:     time.Now().In(time.UTC),
		Type:   store.TypeService,
		Title:  "Partial Entry",
		Source: "manual",
	}); err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest("GET", "/entries", nil)
	req.Header.Set("HX-Request", "true")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("GET /entries with HX-Request should return 200, got: %d", w.Code)
	}

	body := w.Body.String()

	// Should not contain <html> tag
	if strings.Contains(body, "<html") {
		t.Error("HTMX partial should not contain <html> tag")
	}
	// The partial must render the entry and its links (BasePath in data).
	if !strings.Contains(body, "Partial Entry") {
		t.Error("HTMX partial should contain the entry title")
	}
	if !strings.Contains(body, `/entries/`) {
		t.Error("HTMX partial should contain entry links")
	}
	if strings.Contains(body, "template:") {
		t.Errorf("HTMX partial returned a template error: %s", body)
	}
}

func TestDeleteAutoEntryHidden(t *testing.T) {
	d := testDeps(t)
	handler := New(d)

	ctx := context.Background()

	// Add an auto entry (alarm)
	autoID, err := d.Store.AddEntry(ctx, store.Entry{
		At:     time.Now().In(time.UTC),
		Type:   store.TypeAlarm,
		Title:  "Test Alarm",
		Source: "auto",
	})
	if err != nil {
		t.Fatal(err)
	}

	// Try to delete it - should return 400
	req := httptest.NewRequest("POST", "/entries/"+strconv.FormatInt(autoID, 10)+"/delete", nil)
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Errorf("DELETE auto entry should return 400, got: %d", w.Code)
	}

	// Hide it instead
	req = httptest.NewRequest("POST", "/entries/"+strconv.FormatInt(autoID, 10)+"/hide", nil)
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	w = httptest.NewRecorder()
	handler.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("HIDE auto entry should return 200, got: %d", w.Code)
	}

	// Check that it's hidden
	entry, err := d.Store.Entry(ctx, autoID)
	if err != nil {
		t.Fatal(err)
	}

	if !entry.Hidden {
		t.Error("entry should be hidden")
	}
}

func TestEscapesUserContent(t *testing.T) {
	d := testDeps(t)
	handler := New(d)

	ctx := context.Background()

	// Add entry with script in title
	_, err := d.Store.AddEntry(ctx, store.Entry{
		At:     time.Now().In(time.UTC),
		Type:   store.TypeService,
		Title:  "<script>alert('xss')</script>",
		Source: "manual",
	})
	if err != nil {
		t.Fatal(err)
	}

	// Get the journal page
	req := httptest.NewRequest("GET", "/", nil)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)

	body := w.Body.String()

	// Should escape the script tag
	if strings.Contains(body, "<script>alert") {
		t.Error("User content should be escaped, found unescaped script tag")
	}

	// Should contain the escaped version
	if !strings.Contains(body, "&lt;script&gt;") {
		t.Error("User content should be HTML-escaped")
	}
}

func TestCreateEntryWithCostAndFiles(t *testing.T) {
	d := testDeps(t)
	handler := New(d)

	// Create a multipart form with a file using proper CRLF
	body := "--boundary\r\n" +
		"Content-Disposition: form-data; name=\"title\"\r\n\r\n" +
		"Test Entry\r\n" +
		"--boundary\r\n" +
		"Content-Disposition: form-data; name=\"type\"\r\n\r\n" +
		"service\r\n" +
		"--boundary\r\n" +
		"Content-Disposition: form-data; name=\"at\"\r\n\r\n" +
		"2024-01-01T12:00\r\n" +
		"--boundary\r\n" +
		"Content-Disposition: form-data; name=\"cost\"\r\n\r\n" +
		"38,00\r\n" +
		"--boundary\r\n" +
		"Content-Disposition: form-data; name=\"files\"; filename=\"test.jpg\"\r\n" +
		"Content-Type: image/jpeg\r\n\r\n" +
		"\xff\xd8\xff\xe0\x00\x10JFIF\x00\r\n" +
		"--boundary--\r\n"

	req := httptest.NewRequest("POST", "/entries", strings.NewReader(body))
	req.Header.Set("Content-Type", "multipart/form-data; boundary=boundary")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)

	// Should redirect to the new entry
	if w.Code != http.StatusSeeOther {
		t.Errorf("POST /entries should redirect, got: %d", w.Code)
	}

	// Check location header
	location := w.Header().Get("Location")
	if !strings.HasPrefix(location, "/entries/") {
		t.Errorf("redirect location should be /entries/<id>, got: %s", location)
	}

	// Parse the ID from location
	path := strings.TrimPrefix(location, "/entries/")
	id, err := strconv.Atoi(path)
	if err != nil {
		t.Fatal("could not parse entry ID from location")
	}

	// Check the entry
	ctx := context.Background()
	entry, err := d.Store.Entry(ctx, int64(id))
	if err != nil {
		t.Fatal(err)
	}

	// Check cost
	if entry.CostCents == nil {
		t.Error("entry should have cost")
	} else if *entry.CostCents != 3800 {
		t.Errorf("expected cost 3800 cents, got: %d", *entry.CostCents)
	}

	// Check attachments
	attachments, err := d.Store.Attachments(ctx, "entry", int64(id))
	if err != nil {
		t.Fatal(err)
	}

	if len(attachments) != 1 {
		t.Errorf("expected 1 attachment, got: %d", len(attachments))
	}
}

func TestCreateEntryValidationKeepsValues(t *testing.T) {
	d := testDeps(t)
	handler := New(d)

	// Try to create an entry without title
	body := `title=&notes=Test%20notes&type=service&at=2024-01-01T12:00&cost=10,00`

	req := httptest.NewRequest("POST", "/entries", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)

	// Should return 422 with the form re-rendered
	if w.Code != http.StatusUnprocessableEntity {
		t.Errorf("POST /entries without title should return 422, got: %d", w.Code)
	}

	bodyStr := w.Body.String()

	// Should keep the notes value
	if !strings.Contains(bodyStr, "Test notes") {
		t.Error("form should keep notes value on validation error")
	}
}

func TestServiceTaskDonePublishes(t *testing.T) {
	d := testDeps(t)

	published := false
	d.PublishServiceDone = func() error {
		published = true
		return nil
	}

	handler := New(d)

	ctx := context.Background()

	// Create the ordinary_service task with an interval and warn_ratio
	days := 365
	taskID, err := d.Store.AddTask(ctx, store.Task{
		Name:       "Ordinary Service",
		BuiltinKey: "ordinary_service",
		EveryDays:  &days,
		WarnRatio:  0.1,
		Enabled:    true,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Create an entry and mark the task as done
	body := "--boundary\r\n" +
		"Content-Disposition: form-data; name=\"title\"\r\n\r\n" +
		"Test Service\r\n" +
		"--boundary\r\n" +
		"Content-Disposition: form-data; name=\"type\"\r\n\r\n" +
		"service\r\n" +
		"--boundary\r\n" +
		"Content-Disposition: form-data; name=\"at\"\r\n\r\n" +
		"2024-01-01T12:00\r\n" +
		"--boundary\r\n" +
		"Content-Disposition: form-data; name=\"task_" + strconv.FormatInt(taskID, 10) + "\"\r\n\r\n" +
		"on\r\n" +
		"--boundary--\r\n"

	req := httptest.NewRequest("POST", "/entries", strings.NewReader(body))
	req.Header.Set("Content-Type", "multipart/form-data; boundary=boundary")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)

	// PublishServiceDone should have been called
	if !published {
		t.Error("PublishServiceDone should have been called")
	}
}

func TestEntryInstallsPartAndCompletesTask(t *testing.T) {
	d := testDeps(t)
	handler := New(d)

	ctx := context.Background()

	// Create a part
	partID, err := d.Store.AddPart(ctx, store.Part{
		Name: "Test Part",
	})
	if err != nil {
		t.Fatal(err)
	}

	// Create a task for this part with an interval
	days := 30
	taskID, err := d.Store.AddTask(ctx, store.Task{
		Name:      "Test Task",
		PartID:    &partID,
		EveryDays: &days,
		WarnRatio: 0.1,
		Enabled:   true,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Create an entry with part installation and task completion
	body := "--boundary\r\n" +
		"Content-Disposition: form-data; name=\"title\"\r\n\r\n" +
		"Test Entry\r\n" +
		"--boundary\r\n" +
		"Content-Disposition: form-data; name=\"type\"\r\n\r\n" +
		"service\r\n" +
		"--boundary\r\n" +
		"Content-Disposition: form-data; name=\"at\"\r\n\r\n" +
		"2024-01-01T12:00\r\n" +
		"--boundary\r\n" +
		"Content-Disposition: form-data; name=\"part_id\"\r\n\r\n" +
		strconv.FormatInt(partID, 10) + "\r\n" +
		"--boundary\r\n" +
		"Content-Disposition: form-data; name=\"part_price\"\r\n\r\n" +
		"100,00\r\n" +
		"--boundary\r\n" +
		"Content-Disposition: form-data; name=\"replace_current\"\r\n\r\n" +
		"on\r\n" +
		"--boundary\r\n" +
		"Content-Disposition: form-data; name=\"task_" + strconv.FormatInt(taskID, 10) + "\"\r\n\r\n" +
		"on\r\n" +
		"--boundary--\r\n"

	req := httptest.NewRequest("POST", "/entries", strings.NewReader(body))
	req.Header.Set("Content-Type", "multipart/form-data; boundary=boundary")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)

	if w.Code != http.StatusSeeOther {
		t.Errorf("POST /entries should redirect, got: %d", w.Code)
	}

	// Parse entry ID from location
	location := w.Header().Get("Location")
	path := strings.TrimPrefix(location, "/entries/")
	entryID, err := strconv.Atoi(path)
	if err != nil {
		t.Fatal("could not parse entry ID from location")
	}

	// Check that the installation was created
	installations, err := d.Store.InstallationsForEntry(ctx, int64(entryID))
	if err != nil {
		t.Fatal(err)
	}

	if len(installations) != 1 {
		t.Errorf("expected 1 installation, got: %d", len(installations))
	} else if installations[0].PartID != partID {
		t.Errorf("expected part_id %d, got: %d", partID, installations[0].PartID)
	}

	// Check that the task was marked done
	task, err := d.Store.Task(ctx, int64(taskID))
	if err != nil {
		t.Fatal(err)
	}

	if task.LastDoneAt == nil {
		t.Error("task LastDoneAt should be set")
	}
}

func TestJournalRendersFrench(t *testing.T) {
	d := testDeps(t)
	d.Lang = stove.French
	handler := New(d)

	// Add a test entry
	ctx := context.Background()
	_, err := d.Store.AddEntry(ctx, store.Entry{
		At:     time.Now().In(time.UTC),
		Type:   store.TypeService,
		Title:  "Test Entry",
		Source: "manual",
	})
	if err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest("GET", "/", nil)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("GET / should return 200, got: %d", w.Code)
	}

	body := w.Body.String()

	// Check for Journal label (French)
	if !strings.Contains(body, "Journal") {
		t.Error("HTML should contain 'Journal' label in French")
	}

	// Check html lang attribute
	if !strings.Contains(body, `lang="fr"`) {
		t.Error("HTML should have lang=\"fr\" for French")
	}
}

func TestSameOriginCheckStrict(t *testing.T) {
	d := testDeps(t)
	handler := New(d)

	// Test with Sec-Fetch-Site: cross-site and no Origin -> should be rejected
	req := httptest.NewRequest("POST", "/entries", strings.NewReader("title=Test"))
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	// No Origin header
	req.Host = "localhost:8080"
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)

	if w.Code != http.StatusForbidden {
		t.Errorf("POST with Sec-Fetch-Site: cross-site and no Origin should return 403, got: %d", w.Code)
	}

	// Test with no Sec-Fetch-Site and no Origin -> should be rejected
	req = httptest.NewRequest("POST", "/entries", strings.NewReader("title=Test"))
	// No Sec-Fetch-Site, no Origin
	req.Host = "localhost:8080"
	w = httptest.NewRecorder()
	handler.ServeHTTP(w, req)

	if w.Code != http.StatusForbidden {
		t.Errorf("POST with no headers should return 403, got: %d", w.Code)
	}

	// Test with Sec-Fetch-Site: same-origin -> should be OK
	req = httptest.NewRequest("POST", "/entries", strings.NewReader("title=Test"))
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	w = httptest.NewRecorder()
	handler.ServeHTTP(w, req)

	if w.Code == http.StatusForbidden {
		t.Error("POST with Sec-Fetch-Site: same-origin should not return 403")
	}

	// Test with Origin matching host -> should be OK
	req = httptest.NewRequest("POST", "/entries", strings.NewReader("title=Test"))
	req.Header.Set("Origin", "http://localhost:8080")
	req.Host = "localhost:8080"
	w = httptest.NewRecorder()
	handler.ServeHTTP(w, req)

	if w.Code == http.StatusForbidden {
		t.Error("POST with matching Origin should not return 403")
	}
}

func TestNoInlineStyles(t *testing.T) {
	d := testDeps(t)
	handler := New(d)

	// Test journal page
	req := httptest.NewRequest("GET", "/", nil)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)

	body := w.Body.String()
	if strings.Contains(body, `style="`) {
		t.Error("Journal page should not contain inline styles")
	}

	// Test entries page
	req = httptest.NewRequest("GET", "/entries", nil)
	w = httptest.NewRecorder()
	handler.ServeHTTP(w, req)

	body = w.Body.String()
	if strings.Contains(body, `style="`) {
		t.Error("Entries page should not contain inline styles")
	}

	// Test entry form
	req = httptest.NewRequest("GET", "/entries/new", nil)
	w = httptest.NewRecorder()
	handler.ServeHTTP(w, req)

	body = w.Body.String()
	if strings.Contains(body, `style="`) {
		t.Error("Entry form should not contain inline styles")
	}
}

func TestParseDateTimeWithLocation(t *testing.T) {
	// Create a Paris location explicitly
	loc, err := time.LoadLocation("Europe/Paris")
	if err != nil {
		t.Fatalf("failed to load Europe/Paris location: %v", err)
	}

	// Test parsing "2026-12-02T12:00" in Paris timezone
	// Should store hour 12 local, not 13
	parsed, err := parseDateTime("2026-12-02T12:00", loc)
	if err != nil {
		t.Fatalf("parseDateTime failed: %v", err)
	}

	// In Paris (UTC+1 in winter), 12:00 local should be stored as hour 12
	if parsed.Hour() != 12 {
		t.Errorf("Expected hour 12 in Paris timezone, got: %d", parsed.Hour())
	}

	// The location should be Europe/Paris
	if parsed.Location() == nil {
		t.Error("Parsed time should have a location")
	} else if parsed.Location().String() != "Europe/Paris" {
		t.Errorf("Expected location Europe/Paris, got: %s", parsed.Location().String())
	}
}

func TestUploadTooLargeReturns413(t *testing.T) {
	d := testDeps(t)
	// Set a small max upload size for testing
	d.MaxUploadBytes = 100 // 100 bytes
	handler := New(d)

	// Create a request with a body larger than MaxUploadBytes * 4 + 1
	// The middleware uses MaxUploadBytes * 4 + 1 as the limit
	largeBody := strings.Repeat("a", 500) // 500 bytes > 100 * 4 + 1 = 401
	req := httptest.NewRequest("POST", "/entries", strings.NewReader(largeBody))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)

	if w.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("Expected status 413 for too large body, got: %d", w.Code)
	}
}

func TestStaticAssets(t *testing.T) {
	d := testDeps(t)
	handler := New(d)

	cases := []struct {
		path      string
		mediaType string
	}{
		{"/static/style.css", "css"},
		{"/static/htmx.min.js", "javascript"},
	}
	for _, tc := range cases {
		req := httptest.NewRequest("GET", tc.path, nil)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)

		if w.Code != http.StatusOK {
			t.Errorf("GET %s should return 200, got: %d", tc.path, w.Code)
			continue
		}
		if ct := w.Header().Get("Content-Type"); !strings.Contains(ct, tc.mediaType) {
			t.Errorf("GET %s content type = %q, want it to contain %q", tc.path, ct, tc.mediaType)
		}
		if w.Body.Len() == 0 {
			t.Errorf("GET %s should return content", tc.path)
		}
	}

	// Directory listings are never served, including the static root.
	// The embedded FS root must be the static/ directory itself, so a doubled
	// path must not resolve either.
	for _, path := range []string{"/static/", "/static/static/style.css"} {
		req := httptest.NewRequest("GET", path, nil)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)

		if w.Code != http.StatusNotFound {
			t.Errorf("GET %s should return 404, got: %d", path, w.Code)
		}
	}
}

func TestViewEntryPage(t *testing.T) {
	d := testDeps(t)
	handler := New(d)

	ctx := context.Background()
	id, err := d.Store.AddEntry(ctx, store.Entry{
		At:     time.Now().In(time.UTC),
		Type:   store.TypeService,
		Title:  "View me",
		Notes:  "Some notes",
		Source: "manual",
	})
	if err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest("GET", "/entries/"+strconv.FormatInt(id, 10), nil)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("GET /entries/{id} should return 200, got: %d (%s)", w.Code, w.Body.String())
	}
	body := w.Body.String()
	if !strings.Contains(body, "View me") {
		t.Error("entry page should contain the entry title")
	}
	if strings.Contains(body, "template:") {
		t.Errorf("entry page returned a template error: %s", body)
	}
}

func TestEditEntryMultipart(t *testing.T) {
	d := testDeps(t)
	handler := New(d)

	ctx := context.Background()
	id, err := d.Store.AddEntry(ctx, store.Entry{
		At:     time.Now().In(time.UTC),
		Type:   store.TypeService,
		Title:  "Old title",
		Source: "manual",
	})
	if err != nil {
		t.Fatal(err)
	}
	idStr := strconv.FormatInt(id, 10)

	// The edit page must post to the update route, not to /entries/{id}/edit.
	req := httptest.NewRequest("GET", "/entries/"+idStr+"/edit", nil)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("GET edit page should return 200, got: %d", w.Code)
	}
	body := w.Body.String()
	action := `action="/entries/` + idStr + `"`
	if !strings.Contains(body, action) {
		t.Fatalf("edit form should contain %s, body:\n%s", action, body)
	}
	if strings.Contains(body, "template:") {
		t.Fatalf("edit page returned a template error: %s", body)
	}

	// The form is multipart, so the update handler must parse multipart data.
	req = newMultipartRequest("POST", "/entries/"+idStr, map[string]string{
		"at":    "2024-01-01T12:00",
		"type":  "service",
		"title": "New title",
		"notes": "Edited notes",
	}, nil)
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	w = httptest.NewRecorder()
	handler.ServeHTTP(w, req)

	if w.Code != http.StatusSeeOther {
		t.Fatalf("multipart update should redirect, got: %d (%s)", w.Code, w.Body.String())
	}

	entry, err := d.Store.Entry(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if entry.Title != "New title" {
		t.Errorf("entry title = %q, want %q", entry.Title, "New title")
	}
	if entry.Notes != "Edited notes" {
		t.Errorf("entry notes = %q, want %q", entry.Notes, "Edited notes")
	}
}

func TestRenderPageTemplateErrorWritesNothing(t *testing.T) {
	d := testDeps(t)
	tmpl := newTemplater(d.Lang, d.Currency, d.Loc, d.BasePath, d.Version, templateFS)

	// entry.html needs entry fields; an empty struct makes execution fail.
	w := httptest.NewRecorder()
	err := tmpl.renderPage(w, "entry.html", struct{}{})
	if err == nil {
		t.Fatal("expected a template execution error")
	}
	if w.Body.Len() != 0 {
		t.Errorf("a failed render must not write a partial body, got %d bytes", w.Body.Len())
	}
}

func TestPagesRenderWithoutTemplateErrors(t *testing.T) {
	d := testDeps(t)
	handler := New(d)

	ctx := context.Background()
	id, err := d.Store.AddEntry(ctx, store.Entry{
		At:     time.Now().In(time.UTC),
		Type:   store.TypeService,
		Title:  "Render every page",
		Source: "manual",
	})
	if err != nil {
		t.Fatal(err)
	}
	idStr := strconv.FormatInt(id, 10)

	paths := []string{
		"/",
		"/entries",
		"/entries/new",
		"/entries/" + idStr,
		"/entries/" + idStr + "/edit",
	}
	for _, path := range paths {
		req := httptest.NewRequest("GET", path, nil)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)

		if w.Code != http.StatusOK {
			t.Errorf("GET %s should return 200, got: %d", path, w.Code)
		}
		if strings.Contains(w.Body.String(), "template:") {
			t.Errorf("GET %s returned a template error:\n%s", path, w.Body.String())
		}
	}
}
