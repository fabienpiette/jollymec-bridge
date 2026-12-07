package web

import (
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"path/filepath"
	"time"

	"github.com/fabienpiette/jollymec-bridge/internal/logbook/i18n"
	"github.com/fabienpiette/jollymec-bridge/internal/stove"
)

// handleSettings renders the status and information page (GET /settings).
func handleSettings(w http.ResponseWriter, r *http.Request, d Deps, t *templater) {
	var status StatusInfo
	if d.Status != nil {
		status = d.Status()
	}

	data := settingsData{
		templateData:  newTemplateData(r, d),
		MQTTConnected: status.MQTTConnected,
		BridgeOnline:  status.BridgeOnline,
		GotifyEnabled: status.GotifyEnabled,
		DataDir:       d.Store.Dir(),
		Version:       d.Version,
	}
	data.PageTitle = i18n.T(d.Lang, "nav.settings")

	data.MQTTStatus = boolStatus(d.Lang, status.MQTTConnected, "settings.connected", "settings.disconnected")
	data.BridgeStatus = boolStatus(d.Lang, status.BridgeOnline, "settings.online", "settings.offline")
	data.GotifyStatus = boolStatus(d.Lang, status.GotifyEnabled, "settings.enabled", "settings.disabled")

	if status.LastMessage.IsZero() {
		data.LastMessage = i18n.T(d.Lang, "settings.never")
	} else {
		data.LastMessage = t.date(status.LastMessage)
	}

	data.HoursSource = i18n.T(d.Lang, "settings.hours.unknown")
	if d.Hours != nil {
		hours, source := d.Hours()
		switch source {
		case "bridge":
			data.HoursSource = i18n.T(d.Lang, "settings.hours.bridge")
		case "local":
			data.HoursSource = i18n.T(d.Lang, "settings.hours.local")
		}
		if hours != nil {
			data.HoursKnown = true
			data.Hours = formatFloat(d.Lang, *hours)
		}
	}

	size, err := dataDirSize(d.Store.Dir())
	if err != nil {
		slog.Warn("data dir size failed", "dir", d.Store.Dir(), "err", err)
		data.DataSize = i18n.T(d.Lang, "settings.unknown")
	} else {
		data.DataSize = formatBytes(d.Lang, size)
	}

	if err := t.renderPage(w, "settings.html", data); err != nil {
		renderFailure(w, err)
	}
}

// handleBackup streams a consistent tar.gz of the database and attachments.
func handleBackup(w http.ResponseWriter, r *http.Request, d Deps, _ *templater) {
	loc := d.Loc
	if loc == nil {
		loc = time.Local
	}
	name := "jollymec-logbook-" + time.Now().In(loc).Format("2006-01-02") + ".tar.gz"
	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	w.Header().Set("Cache-Control", "no-store")
	if err := d.Store.WriteBackup(r.Context(), w); err != nil {
		slog.Error("backup failed", "err", err)
	}
}

// boolStatus translates a boolean status.
func boolStatus(lang stove.Language, ok bool, trueKey, falseKey string) string {
	if ok {
		return i18n.T(lang, trueKey)
	}
	return i18n.T(lang, falseKey)
}

// dataDirSize sums the size of the regular files under root.
func dataDirSize(root string) (int64, error) {
	var total int64
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !d.Type().IsRegular() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		total += info.Size()
		return nil
	})
	return total, err
}

// formatBytes formats a byte count with a binary unit and one decimal.
func formatBytes(lang stove.Language, n int64) string {
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	units := []string{"KB", "MB", "GB", "TB"}
	v := float64(n)
	unit := ""
	for _, u := range units {
		v /= 1024
		unit = u
		if v < 1024 {
			break
		}
	}
	return formatFloat(lang, v) + " " + unit
}
