-- The queue of a server in use, written by the program of database version 4 (commit
-- f062567): jobs in every state, four of them interrupted by a kill, a paused site and
-- a segment of a recording. The jobs are made up.
PRAGMA user_version = 4;
BEGIN TRANSACTION;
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
INSERT INTO "jobs" VALUES('done0000','https://www.youtube.com/watch?v=olddone0000','{"collection":"test_collection","fetch":{"streams":"separate"},"chat":"messages"}','done',1,'','','','youtube-olddone0000','','','',42,42,0,'2026-12-23T12:00:00.000000000Z','2026-12-23T12:00:01.000000000Z','2026-12-23T12:00:01.000000000Z','2026-12-23T12:00:01.000000000Z','video',0,'');
INSERT INTO "jobs" VALUES('failed00','https://www.youtube.com/watch?v=oldfailed00','{"collection":"test_collection","fetch":{"streams":"separate"},"chat":"messages"}','failed',1,'','','','','','unknown','old message about unknown',42,42,0,'2026-12-23T12:00:01.000000000Z','2026-12-23T12:00:02.000000000Z','2026-12-23T12:00:02.000000000Z','2026-12-23T12:00:02.000000000Z','video',0,'');
INSERT INTO "jobs" VALUES('skipped0','https://www.youtube.com/watch?v=oldskipped0','{"collection":"test_collection","fetch":{"streams":"separate"},"chat":"messages"}','skipped',1,'','','','','','members_only','old message about members_only',42,42,0,'2026-12-23T12:00:02.000000000Z','2026-12-23T12:00:03.000000000Z','2026-12-23T12:00:03.000000000Z','2026-12-23T12:00:03.000000000Z','video',0,'');
INSERT INTO "jobs" VALUES('blockage','https://www.youtube.com/watch?v=oldblockage','{"collection":"test_collection","fetch":{"streams":"separate"},"chat":"messages"}','blocked',1,'','','','','','age_restricted','old message about age_restricted',42,42,0,'2026-12-23T12:00:03.000000000Z','2026-12-23T12:00:04.000000000Z','2026-12-23T12:00:04.000000000Z','2026-12-23T12:00:04.000000000Z','video',0,'');
INSERT INTO "jobs" VALUES('blockacc','https://www.youtube.com/watch?v=oldblockacc','{"collection":"test_collection","fetch":{"streams":"separate"},"chat":"messages"}','blocked',1,'','','','','','access_unverified','old message about access_unverified',42,42,0,'2026-12-23T12:00:04.000000000Z','2026-12-23T12:00:05.000000000Z','2026-12-23T12:00:05.000000000Z','2026-12-23T12:00:05.000000000Z','video',0,'');
INSERT INTO "jobs" VALUES('blockitm','https://www.youtube.com/watch?v=oldblockitm','{"collection":"test_collection","fetch":{"streams":"separate"},"chat":"messages"}','blocked',1,'','','','youtube-oldblockitm','','item_ownership_unverified','old message about item_ownership_unverified',42,42,0,'2026-12-23T12:00:05.000000000Z','2026-12-23T12:00:06.000000000Z','2026-12-23T12:00:06.000000000Z','2026-12-23T12:00:06.000000000Z','video',0,'');
INSERT INTO "jobs" VALUES('cancel00','https://www.youtube.com/watch?v=oldcancel00','{"collection":"test_collection","fetch":{"streams":"separate"},"chat":"messages"}','cancelled',0,'','','','','','','',42,42,0,'2026-12-23T12:00:06.000000000Z','2026-12-23T12:00:07.000000000Z','','2026-12-23T12:00:07.000000000Z','video',0,'');
INSERT INTO "jobs" VALUES('leased00','https://www.youtube.com/watch?v=oldleased00','{"collection":"test_collection","fetch":{"streams":"separate"},"chat":"messages"}','leased',1,'','old-worker','2026-12-23T12:02:08.000000000Z','','','','',42,42,0,'2026-12-23T12:00:07.000000000Z','2026-12-23T12:00:08.000000000Z','2026-12-23T12:00:08.000000000Z','','video',0,'');
INSERT INTO "jobs" VALUES('download','https://www.youtube.com/watch?v=olddownload','{"collection":"test_collection","fetch":{"streams":"separate"},"chat":"messages"}','downloading',1,'','old-worker','2026-12-23T12:02:09.000000000Z','youtube-olddownload','','','',42,42,0,'2026-12-23T12:00:08.000000000Z','2026-12-23T12:00:09.000000000Z','2026-12-23T12:00:09.000000000Z','','video',0,'');
INSERT INTO "jobs" VALUES('uploadin','https://www.youtube.com/watch?v=olduploadin','{"collection":"test_collection","fetch":{"streams":"separate"},"chat":"messages"}','uploading',1,'','old-worker','2026-12-23T12:02:10.000000000Z','youtube-olduploadin','','','',42,42,0,'2026-12-23T12:00:09.000000000Z','2026-12-23T12:00:10.000000000Z','2026-12-23T12:00:10.000000000Z','','video',0,'');
INSERT INTO "jobs" VALUES('verifyin','https://www.youtube.com/watch?v=oldverifyin','{"collection":"test_collection","fetch":{"streams":"separate"},"chat":"messages"}','verifying',1,'','old-worker','2026-12-23T12:02:11.000000000Z','youtube-oldverifyin','','','',42,42,0,'2026-12-23T12:00:10.000000000Z','2026-12-23T12:00:11.000000000Z','2026-12-23T12:00:11.000000000Z','','video',0,'');
INSERT INTO "jobs" VALUES('waiting0','https://www.youtube.com/watch?v=oldwaiting0','{"collection":"test_collection","fetch":{"streams":"separate"},"chat":"messages"}','queued',1,'2026-12-23T13:00:12.000000000Z','','','','','bot_check','site requests are paused',42,42,0,'2026-12-23T12:00:11.000000000Z','2026-12-23T12:00:12.000000000Z','2026-12-23T12:00:12.000000000Z','','video',0,'');
INSERT INTO "jobs" VALUES('queued00','https://www.youtube.com/watch?v=oldqueued00','{"collection":"test_collection","fetch":{"streams":"separate"},"chat":"messages"}','queued',0,'','','','','','','',42,42,0,'2026-12-23T12:00:12.000000000Z','2026-12-23T12:00:12.000000000Z','','','video',0,'');
INSERT INTO "jobs" VALUES('queued01','https://www.youtube.com/watch?v=oldqueued01','{"collection":"test_collection","fetch":{"streams":"separate"},"chat":"messages"}','queued',0,'','','','','','','',42,42,0,'2026-12-23T12:00:13.000000000Z','2026-12-23T12:00:13.000000000Z','','','video',0,'');
INSERT INTO "jobs" VALUES('queued02','https://www.youtube.com/watch?v=oldqueued02','{"collection":"test_collection","fetch":{"streams":"separate"},"chat":"messages"}','queued',0,'','','','','','','',42,42,0,'2026-12-23T12:00:14.000000000Z','2026-12-23T12:00:14.000000000Z','','','video',0,'');
INSERT INTO "jobs" VALUES('queued03','https://www.youtube.com/watch?v=oldqueued03','{"collection":"test_collection","fetch":{"streams":"separate"},"chat":"messages"}','queued',0,'','','','','','','',42,42,0,'2026-12-23T12:00:15.000000000Z','2026-12-23T12:00:15.000000000Z','','','video',0,'');
INSERT INTO "jobs" VALUES('queued04','https://www.youtube.com/watch?v=oldqueued04','{"collection":"test_collection","fetch":{"streams":"separate"},"chat":"messages"}','queued',0,'','','','','','','',42,42,0,'2026-12-23T12:00:16.000000000Z','2026-12-23T12:00:16.000000000Z','','','video',0,'');
INSERT INTO "jobs" VALUES('othersit','https://example.test/video','{"collection":"test_collection","fetch":{"streams":"separate"},"chat":"messages"}','queued',0,'','','','','','','',42,42,0,'2026-12-23T12:00:17.000000000Z','2026-12-23T12:00:17.000000000Z','','','video',0,'');
INSERT INTO "jobs" VALUES('live0000','https://www.youtube.com/watch?v=oldlive0000','{"collection":"test_collection","fetch":{"streams":"separate"},"chat":"messages"}','queued',0,'','','','','','','',42,42,0,'2026-12-23T12:00:18.000000000Z','2026-12-23T12:00:18.000000000Z','','','live',0,'');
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
INSERT INTO "live_segments" VALUES('live0000',1,'s-000001.mkv','',3,'2026-12-23T11:00:19.000000000Z','2026-12-23T12:00:19.000000000Z','2026-12-23T12:00:19.000000000Z','');
CREATE TABLE site_cooldowns (
    site TEXT PRIMARY KEY,
    not_before TEXT NOT NULL,
    updated_at TEXT NOT NULL
);
INSERT INTO "site_cooldowns" VALUES('youtube.com','2026-12-23T13:00:12.000000000Z','2026-12-23T12:00:12.000000000Z');
CREATE UNIQUE INDEX jobs_unfinished_url
    ON jobs(url)
    WHERE state IN ('queued', 'leased', 'downloading', 'uploading', 'verifying', 'blocked');
CREATE INDEX jobs_runnable ON jobs(state, not_before, created_at);
CREATE INDEX jobs_user_created ON jobs(user_id, created_at);
CREATE INDEX jobs_chat_created ON jobs(chat_id, created_at);
CREATE INDEX channels_auto_check ON channels(auto, paused, next_check);
CREATE INDEX channels_user_created ON channels(user_id, created_at);
CREATE INDEX observations_channel_updated
    ON channel_observations(channel_id, updated_at);
CREATE INDEX live_segments_job_sequence ON live_segments(job_id, sequence);
COMMIT;
