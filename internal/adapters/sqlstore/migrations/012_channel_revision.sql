ALTER TABLE channels ADD COLUMN generation TEXT NOT NULL DEFAULT '';
ALTER TABLE channels ADD COLUMN policy_revision INTEGER NOT NULL DEFAULT 0;
UPDATE channels SET generation = lower(hex(randomblob(16)));
