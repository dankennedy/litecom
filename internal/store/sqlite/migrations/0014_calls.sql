-- Calls that have started and not ended (plan 006). The unique channel id enforces one active
-- call per channel.
CREATE TABLE active_calls (
    id              TEXT    NOT NULL PRIMARY KEY,
    channel_id      INTEGER NOT NULL UNIQUE REFERENCES channels (id) ON DELETE CASCADE,
    started_seq     INTEGER NOT NULL,
    started_by      INTEGER NOT NULL,
    video           INTEGER NOT NULL,
    started_unix_ms INTEGER NOT NULL
) STRICT;
