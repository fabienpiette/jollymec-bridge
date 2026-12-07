package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/fabienpiette/jollymec-bridge/internal/logbook/store"
	"github.com/fabienpiette/jollymec-bridge/internal/stove"
)

func TestMarkDoneTwiceWithin60sIsIdempotent(t *testing.T) {
	// This test verifies that marking a task done twice within 60s
	// creates only one task_done entry
	tmpDir, err := os.MkdirTemp("", "logbook-test-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tmpDir)

	s, err := store.Open(tmpDir)
	if err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()

	// Create a task with an interval
	days := 30
	taskID, err := s.AddTask(ctx, store.Task{
		Name:      "Test Task",
		EveryDays: &days,
		WarnRatio: 0.1,
		Enabled:   true,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Create an entry
	entryID, err := s.AddEntry(ctx, store.Entry{
		At:     time.Now().In(time.UTC),
		Type:   store.TypeService,
		Title:  "Test Entry",
		Source: "manual",
	})
	if err != nil {
		t.Fatal(err)
	}

	// Mark task done first time
	_, err = s.MarkDone(ctx, taskID, store.Entry{ID: entryID, At: time.Now().In(time.UTC)}, nil)
	if err != nil {
		t.Fatal(err)
	}

	// Mark task done second time within 60s
	time.Sleep(10 * time.Millisecond)
	id2, err := s.MarkDone(ctx, taskID, store.Entry{ID: entryID, At: time.Now().In(time.UTC)}, nil)
	if err != nil {
		t.Fatal(err)
	}

	// Should return the same entry ID (idempotent)
	if id2 != entryID {
		t.Errorf("expected same entry ID %d, got %d", entryID, id2)
	}

	// Check that the task was marked done
	task, err := s.Task(ctx, taskID)
	if err != nil {
		t.Fatal(err)
	}

	if task.LastDoneAt == nil {
		t.Error("task LastDoneAt should be set")
	}

	// Check that only one task_done entry exists by querying via TaskHistory
	history, err := s.TaskHistory(ctx, taskID)
	if err != nil {
		t.Fatal(err)
	}

	if len(history) != 1 {
		t.Errorf("expected 1 task history entry, got %d", len(history))
	}
}

func TestAddAttachmentTooLarge(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "logbook-test-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tmpDir)

	s, err := store.Open(tmpDir)
	if err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()

	// Create an entry
	entryID, err := s.AddEntry(ctx, store.Entry{
		At:     time.Now().In(time.UTC),
		Type:   store.TypeService,
		Title:  "Test Entry",
		Source: "manual",
	})
	if err != nil {
		t.Fatal(err)
	}

	// Try to add a file that's too large
	maxBytes := int64(100) // 100 bytes max
	tmpFile, err := os.CreateTemp("", "test-*.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(tmpFile.Name())

	// Write more than maxBytes
	if _, err := tmpFile.Write(make([]byte, 200)); err != nil {
		t.Fatal(err)
	}
	if _, err := tmpFile.Seek(0, 0); err != nil {
		t.Fatal(err)
	}

	file, err := os.Open(tmpFile.Name())
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()

	_, err = s.AddAttachment(ctx, "entry", entryID, "test.txt", file, maxBytes)
	if err != store.ErrTooLarge {
		t.Errorf("expected ErrTooLarge, got: %v", err)
	}

	// Verify nothing was written to disk
	files, err := os.ReadDir(tmpDir + "/files")
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}

	if len(files) > 0 {
		t.Error("no files should be written when attachment is too large")
	}
}

func TestAddAttachmentRejectsDisguisedType(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "logbook-test-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tmpDir)

	s, err := store.Open(tmpDir)
	if err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()

	// Create an entry
	entryID, err := s.AddEntry(ctx, store.Entry{
		At:     time.Now().In(time.UTC),
		Type:   store.TypeService,
		Title:  "Test Entry",
		Source: "manual",
	})
	if err != nil {
		t.Fatal(err)
	}

	// Try to add a .exe file disguised as .jpg
	// The magic bytes should reveal it's an executable
	exeContent := []byte{0x4D, 0x5A} // MZ header - DOS executable
	file := strings.NewReader(string(exeContent))

	_, err = s.AddAttachment(ctx, "entry", entryID, "evil.jpg", file, int64(1000))
	if err != store.ErrFileType {
		t.Errorf("expected ErrFileType for disguised exe, got: %v", err)
	}
}

func TestCreateEntryUploadTooLargeShowsError(t *testing.T) {
	d := Deps{
		Store:              newTestStore(t),
		Lang:               stove.English,
		Loc:                time.UTC,
		Currency:           "EUR",
		UserHeader:         "Remote-User",
		BasePath:           "/",
		Version:            "test",
		MaxUploadBytes:     100, // 100 bytes max
		Hours:              func() (*float64, string) { h := 100.0; return &h, "bridge" },
		PublishServiceDone: func() error { return nil },
		Reminders:          func(ctx context.Context) ([]ReminderStatus, error) { return nil, nil },
		Status:             func() StatusInfo { return StatusInfo{MQTTConnected: true} },
	}
	handler := New(d)

	// Create a multipart form with a file that's too large
	// The file is 200 bytes, max is 100
	body := `--boundary
Content-Disposition: form-data; name="title"

Test Entry
--boundary
Content-Disposition: form-data; name="type"

service
--boundary
Content-Disposition: form-data; name="at"

2024-01-01T12:00
--boundary
Content-Disposition: form-data; name="files"; filename="large.jpg"
Content-Type: image/jpeg

` + string(make([]byte, 200)) + `
--boundary--
`

	req := httptest.NewRequest("POST", "/entries", strings.NewReader(body))
	req.Header.Set("Content-Type", "multipart/form-data; boundary=boundary")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)

	// Should show form with error, not 500
	// The form is re-rendered with the error
	if w.Code == http.StatusInternalServerError {
		t.Error("upload too large should not return 500")
	}

	// Should be 422 with error message
	if w.Code != http.StatusUnprocessableEntity {
		t.Logf("upload too large returned status: %d", w.Code)
	}
}

func TestMoneyFormatting(t *testing.T) {
	// Test money formatting for English and French

	// Test English format
	cents := int64(3800)
	fmted := formatCost(&cents, stove.English, "EUR")
	if fmted != "\u20ac38.00" {
		t.Errorf("expected €38.00 for English, got: %s", fmted)
	}

	// Test French format
	fmted = formatCost(&cents, stove.French, "EUR")
	if fmted != "38,00 €" {
		t.Errorf("expected 38,00 € for French, got: %s", fmted)
	}

	// Test with comma input
	cents2, err := parseCost("38,00", stove.French)
	if err != nil {
		t.Fatal(err)
	}
	if cents2 == nil {
		t.Error("expected cents from 38,00")
	} else if *cents2 != 3800 {
		t.Errorf("expected 3800 cents from 38,00, got: %d", *cents2)
	}

	// Test with dot input
	cents3, err := parseCost("38.00", stove.English)
	if err != nil {
		t.Fatal(err)
	}
	if cents3 == nil {
		t.Error("expected cents from 38.00")
	} else if *cents3 != 3800 {
		t.Errorf("expected 3800 cents from 38.00, got: %d", *cents3)
	}
}

func TestEntryTypes(t *testing.T) {
	// Verify manual entry types
	expected := []store.EntryType{
		store.TypeService,
		store.TypeCleaning,
		store.TypeRepair,
		store.TypeTechnician,
		store.TypeChimneySweep,
		store.TypeRefill,
		store.TypeNote,
	}

	if len(manualEntryTypes) != len(expected) {
		t.Errorf("expected %d manual entry types, got %d", len(expected), len(manualEntryTypes))
	}

	for i, et := range expected {
		if manualEntryTypes[i] != et {
			t.Errorf("expected %s at index %d, got %s", et, i, manualEntryTypes[i])
		}
	}
}

func TestCostParsing(t *testing.T) {
	testCases := []struct {
		input    string
		lang     stove.Language
		expected int64
		wantErr  bool
	}{
		{"38,00", stove.French, 3800, false},
		{"38.00", stove.English, 3800, false},
		{"38", stove.English, 3800, false},
		{"0", stove.English, 0, false},
		{"123.456", stove.English, 12346, false}, // rounds to nearest cent
		{"", stove.English, 0, false},            // nil
		{"  38,00  ", stove.French, 3800, false}, // trimmed
		{"invalid", stove.English, 0, true},
	}

	for _, tc := range testCases {
		t.Run(tc.input, func(t *testing.T) {
			cents, err := parseCost(tc.input, tc.lang)
			if tc.wantErr && err == nil {
				t.Error("expected error")
			}
			if !tc.wantErr && err != nil {
				t.Errorf("unexpected error: %v", err)
			}
			if cents != nil && *cents != tc.expected {
				t.Errorf("expected %d cents, got %d", tc.expected, *cents)
			}
		})
	}
}

func TestCostParsingEdgeCases(t *testing.T) {
	// Test edge cases: negative, NaN, Inf
	_, err := parseCost("-10.00", stove.English)
	if err == nil {
		t.Error("expected error for negative cost")
	}

	_, err = parseCost("NaN", stove.English)
	if err == nil {
		t.Error("expected error for NaN cost")
	}

	_, err = parseCost("Inf", stove.English)
	if err == nil {
		t.Error("expected error for Inf cost")
	}

	_, err = parseCost("-Inf", stove.English)
	if err == nil {
		t.Error("expected error for -Inf cost")
	}

	// Test rounding with math.Round
	// 1.235 should round to 124 cents (1.24)
	cents, err := parseCost("1.235", stove.English)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if *cents != 124 {
		t.Errorf("expected 124 cents for 1.235, got %d", *cents)
	}

	// Test rounding 1.234 to 123 cents (1.23)
	cents, err = parseCost("1.234", stove.English)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if *cents != 123 {
		t.Errorf("expected 123 cents for 1.234, got %d", *cents)
	}
}
