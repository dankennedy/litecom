CREATE TABLE pins (
    channel_id      INTEGER NOT NULL REFERENCES channels (id) ON DELETE CASCADE,
    seq             INTEGER NOT NULL,
    pinned_by       INTEGER NOT NULL,
    pinned_unix_ms  INTEGER NOT NULL,
    PRIMARY KEY (channel_id, seq)
) STRICT, WITHOUT ROWID;

-- Per user and thread: whether they follow it, and the highest reply seq they have read.
CREATE TABLE thread_follows (
    user_id    INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    channel_id INTEGER NOT NULL REFERENCES channels (id) ON DELETE CASCADE,
    root_seq   INTEGER NOT NULL,
    following  INTEGER NOT NULL,
    read_seq   INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (user_id, channel_id, root_seq)
) STRICT, WITHOUT ROWID;
