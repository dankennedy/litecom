ALTER TABLE channels ADD COLUMN retention_days INTEGER NOT NULL DEFAULT 0;
CREATE INDEX events_created ON events (channel_id, created_unix_ms);
