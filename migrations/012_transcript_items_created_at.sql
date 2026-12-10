-- Retention deletes expired transcript items by age; without this index each
-- maintenance cycle scanned the whole table and timed out on large databases.
CREATE INDEX transcript_items_created_at ON transcript_items(created_at);
