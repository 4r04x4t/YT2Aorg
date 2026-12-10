ALTER TABLE jobs ADD COLUMN kind TEXT NOT NULL DEFAULT 'video';
ALTER TABLE jobs ADD COLUMN live_from_start INTEGER NOT NULL DEFAULT 0;
ALTER TABLE jobs ADD COLUMN first_captured_at TEXT NOT NULL DEFAULT '';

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
