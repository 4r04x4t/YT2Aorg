DROP INDEX jobs_unfinished_url;
CREATE UNIQUE INDEX jobs_unfinished_url
    ON jobs(url)
    WHERE state IN ('queued', 'leased', 'downloading', 'uploading', 'verifying', 'blocked', 'needs_session');
