CREATE TABLE users (
    id                INTEGER PRIMARY KEY,
    username          TEXT    NOT NULL UNIQUE COLLATE NOCASE,
    display_name      TEXT    NOT NULL,
    password_hash     BLOB,
    role              INTEGER NOT NULL,
    avatar_version    INTEGER NOT NULL DEFAULT 0,
    created_unix_ms   INTEGER NOT NULL
) STRICT;

CREATE TABLE sessions (
    token_hash        BLOB    PRIMARY KEY,
    user_id           INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    created_unix_ms   INTEGER NOT NULL,
    expires_unix_ms   INTEGER NOT NULL
) STRICT, WITHOUT ROWID;

CREATE INDEX sessions_user ON sessions (user_id);

CREATE TABLE channels (
    id                INTEGER PRIMARY KEY,
    kind              INTEGER NOT NULL,
    -- NULL for direct channels, so any number of them can exist.
    name              TEXT    UNIQUE COLLATE NOCASE,
    topic             TEXT    NOT NULL DEFAULT '',
    created_by        INTEGER NOT NULL REFERENCES users (id),
    created_unix_ms   INTEGER NOT NULL,
    last_seq          INTEGER NOT NULL DEFAULT 0
) STRICT;

CREATE TABLE members (
    channel_id        INTEGER NOT NULL REFERENCES channels (id) ON DELETE CASCADE,
    user_id           INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    joined_unix_ms    INTEGER NOT NULL,
    read_seq          INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (channel_id, user_id)
) STRICT, WITHOUT ROWID;

CREATE INDEX members_user ON members (user_id, channel_id);

-- AUTOINCREMENT guarantees pos values are never reused, which resume cursors depend on.
CREATE TABLE events (
    pos               INTEGER PRIMARY KEY AUTOINCREMENT,
    channel_id        INTEGER NOT NULL REFERENCES channels (id),
    seq               INTEGER NOT NULL,
    author_id         INTEGER NOT NULL REFERENCES users (id),
    client_msg_id     TEXT,
    kind              INTEGER NOT NULL,
    thread_root_seq   INTEGER NOT NULL DEFAULT 0,
    target_seq        INTEGER NOT NULL DEFAULT 0,
    payload           BLOB    NOT NULL,
    created_unix_ms   INTEGER NOT NULL,
    UNIQUE (channel_id, seq)
) STRICT;

CREATE UNIQUE INDEX events_client_msg ON events (author_id, client_msg_id) WHERE client_msg_id IS NOT NULL;
