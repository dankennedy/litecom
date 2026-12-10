-- Full-text index of message text. Rows are written in the same transaction as the post, edit or
-- delete that changes them; rowid is the message's event pos.
CREATE VIRTUAL TABLE message_search USING fts5(
    text,
    channel_id UNINDEXED,
    seq UNINDEXED,
    author_id UNINDEXED,
    tokenize = 'unicode61 remove_diacritics 2'
);

-- Small server facts, such as whether the search index has been backfilled.
CREATE TABLE meta (
    key   TEXT PRIMARY KEY,
    value TEXT NOT NULL
) STRICT, WITHOUT ROWID;
