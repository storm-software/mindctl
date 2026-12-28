-- What usage-aware scheduled tasks have started. The key keeps an automation
-- from starting twice for the same account and period, also after a crash.
CREATE TABLE schedule_claims (
    schedule_id TEXT NOT NULL,
    scope TEXT NOT NULL,
    occurrence TEXT NOT NULL,
    entry_id TEXT NOT NULL,
    claimed_at INTEGER NOT NULL,
    PRIMARY KEY (schedule_id, scope, occurrence, entry_id)
) WITHOUT ROWID;
