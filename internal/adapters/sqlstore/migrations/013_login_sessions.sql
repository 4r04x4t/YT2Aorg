-- Login sessions with health and renewal, and what happens with videos that are
-- not for everybody (ADR-0018). Versions 5 to 12 are those of the branch
-- feat/m3-access, so that its databases can be opened, too.

ALTER TABLE cookie_sessions ADD COLUMN channels TEXT NOT NULL DEFAULT '[]';
ALTER TABLE cookie_sessions ADD COLUMN import_id TEXT NOT NULL DEFAULT '';
ALTER TABLE cookie_sessions ADD COLUMN revision INTEGER NOT NULL DEFAULT 0;
ALTER TABLE cookie_sessions ADD COLUMN problem TEXT NOT NULL DEFAULT '';
ALTER TABLE cookie_sessions ADD COLUMN failures INTEGER NOT NULL DEFAULT 0;
ALTER TABLE cookie_sessions ADD COLUMN used_at TEXT NOT NULL DEFAULT '';

-- The branch had set aside sessions whose owner was unclear. Nobody can use,
-- see or remove them, so the logins are not kept.
DELETE FROM cookie_sessions WHERE user_id = -2;
-- The local administrator is user 0, as for jobs and channels.
UPDATE cookie_sessions SET user_id = 0 WHERE user_id = -1;
UPDATE cookie_sessions SET name = name || ' ' || substr(id, 1, 6) WHERE rowid NOT IN (
    SELECT MIN(rowid) FROM cookie_sessions GROUP BY user_id, site, name);
UPDATE cookie_sessions SET
    channels = CASE WHEN channel_id = '' THEN '[]' ELSE json_array(channel_id) END,
    import_id = lower(hex(randomblob(16))),
    -- It was the end of the shortest-lived cookie, which says nothing.
    expires_at = '',
    -- A session that was meant for one proxy must not appear from another address.
    problem = CASE WHEN proxy_id <> '' THEN 'pinned_proxy' WHEN cooldown_until <> '' THEN 'bot_check' ELSE '' END;

CREATE UNIQUE INDEX cookie_sessions_name ON cookie_sessions(user_id, site, name);

-- One unfinished job for each link, as before. Of the jobs that wait for a login
-- there may be one for each user, because nobody can add a login for the job of
-- somebody else.
DROP INDEX jobs_unfinished_url;
CREATE UNIQUE INDEX jobs_unfinished_url ON jobs(url)
    WHERE state IN ('queued', 'leased', 'downloading', 'uploading', 'verifying', 'blocked');
CREATE UNIQUE INDEX jobs_waiting_url ON jobs(url, user_id) WHERE state = 'needs_session';

CREATE TABLE publish_confirmations (
    id TEXT PRIMARY KEY,
    scope TEXT NOT NULL CHECK (scope IN ('channel', 'video')),
    site TEXT NOT NULL CHECK (site <> ''),
    target TEXT NOT NULL CHECK (target <> ''),
    statement TEXT NOT NULL CHECK (statement <> ''),
    language TEXT NOT NULL,
    user_id INTEGER NOT NULL,
    user_name TEXT NOT NULL CHECK (user_name <> ''),
    interface TEXT NOT NULL,
    confirmed_at TEXT NOT NULL CHECK (confirmed_at <> ''),
    withdrawn_at TEXT NOT NULL DEFAULT ''
);

CREATE INDEX publish_confirmations_target ON publish_confirmations(site, target);

-- A confirmation is evidence. It can be withdrawn, but neither changed nor
-- removed.
CREATE TRIGGER publish_confirmations_stay BEFORE DELETE ON publish_confirmations
BEGIN
    SELECT RAISE(ABORT, 'a confirmation cannot be deleted');
END;

CREATE TRIGGER publish_confirmations_fixed
BEFORE UPDATE OF id, scope, site, target, statement, language, user_id, user_name, interface, confirmed_at
ON publish_confirmations
BEGIN
    SELECT RAISE(ABORT, 'a confirmation cannot be changed');
END;

CREATE TABLE members_rules (
    site TEXT NOT NULL,
    channel_id TEXT NOT NULL,
    mode TEXT NOT NULL CHECK (mode IN ('skip', 'keep-private', 'publish')),
    confirmation_id TEXT REFERENCES publish_confirmations(id),
    changed_by INTEGER NOT NULL,
    changed_at TEXT NOT NULL,
    PRIMARY KEY (site, channel_id),
    CHECK (mode <> 'publish' OR (site <> '' AND channel_id <> '' AND confirmation_id IS NOT NULL))
);

-- What the branch kept in tables of their own is in the ledger and in the
-- options of the channel here.
INSERT OR IGNORE INTO channel_observations
    (channel_id, video_id, url, title, availability, published_at, created_at, updated_at)
SELECT channel_id, item_key, url, title, 'pending', published_at,
    strftime('%Y-%m-%dT%H:%M:%f', 'now') || '000000Z', strftime('%Y-%m-%dT%H:%M:%f', 'now') || '000000Z'
FROM channel_pending_items ORDER BY sequence;

UPDATE channels SET options = json_patch(options, json_object('backfill_checks', json((
    SELECT json_group_object(section, next_scan) FROM channel_backfill_state state
    WHERE state.channel_id = channels.id))))
WHERE EXISTS (SELECT 1 FROM channel_backfill_state state WHERE state.channel_id = channels.id);

DROP TABLE channel_pending_items;
DROP TABLE channel_backfill_state;
