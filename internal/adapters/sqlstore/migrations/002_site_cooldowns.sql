CREATE TABLE site_cooldowns (
    site TEXT PRIMARY KEY,
    not_before TEXT NOT NULL,
    updated_at TEXT NOT NULL
);
