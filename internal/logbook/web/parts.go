package web

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/fabienpiette/jollymec-bridge/internal/logbook/i18n"
	"github.com/fabienpiette/jollymec-bridge/internal/logbook/store"
)

// installationDisplay is one installation row rendered on a part page.
type installationDisplay struct {
	ID             int64
	InstalledText  string
	RemovedText    string
	DaysText       string
	HoursText      string
	HoursUnknown   bool
	InPlace        bool
	Price          string
	Supplier       string
	RemovalReason  string
	Notes          string
	SinceText      string // local date of installation, for the list
	AgeText        string // "2 days · 60 h" while in place
	InstalledHours float64
}

// partRow is one row of the parts list.
type partRow struct {
	ID        int64
	Name      string
	Reference string
	Current   *installationDisplay
	Stock     string // empty for parts never bought
}

// partInfo holds the editable identity of a part.
type partInfo struct {
	ID           int64
	Name         string
	Reference    string
	Manufacturer string
	Supplier     string
	SupplierURL  string
	UsualPrice   string
	Notes        string
	Archived     bool
}

type partsPageData struct {
	templateData
	Parts []partRow
}

type partPageData struct {
	templateData
	Part             partInfo
	Current          *installationDisplay
	Installations    []installationDisplay
	HasAverage       bool
	AverageDaysText  string
	AverageHoursText string
	Stock            string // empty for parts never bought
	Purchases        []partPurchaseRow
}

type partPurchaseRow struct {
	EntryID   int64
	At        time.Time
	Supplier  string
	Qty, Used int
	Unit      string
}

type partFormFields struct {
	ID           int64
	Name         string
	Reference    string
	Manufacturer string
	Supplier     string
	SupplierURL  string
	UsualPrice   string
	Notes        string
	Archived     bool
}

type partFormData struct {
	templateData
	Part   partFormFields
	IsEdit bool
	Errors map[string]string
}

type installFormData struct {
	templateData
	Part           partInfo
	Current        *installationDisplay
	InstalledAt    string
	InstalledHours string
	Price          string
	Supplier       string
	Notes          string
	ReplaceCurrent bool
	FromStock      *stockLine
	Nonce          string
	Errors         map[string]string
}

func currentHours(d Deps) *float64 {
	if d.Hours == nil {
		return nil
	}
	hours, _ := d.Hours()
	return hours
}

func partToInfo(p store.Part, d Deps) partInfo {
	price := ""
	if p.UsualPriceCents != nil {
		price = formatDecimal(*p.UsualPriceCents, d.Lang)
	}
	return partInfo{
		ID:           p.ID,
		Name:         p.Name,
		Reference:    p.Reference,
		Manufacturer: p.Manufacturer,
		Supplier:     p.Supplier,
		SupplierURL:  p.SupplierURL,
		UsualPrice:   price,
		Notes:        p.Notes,
		Archived:     p.Archived,
	}
}

func installationToDisplay(in store.Installation, now time.Time, hoursNow *float64, d Deps) installationDisplay {
	disp := installationDisplay{
		ID:             in.ID,
		InstalledText:  dateOnly(&in.InstalledAt, d.Loc),
		SinceText:      dateOnly(&in.InstalledAt, d.Loc),
		Price:          formatCost(in.PriceCents, d.Lang, d.Currency),
		Supplier:       in.Supplier,
		RemovalReason:  in.RemovalReason,
		Notes:          in.Notes,
		InstalledHours: in.InstalledHours,
	}
	if in.RemovedAt != nil {
		disp.RemovedText = dateOnly(in.RemovedAt, d.Loc)
	}
	if in.RemovedAt == nil {
		disp.InPlace = true
	}
	disp.DaysText = i18n.T(d.Lang, "parts.days", formatCompact(d.Lang, in.Lifespan(now, 0).Days))

	// Hours are unknown when the piece was installed without a counter value
	// (stored as 0) or when the current burning hours are unavailable.
	unknown := in.InstalledHours == 0
	var lifespanHours float64
	if disp.InPlace {
		if hoursNow == nil {
			unknown = true
		} else {
			lifespanHours = in.Lifespan(now, *hoursNow).Hours
		}
	} else if in.RemovedHours != nil {
		lifespanHours = in.Lifespan(now, 0).Hours
	} else {
		unknown = true
	}
	if unknown {
		disp.HoursUnknown = true
		disp.HoursText = i18n.T(d.Lang, "parts.hours_unknown")
	} else {
		disp.HoursText = formatCompact(d.Lang, lifespanHours) + " h"
	}
	if disp.InPlace {
		disp.AgeText = disp.DaysText + " · " + disp.HoursText
	}
	return disp
}

func (d Deps) averageLifespan(installations []store.Installation, now time.Time, hoursNow *float64) (days, hours string, ok bool) {
	var daysSum, hoursSum float64
	daysCount, hoursCount := 0, 0
	for _, in := range installations {
		if in.RemovedAt == nil {
			continue
		}
		l := in.Lifespan(now, 0)
		daysSum += l.Days
		daysCount++
		if in.InstalledHours != 0 && in.RemovedHours != nil {
			hoursSum += l.Hours
			hoursCount++
		}
	}
	if daysCount == 0 {
		return "", "", false
	}
	days = i18n.T(d.Lang, "parts.average_days", formatCompact(d.Lang, daysSum/float64(daysCount)))
	if hoursCount > 0 {
		hours = i18n.T(d.Lang, "parts.average_hours", formatCompact(d.Lang, hoursSum/float64(hoursCount)))
	}
	return days, hours, true
}

// handleParts renders the parts catalog (GET /parts).
func handleParts(w http.ResponseWriter, r *http.Request, d Deps, t *templater) {
	ctx := r.Context()
	parts, err := d.Store.Parts(ctx, false)
	if err != nil {
		http.Error(w, "failed to get parts", http.StatusInternalServerError)
		return
	}
	stock, err := d.Store.StockByPart(ctx)
	if err != nil {
		http.Error(w, "failed to get stock", http.StatusInternalServerError)
		return
	}
	now := time.Now()
	hoursNow := currentHours(d)
	rows := make([]partRow, 0, len(parts))
	for _, p := range parts {
		row := partRow{ID: p.ID, Name: p.Name, Reference: p.Reference}
		if n, ok := stock[p.ID]; ok {
			row.Stock = stockText(d.Lang, n)
		}
		current, err := d.Store.CurrentInstallation(ctx, p.ID)
		if err != nil {
			http.Error(w, "failed to get installations", http.StatusInternalServerError)
			return
		}
		if current != nil {
			disp := installationToDisplay(*current, now, hoursNow, d)
			row.Current = &disp
		}
		rows = append(rows, row)
	}
	data := partsPageData{templateData: newTemplateData(r, d), Parts: rows}
	data.PageTitle = i18n.T(d.Lang, "nav.parts")
	if err := t.renderPage(w, "parts.html", data); err != nil {
		renderFailure(w, err)
	}
}

// handleNewPart renders the part creation form (GET /parts/new).
func handleNewPart(w http.ResponseWriter, r *http.Request, d Deps, t *templater) {
	data := partFormData{templateData: newTemplateData(r, d)}
	data.PageTitle = i18n.T(d.Lang, "parts.new")
	if err := t.renderPage(w, "part_form.html", data); err != nil {
		renderFailure(w, err)
	}
}

// handleCreatePart creates a part (POST /parts).
func handleCreatePart(w http.ResponseWriter, r *http.Request, d Deps, t *templater) {
	values, err := parseFormValues(r, d.MaxUploadBytes*2)
	if err != nil {
		http.Error(w, "invalid form data", http.StatusBadRequest)
		return
	}
	part, fields, errs := partFromForm(values, d)
	if len(errs) > 0 {
		renderPartFormStatus(w, r, d, t, fields, false, errs, http.StatusUnprocessableEntity)
		return
	}
	id, err := d.Store.AddPart(r.Context(), part)
	if err != nil {
		http.Error(w, "failed to create part", http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, joinBase(d.BasePath, "parts", strconv.FormatInt(id, 10)), http.StatusSeeOther)
}

// handleViewPart renders one part (GET /parts/{id}).
func handleViewPart(w http.ResponseWriter, r *http.Request, d Deps, t *templater) {
	ctx := r.Context()
	id, err := parseID("id", r)
	if err != nil {
		http.Error(w, "invalid part id", http.StatusBadRequest)
		return
	}
	part, err := d.Store.Part(ctx, id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			http.Error(w, "part not found", http.StatusNotFound)
			return
		}
		http.Error(w, "failed to get part", http.StatusInternalServerError)
		return
	}
	installations, err := d.Store.Installations(ctx, id)
	if err != nil {
		http.Error(w, "failed to get installations", http.StatusInternalServerError)
		return
	}
	now := time.Now()
	hoursNow := currentHours(d)
	var rows []installationDisplay
	var current *installationDisplay
	for _, in := range installations {
		disp := installationToDisplay(in, now, hoursNow, d)
		rows = append(rows, disp)
		if in.RemovedAt == nil {
			copy := disp
			current = &copy
		}
	}
	days, hours, hasAverage := d.averageLifespan(installations, now, hoursNow)
	bought, err := d.Store.PurchaseLinesOfPart(ctx, id)
	if err != nil {
		http.Error(w, "failed to get purchases", http.StatusInternalServerError)
		return
	}
	var purchases []partPurchaseRow
	left := 0
	for _, l := range bought {
		unit := l.UnitCents
		purchases = append(purchases, partPurchaseRow{EntryID: l.EntryID, At: l.At, Supplier: l.Supplier,
			Qty: l.Quantity, Used: l.Used, Unit: formatCost(&unit, d.Lang, d.Currency)})
		left += l.Left()
	}
	data := partPageData{
		templateData:     newTemplateData(r, d),
		Part:             partToInfo(part, d),
		Current:          current,
		Installations:    rows,
		HasAverage:       hasAverage,
		AverageDaysText:  days,
		AverageHoursText: hours,
		Purchases:        purchases,
	}
	if len(bought) > 0 {
		data.Stock = stockText(d.Lang, left)
	}
	data.PageTitle = part.Name
	if err := t.renderPage(w, "part.html", data); err != nil {
		renderFailure(w, err)
	}
}

// handleEditPart renders the part edit form (GET /parts/{id}/edit).
func handleEditPart(w http.ResponseWriter, r *http.Request, d Deps, t *templater) {
	id, err := parseID("id", r)
	if err != nil {
		http.Error(w, "invalid part id", http.StatusBadRequest)
		return
	}
	part, err := d.Store.Part(r.Context(), id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			http.Error(w, "part not found", http.StatusNotFound)
			return
		}
		http.Error(w, "failed to get part", http.StatusInternalServerError)
		return
	}
	info := partToInfo(part, d)
	fields := partFormFields{
		ID: info.ID, Name: info.Name, Reference: info.Reference, Manufacturer: info.Manufacturer,
		Supplier: info.Supplier, SupplierURL: info.SupplierURL, UsualPrice: info.UsualPrice,
		Notes: info.Notes, Archived: info.Archived,
	}
	renderPartFormStatus(w, r, d, t, fields, true, nil, http.StatusOK)
}

// handleUpdatePart saves a part (POST /parts/{id}).
func handleUpdatePart(w http.ResponseWriter, r *http.Request, d Deps, t *templater) {
	id, err := parseID("id", r)
	if err != nil {
		http.Error(w, "invalid part id", http.StatusBadRequest)
		return
	}
	values, err := parseFormValues(r, d.MaxUploadBytes*2)
	if err != nil {
		http.Error(w, "invalid form data", http.StatusBadRequest)
		return
	}
	part, fields, errs := partFromForm(values, d)
	fields.ID = id
	if len(errs) > 0 {
		renderPartFormStatus(w, r, d, t, fields, true, errs, http.StatusUnprocessableEntity)
		return
	}
	part.ID = id
	if err := d.Store.UpdatePart(r.Context(), part); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			http.Error(w, "part not found", http.StatusNotFound)
			return
		}
		http.Error(w, "failed to update part", http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, joinBase(d.BasePath, "parts", strconv.FormatInt(id, 10)), http.StatusSeeOther)
}

// handleArchivePart archives a part (POST /parts/{id}/archive).
func handleArchivePart(w http.ResponseWriter, r *http.Request, d Deps, t *templater) {
	id, err := parseID("id", r)
	if err != nil {
		http.Error(w, "invalid part id", http.StatusBadRequest)
		return
	}
	part, err := d.Store.Part(r.Context(), id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			http.Error(w, "part not found", http.StatusNotFound)
			return
		}
		http.Error(w, "failed to get part", http.StatusInternalServerError)
		return
	}
	part.Archived = true
	if err := d.Store.UpdatePart(r.Context(), part); err != nil {
		http.Error(w, "failed to archive part", http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, joinBase(d.BasePath, "parts"), http.StatusSeeOther)
}

// handleInstallPartForm renders the install-a-piece form (GET /parts/{id}/install).
func handleInstallPartForm(w http.ResponseWriter, r *http.Request, d Deps, t *templater) {
	ctx := r.Context()
	id, err := parseID("id", r)
	if err != nil {
		http.Error(w, "invalid part id", http.StatusBadRequest)
		return
	}
	part, err := d.Store.Part(ctx, id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			http.Error(w, "part not found", http.StatusNotFound)
			return
		}
		http.Error(w, "failed to get part", http.StatusInternalServerError)
		return
	}
	info := partToInfo(part, d)
	data := installFormData{
		templateData:   newTemplateData(r, d),
		Part:           info,
		InstalledAt:    time.Now().In(d.Loc).Format("2006-01-02T15:04"),
		Price:          info.UsualPrice,
		Supplier:       part.Supplier,
		ReplaceCurrent: true,
	}
	if sl, err := oldestStock(ctx, d, id, time.Now()); err != nil {
		http.Error(w, "failed to get stock", http.StatusInternalServerError)
		return
	} else if sl != nil {
		data.FromStock = sl
		data.Price = formatDecimal(sl.UnitCents, d.Lang)
	}
	if current, err := d.Store.CurrentInstallation(ctx, id); err != nil {
		http.Error(w, "failed to get installation", http.StatusInternalServerError)
		return
	} else if current != nil {
		disp := installationToDisplay(*current, time.Now(), currentHours(d), d)
		data.Current = &disp
	}
	if h := currentHours(d); h != nil {
		data.InstalledHours = formatCompact(d.Lang, *h)
	}
	data.PageTitle = info.Name
	data.Nonce = newNonce()
	if err := t.renderPage(w, "install_form.html", data); err != nil {
		renderFailure(w, err)
	}
}

// handleInstallPart records a new piece of a part (POST /parts/{id}/install).
func handleInstallPart(w http.ResponseWriter, r *http.Request, d Deps, t *templater) {
	ctx := r.Context()
	id, err := parseID("id", r)
	if err != nil {
		http.Error(w, "invalid part id", http.StatusBadRequest)
		return
	}
	part, err := d.Store.Part(ctx, id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			http.Error(w, "part not found", http.StatusNotFound)
			return
		}
		http.Error(w, "failed to get part", http.StatusInternalServerError)
		return
	}
	values, err := parseFormValues(r, d.MaxUploadBytes*2)
	if err != nil {
		http.Error(w, "invalid form data", http.StatusBadRequest)
		return
	}
	data := installFormData{
		templateData:   newTemplateData(r, d),
		Part:           partToInfo(part, d),
		InstalledAt:    values["installed_at"],
		InstalledHours: values["installed_hours"],
		Price:          values["price"],
		Supplier:       values["supplier"],
		Notes:          values["notes"],
		ReplaceCurrent: values["replace_current"] == "on",
		Errors:         map[string]string{},
	}
	if current, err := d.Store.CurrentInstallation(ctx, id); err == nil && current != nil {
		disp := installationToDisplay(*current, time.Now(), currentHours(d), d)
		data.Current = &disp
	}
	data.FromStock, _ = oldestStock(ctx, d, id, time.Now())

	installedAt, err := parseDateTime(values["installed_at"], d.Loc)
	if err != nil {
		data.Errors["installed_at"] = i18n.T(d.Lang, "required")
	}
	price, err := parseCost(values["price"], d.Lang)
	if err != nil {
		data.Errors["price"] = err.Error()
	}
	var hours *float64
	if s := strings.TrimSpace(values["installed_hours"]); s != "" {
		h, err := parseDecimal(s)
		if err != nil {
			data.Errors["installed_hours"] = err.Error()
		} else if h < 0 {
			data.Errors["installed_hours"] = i18n.T(d.Lang, "required")
		} else {
			hours = &h
		}
	}
	if len(data.Errors) > 0 {
		renderInstallForm(w, r, d, t, data)
		return
	}
	if hours == nil {
		hours = currentHours(d)
	}
	installedHours := 0.0
	if hours != nil {
		installedHours = *hours
	}

	guardOnce(w, r, values["nonce"], func() string {
		entryID := int64(0)
		if s := strings.TrimSpace(values["entry_id"]); s != "" {
			if v, err := strconv.ParseInt(s, 10, 64); err == nil && v > 0 {
				entryID = v
			}
		}
		if entryID == 0 {
			entry := store.Entry{
				At:     installedAt,
				Type:   store.TypeRepair,
				Title:  i18n.T(d.Lang, "parts.entry_title", part.Name),
				By:     contextUser(r),
				Source: "manual",
			}
			if hours != nil {
				entry.BurnHoursAt = hours
			}
			entryID, err = d.Store.AddEntry(ctx, entry)
			if err != nil {
				http.Error(w, "failed to create install entry", http.StatusInternalServerError)
				return ""
			}
		}

		in := store.Installation{
			PartID:         id,
			InstalledAt:    installedAt,
			InstalledHours: installedHours,
			PriceCents:     price,
			Supplier:       strings.TrimSpace(values["supplier"]),
			Notes:          values["notes"],
			InstallEntryID: &entryID,
		}
		if _, err := installMaybeFromStock(ctx, d, in, values["from_stock"] == "on", data.ReplaceCurrent, "replaced"); err != nil {
			http.Error(w, "failed to install part", http.StatusInternalServerError)
			return ""
		}
		return joinBase(d.BasePath, "parts", strconv.FormatInt(id, 10))
	})
}

func partFromForm(values map[string]string, d Deps) (store.Part, partFormFields, map[string]string) {
	fields := partFormFields{
		Name:         strings.TrimSpace(values["name"]),
		Reference:    strings.TrimSpace(values["reference"]),
		Manufacturer: strings.TrimSpace(values["manufacturer"]),
		Supplier:     strings.TrimSpace(values["supplier"]),
		SupplierURL:  strings.TrimSpace(values["supplier_url"]),
		UsualPrice:   strings.TrimSpace(values["usual_price"]),
		Notes:        values["notes"],
		Archived:     values["archived"] == "on",
	}
	errs := map[string]string{}
	price, err := parseCost(fields.UsualPrice, d.Lang)
	if err != nil {
		errs["usual_price"] = err.Error()
	}
	if fields.Name == "" {
		errs["name"] = i18n.T(d.Lang, "required")
	}
	part := store.Part{
		Name:            fields.Name,
		Reference:       fields.Reference,
		Manufacturer:    fields.Manufacturer,
		Supplier:        fields.Supplier,
		SupplierURL:     fields.SupplierURL,
		UsualPriceCents: price,
		Notes:           fields.Notes,
		Archived:        fields.Archived,
	}
	return part, fields, errs
}

func renderPartFormStatus(w http.ResponseWriter, r *http.Request, d Deps, t *templater, fields partFormFields, isEdit bool, errs map[string]string, status int) {
	data := partFormData{
		templateData: newTemplateData(r, d),
		Part:         fields,
		IsEdit:       isEdit,
		Errors:       errs,
	}
	if isEdit {
		data.PageTitle = fields.Name
	} else {
		data.PageTitle = i18n.T(d.Lang, "parts.new")
	}
	if err := t.renderPageStatus(w, status, "part_form.html", data); err != nil {
		renderFailure(w, err)
	}
}

func renderInstallForm(w http.ResponseWriter, r *http.Request, d Deps, t *templater, data installFormData) {
	data.PageTitle = data.Part.Name
	data.Nonce = newNonce()
	if err := t.renderPageStatus(w, http.StatusUnprocessableEntity, "install_form.html", data); err != nil {
		renderFailure(w, err)
	}
}

// parseDecimal parses a decimal number, accepting a comma as separator.
func parseDecimal(s string) (float64, error) {
	s = strings.Replace(strings.TrimSpace(s), ",", ".", 1)
	return strconv.ParseFloat(s, 64)
}

// joinBase builds a redirect path under the configured base path.
func joinBase(base string, parts ...string) string {
	base = strings.TrimRight(base, "/")
	all := append([]string{base}, parts...)
	return strings.Join(all, "/")
}
