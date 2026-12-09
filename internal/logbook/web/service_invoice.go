package web

import (
	"bytes"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/fabienpiette/jollymec-bridge/internal/logbook/i18n"
	"github.com/fabienpiette/jollymec-bridge/internal/logbook/invoice"
	"github.com/fabienpiette/jollymec-bridge/internal/logbook/store"
)

// matchWindow is how close an existing completion must be to the invoice's
// date to be offered as the one the invoice is for.
const matchWindow = 30 * 24 * time.Hour

// servicePrefill is what an uploaded servicing invoice puts in a task's
// "Mark done" form. Nothing is saved until that form is posted.
type servicePrefill struct {
	Hold, HoldName     string
	DoneOn, Cost, Note string
	Message, Error     string
	MatchID            int64  // an existing completion near the invoice date
	MatchDate          string // its date, for the offer's wording
	MatchHasCost       bool
}

// handleServiceInvoice reads an uploaded servicing invoice and shows the
// task page with the "Mark done" form filled in (POST /tasks/{id}/invoice).
func handleServiceInvoice(w http.ResponseWriter, r *http.Request, d Deps, t *templater) {
	id, err := parseID("id", r)
	if err != nil {
		http.Error(w, "invalid task id", http.StatusBadRequest)
		return
	}
	fail := func(status int, msg string) {
		renderTaskPage(w, r, d, t, id, status, &servicePrefill{Error: msg})
	}
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			fail(http.StatusRequestEntityTooLarge, i18n.T(d.Lang, "attachment.too_large", maxUploadMB(d.MaxUploadBytes)))
			return
		}
		fail(http.StatusBadRequest, i18n.T(d.Lang, "purchase.not_pdf"))
		return
	}
	defer r.MultipartForm.RemoveAll()
	file, header, err := r.FormFile("file")
	if err != nil {
		fail(http.StatusBadRequest, i18n.T(d.Lang, "purchase.not_pdf"))
		return
	}
	defer file.Close()
	head := make([]byte, 5)
	if n, _ := io.ReadFull(file, head); n < 5 || !bytes.Equal(head, []byte("%PDF-")) {
		fail(http.StatusUnprocessableEntity, i18n.T(d.Lang, "purchase.not_pdf"))
		return
	}
	hold := holdingFor(d.Store.Dir())
	token, err := hold.Put(io.MultiReader(bytes.NewReader(head), file), d.MaxUploadBytes)
	if errors.Is(err, errTooLarge) {
		fail(http.StatusRequestEntityTooLarge, i18n.T(d.Lang, "attachment.too_large", maxUploadMB(d.MaxUploadBytes)))
		return
	}
	if err != nil {
		slog.Error("hold service invoice", "err", err)
		http.Error(w, "failed to store upload", http.StatusInternalServerError)
		return
	}

	p := &servicePrefill{Hold: token, HoldName: cleanFileName(header.Filename),
		DoneOn: time.Now().In(d.Loc).Format("2006-01-02")}
	svc, err := readHeldService(d, hold, token)
	if err != nil {
		// Another company, or unreadable: attached as is, filled in by hand.
		slog.Info("service invoice not readable, manual entry", "err", err)
		p.Message = i18n.T(d.Lang, "service.unreadable")
		renderTaskPage(w, r, d, t, id, http.StatusOK, p)
		return
	}
	day := time.Date(svc.Date.Year(), svc.Date.Month(), svc.Date.Day(), 0, 0, 0, 0, d.Loc)
	p.DoneOn = day.Format("2006-01-02")
	p.Cost = formatDecimal(svc.TotalCents, d.Lang)
	p.Note = i18n.T(d.Lang, "service.note", svc.Supplier)
	p.Message = i18n.T(d.Lang, "service.read", svc.Supplier)

	history, err := d.Store.TaskHistory(r.Context(), id)
	if err != nil {
		http.Error(w, "failed to get task history", http.StatusInternalServerError)
		return
	}
	noon := day.Add(12 * time.Hour)
	best := matchWindow + 1
	for _, e := range history {
		gap := e.At.Sub(noon)
		if gap < 0 {
			gap = -gap
		}
		if gap <= matchWindow && gap < best {
			best = gap
			p.MatchID, p.MatchHasCost = e.ID, e.CostCents != nil
			p.MatchDate = longDate(e.At, d.Lang, d.Loc)
		}
	}
	renderTaskPage(w, r, d, t, id, http.StatusOK, p)
}

// readHeldService extracts and reads a held servicing invoice.
func readHeldService(d Deps, hold holding, token string) (invoice.Service, error) {
	toks, err := heldTokens(d, hold, token)
	if err != nil {
		return invoice.Service{}, err
	}
	return invoice.ParseKalorio(toks)
}

// handleServiceInvoiceAttach attaches a held servicing invoice to a
// completion already recorded for the task, filling in its cost when it had
// none (POST /tasks/{id}/invoice/attach).
func handleServiceInvoiceAttach(w http.ResponseWriter, r *http.Request, d Deps, t *templater) {
	ctx := r.Context()
	id, err := parseID("id", r)
	if err != nil {
		http.Error(w, "invalid task id", http.StatusBadRequest)
		return
	}
	values, err := parseFormValues(r, d.MaxUploadBytes*2)
	if err != nil {
		http.Error(w, "invalid form data", http.StatusBadRequest)
		return
	}
	entryID, err := strconv.ParseInt(values["entry_id"], 10, 64)
	if err != nil {
		http.Error(w, "invalid entry", http.StatusBadRequest)
		return
	}
	history, err := d.Store.TaskHistory(ctx, id)
	if err != nil {
		http.Error(w, "failed to get task history", http.StatusInternalServerError)
		return
	}
	var entry *store.Entry
	for i := range history {
		if history[i].ID == entryID {
			entry = &history[i]
		}
	}
	if entry == nil {
		http.Error(w, "entry is not a completion of this task", http.StatusBadRequest)
		return
	}
	hold := holdingFor(d.Store.Dir())
	f, err := hold.Open(values["hold"])
	if err != nil {
		http.Error(w, i18n.T(d.Lang, "service.expired"), http.StatusGone)
		return
	}
	f.Close()
	if entry.CostCents == nil {
		if cost, err := parseCost(values["cost"], d.Lang); err == nil && cost != nil {
			full, err := d.Store.Entry(ctx, entryID)
			if err == nil {
				full.CostCents = cost
				err = d.Store.UpdateEntry(ctx, full)
			}
			if err != nil {
				http.Error(w, "failed to update entry cost", http.StatusInternalServerError)
				return
			}
		}
	}
	attachHeld(ctx, d, hold, values["hold"], cleanFileName(values["hold_name"]), "", entryID)
	http.Redirect(w, r, joinBase(d.BasePath, "tasks", strconv.FormatInt(id, 10)), http.StatusSeeOther)
}

// cleanFileName keeps an uploaded file's base name, without the stray
// spaces some exports leave before the extension.
func cleanFileName(name string) string {
	name = filepath.Base(strings.ReplaceAll(name, "\\", "/"))
	if name == "." || name == "/" {
		return ""
	}
	ext := filepath.Ext(name)
	return strings.TrimSpace(strings.TrimSuffix(name, ext)) + strings.ToLower(ext)
}
