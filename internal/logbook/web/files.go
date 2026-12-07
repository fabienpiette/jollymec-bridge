package web

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"strings"

	"github.com/fabienpiette/jollymec-bridge/internal/logbook/i18n"
	"github.com/fabienpiette/jollymec-bridge/internal/logbook/store"
)

// maxAttachmentsPerRequest bounds how many files one request may carry. It is
// only used to size the request body limit; each file is still checked against
// MaxUploadBytes by the store.
const maxAttachmentsPerRequest = 10

// validOwnerKind reports whether kind is an attachment owner the UI supports.
func validOwnerKind(kind string) bool {
	return kind == "entry" || kind == "part" || kind == "installation"
}

// attachmentURL returns the content-addressed file URL for an attachment.
func attachmentURL(basePath string, id int64) string {
	return strings.TrimRight(basePath, "/") + "/files/" + strconv.FormatInt(id, 10)
}

// buildAttachmentList loads the attachments of an owner and prepares them for
// the attachments partial.
func buildAttachmentList(ctx context.Context, d Deps, ownerKind string, ownerID int64, canUpload bool) (attachmentListData, error) {
	data := attachmentListData{
		BasePath:  d.BasePath,
		OwnerKind: ownerKind,
		OwnerID:   ownerID,
		CanUpload: canUpload,
	}
	attachments, err := d.Store.Attachments(ctx, ownerKind, ownerID)
	if err != nil {
		return data, err
	}
	for _, a := range attachments {
		data.Attachments = append(data.Attachments, attachmentDisplay{
			ID:       a.ID,
			Filename: a.Filename,
			Mime:     a.Mime,
			Size:     a.Size,
			URL:      attachmentURL(d.BasePath, a.ID),
		})
	}
	return data, nil
}

// ownerLocation returns the page to redirect to after a non-htmx attachment
// operation.
func ownerLocation(d Deps, ownerKind string, ownerID int64) string {
	base := strings.TrimRight(d.BasePath, "/")
	switch ownerKind {
	case "entry":
		return base + "/entries/" + strconv.FormatInt(ownerID, 10)
	case "part":
		return base + "/parts/" + strconv.FormatInt(ownerID, 10)
	default:
		return base + "/"
	}
}

// renderAttachmentError renders the attachments partial with an error message.
func renderAttachmentError(w http.ResponseWriter, r *http.Request, d Deps, t *templater,
	ownerKind string, ownerID int64, status int, message string) {
	if !validOwnerKind(ownerKind) {
		ownerKind = "entry"
		ownerID = 0
	}
	data, err := buildAttachmentList(r.Context(), d, ownerKind, ownerID, ownerID > 0)
	if err != nil {
		http.Error(w, "failed to get attachments", http.StatusInternalServerError)
		return
	}
	data.Error = message
	if err := t.renderPartialStatus(w, status, "attachments", data); err != nil {
		renderFailure(w, err)
	}
}

// maxUploadMB rounds the per-file byte limit up to whole megabytes for labels.
func maxUploadMB(n int64) int64 {
	if n <= 0 {
		return 0
	}
	return (n + (1 << 20) - 1) >> 20
}

// ownerFromForm extracts the owner fields from an already parsed multipart form.
func ownerFromForm(r *http.Request) (string, int64) {
	if r.MultipartForm == nil {
		return "", 0
	}
	kind := ""
	if values := r.MultipartForm.Value["owner_kind"]; len(values) > 0 {
		kind = values[0]
	}
	var id int64
	if values := r.MultipartForm.Value["owner_id"]; len(values) > 0 {
		id, _ = strconv.ParseInt(values[0], 10, 64)
	}
	return kind, id
}

// handleUploadAttachment stores the files uploaded with POST /attachments.
func handleUploadAttachment(w http.ResponseWriter, r *http.Request, d Deps, t *templater) {
	ctx := r.Context()

	if !strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
		http.Error(w, "expected multipart form data", http.StatusBadRequest)
		return
	}

	// The global limiter skips this route: size the body for the files it may
	// carry plus room for the text fields.
	limit := d.MaxUploadBytes*maxAttachmentsPerRequest + (1 << 20)
	r.Body = http.MaxBytesReader(w, r.Body, limit)

	if err := r.ParseMultipartForm(32 << 20); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			kind, id := ownerFromForm(r)
			renderAttachmentError(w, r, d, t, kind, id, http.StatusRequestEntityTooLarge,
				i18n.T(d.Lang, "attachment.too_large", maxUploadMB(d.MaxUploadBytes)))
			return
		}
		http.Error(w, "invalid form data: "+err.Error(), http.StatusBadRequest)
		return
	}
	if r.MultipartForm != nil {
		defer r.MultipartForm.RemoveAll()
	}

	ownerKind, ownerID := ownerFromForm(r)
	if !validOwnerKind(ownerKind) || ownerID <= 0 {
		http.Error(w, "invalid attachment owner", http.StatusBadRequest)
		return
	}

	files := append(r.MultipartForm.File["file"], r.MultipartForm.File["files"]...)
	if len(files) == 0 {
		renderAttachmentError(w, r, d, t, ownerKind, ownerID, http.StatusBadRequest,
			i18n.T(d.Lang, "attachment.type_not_allowed"))
		return
	}

	for _, header := range files {
		file, err := header.Open()
		if err != nil {
			http.Error(w, "failed to read upload", http.StatusBadRequest)
			return
		}
		_, err = d.Store.AddAttachment(ctx, ownerKind, ownerID, header.Filename, file, d.MaxUploadBytes)
		file.Close()
		if err == nil {
			continue
		}
		switch {
		case errors.Is(err, store.ErrTooLarge):
			renderAttachmentError(w, r, d, t, ownerKind, ownerID, http.StatusRequestEntityTooLarge,
				i18n.T(d.Lang, "attachment.too_large", maxUploadMB(d.MaxUploadBytes)))
		case errors.Is(err, store.ErrFileType):
			renderAttachmentError(w, r, d, t, ownerKind, ownerID, http.StatusUnprocessableEntity,
				i18n.T(d.Lang, "attachment.type_not_allowed"))
		default:
			slog.Error("failed to store attachment", "owner_kind", ownerKind, "owner_id", ownerID, "err", err)
			http.Error(w, "failed to store attachment", http.StatusInternalServerError)
		}
		return
	}

	if r.Header.Get("HX-Request") == "true" {
		data, err := buildAttachmentList(ctx, d, ownerKind, ownerID, true)
		if err != nil {
			http.Error(w, "failed to get attachments", http.StatusInternalServerError)
			return
		}
		if err := t.renderPartial(w, "attachments", data); err != nil {
			renderFailure(w, err)
		}
		return
	}

	http.Redirect(w, r, ownerLocation(d, ownerKind, ownerID), http.StatusSeeOther)
}

// handleServeFile serves GET /files/{id} from the content-addressed store.
func handleServeFile(w http.ResponseWriter, r *http.Request, d Deps, _ *templater) {
	id, err := parseID("id", r)
	if err != nil {
		http.Error(w, "invalid file id", http.StatusBadRequest)
		return
	}

	a, err := d.Store.Attachment(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, "failed to get attachment", http.StatusInternalServerError)
		return
	}

	f, err := d.Store.OpenAttachment(a)
	if errors.Is(err, store.ErrNotFound) || errors.Is(err, os.ErrNotExist) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, "failed to open attachment", http.StatusInternalServerError)
		return
	}
	defer f.Close()

	disposition := "attachment"
	if strings.HasPrefix(a.Mime, "image/") || a.Mime == "application/pdf" {
		disposition = "inline"
	}

	w.Header().Set("Content-Type", a.Mime)
	w.Header().Set("Content-Disposition", contentDisposition(disposition, a.Filename))
	w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
	http.ServeContent(w, r, "", a.CreatedAt, f)
}

// contentDisposition builds a header value with an RFC 5987 filename.
func contentDisposition(disposition, filename string) string {
	return disposition + "; filename*=UTF-8''" + rfc5987Encode(filename)
}

// rfc5987Encode percent-encodes a filename for the filename* parameter.
func rfc5987Encode(s string) string {
	const attrChars = "!#$&+-.^_`|~"
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
			strings.IndexByte(attrChars, c) >= 0 {
			b.WriteByte(c)
			continue
		}
		fmt.Fprintf(&b, "%%%02X", c)
	}
	return b.String()
}

// handleDeleteAttachment deletes an attachment and its file when unreferenced.
func handleDeleteAttachment(w http.ResponseWriter, r *http.Request, d Deps, t *templater) {
	ctx := r.Context()

	id, err := parseID("id", r)
	if err != nil {
		http.Error(w, "invalid attachment id", http.StatusBadRequest)
		return
	}

	a, err := d.Store.Attachment(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, "failed to get attachment", http.StatusInternalServerError)
		return
	}

	// A part photo references the attachment through a foreign key; clear it
	// before deleting the row.
	if err := d.Store.ClearPartPhoto(ctx, a.ID); err != nil {
		http.Error(w, "failed to clear part photo", http.StatusInternalServerError)
		return
	}
	if err := d.Store.DeleteAttachment(ctx, a.ID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			http.NotFound(w, r)
			return
		}
		http.Error(w, "failed to delete attachment", http.StatusInternalServerError)
		return
	}

	if r.Header.Get("HX-Request") == "true" {
		data, err := buildAttachmentList(ctx, d, a.OwnerKind, a.OwnerID, true)
		if err != nil {
			http.Error(w, "failed to get attachments", http.StatusInternalServerError)
			return
		}
		if err := t.renderPartial(w, "attachments", data); err != nil {
			renderFailure(w, err)
		}
		return
	}

	http.Redirect(w, r, ownerLocation(d, a.OwnerKind, a.OwnerID), http.StatusSeeOther)
}
