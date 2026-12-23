-- Logins (OIDC), under a hash of the cookie. Name is shown and recorded as
-- the author of manual changes.
CREATE TABLE session (
    hash       TEXT PRIMARY KEY,
    subject    TEXT NOT NULL,
    name       TEXT NOT NULL DEFAULT '',
    expires_at INTEGER NOT NULL -- Unix seconds
);
