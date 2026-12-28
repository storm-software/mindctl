-- What scheduled tasks need to know that an account's recorded spend is
-- complete. When this migration ran is where complete records begin.

-- 'api' is charged per token, 'subscription' is not. Attempts from before this
-- migration have neither, because an account's kind may have changed since.
ALTER TABLE provider_attempts ADD COLUMN billing TEXT NOT NULL DEFAULT '' CHECK (billing IN ('', 'api', 'subscription'));
-- Set on failures that the provider cannot have charged for.
ALTER TABLE provider_attempts ADD COLUMN unbilled INTEGER NOT NULL DEFAULT 0 CHECK (unbilled IN (0, 1));
-- Whether actual_cost comes from reported usage and a configured price.
ALTER TABLE attempt_savings ADD COLUMN priced INTEGER NOT NULL DEFAULT 0 CHECK (priced IN (0, 1));

-- The latest request to each API account that was forwarded without a record
-- of its cost.
CREATE TABLE unmetered_requests (
    provider TEXT NOT NULL,
    account_id TEXT NOT NULL,
    last_at INTEGER NOT NULL,
    PRIMARY KEY (provider, account_id)
) WITHOUT ROWID;

-- The end first reported of the current period. Providers report one that
-- drifts by moments from response to response.
ALTER TABLE subscription_limits ADD COLUMN period INTEGER NOT NULL DEFAULT 0;
UPDATE subscription_limits SET period = resets_at;
