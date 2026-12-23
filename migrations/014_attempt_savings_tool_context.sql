-- Tokens kept out of the prompt by replacing large tool results. Rows recorded
-- before this migration had no tool reduction.
ALTER TABLE attempt_savings
    ADD COLUMN tool_tokens_before INTEGER NOT NULL DEFAULT 0 CHECK (tool_tokens_before >= 0);
ALTER TABLE attempt_savings
    ADD COLUMN tool_tokens_saved INTEGER NOT NULL DEFAULT 0 CHECK (tool_tokens_saved >= 0 AND tool_tokens_saved <= tool_tokens_before);
ALTER TABLE attempt_savings
    ADD COLUMN tool_savings REAL NOT NULL DEFAULT 0 CHECK (tool_savings >= 0);
