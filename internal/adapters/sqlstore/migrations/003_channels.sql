CREATE TABLE channels (
    id TEXT PRIMARY KEY,
    url TEXT NOT NULL,
    collection TEXT NOT NULL,
    options TEXT NOT NULL,
    auto INTEGER NOT NULL DEFAULT 0,
    paused INTEGER NOT NULL DEFAULT 0,
    user_id INTEGER NOT NULL DEFAULT 0,
    chat_id INTEGER NOT NULL DEFAULT 0,
    feed_etag TEXT NOT NULL DEFAULT '',
    feed_last_modified TEXT NOT NULL DEFAULT '',
    next_check TEXT NOT NULL DEFAULT '',
    last_checked TEXT NOT NULL DEFAULT '',
    daily_date TEXT NOT NULL DEFAULT '',
    daily_video_count INTEGER NOT NULL DEFAULT 0,
    daily_byte_count INTEGER NOT NULL DEFAULT 0,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE INDEX channels_auto_check ON channels(auto, paused, next_check);
CREATE INDEX channels_user_created ON channels(user_id, created_at);

CREATE TABLE channel_observations (
    channel_id TEXT NOT NULL,
    video_id TEXT NOT NULL,
    url TEXT NOT NULL,
    title TEXT NOT NULL DEFAULT '',
    availability TEXT NOT NULL DEFAULT '',
    published_at TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    PRIMARY KEY(channel_id, video_id),
    FOREIGN KEY(channel_id) REFERENCES channels(id) ON DELETE CASCADE
);

CREATE INDEX observations_channel_updated
    ON channel_observations(channel_id, updated_at);
