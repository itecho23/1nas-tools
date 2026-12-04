package store

import "database/sql"

// DB exposes the underlying SQLite handle so feature repositories that own
// their tables (tasks, instances) share the same connection pool and see the
// migrations applied by Open. Callers must not close it.
func (s *Store) DB() *sql.DB { return s.db }
