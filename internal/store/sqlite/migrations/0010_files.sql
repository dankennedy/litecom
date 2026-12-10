CREATE TABLE files (
    id               TEXT    PRIMARY KEY,
    uploader_id      INTEGER NOT NULL REFERENCES users (id),
    name             TEXT    NOT NULL,
    mime_type        TEXT    NOT NULL,
    size             INTEGER NOT NULL,
    width            INTEGER NOT NULL DEFAULT 0,
    height           INTEGER NOT NULL DEFAULT 0,
    has_preview      INTEGER NOT NULL DEFAULT 0,
    -- 0 until attached to a message, which happens once, in the message's own transaction.
    channel_id       INTEGER NOT NULL DEFAULT 0,
    seq              INTEGER NOT NULL DEFAULT 0,
    deleted          INTEGER NOT NULL DEFAULT 0,
    created_unix_ms  INTEGER NOT NULL
) STRICT, WITHOUT ROWID;

CREATE INDEX files_message ON files (channel_id, seq) WHERE channel_id > 0;
CREATE INDEX files_sweep ON files (created_unix_ms) WHERE channel_id = 0 OR deleted = 1;
