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
	"time"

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

func manualValues() url.Values {
	return url.Values{"source": {"manual"}, "supplier": {"Quincaillerie"}, "date": {"2026-11-02"},
		"part_0": {"new"}, "name_0": {"Joint de porte"}, "ref_0": {"JP-1"}, "qty_0": {"2"}, "unit_0": {"10,00"},
		"shipping": {"5,00"}, "total": {""}}
}

func TestNewPurchaseForm(t *testing.T) {
	d := testDeps(t)
	w := httptest.NewRecorder()
	New(d).ServeHTTP(w, httptest.NewRequest("GET", "/purchases/new", nil))
	body := w.Body.String()
	if w.Code != 200 || !strings.Contains(body, `name="qty_0"`) || !strings.Contains(body, `id="add-line"`) {
		t.Fatalf("status %d: %s", w.Code, body)
	}
	if v, _ := inputValue(body, "date"); v != time.Now().In(d.Loc).Format("2006-01-02") {
		t.Errorf("date = %q", v)
	}
}

func TestManualPurchaseComputesTotalWhenEmpty(t *testing.T) {
	d := testDeps(t)
	d.Lang = stove.French
	w := postForm(New(d), "/purchases", manualValues())
	if w.Code != http.StatusSeeOther {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	es := purchaseEntries(t, d.Store)
	if len(es) != 1 || *es[0].CostCents != 2500 || es[0].Title != "Quincaillerie" {
		t.Fatalf("entries = %+v", es)
	}
	p, _, _ := d.Store.PurchaseForEntry(context.Background(), es[0].ID)
	if p.Source != "manual" || p.ShippingCents != 500 || len(p.Lines) != 1 || p.Lines[0].Quantity != 2 {
		t.Fatalf("purchase = %+v", p)
	}
}

func TestManualPurchaseKeepsTypedTotal(t *testing.T) {
	d := testDeps(t)
	d.Lang = stove.French
	v := manualValues()
	v.Set("total", "24,00")
	if w := postForm(New(d), "/purchases", v); w.Code != http.StatusSeeOther {
		t.Fatalf("status %d", w.Code)
	}
	if c := *purchaseEntries(t, d.Store)[0].CostCents; c != 2400 {
		t.Fatalf("cost = %d", c)
	}
}

func TestManualPurchaseInvalidLineShowsError(t *testing.T) {
	d := testDeps(t)
	d.Lang = stove.French
	v := manualValues()
	v.Set("qty_0", "0")
	w := postForm(New(d), "/purchases", v)
	if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "Ligne 1") {
		t.Fatalf("status %d", w.Code)
	}
	if v, _ := inputValue(w.Body.String(), "name_0"); v != "Joint de porte" {
		t.Errorf("typed values lost: %q", v)
	}
	if len(purchaseEntries(t, d.Store)) != 0 {
		t.Fatal("saved despite error")
	}
}

func TestManualPurchaseFromHoldAttachesPDF(t *testing.T) {
	d := testDeps(t) // real extractor: fallback to manual with a hold token
	h := New(d)
	hold, _ := inputValue(uploadInvoice(t, h).Body.String(), "hold")
	v := manualValues()
	v.Set("hold", hold)
	v.Set("hold_name", "receipt.pdf")
	if w := postForm(h, "/purchases", v); w.Code != http.StatusSeeOther {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	es := purchaseEntries(t, d.Store)
	atts, _ := d.Store.Attachments(context.Background(), "entry", es[0].ID)
	if len(atts) != 1 || atts[0].Filename != "receipt.pdf" {
		t.Fatalf("attachments = %+v", atts)
	}
}

func TestManualPurchaseWithUploadedFile(t *testing.T) {
	d := testDeps(t)
	fields := map[string]string{}
	for k, v := range manualValues() {
		fields[k] = v[0]
	}
	req := newMultipartRequest("POST", "/purchases", fields, map[string][]byte{"file": readFixture(t, "minimal.pdf")})
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	w := httptest.NewRecorder()
	New(d).ServeHTTP(w, req)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	atts, _ := d.Store.Attachments(context.Background(), "entry", purchaseEntries(t, d.Store)[0].ID)
	if len(atts) != 1 {
		t.Fatalf("attachments = %+v", atts)
	}
}

func TestLineRowPartialRendersIndexedFields(t *testing.T) {
	d := testDeps(t)
	req := httptest.NewRequest("GET", "/purchases/line-row?i=3", nil)
	req.Header.Set("HX-Request", "true")
	w := httptest.NewRecorder()
	New(d).ServeHTTP(w, req)
	body := w.Body.String()
	if w.Code != 200 || !strings.Contains(body, `name="qty_3"`) || strings.Contains(body, "<html") {
		t.Fatalf("status %d: %s", w.Code, body)
	}
	if !strings.Contains(body, `hx-swap-oob="true"`) || !strings.Contains(body, "i=4") {
		t.Errorf("add-line button not advanced: %s", body)
	}
}

func TestLineRowRejectsBadIndex(t *testing.T) {
	d := testDeps(t)
	for _, q := range []string{"-1", "x", "200"} {
		w := httptest.NewRecorder()
		New(d).ServeHTTP(w, httptest.NewRequest("GET", "/purchases/line-row?i="+q, nil))
		if w.Code != http.StatusBadRequest {
			t.Errorf("i=%s: status %d", q, w.Code)
		}
	}
}

// importAchat imports FAC/2025/08560 through the UI and returns its entry id.
func importAchat(t *testing.T, d Deps, h http.Handler) int64 {
	t.Helper()
	if w := postForm(h, "/purchases", reviewValues(t, uploadInvoice(t, h).Body.String())); w.Code != http.StatusSeeOther {
		t.Fatalf("import: %d", w.Code)
	}
	return purchaseEntries(t, d.Store)[0].ID
}

func partID(t *testing.T, s *store.Store, ref string) int64 {
	t.Helper()
	ps, _ := s.Parts(context.Background(), true)
	for _, p := range ps {
		if p.Reference == ref {
			return p.ID
		}
	}
	t.Fatalf("no part %s", ref)
	return 0
}

func installFromStock(t *testing.T, s *store.Store, part int64) {
	t.Helper()
	l, ok, _ := s.OldestStockLine(context.Background(), part, time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC))
	if !ok {
		t.Fatal("no stock")
	}
	if _, err := s.Install(context.Background(), store.Installation{PartID: part, InstalledAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		PurchaseLineID: &l.ID, PriceCents: &l.UnitCents}, true, "replaced"); err != nil {
		t.Fatal(err)
	}
}

func getBody(t *testing.T, h http.Handler, path string) (int, string) {
	t.Helper()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
	return w.Code, w.Body.String()
}

func TestAchatPageShowsLines(t *testing.T) {
	d := importDeps(t)
	h := New(d)
	id := importAchat(t, d, h)
	code, body := getBody(t, h, "/entries/"+itoa(id))
	set := partID(t, d.Store, "G/SET/9")
	for _, want := range []string{`href="/parts/` + itoa(set) + `"`, "Set complet vermiculite", "72,00 €", "8,70 €", "81,60 €", "FAC/2025/08560",
		`href="/entries/` + itoa(id) + `/purchase/edit"`} {
		if !strings.Contains(body, want) {
			t.Errorf("Achat page lacks %q", want)
		}
	}
	if code != 200 {
		t.Fatalf("status %d", code)
	}
}

func TestAchatPageShowsLock(t *testing.T) {
	d := importDeps(t)
	h := New(d)
	id := importAchat(t, d, h)
	installFromStock(t, d.Store, partID(t, d.Store, "G/SET/9"))
	_, body := getBody(t, h, "/entries/"+itoa(id))
	if strings.Contains(body, "/purchase/edit") {
		t.Error("purchase edit offered while locked")
	}
	if !strings.Contains(body, "purchase-locked") || !strings.Contains(body, "Set complet vermiculite") {
		t.Errorf("lock not explained: %s", body)
	}
	if strings.Contains(body, `action="/entries/`+itoa(id)+`/delete"`) {
		t.Error("delete offered while locked")
	}
}

func TestDeleteLockedAchatIs409(t *testing.T) {
	d := importDeps(t)
	h := New(d)
	id := importAchat(t, d, h)
	installFromStock(t, d.Store, partID(t, d.Store, "G/SET/9"))
	if w := postForm(h, "/entries/"+itoa(id)+"/delete", url.Values{}); w.Code != http.StatusConflict {
		t.Fatalf("status %d", w.Code)
	}
	if len(purchaseEntries(t, d.Store)) != 1 {
		t.Fatal("deleted")
	}
}

func TestEditPurchaseFormPrefilled(t *testing.T) {
	d := importDeps(t)
	h := New(d)
	id := importAchat(t, d, h)
	code, body := getBody(t, h, "/entries/"+itoa(id)+"/purchase/edit")
	if code != 200 {
		t.Fatalf("status %d", code)
	}
	for name, want := range map[string]string{"unit_0": "72,00", "qty_0": "1", "part_0": itoa(partID(t, d.Store, "G/SET/9")),
		"number": "FAC/2025/08560", "total": "81,60", "shipping": "8,70", "date": "2025-07-03"} {
		if v, _ := inputValue(body, name); v != want {
			t.Errorf("%s = %q, want %q", name, v, want)
		}
	}
	if !strings.Contains(body, `action="/entries/`+itoa(id)+`/purchase"`) {
		t.Error("wrong form action")
	}
}

func TestUpdatePurchaseRewritesLines(t *testing.T) {
	d := importDeps(t)
	h := New(d)
	id := importAchat(t, d, h)
	_, body := getBody(t, h, "/entries/"+itoa(id)+"/purchase/edit")
	v := url.Values{}
	for _, name := range []string{"source", "supplier", "number", "order_ref", "date", "shipping", "total",
		"part_0", "ref_0", "name_0", "manufacturer_0", "qty_0", "unit_0", "unit_ht_0", "rate_0",
		"part_1", "ref_1", "name_1", "manufacturer_1", "qty_1", "unit_1", "unit_ht_1", "rate_1"} {
		val, _ := inputValue(body, name)
		v.Set(name, val)
	}
	v.Set("qty_0", "2")
	v.Set("total", "")
	if w := postForm(h, "/entries/"+itoa(id)+"/purchase", v); w.Code != http.StatusSeeOther {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	if n, _ := d.Store.Stock(context.Background(), partID(t, d.Store, "G/SET/9")); n != 2 {
		t.Fatalf("stock = %d", n)
	}
	e, _ := d.Store.Entry(context.Background(), id)
	if *e.CostCents != 2*7200+90+870 {
		t.Fatalf("cost = %d", *e.CostCents)
	}
	if ps, _ := d.Store.Parts(context.Background(), true); len(ps) != 2 {
		t.Fatalf("edit created parts: %d", len(ps))
	}
}

func TestUpdateLockedPurchaseIs409(t *testing.T) {
	d := importDeps(t)
	h := New(d)
	id := importAchat(t, d, h)
	installFromStock(t, d.Store, partID(t, d.Store, "VITI/149"))
	if code, _ := getBody(t, h, "/entries/"+itoa(id)+"/purchase/edit"); code != http.StatusConflict {
		t.Errorf("edit form status %d", code)
	}
	if w := postForm(h, "/entries/"+itoa(id)+"/purchase", manualValues()); w.Code != http.StatusConflict {
		t.Fatalf("status %d", w.Code)
	}
}

func TestEditAchatGeneralFormKeepsTypeAndCost(t *testing.T) {
	d := importDeps(t)
	h := New(d)
	id := importAchat(t, d, h)
	_, body := getBody(t, h, "/entries/"+itoa(id)+"/edit")
	if strings.Contains(body, `name="cost"`) || strings.Contains(body, `name="part_id"`) {
		t.Error("general edit offers cost or part install on an Achat")
	}
	if v, ok := inputValue(body, "type"); !ok || v != "purchase" {
		t.Errorf("type = %q", v)
	}
	req := newMultipartRequest("POST", "/entries/"+itoa(id), map[string]string{"at": "2025-07-03T00:00", "type": "purchase",
		"title": "Vermiculite et vis", "notes": "Livré en point relais", "cost": "1"}, nil)
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code >= 400 {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	e, _ := d.Store.Entry(context.Background(), id)
	if e.Type != store.TypePurchase || *e.CostCents != 8160 || e.Notes != "Livré en point relais" {
		t.Fatalf("entry = %+v", e)
	}
}

func TestJournalFilterOffersPurchase(t *testing.T) {
	d := testDeps(t)
	d.Lang = stove.French
	_, body := getBody(t, New(d), "/")
	if !strings.Contains(body, `<option value="purchase"`) || !strings.Contains(body, "Achat") {
		t.Fatal("journal filter lacks Achat")
	}
}

func TestManualPurchasePostedTwiceCreatesOne(t *testing.T) {
	d := testDeps(t)
	h := New(d)
	_, body := getBody(t, h, "/purchases/new")
	nonce, _ := inputValue(body, "nonce")
	if nonce == "" {
		t.Fatal("form has no nonce")
	}
	v := manualValues()
	v.Set("nonce", nonce)
	first, second := postForm(h, "/purchases", v), postForm(h, "/purchases", v)
	if first.Code != http.StatusSeeOther || second.Code != http.StatusSeeOther || first.Header().Get("Location") != second.Header().Get("Location") {
		t.Fatalf("codes %d %d, locations %q %q", first.Code, second.Code, first.Header().Get("Location"), second.Header().Get("Location"))
	}
	if n := len(purchaseEntries(t, d.Store)); n != 1 {
		t.Fatalf("%d purchases", n)
	}
}

func TestReviewOffersLinkToManualInstallation(t *testing.T) {
	d := importDeps(t)
	ctx := context.Background()
	set, _ := d.Store.AddPart(ctx, store.Part{Name: "Vermiculite", Reference: "G/SET/9"})
	price := int64(7000)
	instID, _ := d.Store.Install(ctx, store.Installation{PartID: set, InstalledAt: time.Date(2025, 7, 10, 0, 0, 0, 0, time.UTC), PriceCents: &price}, true, "")
	h := New(d)
	body := uploadInvoice(t, h).Body.String()
	if !strings.Contains(body, `name="link_0"`) || !strings.Contains(body, `value="`+itoa(instID)+`"`) {
		t.Fatalf("no link choice for line 0: %s", body)
	}
	if strings.Contains(body, `name="link_1"`) {
		t.Error("link offered for a new part")
	}
	v := reviewValues(t, body)
	v.Set("link_0", itoa(instID))
	if w := postForm(h, "/purchases", v); w.Code != http.StatusSeeOther {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	if n, _ := d.Store.Stock(ctx, set); n != 0 {
		t.Fatalf("stock = %d", n)
	}
	if rep, _ := d.Store.Costs(ctx, time.UTC); rep.Total != 8160 {
		t.Fatalf("costs = %d, want the invoice only", rep.Total)
	}
}
