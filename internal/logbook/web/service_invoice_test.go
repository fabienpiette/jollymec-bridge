package web

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/fabienpiette/jollymec-bridge/internal/logbook/store"
	"github.com/fabienpiette/jollymec-bridge/internal/stove"
)

// kalorioDeps reads every upload as the anonymised Kalorio invoice
// (intervention 18 July 2025, 215,99 € TTC).
func kalorioDeps(t *testing.T, fixture string) (Deps, int64) {
	t.Helper()
	d := testDeps(t)
	d.Lang = stove.French
	toks := strings.Split(strings.TrimRight(string(readFixture(t, fixture)), "\n"), "\n")
	d.ExtractInvoice = func(io.ReaderAt, int64) ([]string, error) { return toks, nil }
	task := addDaysTask(t, d, "Entretien annuel par un technicien", 365)
	return d, task.ID
}

func uploadServiceInvoice(t *testing.T, h http.Handler, taskID int64, content []byte) (int, string) {
	t.Helper()
	req := newMultipartRequest("POST", "/tasks/"+itoa(taskID)+"/invoice", nil, map[string][]byte{"file": content})
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	w := httptestRecorder(h, req)
	return w.Code, w.Body.String()
}

func doneValues(t *testing.T, body string) url.Values {
	t.Helper()
	v := url.Values{}
	for _, n := range []string{"done_on", "note", "cost", "hold", "hold_name"} {
		val, _ := inputValue(body, n)
		v.Set(n, val)
	}
	return v
}

func heldFiles(t *testing.T, d Deps) int {
	t.Helper()
	es, _ := os.ReadDir(filepath.Join(d.Store.Dir(), "import"))
	return len(es)
}

func TestServiceInvoicePrefillsDoneForm(t *testing.T) {
	d, id := kalorioDeps(t, "kalorio-2025-07.tokens")
	ctx := context.Background()
	h := New(d)
	code, body := uploadServiceInvoice(t, h, id, readFixture(t, "minimal.pdf"))
	if code != http.StatusOK {
		t.Fatalf("upload = %d", code)
	}
	v := doneValues(t, body)
	if v.Get("done_on") != "2025-07-18" || v.Get("cost") != "215,99" || v.Get("note") != "Facture Kalorio" || v.Get("hold") == "" {
		t.Fatalf("prefill = %v", v)
	}
	w := postForm(h, "/tasks/"+itoa(id)+"/done", v)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("done = %d %s", w.Code, w.Body.String())
	}
	hist, _ := d.Store.TaskHistory(ctx, id)
	if len(hist) != 1 || hist[0].CostCents == nil || *hist[0].CostCents != 21599 ||
		hist[0].At.In(d.Loc).Format("2006-01-02") != "2025-07-18" {
		t.Fatalf("history = %+v", hist)
	}
	atts, _ := d.Store.Attachments(ctx, "entry", hist[0].ID)
	if len(atts) != 1 {
		t.Fatalf("attachments = %+v", atts)
	}
	if n := heldFiles(t, d); n != 0 {
		t.Errorf("%d files still held", n)
	}
	// Posting again (double submit, back button) cannot duplicate.
	if w := postForm(h, "/tasks/"+itoa(id)+"/done", v); w.Code != http.StatusGone {
		t.Errorf("second done = %d, want 410", w.Code)
	}
	if hist, _ := d.Store.TaskHistory(ctx, id); len(hist) != 1 {
		t.Errorf("history = %d entries", len(hist))
	}
}

func TestServiceInvoiceJoinsExistingCompletion(t *testing.T) {
	d, id := kalorioDeps(t, "kalorio-2025-07.tokens")
	ctx := context.Background()
	h := New(d)
	// Typed by hand yesterday, two days off and without a cost.
	postForm(h, "/tasks/"+itoa(id)+"/done", url.Values{"done_on": {"2025-07-20"}, "note": {"Technicien"}})
	hist, _ := d.Store.TaskHistory(ctx, id)
	existing := hist[0].ID

	code, body := uploadServiceInvoice(t, h, id, readFixture(t, "minimal.pdf"))
	if code != http.StatusOK || !strings.Contains(body, `action="/tasks/`+itoa(id)+`/invoice/attach"`) ||
		!strings.Contains(body, `name="entry_id" value="`+itoa(existing)+`"`) {
		t.Fatalf("no offer to join the existing completion (%d)", code)
	}
	hold, _ := inputValue(body, "hold")
	w := postForm(h, "/tasks/"+itoa(id)+"/invoice/attach", url.Values{"hold": {hold}, "hold_name": {"facture.pdf"},
		"entry_id": {itoa(existing)}, "cost": {"215,99"}})
	if w.Code != http.StatusSeeOther {
		t.Fatalf("attach = %d %s", w.Code, w.Body.String())
	}
	hist, _ = d.Store.TaskHistory(ctx, id)
	if len(hist) != 1 {
		t.Fatalf("history = %d entries, want the existing one only", len(hist))
	}
	if hist[0].CostCents == nil || *hist[0].CostCents != 21599 || hist[0].Notes != "Technicien" {
		t.Errorf("entry = %+v", hist[0])
	}
	if atts, _ := d.Store.Attachments(ctx, "entry", existing); len(atts) != 1 {
		t.Errorf("attachments = %+v", atts)
	}
}

func TestServiceInvoiceKeepsExistingCost(t *testing.T) {
	d, id := kalorioDeps(t, "kalorio-2025-07.tokens")
	ctx := context.Background()
	h := New(d)
	postForm(h, "/tasks/"+itoa(id)+"/done", url.Values{"done_on": {"2025-07-18"}, "cost": {"200"}})
	hist, _ := d.Store.TaskHistory(ctx, id)
	_, body := uploadServiceInvoice(t, h, id, readFixture(t, "minimal.pdf"))
	hold, _ := inputValue(body, "hold")
	postForm(h, "/tasks/"+itoa(id)+"/invoice/attach", url.Values{"hold": {hold}, "entry_id": {itoa(hist[0].ID)}, "cost": {"215,99"}})
	if e, _ := d.Store.Entry(ctx, hist[0].ID); e.CostCents == nil || *e.CostCents != 20000 {
		t.Errorf("cost typed by hand overwritten: %v", e.CostCents)
	}
}

func TestServiceInvoiceAttachRefusesOtherTasksEntry(t *testing.T) {
	d, id := kalorioDeps(t, "kalorio-2025-07.tokens")
	ctx := context.Background()
	h := New(d)
	other, _ := d.Store.AddEntry(ctx, store.Entry{At: time.Now(), Type: store.TypeNote, Title: "x", Source: "manual"})
	_, body := uploadServiceInvoice(t, h, id, readFixture(t, "minimal.pdf"))
	hold, _ := inputValue(body, "hold")
	w := postForm(h, "/tasks/"+itoa(id)+"/invoice/attach", url.Values{"hold": {hold}, "entry_id": {itoa(other)}})
	if w.Code != http.StatusBadRequest {
		t.Errorf("attach to another entry = %d, want 400", w.Code)
	}
}

func TestServiceInvoiceFromOtherCompanyIsAttachedAsIs(t *testing.T) {
	d, id := kalorioDeps(t, "fac-2025-08560.tokens") // a La Centrale invoice: not a service
	ctx := context.Background()
	h := New(d)
	code, body := uploadServiceInvoice(t, h, id, readFixture(t, "minimal.pdf"))
	if code != http.StatusOK || !strings.Contains(body, "à compléter") {
		t.Fatalf("upload = %d, no manual message", code)
	}
	v := doneValues(t, body)
	if v.Get("hold") == "" || v.Get("done_on") != time.Now().In(d.Loc).Format("2006-01-02") || v.Get("cost") != "" {
		t.Fatalf("values = %v", v)
	}
	v.Set("cost", "90")
	if w := postForm(h, "/tasks/"+itoa(id)+"/done", v); w.Code != http.StatusSeeOther {
		t.Fatalf("done = %d", w.Code)
	}
	hist, _ := d.Store.TaskHistory(ctx, id)
	if atts, _ := d.Store.Attachments(ctx, "entry", hist[0].ID); len(atts) != 1 {
		t.Errorf("attachments = %+v", atts)
	}
}

func TestServiceInvoiceRejectsNonPDF(t *testing.T) {
	d, id := kalorioDeps(t, "kalorio-2025-07.tokens")
	code, body := uploadServiceInvoice(t, New(d), id, []byte("hello, not a pdf"))
	if code != http.StatusUnprocessableEntity || !strings.Contains(body, "PDF") {
		t.Errorf("non-PDF = %d", code)
	}
	if n := heldFiles(t, d); n != 0 {
		t.Errorf("%d files held", n)
	}
}

var _ = strconv.Itoa
