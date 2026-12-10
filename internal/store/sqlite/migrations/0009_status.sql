ALTER TABLE users ADD COLUMN status_emoji TEXT NOT NULL DEFAULT '';
ALTER TABLE users ADD COLUMN status_text TEXT NOT NULL DEFAULT '';
ALTER TABLE users ADD COLUMN status_expires_unix_ms INTEGER NOT NULL DEFAULT 0;
CREATE INDEX users_status_expiry ON users (status_expires_unix_ms) WHERE status_expires_unix_ms > 0;
