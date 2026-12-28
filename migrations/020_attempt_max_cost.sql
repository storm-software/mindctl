-- The most an API request can cost, estimated before it is sent. Spend counts
-- it for a response that was cut off, whose cost nobody reports. Zero means
-- that it cannot be estimated.
ALTER TABLE provider_attempts ADD COLUMN max_cost REAL NOT NULL DEFAULT 0 CHECK (max_cost >= 0);
