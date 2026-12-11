CREATE TABLE proxies (
    id TEXT PRIMARY KEY,
    label TEXT NOT NULL,
    secret TEXT NOT NULL,
    site TEXT NOT NULL DEFAULT '',
    channel_id TEXT NOT NULL DEFAULT '',
    user_id INTEGER NOT NULL,
    enabled INTEGER NOT NULL DEFAULT 1,
    failures INTEGER NOT NULL DEFAULT 0,
    cooldown_until TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE INDEX proxies_user_scope ON proxies(user_id, site, channel_id, enabled);

CREATE TABLE cookie_sessions (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    site TEXT NOT NULL,
    channel_id TEXT NOT NULL DEFAULT '',
    user_id INTEGER NOT NULL,
    secret TEXT NOT NULL,
    age_verified INTEGER NOT NULL DEFAULT 0,
    member INTEGER NOT NULL DEFAULT 0,
    proxy_id TEXT NOT NULL DEFAULT '',
    expires_at TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE INDEX cookie_sessions_user_site ON cookie_sessions(user_id, site, expires_at);
