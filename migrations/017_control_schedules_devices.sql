-- Scheduled tasks and paired machines are control documents too. SQLite cannot
-- change a CHECK, so the table is copied into one that allows them.
CREATE TABLE control_documents_next (
    kind TEXT NOT NULL CHECK (kind IN ('project', 'thread', 'item', 'schedule', 'device')),
    parent TEXT NOT NULL,
    id TEXT NOT NULL,
    seq INTEGER NOT NULL,
    updated_at INTEGER NOT NULL,
    key_id TEXT NOT NULL,
    version INTEGER NOT NULL CHECK (version > 0),
    nonce BLOB NOT NULL,
    ciphertext BLOB NOT NULL,
    PRIMARY KEY (kind, parent, id)
) WITHOUT ROWID;
INSERT INTO control_documents_next SELECT * FROM control_documents;
DROP TABLE control_documents;
ALTER TABLE control_documents_next RENAME TO control_documents;
