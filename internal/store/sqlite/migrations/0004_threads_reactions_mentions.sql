CREATE INDEX events_thread ON events (channel_id, thread_root_seq) WHERE thread_root_seq > 0;

CREATE TABLE reactions (
    channel_id   INTEGER NOT NULL REFERENCES channels (id) ON DELETE CASCADE,
    target_seq   INTEGER NOT NULL,
    user_id      INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    emoji        TEXT    NOT NULL,
    PRIMARY KEY (channel_id, target_seq, emoji, user_id)
) STRICT, WITHOUT ROWID;

-- One row per mention; user_id 0 is @channel. author_id lets counts skip the user's own messages.
CREATE TABLE mentions (
    user_id      INTEGER NOT NULL,
    channel_id   INTEGER NOT NULL REFERENCES channels (id) ON DELETE CASCADE,
    seq          INTEGER NOT NULL,
    author_id    INTEGER NOT NULL,
    PRIMARY KEY (user_id, channel_id, seq)
) STRICT, WITHOUT ROWID;

CREATE INDEX mentions_channel ON mentions (channel_id, seq);

ALTER TABLE members ADD COLUMN notify_level INTEGER NOT NULL DEFAULT 1;
