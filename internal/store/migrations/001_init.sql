-- +goose Up

-- Times are stored as Unix seconds.

CREATE TABLE users (
    id            INTEGER PRIMARY KEY,
    name          TEXT    NOT NULL UNIQUE,
    role          TEXT    NOT NULL CHECK (role IN ('admin', 'member')),
    -- Empty until the user has chosen a password through an invite link.
    password_hash TEXT    NOT NULL DEFAULT '',
    created_at    INTEGER NOT NULL
);

-- Every secret a person or browser can present to prove who they are.
-- Only the SHA-256 hash is stored, so a leaked database grants no access.
--   invite   one-time code in an invite link; lets a user choose a password
--   token    long-lived API token, held by the pouch command on a computer
--   session  browser cookie on the server's own hostname
--   handoff  one-time code that carries a sign-in over to an app's hostname
--   app      browser cookie on one app hostname (see the hostname column)
CREATE TABLE credentials (
    id         INTEGER PRIMARY KEY,
    user_id    INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    kind       TEXT    NOT NULL CHECK (kind IN ('invite', 'token', 'session', 'handoff', 'app')),
    hash       TEXT    NOT NULL UNIQUE,
    label      TEXT    NOT NULL DEFAULT '',
    hostname   TEXT    NOT NULL DEFAULT '',
    expires_at INTEGER NOT NULL DEFAULT 0, -- 0 means never
    created_at INTEGER NOT NULL
);

-- A computer waiting to be signed in by "pouch login". The command shows a
-- short code, the person approves that code in their browser, and the
-- command then collects a token.
CREATE TABLE cli_logins (
    secret_hash TEXT    PRIMARY KEY,   -- known only to the waiting command
    code        TEXT    NOT NULL UNIQUE, -- shown to the person, e.g. BCDF-GHJK
    label       TEXT    NOT NULL,      -- the computer's name
    user_id     INTEGER REFERENCES users (id) ON DELETE CASCADE, -- set on approval
    expires_at  INTEGER NOT NULL
);

-- Public keys allowed to SSH into a user's boxes. Each belongs to the
-- sign-in (token) of the computer that holds the private half, so signing
-- that computer out removes its key too. Boxes on your own computer have
-- no sign-ins, and token_id is empty there.
CREATE TABLE ssh_keys (
    user_id    INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    token_id   INTEGER REFERENCES credentials (id) ON DELETE CASCADE,
    public_key TEXT    NOT NULL,
    PRIMARY KEY (user_id, public_key)
);

CREATE TABLE boxes (
    id           INTEGER PRIMARY KEY,
    name         TEXT    NOT NULL UNIQUE,
    user_id      INTEGER NOT NULL REFERENCES users (id),
    -- Whether the server should keep this box running, for example after
    -- the server itself restarts.
    want_running INTEGER NOT NULL DEFAULT 1,
    host_key     TEXT    NOT NULL DEFAULT '',
    created_at   INTEGER NOT NULL
);

CREATE TABLE apps (
    hostname   TEXT    PRIMARY KEY,
    box_id     INTEGER NOT NULL REFERENCES boxes (id) ON DELETE CASCADE,
    port       INTEGER NOT NULL,
    visibility TEXT    NOT NULL CHECK (visibility IN ('private', 'public')),
    created_at INTEGER NOT NULL
);
