# Logbook: purchases, stock and invoice import

Status: approved by the owner on 2026-12-08, after a grilling session (Q1–Q22).

## Why

The owner orders stove parts from La Centrale du Poêle (lacentraledupoele.com)
and receives PDF invoices. Today every part, price and installation is typed by
hand, and the logbook cannot answer three questions the owner cares about:

1. When did I last replace X, and what did it cost?
2. Do I have a spare on the shelf?
3. How much have I spent on the stove this year?

Question 1 already works for installations, but the price is typed by hand.
Questions 2 and 3 need a notion of **purchase** that the logbook does not have.
Today, a part bought but not installed leaves no trace, and `Coûts` only adds
up entry costs plus installation prices.

## Goals

- Record purchases, from an imported invoice or by hand, and derive **stock**
  per part.
- Import La Centrale du Poêle PDF invoices into purchases after a review step.
- Count money once, on the day it was paid, in the existing cost report.
- Show stock where the "do I have a spare" question comes up: parts, part
  pages, tasks linked to a part, and their Gotify reminders.

## Non-goals

- Readers for other suppliers (Q1). Purchases from elsewhere use the manual
  form; a reader can be added later.
- Publishing stock over MQTT or to Home Assistant (Q18).
- Fetching the shop's product pages or URLs.
- Accounting features: VAT reports, refunds, per-supplier statistics.

## Anti-goals (would make this a failure even if it works)

- Anything written to the database before the owner confirms an import (Q2).
- Money counted twice: once at purchase and again at installation (Q6).
- Stock that goes negative, or silently changes when history is edited (Q12, Q13, Q19).
- A dead end when a PDF can't be read (Q14).
- The owner's invoices (name, address, phone) ending up in the repository:
  test fixtures are anonymised copies.

## Constraints

- Go, `modernc.org/sqlite`, `html/template` + htmx. Strict CSP: no inline
  scripts or styles. The runtime image is distroless, so there is **no
  `pdftotext`** and PDF text extraction must be pure Go.
- Schema changes go in a new migration (`store/migrations/002_*.sql`). The
  existing `001_init.sql` is never edited.
- Every new UI string is added in English and French (`internal/logbook/i18n`,
  where a test enforces key parity).
- Amounts are integer cents, formatted with the existing helpers.

## Approaches considered

1. **Supplier-specific reader + review screen** (chosen). Extract the PDF text
   in Go, then parse La Centrale du Poêle's fixed layout (TCPDF: header with
   invoice number/date/order, a line table, then the totals block). This is
   reliable for the one supplier the owner uses. When it fails, the manual
   form is pre-filled. Chosen because it matches Q1 and keeps parsing
   deterministic and testable.
2. **Generic table heuristics** (find columns that look like reference /
   price / quantity in any invoice). This handles more shops but is fragile
   and hard to test, and there is only one supplier today.
3. **Extraction by an LLM.** This handles any layout, but needs an external
   service or API key and sends invoices (with personal data) off the LAN.
   Rejected.

## Domain model

### Purchase (new)

An invoice or receipt. It always has exactly one journal **entry** of the new
type `purchase` (label "Achat" / "Purchase"):

- the entry's `at` = invoice date
- the entry's title = e.g. "La Centrale du Poêle FAC/2026/13919"
- the entry's `cost_cents` = **total paid** (VAT and shipping included),
  editable in the manual form (Q16)
- the PDF is an attachment of that entry (owner kind `entry`, no new kind)

Purchase header fields, stored on a `purchase` row linked 1:1 to the entry:
supplier, invoice number (optional, unique when present: Q7), order reference
(optional), shipping in cents with VAT, total with VAT, and the source
(`import` | `manual`).

### Purchase line (new)

Each line has a part, a quantity (integer ≥ 1) and a **unit price with VAT**
in cents. The unit price excludes any share of shipping (Q4). The VAT rate
and the original HT unit price come from the invoice and are kept for
reference.

### Stock (derived, never stored)

`stock(part) = Σ purchase_line.quantity − count(installations drawn from a
purchase line of that part)`

Installations entered by hand (no purchase behind them) don't consume stock.
Stock is never negative (Q12): an installation can only draw from a purchase
line that has units left.

### Installation (changed)

It gets an optional `purchase_line_id`:

- **From stock** (Q11): when a part with stock > 0 is installed from the entry
  form, the oldest purchase line with units left is used (FIFO). The price is
  pre-filled from that line's unit price with VAT, and the UI shows "pris du
  stock (achat du 22/10/2026)". This installation's price is **not counted**
  in `Coûts` (Q6), because the purchase entry already counted it.
- **Manual** (no stock, or nothing chosen): unchanged from today; its price
  counts in `Coûts`.
- **Already installed at import** (Q8): on the review screen, a line can carry
  a "déjà installée le …" date. Confirming the import then creates the
  installation, drawn from that line, on that date. Its burning hours are
  unknown (0, the existing convention) unless the bridge's hours history
  covers that date. It replaces the part's current installation only if
  that one started **before** the given date; otherwise it is recorded as a
  closed past installation that never touches a later one (builder's call,
  noted on 2026-12-08: a past date must never rewrite later history).
- **Removal** (Q20): removing a part never returns it to stock.

### Part (changed)

There is no new column; the stock count is computed. Each confirmed import
sets the part's `usual_price_cents` to the latest purchase's unit price with
VAT (Q21). Parts created by an import get:
- name and reference from the invoice line
- supplier "La Centrale du Poêle"
- manufacturer "Jolly Mec" when the product name contains "Jolly Mec" /
  "Jolly-Mec" (the suffix " - ref <reference>" and the trailing
  " - Jolly Mec" are removed from the name)
- the usual price

## Import flow

1. On **Pièces**, the button **Importer une facture** opens an upload form
   (PDF only, existing upload size limit).
2. The server extracts the text and parses it (see Reader). The file is kept
   in a short-lived holding area (`DATA_DIR/import/<random>.pdf`), not in the
   database, until the import is confirmed or abandoned. Abandoned files older
   than 24 h are cleaned up at startup and daily.
3. **Duplicate check** (Q7): if the invoice number already belongs to a
   purchase, the page says so and links to that Achat entry. Nothing else
   happens.
4. **Review screen** (Q2), all fields editable:
   - header: supplier, invoice number, date, order reference, shipping with
     VAT, total paid
   - one row per line: reference, name, quantity, unit price with VAT
     (computed from HT × (1 + VAT rate), rounded to the cent), and the matched
     part (Q5). An exact reference match picks the existing part; otherwise
     "Nouvelle pièce" is pre-filled from the line, with a select to choose
     another existing part instead.
   - optional per line: "déjà installée le …" (Q8)
   - **totals check** (Q15): Σ(HT lines) + HT shipping + VAT = total paid, as
     printed on the invoice. A difference of a cent or more shows a warning;
     confirming is still allowed.
5. **Confirm** writes everything in one transaction:
   - the purchase entry and row, with the PDF moved from the holding area to
     an attachment
   - the parts to create, and usual prices updated
   - the purchase lines
   - the installations for lines with a date
6. **Unreadable PDF** (Q14): if extraction or parsing fails (not a La Centrale
   du Poêle invoice, or the layout changed), the manual purchase form opens with
   the PDF attached, plus a short message saying what could not be read.

## Manual purchase (Q16)

**Pièces → Nouvel achat**:
- date, supplier, invoice number (optional), one or more lines (part,
  quantity, unit price with VAT), shipping, optional attachment
- the total is calculated as Σ lines + shipping and can be overwritten with
  the amount actually paid
- adding a line reuses the htmx pattern already used elsewhere (no inline
  script)

## Editing and deleting (Q13, Q19)

- An Achat entry's title, notes and attachments are always editable.
- Its lines (part, quantity, price), its header amounts and its deletion are
  **locked** once any installation draws from one of its lines. The page lists
  those installations and explains why.
- Deleting an Achat with nothing installed removes its lines (and therefore
  its stock).

## Where stock shows (Q10, Q17)

- Pièces list: "N en stock" on each row (nothing when 0 and never bought).
- Part page: stock, the purchase history (date, quantity, unit price, link to
  the Achat entry), and the existing installation history.
- Task page, for a task with a linked part: "1 en stock" or "Aucun en stock :
  à commander".
- Gotify reminder body for such a task: the same sentence appended.

## Costs page (Q22)

- *Par type*: purchases appear as **Achat**, from their entry cost.
- *Par pièce*: Σ(quantity × unit price with VAT) of purchase lines per part,
  plus manual installations as today. Installations from stock add nothing.
- Shipping appears as a **Livraison** line under *Par pièce*. The lines won't
  add up to the grand total, because VAT rounding and overwritten totals
  remain. The grand total and *Par année* keep coming from entry costs plus
  manual installations.

## Reader: La Centrale du Poêle

### Text extraction

A pure-Go PDF text extractor that gives text with positions. Candidate:
`github.com/ledongthuc/pdf` (BSD-3), which handles the TCPDF FlateDecode
streams; the builder confirms it against the samples. Positions are needed
because product names wrap onto a second line inside the table.

### Layout of the two samples (TCPDF 6.3.5, one page)

- Top right: `FACTURE`, invoice date `dd/mm/yyyy`, invoice number
  `FAC/yyyy/nnnnn`.
- The header row "Numéro de facture | Date de facturation | Réf. de commande |
  Date de commande" is followed by the values.
- Table headers: "Référence, Produit, Taux de taxe, Prix unitaire (HT),
  Quantité, Total (HT)". Each row has a reference (e.g. `G/SET/9`,
  `VITI/149`, `G/602986`), a name that may wrap onto a second line, `20 %`,
  `60,00 €`, `1`, `60,00 €`.
- Totals block: "Total produits", "Frais de livraison" (HT), "Total (HT)",
  "Taxe totale", "Total", plus a tax detail table (Produits / Livraison at
  20.000 %).
- Footer: "La Centrale du Poêle - 2 route de Lunel Viel - 34400 St Just -
  France". This is how the reader recognises the supplier.
- Amounts use a French decimal comma and a `€` suffix.

The reader returns a structured result (header, lines, totals) or an error
saying which part is missing. It is a pure function of the extracted text,
unit-tested against fixtures.

### Fixtures

These are anonymised copies of the two owner invoices: the name, addresses and
phone replaced by placeholders, everything else kept. Store them as **extracted
text fixtures**, plus small PDFs produced from them if the extractor needs
real PDF input in its tests. The owner's originals stay in the gitignored
`tmp/` and are never committed.

Expected results for the samples:

| Invoice | Date | Lines (ref, qty, HT unit → TTC unit) | Shipping HT | Total TTC |
|---|---|---|---|---|
| FAC/2025/08560 | 2025-07-03 | G/SET/9 ×1 60,00 → 72,00; VITI/149 ×1 0,75 → 0,90 | 7,25 | 81,60 |
| FAC/2026/13919 | 2026-10-22 | G/602986 ×1 21,00 → 25,20; G/602950 ×1 21,00 → 25,20 | 9,55 | 61,86 |

Check for the first: 60,75 + 7,25 = 68,00 HT; VAT 13,60; total 81,60, so no
warning.

## Left to the builder

- Exact schema and indexes for `purchase` / `purchase_line`, and the
  `installation.purchase_line_id` column with `ON DELETE RESTRICT` semantics
  that enforce the lock.
- Choice and pinning of the PDF extraction library (add it to `go.mod` and
  check its licence).
- The holding-area cleanup mechanism (a startup sweep plus a daily tick on the
  existing scheduler).
- Add `purchase` to the journal type filter and to the entry type labels.
- Template structure for the review and manual forms, within the existing
  design system (`static/style.css`, booklet style).
- How the entry form offers "pris du stock": an automatic FIFO pick with the
  information line is required; a select over other purchase lines is
  optional.

## Acceptance (beyond unit tests)

CI cannot show that the import works with the real invoices, or that the
pages read well. After merge, a human or a later session checks on a local
instance:
- import both owner PDFs: correct review, no totals warning, confirm
- stock 1 on each part
- importing again is refused
- install one table support → stock 0, *Coûts* total unchanged
- deleting that Achat is refused
- with screenshots of the review screen and the part page, desktop and mobile
