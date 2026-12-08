-- Purchases (invoices) and their lines; stock is derived from them.
CREATE TABLE purchase (
    id             INTEGER PRIMARY KEY,
    entry_id       INTEGER NOT NULL UNIQUE REFERENCES entry (id),
    supplier       TEXT NOT NULL DEFAULT '',
    invoice_number TEXT NOT NULL DEFAULT '',
    order_ref      TEXT NOT NULL DEFAULT '',
    source         TEXT NOT NULL DEFAULT 'manual',
    shipping_cents INTEGER NOT NULL DEFAULT 0,
    total_cents    INTEGER NOT NULL DEFAULT 0
);
CREATE UNIQUE INDEX purchase_invoice ON purchase (supplier, invoice_number) WHERE invoice_number <> '';

CREATE TABLE purchase_line (
    id            INTEGER PRIMARY KEY,
    purchase_id   INTEGER NOT NULL REFERENCES purchase (id) ON DELETE CASCADE,
    part_id       INTEGER NOT NULL REFERENCES part (id),
    quantity      INTEGER NOT NULL CHECK (quantity >= 1),
    unit_cents    INTEGER NOT NULL,
    unit_ht_cents INTEGER NULL,
    tax_rate_bp   INTEGER NULL
);
CREATE INDEX purchase_line_part ON purchase_line (part_id);

ALTER TABLE installation ADD COLUMN purchase_line_id INTEGER NULL REFERENCES purchase_line (id) ON DELETE RESTRICT;
CREATE INDEX installation_purchase_line ON installation (purchase_line_id);
