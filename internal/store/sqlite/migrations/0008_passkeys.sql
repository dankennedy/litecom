CREATE TABLE passkeys (
    id                 BLOB    PRIMARY KEY,           -- credential id
    user_id            INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    name               TEXT    NOT NULL DEFAULT '',
    data               BLOB    NOT NULL,              -- the verified credential (public key, sign count, flags) as JSON
    created_unix_ms    INTEGER NOT NULL,
    last_used_unix_ms  INTEGER NOT NULL DEFAULT 0
) STRICT, WITHOUT ROWID;

CREATE INDEX passkeys_user ON passkeys (user_id);
