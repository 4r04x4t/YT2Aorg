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
);

CREATE UNIQUE INDEX jobs_unfinished_url
    ON jobs(url)
    WHERE state IN ('queued', 'leased', 'downloading', 'uploading', 'verifying', 'blocked');

CREATE INDEX jobs_runnable ON jobs(state, not_before, created_at);
CREATE INDEX jobs_user_created ON jobs(user_id, created_at);
CREATE INDEX jobs_chat_created ON jobs(chat_id, created_at);
