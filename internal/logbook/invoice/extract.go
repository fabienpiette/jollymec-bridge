// Package invoice reads supplier PDF invoices into structured purchases.
// It is pure: no database, no HTTP.
package invoice

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/ledongthuc/pdf"
)

// ErrNotPDF reports an input that is not a readable PDF.
var ErrNotPDF = errors.New("invoice: not a readable PDF")

// Extract returns the text pieces of every page, trimmed and non-empty, in
// drawing order. For the TCPDF invoices this is reading order; the library
// gives no usable positions for them, so callers parse a token stream.
func Extract(r io.ReaderAt, size int64) (tokens []string, err error) {
	head := make([]byte, 5)
	if _, err := r.ReadAt(head, 0); err != nil || !bytes.Equal(head, []byte("%PDF-")) {
		return nil, ErrNotPDF
	}
	// The library panics on some malformed files; a bad upload must not
	// take the server down.
	defer func() {
		if p := recover(); p != nil {
			tokens, err = nil, fmt.Errorf("%w: %v", ErrNotPDF, p)
		}
	}()
	doc, err := pdf.NewReader(r, size)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrNotPDF, err)
	}
	for i := 1; i <= doc.NumPage(); i++ {
		p := doc.Page(i)
		if p.V.IsNull() {
			continue
		}
		rows, err := p.GetTextByRow()
		if err != nil {
			return nil, fmt.Errorf("%w: page %d: %v", ErrNotPDF, i, err)
		}
		for _, row := range rows {
			for _, w := range row.Content {
				if s := strings.TrimSpace(w.S); s != "" {
					tokens = append(tokens, s)
				}
			}
		}
	}
	return tokens, nil
}
