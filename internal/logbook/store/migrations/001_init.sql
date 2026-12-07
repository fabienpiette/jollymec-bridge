CREATE TABLE attachment (
    id         INTEGER PRIMARY KEY,
    owner_kind TEXT NOT NULL CHECK (owner_kind IN ('entry', 'part', 'installation')),
    owner_id   INTEGER NOT NULL,
    filename   TEXT NOT NULL,
    mime       TEXT NOT NULL,
    size       INTEGER NOT NULL,
    sha256     TEXT NOT NULL,
    stored_name TEXT NOT NULL,
    created_at TEXT NOT NULL
);
CREATE INDEX attachment_owner ON attachment (owner_kind, owner_id);

CREATE TABLE entry (
    id            INTEGER PRIMARY KEY,
    at            TEXT NOT NULL,
    type          TEXT NOT NULL,
    title         TEXT NOT NULL DEFAULT '',
    notes         TEXT NOT NULL DEFAULT '',
    cost_cents    INTEGER NULL,
    by            TEXT NOT NULL DEFAULT '',
    source        TEXT NOT NULL CHECK (source IN ('manual', 'auto')),
    burn_hours_at REAL NULL,
    hidden        INTEGER NOT NULL DEFAULT 0,
    created_at    TEXT NOT NULL,
    updated_at    TEXT NOT NULL,
    deleted_at    TEXT NULL
);
CREATE INDEX entry_at ON entry (at);

CREATE TABLE part (
    id                  INTEGER PRIMARY KEY,
    name                TEXT NOT NULL,
    reference           TEXT NOT NULL DEFAULT '',
    manufacturer        TEXT NOT NULL DEFAULT '',
    supplier            TEXT NOT NULL DEFAULT '',
    supplier_url        TEXT NOT NULL DEFAULT '',
    usual_price_cents   INTEGER NULL,
    notes               TEXT NOT NULL DEFAULT '',
    photo_attachment_id INTEGER NULL REFERENCES attachment (id),
    archived            INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE installation (
    id               INTEGER PRIMARY KEY,
    part_id          INTEGER NOT NULL REFERENCES part (id),
    installed_at     TEXT NOT NULL,
    removed_at       TEXT NULL,
    installed_hours  REAL NOT NULL DEFAULT 0,
    removed_hours    REAL NULL,
    price_cents      INTEGER NULL,
    supplier         TEXT NOT NULL DEFAULT '',
    removal_reason   TEXT NOT NULL DEFAULT '',
    notes            TEXT NOT NULL DEFAULT '',
    install_entry_id INTEGER NULL REFERENCES entry (id),
    removal_entry_id INTEGER NULL REFERENCES entry (id)
);
CREATE INDEX installation_part ON installation (part_id);

CREATE TABLE task (
    id                INTEGER PRIMARY KEY,
    name              TEXT NOT NULL,
    notes             TEXT NOT NULL DEFAULT '',
    every_hours       REAL NULL,
    every_days        INTEGER NULL,
    heating_days_only INTEGER NOT NULL DEFAULT 0,
    season_deadline   TEXT NULL,
    part_id           INTEGER NULL REFERENCES part (id),
    last_done_at      TEXT NULL,
    last_done_hours   REAL NULL,
    warn_ratio        REAL NOT NULL DEFAULT 0.1,
    enabled           INTEGER NOT NULL DEFAULT 1,
    builtin_key       TEXT NULL
);

CREATE UNIQUE INDEX task_builtin_key ON task (builtin_key) WHERE builtin_key IS NOT NULL;

CREATE TABLE task_done (
    task_id  INTEGER NOT NULL REFERENCES task (id),
    entry_id INTEGER NOT NULL REFERENCES entry (id),
    PRIMARY KEY (task_id, entry_id)
);

CREATE TABLE day_stats (
    day        TEXT PRIMARY KEY, -- YYYY-MM-DD, local time
    burn_hours REAL NOT NULL DEFAULT 0,
    kg         REAL NOT NULL DEFAULT 0
);

CREATE TABLE kv (
    key   TEXT PRIMARY KEY,
    value TEXT NOT NULL
);
