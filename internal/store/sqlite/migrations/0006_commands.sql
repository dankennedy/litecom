CREATE TABLE commands (
    id               INTEGER PRIMARY KEY,
    name             TEXT    NOT NULL UNIQUE,
    url              TEXT    NOT NULL,
    -- Kept in clear because the server needs it to sign each request.
    secret           TEXT    NOT NULL,
    description      TEXT    NOT NULL DEFAULT '',
    usage            TEXT    NOT NULL DEFAULT '',
    created_by       INTEGER NOT NULL REFERENCES users (id),
    created_unix_ms  INTEGER NOT NULL
) STRICT;
