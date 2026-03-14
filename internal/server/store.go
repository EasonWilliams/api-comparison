package server

import (
	"sync"
	"time"

	"api-comparison/internal/model"
)

// ReportStore manages in-memory storage of comparison reports with automatic cleanup.
type ReportStore struct {
	reports map[string]reportEntry
	mu      sync.RWMutex
	maxAge  time.Duration
	maxSize int
}

type reportEntry struct {
	Result    model.ComparisonResult
	CreatedAt time.Time
}

// NewReportStore creates a store with the given retention policy.
func NewReportStore(maxAge time.Duration, maxSize int) *ReportStore {
	store := &ReportStore{
		reports: make(map[string]reportEntry),
		maxAge:  maxAge,
		maxSize: maxSize,
	}
	go store.cleanupLoop()
	return store
}

func (s *ReportStore) Save(id string, result model.ComparisonResult) {
	s.mu.Lock()
	defer s.mu.Unlock()

	// Enforce max size limit (evict oldest)
	if len(s.reports) >= s.maxSize {
		var oldestID string
		var oldestTime time.Time
		first := true
		for k, v := range s.reports {
			if first || v.CreatedAt.Before(oldestTime) {
				oldestTime = v.CreatedAt
				oldestID = k
				first = false
			}
		}
		if !first {
			delete(s.reports, oldestID)
		}
	}

	s.reports[id] = reportEntry{
		Result:    result,
		CreatedAt: time.Now(),
	}
}

func (s *ReportStore) Get(id string) (model.ComparisonResult, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	entry, ok := s.reports[id]
	return entry.Result, ok
}

func (s *ReportStore) cleanupLoop() {
	ticker := time.NewTicker(10 * time.Minute)
	defer ticker.Stop()

	for range ticker.C {
		s.cleanup()
	}
}

func (s *ReportStore) cleanup() {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now()
	for id, entry := range s.reports {
		if now.Sub(entry.CreatedAt) > s.maxAge {
			delete(s.reports, id)
		}
	}
}
