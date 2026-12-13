package idempotency

import (
	"context"
	"errors"
	"sync"
	"time"
)

const defaultMemoryStoreCapacity = 10000

var ErrCapacityExceeded = errors.New("idempotency memory store capacity exceeded")

type Store interface {
	Claim(context.Context, string, time.Duration) (bool, error)
}

type MemoryStore struct {
	mu          sync.Mutex
	claims      map[string]time.Time
	capacity    int
	nextCleanup time.Time
	now         func() time.Time
}

func NewMemoryStore() *MemoryStore {
	return &MemoryStore{claims: make(map[string]time.Time), capacity: defaultMemoryStoreCapacity, now: time.Now}
}

func (s *MemoryStore) Claim(ctx context.Context, key string, ttl time.Duration) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if key == "" {
		return false, errors.New("idempotency key is required")
	}
	if ttl <= 0 {
		return false, errors.New("idempotency ttl must be positive")
	}

	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.nextCleanup.IsZero() || !now.Before(s.nextCleanup) {
		s.sweepExpiredLocked(now, ttl)
	}
	if expires, exists := s.claims[key]; exists && now.Before(expires) {
		return false, nil
	}
	capacity := s.capacity
	if capacity <= 0 {
		capacity = defaultMemoryStoreCapacity
	}
	if _, exists := s.claims[key]; !exists && len(s.claims) >= capacity {
		s.sweepExpiredLocked(now, ttl)
		if len(s.claims) >= capacity {
			return false, ErrCapacityExceeded
		}
	}
	s.claims[key] = now.Add(ttl)
	return true, nil
}

func (s *MemoryStore) sweepExpiredLocked(now time.Time, ttl time.Duration) {
	for storedKey, expires := range s.claims {
		if !now.Before(expires) {
			delete(s.claims, storedKey)
		}
	}
	cleanupInterval := min(ttl, time.Minute)
	s.nextCleanup = now.Add(cleanupInterval)
}
