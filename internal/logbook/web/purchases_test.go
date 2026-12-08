package web

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/fabienpiette/jollymec-bridge/internal/logbook/store"
	"github.com/fabienpiette/jollymec-bridge/internal/stove"
)

func readFixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "invoice", "testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// importDeps reads every upload as the anonymised FAC/2025/08560 tokens.
func importDeps(t *testing.T) Deps {
	d := testDeps(t)
	d.Lang = stove.French
	toks := strings.Split(strings.TrimRight(string(readFixture(t, "fac-2025-08560.tokens")), "\n"), "\n")
	d.ExtractInvoice = func(io.ReaderAt, int64) ([]string, error) { return toks, nil }
	return d
}

func uploadInvoice(t *testing.T, h http.Handler) *httptest.ResponseRecorder {
	t.Helper()
	req := newMultipartRequest("POST", "/purchases/import", nil, map[string][]byte{"file": readFixture(t, "minimal.pdf")})
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

// reviewValues rebuilds the form the review page would post for FAC/2025/08560.
func reviewValues(t *testing.T, body string) url.Values {
	t.Helper()
	v := url.Values{}
	for _, name := range []string{"hold", "hold_name", "source", "supplier", "number", "order_ref", "date", "shipping", "total",
		"ref_0", "name_0", "manufacturer_0", "qty_0", "unit_0", "unit_ht_0", "rate_0", "part_0",
		"ref_1", "name_1", "manufacturer_1", "qty_1", "unit_1", "unit_ht_1", "rate_1", "part_1"} {
		val, ok := inputValue(body, name)
		if !ok {
			t.Fatalf("review form has no field %q", name)
		}
		v.Set(name, val)
	}
	return v
}

// inputValue finds name="x" and returns its value="…" (inputs) or the
// selected option (selects). Good enough for our own templates.
func inputValue(body, name string) (string, bool) {
	i := strings.Index(body, `name="`+name+`"`)
	if i < 0 {
		return "", false
	}
	tagStart := strings.LastIndex(body[:i], "<")
	rest := body[tagStart:]
	if strings.HasPrefix(rest, "<select") {
		end := strings.Index(rest, "</select>")
		sel := rest[:end]
		j := strings.Index(sel, " selected")
		if j < 0 {
			return "", true
		}
		k := strings.LastIndex(sel[:j], `value="`)
		v := sel[k+len(`value="`):]
		return v[:strings.Index(v, `"`)], true
	}
	tag := rest[:strings.Index(rest, ">")]
	k := strings.Index(tag, `value="`)
	if k < 0 {
		return "", true
	}
	v := tag[k+len(`value="`):]
	return v[:strings.Index(v, `"`)], true
}

func purchaseEntries(t *testing.T, s *store.Store) []store.Entry {
	t.Helper()
	es, err := s.Entries(context.Background(), store.EntryFilter{Types: []store.EntryType{store.TypePurchase}})
	if err != nil {
		t.Fatal(err)
	}
	return es
}

func TestImportShowsReviewWithMatchedAndNewParts(t *testing.T) {
	d := importDeps(t)
	set, err := d.Store.AddPart(context.Background(), store.Part{Name: "Vermiculite", Reference: "G/SET/9"})
	if err != nil {
		t.Fatal(err)
	}
	w := uploadInvoice(t, New(d))
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	body := w.Body.String()
	if v, _ := inputValue(body, "part_0"); v != itoa(set) {
		t.Errorf("line 0 part = %q, want existing %d", v, set)
	}
	if v, _ := inputValue(body, "part_1"); v != "new" {
		t.Errorf("line 1 part = %q, want new", v)
	}
	for name, want := range map[string]string{"number": "FAC/2025/08560", "date": "2025-07-03", "unit_0": "72,00", "unit_1": "0,90",
		"name_1": "Vis pour la fixation des panneaux latéraux", "manufacturer_1": "Jolly Mec", "shipping": "8,70", "total": "81,60", "source": "import"} {
		if v, _ := inputValue(body, name); v != want {
			t.Errorf("%s = %q, want %q", name, v, want)
		}
	}
	if strings.Contains(body, "totals-warning") {
		t.Error("unexpected totals warning")
	}
	if len(purchaseEntries(t, d.Store)) != 0 {
		t.Error("upload wrote a purchase before confirmation")
	}
}

func TestImportWarnsWhenTotalsDisagree(t *testing.T) {
	d := importDeps(t)
	toks := strings.Split(strings.ReplaceAll(strings.TrimRight(string(readFixture(t, "fac-2025-08560.tokens")), "\n"), "81,60 €", "81,70 €"), "\n")
	d.ExtractInvoice = func(io.ReaderAt, int64) ([]string, error) { return toks, nil }
	body := uploadInvoice(t, New(d)).Body.String()
	if !strings.Contains(body, "totals-warning") || !strings.Contains(body, "81,60") {
		t.Fatalf("no warning: %s", body)
	}
}

func TestConfirmCreatesAchatWithAttachment(t *testing.T) {
	d := importDeps(t)
	h := New(d)
	v := reviewValues(t, uploadInvoice(t, h).Body.String())
	w := postForm(h, "/purchases", v)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	es := purchaseEntries(t, d.Store)
	if len(es) != 1 || *es[0].CostCents != 8160 || es[0].Title != "La Centrale du Poêle FAC/2025/08560" {
		t.Fatalf("entries = %+v", es)
	}
	if loc := w.Header().Get("Location"); loc != "/entries/"+itoa(es[0].ID) {
		t.Errorf("redirect = %q", loc)
	}
	atts, _ := d.Store.Attachments(context.Background(), "entry", es[0].ID)
	if len(atts) != 1 || atts[0].Mime != "application/pdf" {
		t.Fatalf("attachments = %+v", atts)
	}
	left, _ := os.ReadDir(filepath.Join(d.Store.Dir(), "import"))
	if len(left) != 0 {
		t.Errorf("holding area not emptied: %v", left)
	}
	p, ok, _ := d.Store.PurchaseForEntry(context.Background(), es[0].ID)
	if !ok || p.Source != "import" || p.ShippingCents != 870 || len(p.Lines) != 2 || p.Lines[0].UnitCents != 7200 ||
		p.Lines[0].UnitHTCents == nil || *p.Lines[0].UnitHTCents != 6000 || p.Lines[0].TaxRateBP == nil || *p.Lines[0].TaxRateBP != 2000 {
		t.Fatalf("purchase = %+v", p)
	}
}

func TestConfirmWithInstalledDateRecordsInstallation(t *testing.T) {
	d := importDeps(t)
	h := New(d)
	v := reviewValues(t, uploadInvoice(t, h).Body.String())
	v.Set("installed_0", "2025-07-10")
	if w := postForm(h, "/purchases", v); w.Code != http.StatusSeeOther {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	ps, _ := d.Store.Parts(context.Background(), true)
	for _, p := range ps {
		n, _ := d.Store.Stock(context.Background(), p.ID)
		cur, _ := d.Store.CurrentInstallation(context.Background(), p.ID)
		switch p.Reference {
		case "G/SET/9":
			if n != 0 || cur == nil || cur.InstalledAt.Format("2006-01-02") != "2025-07-10" {
				t.Errorf("set: stock %d, installation %+v", n, cur)
			}
		case "VITI/149":
			if n != 1 || cur != nil {
				t.Errorf("screw: stock %d, installation %+v", n, cur)
			}
		}
	}
}

func TestImportDuplicateLinksExistingAchat(t *testing.T) {
	d := importDeps(t)
	h := New(d)
	if w := postForm(h, "/purchases", reviewValues(t, uploadInvoice(t, h).Body.String())); w.Code != http.StatusSeeOther {
		t.Fatalf("confirm: %d", w.Code)
	}
	id := purchaseEntries(t, d.Store)[0].ID
	body := uploadInvoice(t, h).Body.String()
	if !strings.Contains(body, `href="/entries/`+itoa(id)+`"`) || strings.Contains(body, `name="qty_0"`) {
		t.Fatalf("duplicate page: %s", body)
	}
	left, _ := os.ReadDir(filepath.Join(d.Store.Dir(), "import"))
	if len(left) != 0 {
		t.Errorf("duplicate upload kept in holding: %v", left)
	}
}

func TestConfirmTwiceCreatesOneAchat(t *testing.T) {
	d := importDeps(t)
	h := New(d)
	v := reviewValues(t, uploadInvoice(t, h).Body.String())
	postForm(h, "/purchases", v)
	w := postForm(h, "/purchases", v)
	if w.Code != http.StatusConflict {
		t.Fatalf("second confirm status %d", w.Code)
	}
	if n := len(purchaseEntries(t, d.Store)); n != 1 {
		t.Fatalf("%d purchases", n)
	}
}

func TestImportUnreadableFallsBackToManualForm(t *testing.T) {
	d := testDeps(t) // real extractor: minimal.pdf is a PDF but not an invoice
	d.Lang = stove.French
	body := uploadInvoice(t, New(d)).Body.String()
	hold, ok := inputValue(body, "hold")
	if !ok || hold == "" {
		t.Fatalf("no hold token in fallback form: %s", body)
	}
	if src, _ := inputValue(body, "source"); src != "manual" {
		t.Errorf("source = %q", src)
	}
	if !strings.Contains(body, "pas pu être lue automatiquement") {
		t.Error("no explanation")
	}
}

func TestImportRejectsNonPDF(t *testing.T) {
	d := testDeps(t)
	req := newMultipartRequest("POST", "/purchases/import", nil, map[string][]byte{"file": []byte("hello")})
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	w := httptest.NewRecorder()
	New(d).ServeHTTP(w, req)
	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status %d", w.Code)
	}
	left, _ := os.ReadDir(filepath.Join(d.Store.Dir(), "import"))
	if len(left) != 0 {
		t.Errorf("non-PDF kept: %v", left)
	}
}

func TestConfirmWithExpiredHoldIsRefused(t *testing.T) {
	d := importDeps(t)
	h := New(d)
	v := reviewValues(t, uploadInvoice(t, h).Body.String())
	os.RemoveAll(filepath.Join(d.Store.Dir(), "import"))
	w := postForm(h, "/purchases", v)
	if w.Code != http.StatusGone || len(purchaseEntries(t, d.Store)) != 0 {
		t.Fatalf("status %d, purchases %d", w.Code, len(purchaseEntries(t, d.Store)))
	}
}

func TestConfirmRejectsCrossSitePost(t *testing.T) {
	d := importDeps(t)
	req := httptest.NewRequest("POST", "/purchases", strings.NewReader("supplier=x"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", "https://evil.example")
	w := httptest.NewRecorder()
	New(d).ServeHTTP(w, req)
	if w.Code != http.StatusForbidden {
		t.Fatalf("status %d", w.Code)
	}
}

func TestPartsPageOffersImport(t *testing.T) {
	d := testDeps(t)
	d.Lang = stove.French
	w := httptest.NewRecorder()
	New(d).ServeHTTP(w, httptest.NewRequest("GET", "/parts", nil))
	for _, want := range []string{`href="/purchases/import"`, "Importer une facture", `href="/purchases/new"`, "Nouvel achat"} {
		if !strings.Contains(w.Body.String(), want) {
			t.Errorf("parts page lacks %q", want)
		}
	}
}

func TestImportFormIsUnderParts(t *testing.T) {
	d := testDeps(t)
	w := httptest.NewRecorder()
	New(d).ServeHTTP(w, httptest.NewRequest("GET", "/purchases/import", nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), `enctype="multipart/form-data"`) {
		t.Fatalf("status %d", w.Code)
	}
	if !strings.Contains(w.Body.String(), `href="/parts" class="nav-item" aria-current="page"`) {
		t.Error("nav does not mark Parts as current")
	}
}

func itoa(v int64) string { return strconv.FormatInt(v, 10) }
