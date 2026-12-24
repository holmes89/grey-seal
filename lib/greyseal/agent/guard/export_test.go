package guard

import "time"

// SetClock replaces the store's clock in tests.
func SetClock(s *MemoryStore, now func() time.Time) { s.now = now }
