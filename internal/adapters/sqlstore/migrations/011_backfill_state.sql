CREATE TABLE channel_backfill_state (
    channel_id TEXT NOT NULL,
    section TEXT NOT NULL,
    next_scan TEXT NOT NULL,
    PRIMARY KEY(channel_id, section),
    FOREIGN KEY(channel_id) REFERENCES channels(id) ON DELETE CASCADE
);
