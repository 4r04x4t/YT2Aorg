-- The job database as the released program with the format 4 made it, printed by sqlite3.
CREATE TABLE jobs (
    id TEXT PRIMARY KEY,
    url TEXT NOT NULL,
    options TEXT NOT NULL,
    state TEXT NOT NULL,
    attempts INTEGER NOT NULL DEFAULT 0,
    not_before TEXT NOT NULL,
    lease_owner TEXT NOT NULL DEFAULT '',
    lease_expires TEXT NOT NULL DEFAULT '',
    identifier TEXT NOT NULL DEFAULT '',
    item_url TEXT NOT NULL DEFAULT '',
    error_kind TEXT NOT NULL DEFAULT '',
    error_message TEXT NOT NULL DEFAULT '',
    user_id INTEGER NOT NULL DEFAULT 0,
    chat_id INTEGER NOT NULL DEFAULT 0,
    message_id INTEGER NOT NULL DEFAULT 0,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    started_at TEXT NOT NULL DEFAULT '',
    finished_at TEXT NOT NULL DEFAULT ''
, kind TEXT NOT NULL DEFAULT 'video', live_from_start INTEGER NOT NULL DEFAULT 0, first_captured_at TEXT NOT NULL DEFAULT '');
CREATE UNIQUE INDEX jobs_unfinished_url
    ON jobs(url)
    WHERE state IN ('queued', 'leased', 'downloading', 'uploading', 'verifying', 'blocked');
CREATE INDEX jobs_runnable ON jobs(state, not_before, created_at);
CREATE INDEX jobs_user_created ON jobs(user_id, created_at);
CREATE INDEX jobs_chat_created ON jobs(chat_id, created_at);
CREATE TABLE site_cooldowns (
    site TEXT PRIMARY KEY,
    not_before TEXT NOT NULL,
    updated_at TEXT NOT NULL
);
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
CREATE TABLE live_segments (
    job_id TEXT NOT NULL,
    sequence INTEGER NOT NULL,
    name TEXT NOT NULL,
    path TEXT NOT NULL DEFAULT '',
    size INTEGER NOT NULL DEFAULT 0,
    started_at TEXT NOT NULL,
    ended_at TEXT NOT NULL,
    created_at TEXT NOT NULL,
    uploaded_at TEXT NOT NULL DEFAULT '',
    PRIMARY KEY(job_id, sequence),
    FOREIGN KEY(job_id) REFERENCES jobs(id) ON DELETE CASCADE
);
CREATE INDEX live_segments_job_sequence ON live_segments(job_id, sequence);
PRAGMA user_version = 4;
