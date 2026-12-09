package web

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/fabienpiette/jollymec-bridge/internal/logbook/i18n"
	"github.com/fabienpiette/jollymec-bridge/internal/logbook/invoice"
	"github.com/fabienpiette/jollymec-bridge/internal/logbook/store"
)

// purchaseLineForm is one editable line of the purchase form. Field names
// are suffixed with Index (qty_0, unit_0…).
type purchaseLineForm struct {
	Index                              int
	Ref, Name, Manufacturer, Qty, Unit string
	UnitHT, Rate                       string // raw cents / basis points from an invoice
	Part                               string // part id or "new"
	Installed                          string // YYYY-MM-DD, optional
	Error                              string
	Parts                              []partOption
	Link                               string       // id of a hand-typed installation this line paid for
	Links                              []partOption // candidates, for an existing part
}

type partOption struct {
	ID    string
	Label string
}

type purchaseFormData struct {
	templateData
	Action                           string
	Review                           bool // import review (vs manual entry)
	Hold, HoldName, Source           string
	Supplier, Number, OrderRef, Date string
	Shipping, Total, Notes           string
	Lines                            []purchaseLineForm
	Warning, Message                 string
	Errors                           map[string]string
	DuplicateID                      int64
	CanUpload                        bool
	IsEdit                           bool
	Nonce                            string
}

// addLineData drives the "add a line" button; OOB re-renders it with the
// next index after each added row.
type addLineData struct {
	URL  string
	Next int
	OOB  bool
}

type importFormData struct {
	templateData
	Message     string
	DuplicateID int64
}

func (d Deps) extractInvoice(r io.ReaderAt, size int64) ([]string, error) {
	if d.ExtractInvoice != nil {
		return d.ExtractInvoice(r, size)
	}
	return invoice.Extract(r, size)
}

// handleImportForm shows the invoice upload form (GET /purchases/import).
func handleImportForm(w http.ResponseWriter, r *http.Request, d Deps, t *templater) {
	renderImportForm(w, r, d, t, http.StatusOK, "", 0)
}

func renderImportForm(w http.ResponseWriter, r *http.Request, d Deps, t *templater, status int, msg string, dup int64) {
	data := importFormData{templateData: newTemplateData(r, d), Message: msg, DuplicateID: dup}
	data.PageTitle = i18n.T(d.Lang, "purchase.import")
	if err := t.renderPageStatus(w, status, "import_form.html", data); err != nil {
		renderFailure(w, err)
	}
}

// handleImportUpload reads an uploaded invoice and shows the review form
// (POST /purchases/import). Nothing is written to the database.
func handleImportUpload(w http.ResponseWriter, r *http.Request, d Deps, t *templater) {
	ctx := r.Context()
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			renderImportForm(w, r, d, t, http.StatusRequestEntityTooLarge, i18n.T(d.Lang, "attachment.too_large", maxUploadMB(d.MaxUploadBytes)), 0)
			return
		}
		renderImportForm(w, r, d, t, http.StatusBadRequest, i18n.T(d.Lang, "purchase.not_pdf"), 0)
		return
	}
	defer r.MultipartForm.RemoveAll()
	file, header, err := r.FormFile("file")
	if err != nil {
		renderImportForm(w, r, d, t, http.StatusBadRequest, i18n.T(d.Lang, "purchase.not_pdf"), 0)
		return
	}
	defer file.Close()

	head := make([]byte, 5)
	if n, _ := io.ReadFull(file, head); n < 5 || !bytes.Equal(head, []byte("%PDF-")) {
		renderImportForm(w, r, d, t, http.StatusUnprocessableEntity, i18n.T(d.Lang, "purchase.not_pdf"), 0)
		return
	}
	hold := holdingFor(d.Store.Dir())
	token, err := hold.Put(io.MultiReader(bytes.NewReader(head), file), d.MaxUploadBytes)
	if errors.Is(err, errTooLarge) {
		renderImportForm(w, r, d, t, http.StatusRequestEntityTooLarge, i18n.T(d.Lang, "attachment.too_large", maxUploadMB(d.MaxUploadBytes)), 0)
		return
	}
	if err != nil {
		slog.Error("hold invoice", "err", err)
		http.Error(w, "failed to store upload", http.StatusInternalServerError)
		return
	}

	inv, err := readHeld(d, hold, token)
	form := purchaseFormData{templateData: newTemplateData(r, d), Hold: token, HoldName: header.Filename,
		Action: urlJoin(d.BasePath, "purchases"), Errors: map[string]string{}}
	if err != nil {
		// Unreadable: hand over to the manual form, the PDF still attached.
		slog.Info("invoice not readable, manual entry", "file", header.Filename, "err", err)
		form.Source = "manual"
		form.Message = i18n.T(d.Lang, "purchase.unreadable")
		form.Date = time.Now().In(d.Loc).Format("2006-01-02")
		form.Lines = []purchaseLineForm{{Index: 0, Part: "new", Qty: "1"}}
		renderPurchaseForm(ctx, w, d, t, http.StatusOK, form)
		return
	}
	if id, ok, err := d.Store.PurchaseByNumber(ctx, inv.Supplier, inv.Number); err != nil {
		http.Error(w, "failed to check invoice", http.StatusInternalServerError)
		return
	} else if ok {
		hold.Remove(token)
		renderImportForm(w, r, d, t, http.StatusOK, "", id)
		return
	}

	parts, err := d.Store.Parts(ctx, true)
	if err != nil {
		http.Error(w, "failed to list parts", http.StatusInternalServerError)
		return
	}
	byRef := map[string]int64{}
	for _, p := range parts {
		if p.Reference != "" {
			if _, seen := byRef[p.Reference]; !seen {
				byRef[p.Reference] = p.ID
			}
		}
	}
	form.Review, form.Source = true, "import"
	form.Supplier, form.Number, form.OrderRef = inv.Supplier, inv.Number, inv.OrderRef
	form.Date = inv.Date.Format("2006-01-02")
	form.Shipping = formatDecimal(inv.ShippingTTCCents(), d.Lang)
	form.Total = formatDecimal(inv.TotalCents, d.Lang)
	for i, l := range inv.Lines {
		name, maker := invoice.CleanName(l.Name, l.Reference)
		lf := purchaseLineForm{Index: i, Ref: l.Reference, Name: name, Manufacturer: maker,
			Qty: strconv.Itoa(l.Quantity), Unit: formatDecimal(l.UnitTTCCents(), d.Lang),
			UnitHT: strconv.FormatInt(l.UnitHTCents, 10), Rate: strconv.Itoa(l.TaxRateBP), Part: "new"}
		if id, ok := byRef[l.Reference]; ok {
			lf.Part = strconv.FormatInt(id, 10)
		}
		form.Lines = append(form.Lines, lf)
	}
	if diff := inv.TotalsDiffCents(); diff != 0 {
		form.Warning = totalsWarning(d, inv.TotalCents+diff, inv.TotalCents)
	}
	renderPurchaseForm(ctx, w, d, t, http.StatusOK, form)
}

func readHeld(d Deps, hold holding, token string) (invoice.Invoice, error) {
	toks, err := heldTokens(d, hold, token)
	if err != nil {
		return invoice.Invoice{}, err
	}
	return invoice.ParseCentrale(toks)
}

// heldTokens extracts the text tokens of a held PDF.
func heldTokens(d Deps, hold holding, token string) ([]string, error) {
	f, err := hold.Open(token)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	return d.extractInvoice(f, info.Size())
}

func totalsWarning(d Deps, recorded, total int64) string {
	return i18n.T(d.Lang, "purchase.totals_warning",
		formatCost(&recorded, d.Lang, d.Currency), formatCost(&total, d.Lang, d.Currency))
}

// renderPurchaseForm fills the part choices and renders the form.
func renderPurchaseForm(ctx context.Context, w http.ResponseWriter, d Deps, t *templater, status int, form purchaseFormData) {
	opts, err := partOptions(ctx, d, form.Lines)
	if err != nil {
		http.Error(w, "failed to list parts", http.StatusInternalServerError)
		return
	}
	for i := range form.Lines {
		form.Lines[i].Parts = opts
		links, err := linkOptions(ctx, d, form.Lines[i].Part)
		if err != nil {
			http.Error(w, "failed to list installations", http.StatusInternalServerError)
			return
		}
		form.Lines[i].Links = links
	}
	if form.Review {
		form.PageTitle = i18n.T(d.Lang, "purchase.review")
	} else if form.IsEdit {
		form.PageTitle = i18n.T(d.Lang, "purchase.edit")
	} else {
		form.PageTitle = i18n.T(d.Lang, "purchase.new")
	}
	form.CanUpload = form.Hold == "" && !form.IsEdit
	form.Nonce = newNonce()
	if err := t.renderPageStatus(w, status, "purchase_form.html", form); err != nil {
		renderFailure(w, err)
	}
}

// partOptions lists active parts, plus archived ones a line already points at.
func partOptions(ctx context.Context, d Deps, lines []purchaseLineForm) ([]partOption, error) {
	parts, err := d.Store.Parts(ctx, true)
	if err != nil {
		return nil, err
	}
	chosen := map[string]bool{}
	for _, l := range lines {
		chosen[l.Part] = true
	}
	opts := []partOption{}
	for _, p := range parts {
		id := strconv.FormatInt(p.ID, 10)
		if p.Archived && !chosen[id] {
			continue
		}
		label := p.Name
		if p.Reference != "" {
			label += " (" + p.Reference + ")"
		}
		opts = append(opts, partOption{ID: id, Label: label})
	}
	sort.SliceStable(opts, func(i, j int) bool { return strings.ToLower(opts[i].Label) < strings.ToLower(opts[j].Label) })
	return opts, nil
}

// lineIndexes returns the sorted indexes of posted lines (qty_N fields).
func lineIndexes(r *http.Request) []int {
	var idx []int
	for k := range r.Form {
		if n, ok := strings.CutPrefix(k, "qty_"); ok {
			if i, err := strconv.Atoi(n); err == nil && i >= 0 && i < 200 {
				idx = append(idx, i)
			}
		}
	}
	sort.Ints(idx)
	return idx
}

// parsePurchaseForm reads the posted form. On errors, form carries them.
func parsePurchaseForm(r *http.Request, d Deps) (store.NewPurchase, purchaseFormData, bool) {
	f := purchaseFormData{
		Hold: r.FormValue("hold"), HoldName: r.FormValue("hold_name"), Source: r.FormValue("source"),
		Supplier: strings.TrimSpace(r.FormValue("supplier")), Number: strings.TrimSpace(r.FormValue("number")),
		OrderRef: strings.TrimSpace(r.FormValue("order_ref")), Date: r.FormValue("date"),
		Shipping: r.FormValue("shipping"), Total: r.FormValue("total"), Notes: r.FormValue("notes"),
		Errors: map[string]string{},
	}
	f.Review = f.Source == "import" && f.Hold != ""
	if !f.Review {
		f.Source = "manual"
	}
	p := store.NewPurchase{Supplier: f.Supplier, InvoiceNumber: f.Number, OrderRef: f.OrderRef, Source: f.Source, Notes: f.Notes}

	at, err := time.ParseInLocation("2006-01-02", f.Date, d.Loc)
	if err != nil {
		f.Errors["date"] = i18n.T(d.Lang, "purchase.error_date")
	}
	p.At = at
	if c, err := parseCost(f.Shipping, d.Lang); err != nil {
		f.Errors["shipping"] = i18n.T(d.Lang, "purchase.error_amount")
	} else if c != nil {
		p.ShippingCents = *c
	}

	var sum int64
	for _, i := range lineIndexes(r) {
		s := strconv.Itoa(i)
		lf := purchaseLineForm{Index: i, Ref: strings.TrimSpace(r.FormValue("ref_" + s)), Name: strings.TrimSpace(r.FormValue("name_" + s)),
			Manufacturer: strings.TrimSpace(r.FormValue("manufacturer_" + s)), Qty: strings.TrimSpace(r.FormValue("qty_" + s)),
			Unit: strings.TrimSpace(r.FormValue("unit_" + s)), UnitHT: r.FormValue("unit_ht_" + s), Rate: r.FormValue("rate_" + s),
			Part: r.FormValue("part_" + s), Installed: r.FormValue("installed_" + s), Link: r.FormValue("link_" + s)}
		if lf.Part == "" {
			lf.Part = "new"
		}
		if lf.Part == "new" && lf.Name == "" && lf.Ref == "" && lf.Unit == "" {
			continue // blank spare row
		}
		f.Lines = append(f.Lines, lf)
		line, msg := parseLine(lf, p.Supplier, d)
		if msg != "" {
			f.Lines[len(f.Lines)-1].Error = msg
			f.Errors["lines"] = msg
			continue
		}
		sum += int64(line.Quantity) * line.UnitCents
		p.Lines = append(p.Lines, line)
	}
	if len(f.Lines) == 0 {
		f.Errors["lines"] = i18n.T(d.Lang, "purchase.error_lines")
		f.Lines = []purchaseLineForm{{Index: 0, Part: "new", Qty: "1"}}
	}

	computed := sum + p.ShippingCents
	if c, err := parseCost(f.Total, d.Lang); err != nil {
		f.Errors["total"] = i18n.T(d.Lang, "purchase.error_amount")
	} else if c != nil {
		p.TotalCents = *c
	} else {
		p.TotalCents = computed
	}
	if len(f.Errors) == 0 && p.TotalCents != computed {
		f.Warning = totalsWarning(d, computed, p.TotalCents)
	}
	p.Title = strings.TrimSpace(p.Supplier + " " + p.InvoiceNumber)
	if p.Title == "" {
		p.Title = i18n.T(d.Lang, "type.purchase")
	}
	return p, f, len(f.Errors) == 0
}

func parseLine(lf purchaseLineForm, supplier string, d Deps) (store.NewPurchaseLine, string) {
	var l store.NewPurchaseLine
	bad := func(key string) (store.NewPurchaseLine, string) {
		return l, i18n.T(d.Lang, "purchase.error_line", lf.Index+1, i18n.T(d.Lang, key))
	}
	q, err := strconv.Atoi(lf.Qty)
	if err != nil || q < 1 {
		return bad("purchase.error_qty")
	}
	l.Quantity = q
	c, err := parseCost(lf.Unit, d.Lang)
	if err != nil || c == nil {
		return bad("purchase.error_unit")
	}
	l.UnitCents = *c
	if lf.Part == "new" {
		if lf.Name == "" {
			return bad("purchase.error_name")
		}
		l.NewPart = &store.Part{Name: lf.Name, Reference: lf.Ref, Manufacturer: lf.Manufacturer, Supplier: supplier}
	} else {
		id, err := strconv.ParseInt(lf.Part, 10, 64)
		if err != nil {
			return bad("purchase.error_part")
		}
		l.PartID = &id
	}
	if v, err := strconv.ParseInt(lf.UnitHT, 10, 64); err == nil {
		l.UnitHTCents = &v
	}
	if v, err := strconv.Atoi(lf.Rate); err == nil {
		l.TaxRateBP = &v
	}
	if lf.Link != "" && l.PartID != nil {
		id, err := strconv.ParseInt(lf.Link, 10, 64)
		if err != nil {
			return bad("purchase.error_link")
		}
		if lf.Installed != "" {
			return bad("purchase.error_both")
		}
		l.LinkInstallationID = &id
	}
	if lf.Installed != "" {
		at, err := time.ParseInLocation("2006-01-02", lf.Installed, d.Loc)
		if err != nil {
			return bad("purchase.error_date")
		}
		l.InstalledAt = &at
	}
	return l, ""
}

// handleCreatePurchase saves a reviewed import or a manual purchase
// (POST /purchases).
func handleCreatePurchase(w http.ResponseWriter, r *http.Request, d Deps, t *templater) {
	if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
		if err := r.ParseMultipartForm(32 << 20); err != nil {
			http.Error(w, "invalid form data", http.StatusBadRequest)
			return
		}
		defer r.MultipartForm.RemoveAll()
	} else if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form data", http.StatusBadRequest)
		return
	}
	guardOnce(w, r, r.FormValue("nonce"), func() string { return savePurchase(w, r, d, t) })
}

// savePurchase validates and saves the posted purchase. It returns the
// redirect target, or "" after writing its own response.
func savePurchase(w http.ResponseWriter, r *http.Request, d Deps, t *templater) string {
	ctx := r.Context()
	p, form, ok := parsePurchaseForm(r, d)
	form.templateData = newTemplateData(r, d)
	form.Action = urlJoin(d.BasePath, "purchases")
	if !ok {
		renderPurchaseForm(ctx, w, d, t, http.StatusUnprocessableEntity, form)
		return ""
	}
	hold := holdingFor(d.Store.Dir())
	if form.Hold != "" {
		f, err := hold.Open(form.Hold)
		if err != nil {
			// Already confirmed (double submit) reads better than "expired".
			if id, ok, _ := d.Store.PurchaseByNumber(ctx, p.Supplier, p.InvoiceNumber); ok {
				form.DuplicateID = id
				renderPurchaseForm(ctx, w, d, t, http.StatusConflict, form)
				return ""
			}
			renderImportForm(w, r, d, t, http.StatusGone, i18n.T(d.Lang, "purchase.expired"), 0)
			return ""
		}
		f.Close()
	}

	entryID, err := d.Store.CreatePurchase(ctx, p)
	if errors.Is(err, store.ErrDuplicateInvoice) {
		form.DuplicateID, _, _ = d.Store.PurchaseByNumber(ctx, p.Supplier, p.InvoiceNumber)
		renderPurchaseForm(ctx, w, d, t, http.StatusConflict, form)
		return ""
	}
	if err != nil {
		form.Errors["lines"] = err.Error()
		renderPurchaseForm(ctx, w, d, t, http.StatusUnprocessableEntity, form)
		return ""
	}

	if form.Hold != "" {
		attachHeld(ctx, d, hold, form.Hold, form.HoldName, p.InvoiceNumber, entryID)
	}
	if r.MultipartForm != nil {
		for _, fh := range r.MultipartForm.File["file"] {
			f, err := fh.Open()
			if err != nil {
				continue
			}
			if _, err := d.Store.AddAttachment(ctx, "entry", entryID, fh.Filename, f, d.MaxUploadBytes); err != nil {
				slog.Warn("attach purchase file", "entry", entryID, "err", err)
			}
			f.Close()
		}
	}
	return urlJoin(d.BasePath, "entries/"+strconv.FormatInt(entryID, 10))
}

// attachHeld moves a held invoice onto the purchase entry. A failure leaves
// the purchase saved and the file in holding until the sweep.
func attachHeld(ctx context.Context, d Deps, hold holding, token, name, number string, entryID int64) {
	f, err := hold.Open(token)
	if err != nil {
		slog.Warn("held invoice vanished", "entry", entryID, "err", err)
		return
	}
	defer f.Close()
	if number != "" {
		name = strings.ReplaceAll(number, "/", "-") + ".pdf"
	} else if name == "" {
		name = "facture.pdf"
	}
	if _, err := d.Store.AddAttachment(ctx, "entry", entryID, name, f, d.MaxUploadBytes); err != nil {
		slog.Warn("attach held invoice", "entry", entryID, "err", err)
		return
	}
	f.Close()
	if err := hold.Remove(token); err != nil {
		slog.Warn("remove held invoice", "err", err)
	}
}

// urlJoin joins the base path and a relative path.
func urlJoin(base, rel string) string {
	return strings.TrimRight(base, "/") + "/" + strings.TrimLeft(rel, "/")
}

// handleNewPurchase shows an empty manual purchase form (GET /purchases/new).
func handleNewPurchase(w http.ResponseWriter, r *http.Request, d Deps, t *templater) {
	form := purchaseFormData{templateData: newTemplateData(r, d), Action: urlJoin(d.BasePath, "purchases"),
		Source: "manual", Date: time.Now().In(d.Loc).Format("2006-01-02"), Errors: map[string]string{},
		Lines: []purchaseLineForm{{Index: 0, Part: "new", Qty: "1"}}}
	renderPurchaseForm(r.Context(), w, d, t, http.StatusOK, form)
}

// handleLineRow returns one more empty line and the advanced "add a line"
// button (GET /purchases/line-row?i=N, htmx).
func handleLineRow(w http.ResponseWriter, r *http.Request, d Deps, t *templater) {
	i, err := strconv.Atoi(r.URL.Query().Get("i"))
	if err != nil || i < 0 || i >= 199 {
		http.Error(w, "invalid line index", http.StatusBadRequest)
		return
	}
	line := purchaseLineForm{Index: i, Part: "new", Qty: "1"}
	opts, err := partOptions(r.Context(), d, nil)
	if err != nil {
		http.Error(w, "failed to list parts", http.StatusInternalServerError)
		return
	}
	line.Parts = opts
	var buf bytes.Buffer
	if err := t.render(&buf, "purchase_line_row", line); err != nil {
		renderFailure(w, err)
		return
	}
	next := addLineData{URL: t.url(d.BasePath, "purchases/line-row"), Next: i + 1, OOB: true}
	if err := t.render(&buf, "purchase_add_line", next); err != nil {
		renderFailure(w, err)
		return
	}
	writeHTML(w, http.StatusOK, &buf)
}

// loadPurchase returns the entry's purchase, writing 404 when there is none.
func loadPurchase(w http.ResponseWriter, r *http.Request, d Deps) (store.Entry, store.Purchase, bool) {
	id, err := parseID("id", r)
	if err != nil {
		http.Error(w, "invalid entry id", http.StatusBadRequest)
		return store.Entry{}, store.Purchase{}, false
	}
	e, err := d.Store.Entry(r.Context(), id)
	if err != nil {
		http.Error(w, "entry not found", http.StatusNotFound)
		return e, store.Purchase{}, false
	}
	p, ok, err := d.Store.PurchaseForEntry(r.Context(), id)
	if err != nil || !ok {
		http.Error(w, "purchase not found", http.StatusNotFound)
		return e, p, false
	}
	return e, p, true
}

func purchaseLocked(ctx context.Context, w http.ResponseWriter, d Deps, entryID int64) bool {
	used, err := d.Store.InstallationsFromPurchase(ctx, entryID)
	if err != nil {
		http.Error(w, "failed to check purchase", http.StatusInternalServerError)
		return true
	}
	if len(used) > 0 {
		http.Error(w, i18n.T(d.Lang, "purchase.locked"), http.StatusConflict)
		return true
	}
	return false
}

// handleEditPurchase shows a purchase's form (GET /entries/{id}/purchase/edit).
func handleEditPurchase(w http.ResponseWriter, r *http.Request, d Deps, t *templater) {
	ctx := r.Context()
	e, p, ok := loadPurchase(w, r, d)
	if !ok || purchaseLocked(ctx, w, d, e.ID) {
		return
	}
	form := purchaseFormData{templateData: newTemplateData(r, d), Action: urlJoin(d.BasePath, "entries/"+strconv.FormatInt(e.ID, 10)+"/purchase"),
		Source: p.Source, Supplier: p.Supplier, Number: p.InvoiceNumber, OrderRef: p.OrderRef,
		Date: e.At.In(d.Loc).Format("2006-01-02"), Shipping: formatDecimal(p.ShippingCents, d.Lang),
		Total: formatDecimal(p.TotalCents, d.Lang), Notes: e.Notes, Errors: map[string]string{}, IsEdit: true}
	for i, l := range p.Lines {
		part, err := d.Store.Part(ctx, l.PartID)
		if err != nil {
			http.Error(w, "failed to load part", http.StatusInternalServerError)
			return
		}
		lf := purchaseLineForm{Index: i, Part: strconv.FormatInt(l.PartID, 10), Ref: part.Reference, Name: part.Name,
			Manufacturer: part.Manufacturer, Qty: strconv.Itoa(l.Quantity), Unit: formatDecimal(l.UnitCents, d.Lang)}
		if l.UnitHTCents != nil {
			lf.UnitHT = strconv.FormatInt(*l.UnitHTCents, 10)
		}
		if l.TaxRateBP != nil {
			lf.Rate = strconv.Itoa(*l.TaxRateBP)
		}
		form.Lines = append(form.Lines, lf)
	}
	renderPurchaseForm(ctx, w, d, t, http.StatusOK, form)
}

// handleUpdatePurchase saves an edited purchase (POST /entries/{id}/purchase).
func handleUpdatePurchase(w http.ResponseWriter, r *http.Request, d Deps, t *templater) {
	ctx := r.Context()
	e, cur, ok := loadPurchase(w, r, d)
	if !ok {
		return
	}
	if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
		if err := r.ParseMultipartForm(32 << 20); err != nil {
			http.Error(w, "invalid form data", http.StatusBadRequest)
			return
		}
		defer r.MultipartForm.RemoveAll()
	} else if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form data", http.StatusBadRequest)
		return
	}
	r.Form.Del("hold") // attachments are managed on the entry page
	p, form, valid := parsePurchaseForm(r, d)
	p.Source, form.Source, form.Review = cur.Source, cur.Source, false
	form.templateData = newTemplateData(r, d)
	form.Action = urlJoin(d.BasePath, "entries/"+strconv.FormatInt(e.ID, 10)+"/purchase")
	form.IsEdit = true
	if !valid {
		renderPurchaseForm(ctx, w, d, t, http.StatusUnprocessableEntity, form)
		return
	}
	// The general edit form owns the title; keep a custom one.
	if e.Title != strings.TrimSpace(cur.Supplier+" "+cur.InvoiceNumber) {
		p.Title = e.Title
	}
	err := d.Store.ReplacePurchase(ctx, e.ID, p)
	switch {
	case errors.Is(err, store.ErrPurchaseLocked):
		http.Error(w, i18n.T(d.Lang, "purchase.locked"), http.StatusConflict)
		return
	case errors.Is(err, store.ErrDuplicateInvoice):
		form.DuplicateID, _, _ = d.Store.PurchaseByNumber(ctx, p.Supplier, p.InvoiceNumber)
		renderPurchaseForm(ctx, w, d, t, http.StatusConflict, form)
		return
	case err != nil:
		form.Errors["lines"] = err.Error()
		renderPurchaseForm(ctx, w, d, t, http.StatusUnprocessableEntity, form)
		return
	}
	http.Redirect(w, r, urlJoin(d.BasePath, "entries/"+strconv.FormatInt(e.ID, 10)), http.StatusSeeOther)
}

// purchaseView is the Achat block of an entry page.
type purchaseView struct {
	Supplier, Number, OrderRef string
	Shipping, Total            string
	Lines                      []purchaseLineView
	Locked                     bool
	Installed                  []installedFromView
}

type purchaseLineView struct {
	PartID         int64
	PartName, Ref  string
	Qty, Used      int
	Unit, Subtotal string
}

type installedFromView struct {
	PartID   int64
	PartName string
	At       time.Time
}

func buildPurchaseView(ctx context.Context, d Deps, entryID int64) (*purchaseView, error) {
	p, ok, err := d.Store.PurchaseForEntry(ctx, entryID)
	if err != nil || !ok {
		return nil, err
	}
	v := &purchaseView{Supplier: p.Supplier, Number: p.InvoiceNumber, OrderRef: p.OrderRef,
		Shipping: formatCost(&p.ShippingCents, d.Lang, d.Currency), Total: formatCost(&p.TotalCents, d.Lang, d.Currency)}
	names := map[int64]string{}
	name := func(id int64) (string, string) {
		part, err := d.Store.Part(ctx, id)
		if err != nil {
			return "#" + strconv.FormatInt(id, 10), ""
		}
		names[id] = part.Name
		return part.Name, part.Reference
	}
	for _, l := range p.Lines {
		n, ref := name(l.PartID)
		sub := int64(l.Quantity) * l.UnitCents
		v.Lines = append(v.Lines, purchaseLineView{PartID: l.PartID, PartName: n, Ref: ref, Qty: l.Quantity, Used: l.Used,
			Unit: formatCost(&l.UnitCents, d.Lang, d.Currency), Subtotal: formatCost(&sub, d.Lang, d.Currency)})
	}
	used, err := d.Store.InstallationsFromPurchase(ctx, entryID)
	if err != nil {
		return nil, err
	}
	for _, in := range used {
		v.Installed = append(v.Installed, installedFromView{PartID: in.PartID, PartName: names[in.PartID], At: in.InstalledAt})
	}
	v.Locked = len(used) > 0
	return v, nil
}

// linkOptions lists the hand-typed installations of an existing part that an
// invoice line could have paid for.
func linkOptions(ctx context.Context, d Deps, part string) ([]partOption, error) {
	id, err := strconv.ParseInt(part, 10, 64)
	if err != nil {
		return nil, nil // new part: nothing to link
	}
	ins, err := d.Store.ManualInstallations(ctx, id)
	if err != nil {
		return nil, err
	}
	var out []partOption
	for _, in := range ins {
		label := i18n.T(d.Lang, "purchase.link_option", longDate(in.InstalledAt, d.Lang, d.Loc))
		if in.PriceCents != nil {
			label += " (" + formatCost(in.PriceCents, d.Lang, d.Currency) + ")"
		}
		out = append(out, partOption{ID: strconv.FormatInt(in.ID, 10), Label: label})
	}
	return out, nil
}
