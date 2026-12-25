-- What archive.org has refused is remembered for each item, so that nothing
-- sends it again by itself. holds is 1 while a spam verdict stops all leasing.
CREATE TABLE refused_uploads (
    identifier TEXT PRIMARY KEY,
    spam INTEGER NOT NULL,
    holds INTEGER NOT NULL,
    message TEXT NOT NULL,
    refused_at TEXT NOT NULL
);

-- The jobs that were refused before.
INSERT OR IGNORE INTO refused_uploads (identifier, spam, holds, message, refused_at)
SELECT identifier, error_kind = 'archive_spam', error_kind = 'archive_spam' AND state = 'blocked',
    error_message, updated_at
FROM jobs WHERE error_kind IN ('archive_spam', 'archive_refused') AND identifier <> ''
ORDER BY error_kind = 'archive_spam' DESC, state = 'blocked' DESC;
