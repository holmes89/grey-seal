package guard

import (
	"context"
	"sync"
	"time"
)

// DefaultTTL bounds how long a run's state is kept, in Redis and in memory.
const DefaultTTL = 24 * time.Hour

var _ Store = (*MemoryStore)(nil)

// MemoryStore keeps run state in process memory, for when REDIS_URL is
// unset. State is lost on restart; entries expire after the TTL, counted
// from the run's last write.
type MemoryStore struct {
	ttl time.Duration
	now func() time.Time

	mu   sync.Mutex
	runs map[string]*memRun
}

type memRun struct {
	calls    map[string]int
	attempts int
	touched  time.Time
}

// NewMemoryStore returns an empty in-memory store with the given TTL
// (DefaultTTL when ttl <= 0).
func NewMemoryStore(ttl time.Duration) *MemoryStore {
	if ttl <= 0 {
		ttl = DefaultTTL
	}
	return &MemoryStore{ttl: ttl, now: time.Now, runs: map[string]*memRun{}}
}

// run returns the run's live state, creating it; s.mu must be held.
func (s *MemoryStore) run(runID string) *memRun {
	now := s.now()
	for id, r := range s.runs {
		if now.Sub(r.touched) > s.ttl {
			delete(s.runs, id)
		}
	}
	r, ok := s.runs[runID]
	if !ok {
		r = &memRun{calls: map[string]int{}}
		s.runs[runID] = r
	}
	r.touched = now
	return r
}

func (s *MemoryStore) AddCall(_ context.Context, runID, hash string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.run(runID)
	r.calls[hash]++
	return r.calls[hash], nil
}

func (s *MemoryStore) AddFailure(_ context.Context, runID string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.run(runID)
	r.attempts++
	return r.attempts, nil
}

func (s *MemoryStore) Clear(_ context.Context, runID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.runs, runID)
	return nil
}
