-- The latest share of each subscription allowance used, as the provider's
-- response headers report it. One row per account and window; no history.
CREATE TABLE subscription_limits (
    provider TEXT NOT NULL,
    account_id TEXT NOT NULL,
    name TEXT NOT NULL,
    used_percent REAL NOT NULL CHECK (used_percent >= 0),
    -- Zero when the provider didn't say.
    resets_at INTEGER NOT NULL,
    observed_at INTEGER NOT NULL,
    PRIMARY KEY (provider, account_id, name)
) WITHOUT ROWID;
