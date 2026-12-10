package web

import (
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/fabienpiette/jollymec-bridge/internal/logbook/fuel"
	"github.com/fabienpiette/jollymec-bridge/internal/logbook/i18n"
	"github.com/fabienpiette/jollymec-bridge/internal/logbook/store"
	"github.com/fabienpiette/jollymec-bridge/internal/stove"
)

const (
	defaultBagKg = 15
	maxBags      = 10000
	maxBagKg     = 2000 // a big bag
)

// pelletsData is the Pellets page.
type pelletsData struct {
	templateData
	Stock, StockDays, StockHint string // Stock is "" without any count
	Pace, PaceCost              string
	Correction, Pending, Odd    string
	Daily, Monthly              *fuelChart
	Months                      []monthRow // newest first
	Seasons                     []seasonRow
	Counts                      []countRow
	Purchases                   []pelletPurchaseRow
}

type seasonRow struct {
	Label, Burnt, Note, Cost, Bought, BoughtCost string
}

type monthRow struct {
	Label, Burnt, Cost string
}

type countRow struct {
	ID         int64
	Date, Bags string
}

type pelletPurchaseRow struct {
	EntryID                             int64
	Date, Supplier, Bags, PerKg, Amount string
}

// handlePellets renders stock, consumption and purchases (GET /pellets).
func handlePellets(w http.ResponseWriter, r *http.Request, d Deps, t *templater) {
	ctx := r.Context()
	now := time.Now()
	rep, err := fuel.Load(ctx, d.Store, now, d.Loc)
	if err != nil {
		slog.Error("pellet report", "err", err)
		http.Error(w, "failed to compute the pellet report", http.StatusInternalServerError)
		return
	}
	counts, err := d.Store.PelletCounts(ctx)
	if err != nil {
		http.Error(w, "failed to get counts", http.StatusInternalServerError)
		return
	}
	purchases, err := d.Store.PelletPurchases(ctx)
	if err != nil {
		http.Error(w, "failed to get purchases", http.StatusInternalServerError)
		return
	}

	data := pelletsData{templateData: newTemplateData(r, d)}
	data.PageTitle = i18n.T(d.Lang, "nav.pellets")
	kg := func(v float64) string { return formatCompact(d.Lang, v) + " kg" }
	money := func(cents float64) string {
		c := int64(math.Round(cents))
		return formatCost(&c, d.Lang, d.Currency)
	}
	if rep.StockKg != nil {
		data.Stock = i18n.Bags(d.Lang, int(math.Round(*rep.StockKg/rep.BagKg)))
		data.StockHint = i18n.T(d.Lang, "pellets.stock_hint", d.longDay(rep.LastCount.Day), i18n.Bags(d.Lang, rep.LastCount.Bags))
		if rep.DaysLeft != nil {
			data.StockDays = i18n.T(d.Lang, "pellets.days_left", int(*rep.DaysLeft))
		}
	}
	if rep.PerDay != nil {
		data.Pace = i18n.T(d.Lang, "pellets.per_day", kg(*rep.PerDay))
		if rep.CentsPerKg > 0 {
			data.PaceCost = i18n.T(d.Lang, "pellets.per_day", money(*rep.PerDay*rep.CentsPerKg))
		}
	}
	d.describeChecks(rep, &data)
	data.Daily = dailyChart(rep.Days, now.In(d.Loc), d.Lang)
	data.Monthly = monthlyChart(rep.Months, d.Lang)

	for i := len(rep.Months) - 1; i >= max(0, len(rep.Months)-fuelMonths); i-- {
		m := rep.Months[i]
		row := monthRow{Label: monthLabel(m.Month, d.Lang), Burnt: kg(math.Round(m.Kg)), Cost: "–"}
		if m.Cents > 0 {
			row.Cost = money(m.Cents)
		}
		data.Months = append(data.Months, row)
	}

	for i, s := range rep.Seasons {
		row := seasonRow{Label: fmt.Sprintf("%d-%d", s.Start, s.Start+1), Burnt: "–", Bought: "–"}
		var notes []string
		if i == 0 {
			notes = append(notes, i18n.T(d.Lang, "pellets.season_now"))
		}
		if s.Kg != nil {
			row.Burnt = kg(math.Round(*s.Kg))
			if s.Cents > 0 {
				row.Cost = money(s.Cents)
			}
		}
		if s.Since != "" {
			notes = append(notes, i18n.T(d.Lang, "pellets.season_since", d.longDay(s.Since)))
		}
		if s.Measured {
			notes = append(notes, i18n.T(d.Lang, "pellets.season_measured"))
		}
		row.Note = strings.Join(notes, ", ")
		if s.BoughtKg > 0 {
			row.Bought, row.BoughtCost = kg(s.BoughtKg), money(float64(s.BoughtCents))
		}
		data.Seasons = append(data.Seasons, row)
	}
	for i := len(counts) - 1; i >= 0; i-- {
		data.Counts = append(data.Counts, countRow{ID: counts[i].ID, Date: d.longDay(counts[i].Day), Bags: i18n.Bags(d.Lang, counts[i].Bags)})
	}
	for i := len(purchases) - 1; i >= 0; i-- {
		p := purchases[i]
		data.Purchases = append(data.Purchases, pelletPurchaseRow{EntryID: p.EntryID, Date: longDate(p.At, d.Lang, d.Loc), Supplier: p.Supplier,
			Bags: i18n.Bags(d.Lang, p.Bags), PerKg: money(float64(p.TotalCents) / p.Kg()), Amount: money(float64(p.TotalCents))})
	}
	if err := t.renderPage(w, "pellets.html", data); err != nil {
		renderFailure(w, err)
	}
}

// longDay formats a YYYY-MM-DD day as longDate does.
func (d Deps) longDay(day string) string {
	tm, err := time.ParseInLocation(time.DateOnly, day, d.Loc)
	if err != nil {
		return day
	}
	return longDate(tm, d.Lang, d.Loc)
}

// describeChecks says how far the estimate can be trusted.
func (d Deps) describeChecks(rep fuel.Report, data *pelletsData) {
	kg := func(v float64) string { return formatCompact(d.Lang, math.Round(v)) }
	var used *fuel.Check
	for i := range rep.Checks {
		if rep.Checks[i].Status == fuel.StatusUsed {
			used = &rep.Checks[i]
		}
	}
	if used != nil {
		f := fmt.Sprintf("%.2f", used.Factor)
		if d.Lang == stove.French {
			f = strings.Replace(f, ".", ",", 1)
		}
		data.Correction = i18n.T(d.Lang, "pellets.corrected", f, d.longDay(used.From), d.longDay(used.To), kg(used.RealKg), kg(used.EstKg))
	} else {
		data.Correction = i18n.T(d.Lang, "pellets.uncorrected")
	}
	if n := len(rep.Checks); n > 0 {
		switch c := rep.Checks[n-1]; c.Status {
		case fuel.StatusShort:
			data.Pending = i18n.T(d.Lang, "pellets.pending", d.longDay(c.From), i18n.Bags(d.Lang, int(math.Round(c.RealKg/rep.BagKg))))
		case fuel.StatusOdd:
			data.Odd = i18n.T(d.Lang, "pellets.odd", d.longDay(c.To))
		}
	}
}

// --- Counts ---

type pelletCountForm struct {
	templateData
	Day, Bags, BagKg string
	Errors           map[string]string
}

// handlePelletCountForm asks for the bags left (GET /pellets/count).
func handlePelletCountForm(w http.ResponseWriter, r *http.Request, d Deps, t *templater) {
	form := pelletCountForm{templateData: newTemplateData(r, d), BagKg: formatCompact(d.Lang, defaultBagKg)}
	form.Day = form.Today
	ps, err := d.Store.PelletPurchases(r.Context())
	if err != nil {
		http.Error(w, "failed to get purchases", http.StatusInternalServerError)
		return
	}
	if n := len(ps); n > 0 {
		form.BagKg = formatWeight(ps[n-1].BagKg, d.Lang)
	}
	renderPelletCount(w, d, t, http.StatusOK, form)
}

func renderPelletCount(w http.ResponseWriter, d Deps, t *templater, status int, form pelletCountForm) {
	form.PageTitle = i18n.T(d.Lang, "pellets.count")
	if err := t.renderPageStatus(w, status, "pellet_count_form.html", form); err != nil {
		renderFailure(w, err)
	}
}

// handleCreatePelletCount records a count (POST /pellets/counts).
func handleCreatePelletCount(w http.ResponseWriter, r *http.Request, d Deps, t *templater) {
	values, err := parseFormValues(r, 1<<20)
	if err != nil {
		http.Error(w, "invalid form data", http.StatusBadRequest)
		return
	}
	form := pelletCountForm{templateData: newTemplateData(r, d), Day: values["day"], Bags: values["bags"], BagKg: values["bag_kg"], Errors: map[string]string{}}
	if _, ok := pastDay(form.Day, d.Loc); !ok {
		form.Errors["day"] = i18n.T(d.Lang, "pellets.error_date")
	}
	bags, ok := parseBags(form.Bags, 0)
	if !ok {
		form.Errors["bags"] = i18n.T(d.Lang, "pellets.error_bags")
	}
	bagKg, ok := parseBagKg(form.BagKg)
	if !ok {
		form.Errors["bag_kg"] = i18n.T(d.Lang, "pellets.error_bag_kg")
	}
	if len(form.Errors) > 0 {
		renderPelletCount(w, d, t, http.StatusUnprocessableEntity, form)
		return
	}
	if err := d.Store.SetPelletCount(r.Context(), store.PelletCount{Day: form.Day, Bags: bags, BagKg: bagKg}); err != nil {
		slog.Error("save pellet count", "err", err)
		http.Error(w, "failed to save the count", http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, joinBase(d.BasePath, "pellets"), http.StatusSeeOther)
}

// handleDeletePelletCount removes a count (POST /pellets/counts/{id}/delete).
func handleDeletePelletCount(w http.ResponseWriter, r *http.Request, d Deps, _ *templater) {
	id, err := parseID("id", r)
	if err != nil {
		http.Error(w, "invalid count id", http.StatusBadRequest)
		return
	}
	if err := d.Store.DeletePelletCount(r.Context(), id); err != nil && !errors.Is(err, store.ErrNotFound) {
		http.Error(w, "failed to delete the count", http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, joinBase(d.BasePath, "pellets"), http.StatusSeeOther)
}

// pastDay parses a YYYY-MM-DD day, today at the latest.
func pastDay(s string, loc *time.Location) (time.Time, bool) {
	day, err := time.ParseInLocation(time.DateOnly, strings.TrimSpace(s), loc)
	return day, err == nil && !day.After(time.Now())
}

func parseBags(s string, least int) (int, bool) {
	n, err := strconv.Atoi(strings.TrimSpace(s))
	return n, err == nil && n >= least && n <= maxBags
}

func parseBagKg(s string) (float64, bool) {
	v, err := parseDecimal(strings.TrimSpace(s))
	return v, err == nil && v > 0 && v <= maxBagKg
}

// formatWeight formats a bag weight for a form input, without rounding.
func formatWeight(v float64, lang stove.Language) string {
	s := strconv.FormatFloat(v, 'f', -1, 64)
	if lang == stove.French {
		s = strings.Replace(s, ".", ",", 1)
	}
	return s
}

// --- Purchases ---

type pelletPurchaseForm struct {
	templateData
	Action, Back                      string
	Date, Supplier, Brand             string
	Bags, BagKg, Total, Number, Notes string
	Nonce                             string
	IsEdit                            bool
	DuplicateID                       int64
	Errors                            map[string]string
}

func renderPelletPurchase(w http.ResponseWriter, d Deps, t *templater, status int, form pelletPurchaseForm) {
	form.PageTitle = i18n.T(d.Lang, "pellets.purchase_new")
	if form.IsEdit {
		form.PageTitle = i18n.T(d.Lang, "purchase.edit")
	} else {
		form.Nonce = newNonce()
	}
	if err := t.renderPageStatus(w, status, "pellet_purchase_form.html", form); err != nil {
		renderFailure(w, err)
	}
}

// handleNewPelletPurchase shows an empty form, with what rarely changes taken
// from the last purchase (GET /pellets/purchases/new).
func handleNewPelletPurchase(w http.ResponseWriter, r *http.Request, d Deps, t *templater) {
	form := newPelletPurchaseForm(r, d)
	form.Date, form.BagKg = form.Today, formatCompact(d.Lang, defaultBagKg)
	ps, err := d.Store.PelletPurchases(r.Context())
	if err != nil {
		http.Error(w, "failed to get purchases", http.StatusInternalServerError)
		return
	}
	if n := len(ps); n > 0 {
		last := ps[n-1]
		form.Supplier, form.Brand, form.BagKg = last.Supplier, last.Brand, formatWeight(last.BagKg, d.Lang)
	}
	renderPelletPurchase(w, d, t, http.StatusOK, form)
}

func newPelletPurchaseForm(r *http.Request, d Deps) pelletPurchaseForm {
	return pelletPurchaseForm{templateData: newTemplateData(r, d), Action: joinBase(d.BasePath, "pellets", "purchases"),
		Back: joinBase(d.BasePath, "pellets"), Errors: map[string]string{}}
}

// parsePelletPurchase reads and checks the posted fields into form.
func parsePelletPurchase(r *http.Request, d Deps, form *pelletPurchaseForm) (store.PelletPurchase, bool) {
	v := func(name string) string { return strings.TrimSpace(r.FormValue(name)) }
	form.Date, form.Supplier, form.Brand, form.Bags, form.BagKg = v("date"), v("supplier"), v("brand"), v("bags"), v("bag_kg")
	form.Total, form.Number, form.Notes = v("total"), v("number"), v("notes")
	p := store.PelletPurchase{Supplier: form.Supplier, Brand: form.Brand, InvoiceNumber: form.Number, Notes: form.Notes}
	day, ok := pastDay(form.Date, d.Loc)
	if !ok {
		form.Errors["date"] = i18n.T(d.Lang, "pellets.error_date")
	}
	p.At = time.Date(day.Year(), day.Month(), day.Day(), 12, 0, 0, 0, d.Loc)
	if p.Bags, ok = parseBags(form.Bags, 1); !ok {
		form.Errors["bags"] = i18n.T(d.Lang, "pellets.error_bags")
	}
	if p.BagKg, ok = parseBagKg(form.BagKg); !ok {
		form.Errors["bag_kg"] = i18n.T(d.Lang, "pellets.error_bag_kg")
	}
	if cents, err := parseCost(form.Total, d.Lang); err != nil || cents == nil {
		form.Errors["total"] = i18n.T(d.Lang, "pellets.error_total")
	} else {
		p.TotalCents = *cents
	}
	p.Title = i18n.T(d.Lang, "pellets.entry_title", i18n.Bags(d.Lang, p.Bags))
	if p.Supplier != "" {
		p.Title += ", " + p.Supplier
	}
	return p, len(form.Errors) == 0
}

// handleCreatePelletPurchase saves a purchase and its invoice
// (POST /pellets/purchases).
func handleCreatePelletPurchase(w http.ResponseWriter, r *http.Request, d Deps, t *templater) {
	if err := r.ParseMultipartForm(32 << 20); err != nil && !errors.Is(err, http.ErrNotMultipart) {
		var tooLarge *http.MaxBytesError
		if !errors.As(err, &tooLarge) {
			http.Error(w, "invalid form data", http.StatusBadRequest)
			return
		}
		form := newPelletPurchaseForm(r, d)
		form.Date, form.BagKg = form.Today, formatCompact(d.Lang, defaultBagKg)
		form.Errors["file"] = i18n.T(d.Lang, "attachment.too_large", maxUploadMB(d.MaxUploadBytes))
		renderPelletPurchase(w, d, t, http.StatusRequestEntityTooLarge, form)
		return
	}
	if r.MultipartForm != nil {
		defer r.MultipartForm.RemoveAll()
	}
	guardOnce(w, r, r.FormValue("nonce"), func() string { return savePelletPurchase(w, r, d, t) })
}

func savePelletPurchase(w http.ResponseWriter, r *http.Request, d Deps, t *templater) string {
	ctx := r.Context()
	form := newPelletPurchaseForm(r, d)
	p, ok := parsePelletPurchase(r, d, &form)
	if !ok {
		renderPelletPurchase(w, d, t, http.StatusUnprocessableEntity, form)
		return ""
	}
	id, err := d.Store.CreatePelletPurchase(ctx, p)
	if err != nil {
		failPelletPurchase(w, r, d, t, form, p, err)
		return ""
	}
	if r.MultipartForm != nil {
		for _, fh := range r.MultipartForm.File["file"] {
			f, err := fh.Open()
			if err == nil {
				_, err = d.Store.AddAttachment(ctx, "entry", id, fh.Filename, f, d.MaxUploadBytes)
				f.Close()
			}
			if err == nil {
				continue
			}
			// Nothing is kept without its invoice: the form comes back filled in.
			if err := d.Store.DeleteEntry(ctx, id); err != nil {
				slog.Error("undo pellet purchase", "entry", id, "err", err)
			}
			switch {
			case errors.Is(err, store.ErrTooLarge):
				form.Errors["file"] = i18n.T(d.Lang, "attachment.too_large", maxUploadMB(d.MaxUploadBytes))
			case errors.Is(err, store.ErrFileType):
				form.Errors["file"] = i18n.T(d.Lang, "attachment.type_not_allowed")
			default:
				slog.Error("attach pellet invoice", "err", err)
				form.Errors["file"] = i18n.T(d.Lang, "pellets.error_file")
			}
			renderPelletPurchase(w, d, t, http.StatusUnprocessableEntity, form)
			return ""
		}
	}
	return joinBase(d.BasePath, "entries", strconv.FormatInt(id, 10))
}

// failPelletPurchase shows why the store refused p.
func failPelletPurchase(w http.ResponseWriter, r *http.Request, d Deps, t *templater, form pelletPurchaseForm, p store.PelletPurchase, err error) {
	if errors.Is(err, store.ErrDuplicateInvoice) {
		form.DuplicateID, _, _ = d.Store.PelletPurchaseByNumber(r.Context(), p.Supplier, p.InvoiceNumber)
		renderPelletPurchase(w, d, t, http.StatusConflict, form)
		return
	}
	slog.Error("save pellet purchase", "err", err)
	http.Error(w, "failed to save the purchase", http.StatusInternalServerError)
}

// loadPelletPurchase reads the purchase named by the request path.
func loadPelletPurchase(w http.ResponseWriter, r *http.Request, d Deps) (store.PelletPurchase, bool) {
	id, err := parseID("id", r)
	if err != nil {
		http.Error(w, "invalid entry id", http.StatusBadRequest)
		return store.PelletPurchase{}, false
	}
	p, err := d.Store.PelletPurchase(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		http.Error(w, "purchase not found", http.StatusNotFound)
		return p, false
	}
	if err != nil {
		http.Error(w, "failed to get the purchase", http.StatusInternalServerError)
		return p, false
	}
	return p, true
}

func editPelletPurchaseForm(r *http.Request, d Deps, entryID int64) pelletPurchaseForm {
	form := newPelletPurchaseForm(r, d)
	id := strconv.FormatInt(entryID, 10)
	form.IsEdit, form.Action, form.Back = true, joinBase(d.BasePath, "entries", id, "pellets"), joinBase(d.BasePath, "entries", id)
	return form
}

// handleEditPelletPurchase shows a purchase's form (GET /entries/{id}/pellets/edit).
func handleEditPelletPurchase(w http.ResponseWriter, r *http.Request, d Deps, t *templater) {
	p, ok := loadPelletPurchase(w, r, d)
	if !ok {
		return
	}
	form := editPelletPurchaseForm(r, d, p.EntryID)
	form.Date, form.Supplier, form.Brand = p.At.In(d.Loc).Format(time.DateOnly), p.Supplier, p.Brand
	form.Bags, form.BagKg, form.Total = strconv.Itoa(p.Bags), formatWeight(p.BagKg, d.Lang), formatDecimal(p.TotalCents, d.Lang)
	form.Number, form.Notes = p.InvoiceNumber, p.Notes
	renderPelletPurchase(w, d, t, http.StatusOK, form)
}

// handleUpdatePelletPurchase saves an edited purchase (POST /entries/{id}/pellets).
func handleUpdatePelletPurchase(w http.ResponseWriter, r *http.Request, d Deps, t *templater) {
	cur, ok := loadPelletPurchase(w, r, d)
	if !ok {
		return
	}
	if err := r.ParseMultipartForm(32 << 20); err != nil && !errors.Is(err, http.ErrNotMultipart) {
		http.Error(w, "invalid form data", http.StatusBadRequest)
		return
	}
	if r.MultipartForm != nil {
		defer r.MultipartForm.RemoveAll()
	}
	form := editPelletPurchaseForm(r, d, cur.EntryID)
	p, ok := parsePelletPurchase(r, d, &form)
	if !ok {
		renderPelletPurchase(w, d, t, http.StatusUnprocessableEntity, form)
		return
	}
	p.EntryID = cur.EntryID
	if err := d.Store.UpdatePelletPurchase(r.Context(), p); err != nil {
		failPelletPurchase(w, r, d, t, form, p, err)
		return
	}
	http.Redirect(w, r, form.Back, http.StatusSeeOther)
}

// pelletPurchaseView is the pellets block of an entry page.
type pelletPurchaseView struct {
	Supplier, Brand, Number, Bags, Weight, PerKg, PerBag string
}

func (d Deps) pelletPurchaseView(p store.PelletPurchase) *pelletPurchaseView {
	perKg, perBag := int64(math.Round(float64(p.TotalCents)/p.Kg())), int64(math.Round(float64(p.TotalCents)/float64(p.Bags)))
	return &pelletPurchaseView{Supplier: p.Supplier, Brand: p.Brand, Number: p.InvoiceNumber,
		Bags:   i18n.T(d.Lang, "pellets.bags_of", i18n.Bags(d.Lang, p.Bags), formatWeight(p.BagKg, d.Lang)),
		Weight: formatCompact(d.Lang, p.Kg()) + " kg",
		PerKg:  formatCost(&perKg, d.Lang, d.Currency), PerBag: formatCost(&perBag, d.Lang, d.Currency)}
}
