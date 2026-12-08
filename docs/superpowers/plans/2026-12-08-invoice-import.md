# Purchases, stock and invoice import: implementation plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** record stove-part purchases (imported from La Centrale du Poêle PDF invoices or entered by hand), derive stock per part, and count money once in *Coûts*.

**Architecture:** a new pure package `internal/logbook/invoice` turns a PDF into tokens and parses them into an `Invoice`. The store gains `purchase` / `purchase_line` tables (migration 002), an `installation.purchase_line_id`, a derived stock, and one transactional `CreatePurchase`. The web layer adds import (upload → review → confirm), a manual purchase form, the Achat entry, and stock displays.

**Tech Stack:** Go 1.26, `modernc.org/sqlite`, `html/template` + htmx 2.0.4, `github.com/ledongthuc/pdf` (BSD-3, pure Go).

**Spec:** `docs/superpowers/specs/2026-12-08-invoice-import-design.md`

## Global Constraints

- Strict CSP: no inline `<script>` or `style=`. Dynamic rows use htmx `hx-get` partials.
- New migration `internal/logbook/store/migrations/002_purchases.sql`. Never edit `001_init.sql`.
- Every UI string goes in both `en` and `fr` in `internal/logbook/i18n/i18n.go`; the parity test must stay green.
- Money is integer cents. Parse with `parseCost`, display with `formatCost` (`web/server.go`).
- Writes go through the existing same-origin check (all routes registered with `withDeps`).
- Never commit the owner's invoices. `tmp/` is gitignored, and fixtures are anonymised token files.
- Supplier display name: `La Centrale du Poêle`. Entry type: `purchase`, label "Purchase" / "Achat".
- Run `go test ./...` and `go vet ./...` from the repo root before every commit.

## Review Focus

1. **Rounding across lines:** a line's unit price with VAT is rounded half up per unit. Quantity > 1 multiplies the rounded unit, so a total can drift a cent. Expected: a visible warning, never a silent rewrite. Test: `TestCheckTotalsReportsCentDrift` (Task 1).
2. **Same reference twice on one invoice:** two lines with the same reference must map to one part, and stock is the sum. Test: `TestCreatePurchaseSameRefTwiceCreatesOnePart` (Task 2).
3. **Installing the last unit twice:** two installs from the same line with quantity 1. The second must fall back to manual, and stock never goes negative. Test: `TestInstallFromEmptyLineRefused` (Task 2).
4. **Confirm posted twice** (double click, or back and resubmit): must not create two Achats. The duplicate-number check runs inside the confirm transaction too. Test: `TestCreatePurchaseRejectsDuplicateNumber` (Task 2) + `TestConfirmTwiceCreatesOneAchat` (Task 4).
5. **Upload that isn't a PDF, or a PDF from another shop:** falls back to the manual form with the file attached; no 500. Test: `TestImportUnreadableFallsBackToManualForm` (Task 4).

---

### Task 1: Invoice reader (`internal/logbook/invoice`)

**Files:**
- Create: `internal/logbook/invoice/extract.go`, `internal/logbook/invoice/centrale.go`
- Create: `internal/logbook/invoice/testdata/fac-2025-08560.tokens`, `internal/logbook/invoice/testdata/fac-2026-13919.tokens`, `internal/logbook/invoice/testdata/minimal.pdf`
- Test: `internal/logbook/invoice/extract_test.go`, `internal/logbook/invoice/centrale_test.go`
- Modify: `go.mod`, `go.sum` (add `github.com/ledongthuc/pdf`)

**Interfaces:**
- Produces:
  ```go
  func Extract(r io.ReaderAt, size int64) ([]string, error) // trimmed, non-empty text pieces in drawing order
  var ErrNotPDF, ErrUnknownLayout error
  type Invoice struct {
      Supplier, Number, OrderRef string
      Date time.Time            // date only, time.Local midnight
      Lines []Line
      ProductsHTCents, ShippingHTCents, ShippingTaxCents, TaxCents, TotalCents int64
  }
  type Line struct {
      Reference, Name string
      TaxRateBP int              // basis points: 20 % = 2000
      UnitHTCents int64
      Quantity int
  }
  func (l Line) UnitTTCCents() int64            // UnitHT × (10000+BP)/10000, rounded half up
  func (inv Invoice) ShippingTTCCents() int64   // ShippingHT + ShippingTax
  func (inv Invoice) TotalsDiffCents() int64    // Σ qty×UnitTTC + ShippingTTC − TotalCents
  func ParseCentrale(tokens []string) (Invoice, error)
  func CleanName(name, ref string) (clean string, manufacturer string)
  const SupplierCentrale = "La Centrale du Poêle"
  ```

The extractor yields **no positions** for these TCPDF files, but the pieces come out in reading order (verified 2026-12-08). The parser walks the token stream:
- Recognise the supplier by a token containing `La Centrale du Poêle - 2 route de Lunel Viel`; otherwise `ErrUnknownLayout`.
- Header: after the token `Date de commande`, the next four tokens are number, invoice date, order ref and order date.
- Lines: start after the second `(HT)` token. Repeat until the token `Détail des taxes`:
  - a reference matching `^[A-Z0-9]+(/[A-Z0-9]+)+$`
  - name tokens joined with a single space until a token matching `^\d+ %$`
  - then the unit HT, the quantity and the line total HT
- Shipping tax: the amount after the `Livraison` token inside the tax detail block.
- Totals: the amounts after `Total produits`, `Frais de livraison`, `Taxe totale`, and the **last** `Total`.
- Amounts: `1 234,56 €` → cents. Strip spaces and NBSP, use the comma as the decimal separator.
- Any of these missing → wrap `ErrUnknownLayout` with which part.

Fixture format: one token per line, UTF-8. Produce each fixture by running `Extract` on the owner's PDF in `tmp/`, then replace every token between `Adresse de livraison` and `Numéro de facture`, and the phone after `Tél. :`, with `REDACTED`. Before committing, `grep -i -E 'piette|tilloy|sang' testdata/*` must print nothing. `minimal.pdf` is hand-written: one page, uncompressed, two `Tj` strings `Hello` and `World`.

- [ ] **Step 1: Write the failing tests**

```go
func TestExtractMinimalPDF(t *testing.T)           // tokens == []string{"Hello", "World"}
func TestExtractRejectsNonPDF(t *testing.T)        // errors.Is(err, ErrNotPDF) for []byte("hello")
func TestParseCentrale2025(t *testing.T) {
    // Number "FAC/2025/08560", Date 2025-07-03, OrderRef "000239886"
    // Lines: {G/SET/9, qty 1, UnitHT 6000, BP 2000} → UnitTTC 7200;
    //        {VITI/149, qty 1, UnitHT 75} → UnitTTC 90
    // ShippingHT 725, Total 8160, TotalsDiffCents() == 0
}
func TestParseCentrale2026(t *testing.T) {
    // Number "FAC/2026/13919", Date 2026-10-22
    // Lines G/602986 and G/602950, UnitHT 2100 → UnitTTC 2520
    // Lines[0].Name == "Support de table en aluminium - côté droit - Jolly Mec" (wrapped name joined)
    // ShippingHT 955, ShippingTax 191, Total 6186, TotalsDiffCents() == 0
}
func TestParseCentraleUnknownLayout(t *testing.T)  // tokens without the footer → ErrUnknownLayout
func TestParseCentraleMissingTotals(t *testing.T)  // 2026 tokens truncated before "Total produits" → ErrUnknownLayout
func TestCheckTotalsReportsCentDrift(t *testing.T)  // Line{UnitHT 334, BP 2000, Qty 3} → UnitTTC 401; ShippingHT 0; Total 1202 → TotalsDiffCents() == 1
func TestCleanName(t *testing.T) {
    // ("Set complet vermiculite Jolly Mec - ref G/SET/9", "G/SET/9") → ("Set complet vermiculite", "Jolly Mec")
    // ("Vis pour la fixation des panneaux latéraux Jolly-Mec - ref VITI/149", "VITI/149") → ("Vis pour la fixation des panneaux latéraux", "Jolly Mec")
    // ("Support de table en aluminium - côté droit - Jolly Mec", "G/602986") → ("Support de table en aluminium - côté droit", "Jolly Mec")
    // ("Joint de porte", "X/1") → ("Joint de porte", "")
}
```

- [ ] **Step 2: Run them and see them fail.** `go test ./internal/logbook/invoice/`. Expected: build failure (undefined `Extract`).
- [ ] **Step 3: Add the dependency and implement `Extract`.** Use `pdf.NewReader(r, size)` and `Page(i).GetTextByRow()` over all pages, collecting `Content[].S` trimmed and non-empty. A `%PDF-` header check comes first (→ `ErrNotPDF`), and any library error or panic is recovered as `ErrNotPDF`.
- [ ] **Step 4: Generate the two anonymised fixtures and write `minimal.pdf`.** Run the grep check.
- [ ] **Step 5: Implement `ParseCentrale`, `CleanName` and the money helpers.** `CleanName` strips ` - ref <ref>`, then a trailing ` - Jolly Mec`, ` Jolly Mec` or ` Jolly-Mec`, case-insensitive. It returns manufacturer `Jolly Mec` when one was present anywhere in the name.
- [ ] **Step 6: Run the tests and see them pass.** `go test ./internal/logbook/invoice/ -v` → PASS.
- [ ] **Step 7: Commit.** `feat(logbook/invoice): read La Centrale du Poêle PDF invoices`

### Task 2: Purchases and stock in the store

**Files:**
- Create: `internal/logbook/store/migrations/002_purchases.sql`, `internal/logbook/store/purchases.go`
- Modify: `internal/logbook/store/entries.go` (add `TypePurchase`, plus the `DeleteEntry` lock), `internal/logbook/store/parts.go` (`Installation.PurchaseLineID`, `Install` checks stock)
- Test: `internal/logbook/store/purchases_test.go`

**Interfaces:**
- Produces:
  ```go
  const TypePurchase EntryType = "purchase"
  var ErrDuplicateInvoice, ErrPurchaseLocked, ErrNoStock error
  type Purchase struct {
      ID, EntryID int64
      Supplier, InvoiceNumber, OrderRef, Source string // Source "import" | "manual"
      ShippingCents, TotalCents int64                    // with VAT
      Lines []PurchaseLine
  }
  type PurchaseLine struct {
      ID, PurchaseID, PartID int64
      Quantity int
      UnitCents int64          // with VAT
      UnitHTCents *int64; TaxRateBP *int
      Used int                 // installations drawn from it (read-only)
  }
  type NewPurchaseLine struct {
      PartID *int64; NewPart *Part // exactly one set
      Quantity int; UnitCents int64; UnitHTCents *int64; TaxRateBP *int
      InstalledAt *time.Time   // Q8: already installed on this date
  }
  type NewPurchase struct {
      At time.Time; Title, Notes string
      Supplier, InvoiceNumber, OrderRef, Source string
      ShippingCents, TotalCents int64
      Lines []NewPurchaseLine
  }
  func (s *Store) CreatePurchase(ctx context.Context, p NewPurchase) (entryID int64, err error)
  func (s *Store) PurchaseByNumber(ctx context.Context, supplier, number string) (entryID int64, ok bool, err error)
  func (s *Store) PurchaseForEntry(ctx context.Context, entryID int64) (Purchase, bool, error)
  func (s *Store) PurchaseLinesOfPart(ctx context.Context, partID int64) ([]PurchaseLineView, error) // + At, EntryID
  func (s *Store) Stock(ctx context.Context, partID int64) (int, error)
  func (s *Store) StockByPart(ctx context.Context) (map[int64]int, error)
  func (s *Store) OldestStockLine(ctx context.Context, partID int64) (PurchaseLineView, bool, error) // FIFO by entry.at, then line id
  func (s *Store) InstallationsFromPurchase(ctx context.Context, entryID int64) ([]Installation, error)
  func (s *Store) ReplacePurchase(ctx context.Context, entryID int64, p NewPurchase) error // ErrPurchaseLocked if any line used
  ```
  `Installation` gains `PurchaseLineID *int64`.

Schema (002):
- `purchase(id, entry_id UNIQUE REFERENCES entry, supplier, invoice_number, order_ref, source, shipping_cents, total_cents)`
- `UNIQUE INDEX ON purchase(supplier, invoice_number) WHERE invoice_number <> ''`
- `purchase_line(id, purchase_id REFERENCES purchase ON DELETE CASCADE, part_id REFERENCES part, quantity CHECK (quantity >= 1), unit_cents, unit_ht_cents, tax_rate_bp)`
- `ALTER TABLE installation ADD COLUMN purchase_line_id INTEGER REFERENCES purchase_line(id) ON DELETE RESTRICT`

Entry deletion is soft (`deleted_at`), so the lock is enforced in Go, not only by the FK. Stock and lookups ignore purchases whose entry is soft-deleted.

`CreatePurchase` runs as one transaction:
1. Duplicate check → `ErrDuplicateInvoice`.
2. Insert the entry (type `purchase`, `cost_cents` = TotalCents, source `manual`, so it stays deletable).
3. Insert the purchase.
4. For each line:
   - create `NewPart` when set. Reuse a part created earlier in the same call when the reference matches.
   - insert the line
   - set `part.usual_price_cents = UnitCents`
   - if `InstalledAt` is set, insert an installation with `PurchaseLineID`, `PriceCents = UnitCents`, hours 0 and `InstallEntryID` = the new entry. **Past-date rule:** if the part has an open installation with `installed_at < InstalledAt`, close it at that date with reason `replaced`. If an installation exists after `InstalledAt`, insert this one closed at the earliest later `installed_at`, reason `replaced`, and leave the open one untouched.
5. Record linked tasks as done only when the installation is the open one.

`Install` with `PurchaseLineID` set must check `quantity − used > 0` inside its transaction, or return `ErrNoStock`.

- [ ] **Step 1: Write the failing tests**

```go
func TestCreatePurchaseRecordsEntryLinesAndStock(t *testing.T)       // entry type purchase, cost 8160; Stock(G/SET/9 part) == 1; usual price 7200
func TestCreatePurchaseSameRefTwiceCreatesOnePart(t *testing.T)      // two NewPart lines ref "X/1" qty 1 and 2 → one part, Stock == 3
func TestCreatePurchaseRejectsDuplicateNumber(t *testing.T)          // second call same supplier+number → ErrDuplicateInvoice, entry count unchanged
func TestCreatePurchaseInstalledAtConsumesStock(t *testing.T)        // InstalledAt set → Stock == 0, installation has PurchaseLineID, PriceCents 7200
func TestPastInstallDoesNotReplaceNewerOne(t *testing.T)             // open install 2026-01-01; import with InstalledAt 2025-07-03 → new row removed_at 2026-01-01, 2026 row still open
func TestOldestStockLineIsFIFO(t *testing.T)                         // purchases 2025-07-03 and 2026-10-22 same part → oldest first; after one install → the 2026 line
func TestInstallFromEmptyLineRefused(t *testing.T)                   // qty 1, two installs → second returns ErrNoStock; Stock == 0
func TestDeletePurchaseLockedWhenInstalled(t *testing.T)             // DeleteEntry → ErrPurchaseLocked; without installs → ok and Stock drops to 0
func TestReplacePurchaseLockedWhenInstalled(t *testing.T)            // ReplacePurchase → ErrPurchaseLocked
func TestStockIgnoresDeletedPurchases(t *testing.T)
```

- [ ] **Step 2: Run them and see them fail.** `go test ./internal/logbook/store/ -run 'Purchase|Stock|Install'`
- [ ] **Step 3: Write the migration and `purchases.go`, extend `Installation` / `Install` / `queryInstallations`, and add `TypePurchase` to `Valid()`.**
- [ ] **Step 4: Run the tests and see them pass.** `go test ./internal/logbook/...` → all PASS, including the existing ones.
- [ ] **Step 5: Commit.** `feat(logbook/store): purchases, purchase lines and derived stock`

### Task 3: Costs count money once

**Files:**
- Modify: `internal/logbook/store/stats.go`, `internal/logbook/web/templates/costs.html`, `internal/logbook/i18n/i18n.go`
- Test: `internal/logbook/store/stats_test.go`

**Interfaces:**
- Consumes: Task 2 schema.
- Produces: `CostReport.ShippingCents int64`. i18n keys `costs.shipping` ("Shipping" / "Livraison") and `type.purchase` ("Purchase" / "Achat"), following the file's existing key pattern for type labels.

Changes:
- Installation query: add `AND i.purchase_line_id IS NULL`.
- New query: for purchase lines of non-deleted purchase entries, add `quantity × unit_cents` to `ByPart[part.name]`.
- Add each non-deleted purchase's `shipping_cents` to `ShippingCents`.
- Year, type and grand totals stay: entry costs plus manual installations.

- [ ] **Step 1: Write the failing tests**

```go
func TestCostsCountPurchaseOnceWhenInstalledFromStock(t *testing.T)
    // purchase total 6186 (2 lines 2520, shipping 1146); install one from stock with PriceCents 2520
    // → Total == 6186; ByType["purchase"] == 6186; ByPart[support droit] == 2520; ShippingCents == 1146
func TestCostsStillCountManualInstallations(t *testing.T) // install with no PurchaseLineID, price 1500 → Total == 1500
```

- [ ] **Step 2: Run them and see them fail.** `go test ./internal/logbook/store/ -run Costs`
- [ ] **Step 3: Implement it and render a `Livraison` row in *Par pièce* when `ShippingCents > 0`.**
- [ ] **Step 4: Run the tests and see them pass.** `go test ./internal/logbook/...`
- [ ] **Step 5: Commit.** `feat(logbook): count purchases once in costs`

### Task 4: Import flow (upload → review → confirm)

**Files:**
- Create: `internal/logbook/web/purchases.go`, `internal/logbook/web/holding.go`, `internal/logbook/web/templates/import_form.html`, `internal/logbook/web/templates/import_review.html`
- Modify: `internal/logbook/web/server.go` (routes), `internal/logbook/web/templates/parts.html` (buttons), `internal/logbook/i18n/i18n.go`, `cmd/jollymec-logbook/main.go` (sweep), `internal/logbook/web/static/style.css`
- Test: `internal/logbook/web/purchases_test.go`, `internal/logbook/web/holding_test.go`

**Interfaces:**
- Consumes: `invoice.Extract`, `invoice.ParseCentrale`, `invoice.CleanName`, `store.CreatePurchase`, `store.PurchaseByNumber`, `store.ErrDuplicateInvoice`.
- Produces:
  ```go
  // holding.go — files under DATA_DIR/import/, names are 32 hex chars + ".pdf"
  type holding struct{ dir string }
  func (h holding) Put(r io.Reader, max int64) (token string, err error)
  func (h holding) Open(token string) (*os.File, error)   // rejects any token not matching ^[0-9a-f]{32}$
  func (h holding) Remove(token string) error
  func (h holding) Sweep(olderThan time.Duration) (int, error)
  ```
  Routes:
  - `GET /purchases/import` (form)
  - `POST /purchases/import` (upload → review, or duplicate notice, or manual fallback, Task 5)
  - `POST /purchases/import/confirm`
  - `Deps` gains `DataDir string` if not already reachable. Check how `AddAttachment` finds its directory and reuse that.

The review form carries:
- `hold=<token>`
- header fields: supplier, number, date, order_ref, shipping (TTC), total
- per line i: `ref_i`, `name_i`, `manufacturer_i`, `qty_i`, `unit_i` (TTC), `part_i` (existing part id, or `new`), `installed_i` (date, optional)

Matching: a part whose `Reference` equals the line reference exactly (archived parts included, since the part still exists), otherwise `new`. The totals warning is computed on the server from the posted values on re-render, and from `TotalsDiffCents` on first display. It shows when the difference is ≠ 0.

Confirm:
1. Parse the posted form.
2. Call `CreatePurchase`. Title `"<supplier> <number>"`, source `import`.
3. Attach the held PDF to the entry with `AddAttachment("entry", entryID, "<number>.pdf" with "/" → "-", …)`.
4. Remove the held file.
5. Redirect to `/entries/{id}`.

On `ErrDuplicateInvoice`, render the duplicate notice with the link. On an expired or missing hold token, redirect to `/purchases/import` with a message.

The attachment is added after the purchase transaction. If attaching fails, the purchase stays and the page says the PDF could not be attached (it is still in holding until the sweep). That is acceptable: the data is safe and the file can be re-attached by hand.

Sweep: call `holding.Sweep(24*time.Hour)` at startup and on the existing 1-minute `tickTicker`, at most once per hour (keep a last-sweep time).

- [ ] **Step 1: Write the failing tests** (they build a multipart upload from `invoice/testdata/minimal.pdf`, and for parsing they inject a fake extractor `Deps.ExtractInvoice func(io.ReaderAt, int64) ([]string, error)` that returns the fixture tokens)

```go
func TestImportShowsReviewWithMatchedAndNewParts(t *testing.T)  // existing part ref G/SET/9 → selected; VITI/149 → "new"; no totals warning
func TestImportDuplicateLinksExistingAchat(t *testing.T)        // after a confirm, re-upload → 200 with link to /entries/{id}, no review form
func TestConfirmCreatesAchatWithAttachment(t *testing.T)        // redirect to /entries/{id}; entry type purchase cost 8160; 1 attachment; holding dir empty
func TestConfirmTwiceCreatesOneAchat(t *testing.T)              // second POST same form → duplicate notice; one purchase entry
func TestImportUnreadableFallsBackToManualForm(t *testing.T)    // extractor returns ErrUnknownLayout → manual form rendered with hold token and message
func TestConfirmRejectsCrossSitePost(t *testing.T)              // Origin evil.example → 403
func TestHoldingRejectsPathTokens(t *testing.T)                 // Open("../x") and Open("ABC") → error
func TestHoldingSweepRemovesOldFiles(t *testing.T)
```

- [ ] **Step 2: Run them and see them fail.** `go test ./internal/logbook/web/ -run 'Import|Confirm|Holding'`
- [ ] **Step 3: Implement the holding area, handlers, templates and routes, and add the *Importer une facture* / *Nouvel achat* buttons to `parts.html`.** On the review screen, rows are a table on desktop and stacked cards on mobile, reusing the booklet classes. The warning uses the existing amber state colour.
- [ ] **Step 4: Run the tests and see them pass.** `go test ./internal/logbook/...`
- [ ] **Step 5: Commit.** `feat(logbook/web): import La Centrale du Poêle invoices`

### Task 5: Manual purchase, Achat page and edit lock

**Files:**
- Create: `internal/logbook/web/templates/purchase_form.html`, `internal/logbook/web/templates/purchase_line_row.html`
- Modify: `internal/logbook/web/purchases.go`, `internal/logbook/web/entries.go` (entry view shows purchase lines; edit/delete of Achat), `internal/logbook/web/templates/entry.html`, `internal/logbook/web/templates/journal.html` (filter option), `internal/logbook/web/server.go`, `internal/logbook/i18n/i18n.go`
- Test: `internal/logbook/web/purchases_test.go`

**Interfaces:**
- Consumes: `store.CreatePurchase`, `store.ReplacePurchase`, `store.PurchaseForEntry`, `store.InstallationsFromPurchase`, `store.ErrPurchaseLocked`, holding (Task 4).
- Produces routes:
  - `GET /purchases/new` (optional `?hold=<token>&msg=<key>` from the import fallback)
  - `POST /purchases`
  - `GET /purchases/line-row?i=<n>`: htmx partial for one more line
  - `GET /entries/{id}/purchase/edit`
  - `POST /entries/{id}/purchase`

Form fields match Task 4's review form: same names, with `part_i` as a select of active parts. The total is prefilled as Σ qty × unit + shipping. When the posted total is empty, it is computed the same way. When it's filled, it wins (Q16).

On an Achat entry page:
- the lines table (part link, qty, unit, used), shipping and total
- edit and delete are disabled with an explanation listing the installations when `InstallationsFromPurchase` isn't empty
- `POST /entries/{id}/delete` on a locked Achat → 409 with the same explanation

The general entry edit form, for an Achat, still edits title, notes and attachments only (Q19). Its cost field is hidden, since the total belongs to the purchase form.

- [ ] **Step 1: Write the failing tests**

```go
func TestManualPurchaseComputesTotalWhenEmpty(t *testing.T)     // 2 × 1000 + shipping 500, total "" → entry cost 2500
func TestManualPurchaseKeepsTypedTotal(t *testing.T)            // total "24,00" → 2400
func TestManualPurchaseFromHoldAttachesPDF(t *testing.T)
func TestLineRowPartialRendersIndexedFields(t *testing.T)       // ?i=3 → name="qty_3"
func TestAchatPageShowsLinesAndLock(t *testing.T)               // after install from stock → edit/delete disabled, installation listed
func TestDeleteLockedAchatIs409(t *testing.T)
func TestJournalFilterOffersPurchase(t *testing.T)              // fr → option "Achat"
```

- [ ] **Step 2: Run them and see them fail.**
- [ ] **Step 3: Implement it.**
- [ ] **Step 4: Run the tests and see them pass.** `go test ./internal/logbook/...`
- [ ] **Step 5: Commit.** `feat(logbook/web): manual purchases and Achat entry page`

### Task 6: Stock where it matters

**Files:**
- Modify: `internal/logbook/web/parts.go` (list and view), `internal/logbook/web/templates/parts.html`, `internal/logbook/web/templates/part.html`, `internal/logbook/web/entries.go` + `internal/logbook/web/templates/entry_form.html` (install from stock), `internal/logbook/web/parts.go` (`handleInstallPartForm` / `handleInstallPart`, same), `internal/logbook/web/tasks.go` + `internal/logbook/web/templates/task.html`, `internal/logbook/reminders/notifier.go`, `cmd/jollymec-logbook/main.go` (wiring), `internal/logbook/i18n/i18n.go`
- Test: `internal/logbook/web/stock_test.go`, `internal/logbook/reminders/notifier_test.go`

**Interfaces:**
- Consumes: `store.StockByPart`, `store.Stock`, `store.OldestStockLine`, `store.PurchaseLinesOfPart`, `store.ErrNoStock`.
- Produces:
  - i18n keys `stock.count` ("%d in stock" / "%d en stock"), `stock.none` ("None in stock: order one" / "Aucun en stock : à commander"), `stock.from` ("From stock (bought %s)" / "Pris du stock (achat du %s)")
  - `reminders.NewNotifier(s *store.Store, snd Sender, lang stove.Language)` unchanged. Its internal `kvStore` interface gains `Stock(ctx context.Context, partID int64) (int, error)`.

Install from stock: when the selected part has `OldestStockLine`, the install form shows the `stock.from` line and pre-fills the price with its `UnitCents`. Price prefill on part change uses the htmx partial pattern the entry form already uses, if it has one; otherwise it's server-side on render only. On submit, the hidden `purchase_line_id` is re-checked by `OldestStockLine` at save time, not trusted from the form. On `ErrNoStock` (a race), the install is saved as manual and the page shows a notice.

Reminder: for a task with `PartID`, append `" — " + stock.count` or `stock.none` to the body.

- [ ] **Step 1: Write the failing tests**

```go
func TestPartsListShowsStock(t *testing.T)                    // "1 en stock" on the bought part's row, nothing on a never-bought part
func TestPartPageShowsPurchaseHistory(t *testing.T)           // date, qty, unit, link to /entries/{id}
func TestInstallFromStockUsesOldestLineAndPrice(t *testing.T) // form shows "Pris du stock (achat du 3 juil. 2025)", saved installation has PurchaseLineID of the 2025 line
func TestInstallWithoutStockIsManual(t *testing.T)            // PurchaseLineID nil, price counted in costs
func TestTaskPageShowsStock(t *testing.T)                     // "Aucun en stock : à commander"
func TestReminderBodyMentionsStock(t *testing.T)              // fake kv store Stock → 1 → body contains "1 en stock"
```

- [ ] **Step 2: Run them and see them fail.**
- [ ] **Step 3: Implement it.**
- [ ] **Step 4: Run the tests and see them pass.** `go test ./... && go vet ./...`
- [ ] **Step 5: Commit.** `feat(logbook): show stock on parts, tasks and reminders; install from stock`

### Task 7: Real-app acceptance and PR

- [ ] **Step 1: Build and run locally** against a scratch data dir: `go build -o /tmp/claude-1000/s/491741811743/scratchpad/jlb ./cmd/jollymec-logbook`, with the env the previous local runs used.
- [ ] **Step 2: Walk through the spec's acceptance list** with both PDFs from `tmp/`:
  - review correct, no warning, confirm
  - stock 1 on each part
  - re-import refused
  - install one support → stock 0, *Coûts* total unchanged
  - deleting that Achat refused
- [ ] **Step 3: Take screenshots** of the review screen and the part page, at desktop 1280 and mobile 390 widths, with snap chromium `--headless --screenshot` into `~/snap/chromium/common/`. Look at them.
- [ ] **Step 4: Run a whole-branch review** (one fresh reviewer, most capable model), fix what it finds, then `go test ./... && go vet ./...`.
- [ ] **Step 5: Push and open the PR** against `main` with the screenshots described and the CI-vs-real-app note. Do not merge: the owner merges.
