-- One-line ticket summary (goq-ticket-lean-summary-view). Nullable: when unset,
-- the API derives it from the first non-blank line of description at read time,
-- so no backfill is needed. Re-run of the constraint raises duplicate_object
-- (42710), which migrate.Run treats as already applied.
ALTER TABLE tickets ADD COLUMN IF NOT EXISTS summary TEXT;

ALTER TABLE tickets ADD CONSTRAINT tickets_summary_len
    CHECK (summary IS NULL OR char_length(summary) <= 200);
