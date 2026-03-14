package server

import (
	"container/list"
	"sync"
	"time"

	"api-comparison/internal/model"
)

// ReportStore manages in-memory storage of comparison reports with automatic cleanup.
// It uses a combination of map and doubly linked list to implement an O(1) LRU eviction policy.
type ReportStore struct {
	reports  map[string]*list.Element // Key -> List Element
	lruList  *list.List               // Front is newest, Back is oldest
	mu       sync.RWMutex
	maxAge   time.Duration
	maxSize  int
	stopChan chan struct{}
}

type reportEntry struct {
	ID        string
	Result    model.ComparisonResult
	CreatedAt time.Time
}

// NewReportStore creates a store with the given retention policy.
func NewReportStore(maxAge time.Duration, maxSize int) *ReportStore {
	store := &ReportStore{
		reports:  make(map[string]*list.Element),
		lruList:  list.New(),
		maxAge:   maxAge,
		maxSize:  maxSize,
		stopChan: make(chan struct{}),
	}
	go store.cleanupLoop()
	return store
}

// Stop stops the cleanup goroutine.
func (s *ReportStore) Stop() {
	close(s.stopChan)
}

func (s *ReportStore) Save(id string, result model.ComparisonResult) {
	s.mu.Lock()
	defer s.mu.Unlock()

	// If exists, move to front and update
	if elem, ok := s.reports[id]; ok {
		s.lruList.MoveToFront(elem)
		entry := elem.Value.(*reportEntry)
		entry.Result = result
		// We don't update CreatedAt usually, but for a new save of same ID maybe we should?
		// Assuming ID is unique per run, this update case is rare (partial -> full update).
		return
	}

	// Create new entry
	entry := &reportEntry{
		ID:        id,
		Result:    result,
		CreatedAt: time.Now(),
	}
	elem := s.lruList.PushFront(entry)
	s.reports[id] = elem

	// Evict if over size
	if s.lruList.Len() > s.maxSize {
		s.evictOldest()
	}
}

func (s *ReportStore) Get(id string) (model.ComparisonResult, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	if elem, ok := s.reports[id]; ok {
		// Note: In a pure cache, Get might move to front.
		// But for a report store, viewing a report shouldn't necessarily prevent it from being
		// cleaned up if it's old. However, "active use" usually implies keep alive.
		// Let's NOT promote on Get to keep logic simple: strict time-based + size-based eviction.
		return elem.Value.(*reportEntry).Result, true
	}
	return model.ComparisonResult{}, false
}

func (s *ReportStore) evictOldest() {
	elem := s.lruList.Back()
	if elem != nil {
		s.removeElement(elem)
	}
}

func (s *ReportStore) removeElement(elem *list.Element) {
	s.lruList.Remove(elem)
	entry := elem.Value.(*reportEntry)
	delete(s.reports, entry.ID)
}

func (s *ReportStore) cleanupLoop() {
	ticker := time.NewTicker(5 * time.Minute) // Check every 5 minutes
	defer ticker.Stop()

	for {
		select {
		case <-ticker.C:
			s.cleanup()
		case <-s.stopChan:
			return
		}
	}
}

func (s *ReportStore) cleanup() {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now()
	// Since list is ordered by insertion time (approx), we can check from back (oldest)
	// and stop when we find one that is new enough.
	// NOTE: If Save() updated an existing item and moved it to front, CreatedAt might not be strictly monotonic in the list
	// if we didn't update CreatedAt. But here we assume ID is unique for new runs.
	// If we support updates, we should probably check all or rely on strict ordering.
	// For simplicity and correctness, iterating from Back is efficient if most old items are at the back.

	for {
		elem := s.lruList.Back()
		if elem == nil {
			break
		}
		entry := elem.Value.(*reportEntry)
		if now.Sub(entry.CreatedAt) > s.maxAge {
			s.removeElement(elem)
		} else {
			// If the oldest item is not expired, then newer items are definitely not expired
			// (Assuming CreatedAt correlates with insertion order)
			break
		}
	}
}
