ALTER TABLE users ADD COLUMN email TEXT NOT NULL DEFAULT '';

ALTER TABLE sessions ADD COLUMN last_used_unix_ms INTEGER NOT NULL DEFAULT 0;

-- NULL except for direct channels, so the unique index only constrains those.
ALTER TABLE channels ADD COLUMN direct_key TEXT;
CREATE UNIQUE INDEX channels_direct_key ON channels (direct_key) WHERE direct_key IS NOT NULL;
CREATE INDEX channels_kind ON channels (kind);

CREATE TABLE invites (
    token_hash        BLOB    PRIMARY KEY,
    email             TEXT    NOT NULL,
    created_by        INTEGER NOT NULL REFERENCES users (id),
    created_unix_ms   INTEGER NOT NULL,
    expires_unix_ms   INTEGER NOT NULL,
    used_unix_ms      INTEGER NOT NULL DEFAULT 0,
    used_by           INTEGER REFERENCES users (id)
) STRICT, WITHOUT ROWID;
