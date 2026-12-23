-- Large tool results kept outside the model prompt. A row is readable only by
-- its client, workspace and session; the last two are stored as digests.
-- dedup_key is a keyed digest of the tool call and its text.
CREATE TABLE context_sources (
    handle TEXT PRIMARY KEY,
    client_id TEXT NOT NULL,
    workspace_key TEXT NOT NULL,
    session_key TEXT NOT NULL,
    dedup_key TEXT NOT NULL,
    bytes INTEGER NOT NULL CHECK (bytes > 0),
    created_at INTEGER NOT NULL,
    expires_at INTEGER NOT NULL,
    UNIQUE (client_id, workspace_key, session_key, dedup_key)
);
CREATE INDEX context_sources_expires_at ON context_sources(expires_at);

CREATE TABLE context_source_chunks (
    handle TEXT NOT NULL REFERENCES context_sources(handle) ON DELETE CASCADE,
    position INTEGER NOT NULL CHECK (position >= 0),
    start_line INTEGER NOT NULL CHECK (start_line > 0),
    end_line INTEGER NOT NULL CHECK (end_line >= start_line),
    key_id TEXT NOT NULL,
    version INTEGER NOT NULL CHECK (version > 0),
    nonce BLOB NOT NULL,
    ciphertext BLOB NOT NULL,
    PRIMARY KEY (handle, position)
);
