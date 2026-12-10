-- Pellet purchases (one entry of type 'pellets' each) and counts of the
-- unopened bags left; consumption is derived from them and day_stats.
CREATE TABLE pellet_purchase (
    id             INTEGER PRIMARY KEY,
    entry_id       INTEGER NOT NULL UNIQUE REFERENCES entry (id),
    supplier       TEXT NOT NULL DEFAULT '',
    brand          TEXT NOT NULL DEFAULT '',
    bags           INTEGER NOT NULL CHECK (bags >= 1),
    bag_kg         REAL NOT NULL CHECK (bag_kg > 0),
    invoice_number TEXT NOT NULL DEFAULT '',
    total_cents    INTEGER NOT NULL CHECK (total_cents >= 0)
);
CREATE UNIQUE INDEX pellet_purchase_invoice ON pellet_purchase (supplier, invoice_number) WHERE invoice_number <> '';

CREATE TABLE pellet_count (
    id     INTEGER PRIMARY KEY,
    day    TEXT NOT NULL UNIQUE, -- YYYY-MM-DD, local time
    bags   INTEGER NOT NULL CHECK (bags >= 0),
    bag_kg REAL NOT NULL CHECK (bag_kg > 0)
);
