-- What archive.org has refused is remembered for each item, so that nothing
-- sends it again by itself. holds is 1 while a spam verdict stops all leasing.
CREATE TABLE refused_uploads (
    identifier TEXT PRIMARY KEY,
    spam INTEGER NOT NULL,
    holds INTEGER NOT NULL,
    message TEXT NOT NULL,
    refused_at TEXT NOT NULL
);

-- The released program knew no refusals: it gave such a job up as failed for an
-- unknown reason, or still waited to try it again, and its text does not always
-- tell a spam verdict from "503 SlowDown". Both count as refused, because only
-- the owner may send such an upload again.
UPDATE jobs SET error_kind =
    CASE WHEN error_message LIKE '%appears to be spam%' THEN 'archive_spam' ELSE 'archive_refused' END
WHERE error_kind = 'unknown' AND state NOT IN ('done', 'skipped')
    AND (error_message LIKE '%appears to be spam%'
        OR error_message LIKE '%PUT %giving up after%503 SlowDown%');

-- Such a job waits for its owner. One whose link has another unfinished job stays
-- as it is; its item is remembered below all the same.
UPDATE OR IGNORE jobs SET state = 'blocked'
WHERE error_kind IN ('archive_spam', 'archive_refused') AND state IN ('failed', 'queued');

-- The jobs that were refused before.
INSERT OR IGNORE INTO refused_uploads (identifier, spam, holds, message, refused_at)
SELECT identifier, error_kind = 'archive_spam', error_kind = 'archive_spam' AND state = 'blocked',
    error_message, updated_at
FROM jobs WHERE error_kind IN ('archive_spam', 'archive_refused') AND identifier <> ''
ORDER BY error_kind = 'archive_spam' DESC, state = 'blocked' DESC;
