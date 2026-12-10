CREATE INDEX events_target ON events (channel_id, target_seq) WHERE target_seq > 0;
