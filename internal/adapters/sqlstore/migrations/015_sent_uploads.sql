-- What `yt2aorg archive` has sent and archive.org did not list yet. Commands have no
-- job that could remember it, so that the next command or job for the same item does
-- not send it a second time. journal has the form of the "upload" option of a job.
CREATE TABLE sent_uploads (
    identifier TEXT PRIMARY KEY,
    journal TEXT NOT NULL,
    updated_at TEXT NOT NULL
);
