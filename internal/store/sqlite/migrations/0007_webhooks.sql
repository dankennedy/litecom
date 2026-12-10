CREATE TABLE webhooks (
    id               INTEGER PRIMARY KEY,
    kind             INTEGER NOT NULL,               -- 1 incoming, 2 outgoing
    name             TEXT    NOT NULL,
    channel_id       INTEGER NOT NULL DEFAULT 0,     -- 0: every public channel (outgoing only)
    token_hash       BLOB    UNIQUE,                 -- incoming: hash of the URL token
    url              TEXT    NOT NULL DEFAULT '',    -- outgoing: receiver
    secret           TEXT    NOT NULL DEFAULT '',    -- outgoing: signing secret, needed in clear to sign
    trigger_words    TEXT    NOT NULL DEFAULT '',    -- outgoing: newline-separated
    bot_user_id      INTEGER NOT NULL REFERENCES users (id),
    created_by       INTEGER NOT NULL REFERENCES users (id),
    created_unix_ms  INTEGER NOT NULL
) STRICT;

-- Deliveries for outgoing webhooks, written in the same transaction as the event they deliver.
CREATE TABLE outbox (
    id                    INTEGER PRIMARY KEY AUTOINCREMENT,
    webhook_id            INTEGER NOT NULL REFERENCES webhooks (id) ON DELETE CASCADE,
    channel_id            INTEGER NOT NULL,
    seq                   INTEGER NOT NULL,
    status                INTEGER NOT NULL DEFAULT 0, -- 0 pending, 1 delivered, 2 given up
    attempts              INTEGER NOT NULL DEFAULT 0,
    next_attempt_unix_ms  INTEGER NOT NULL,
    created_unix_ms       INTEGER NOT NULL,
    last_error            TEXT    NOT NULL DEFAULT ''
) STRICT;

CREATE INDEX outbox_due ON outbox (next_attempt_unix_ms) WHERE status = 0;
