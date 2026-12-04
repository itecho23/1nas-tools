-- Settings and file management reuse the existing settings key-value table;
-- file roots are stored as JSON under settings.files. This migration only adds
-- an index that keeps file-operation audit queries fast as the log grows.
CREATE INDEX IF NOT EXISTS idx_audit_events_action ON audit_events(action, ts DESC);
