-- Projects, threads and transcript items of the harness control plane. Each row
-- is one encrypted JSON document; parent is a thread ID for items and empty
-- otherwise. Only the ordering and expiry columns are readable.
CREATE TABLE control_documents (
    kind TEXT NOT NULL CHECK (kind IN ('project', 'thread', 'item')),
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
