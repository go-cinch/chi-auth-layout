package auth

import (
	"context"
	"errors"
	"sync"
	"time"
{{- if .Computed.enable_redis_final }}
	"strconv"

	"github.com/redis/go-redis/v9"
	"{{ .Computed.module_name_final }}/internal/infra/rds"
{{- end }}
)

const (
	defaultVerificationCapacity        = 10000
	defaultVerificationCleanupInterval = time.Minute
)

var errVerificationStoreClosed = errors.New("verification state store is closed")

// VerificationStateStore stores transient Verification state. Redis-backed deployments
// never fall back to process memory: losing Redis must not bypass or widen verification.
type VerificationStateStore interface {
	Put(context.Context, string, string, time.Duration) error
	Get(context.Context, string) (string, error)
	Take(context.Context, string) (string, error)
	Attempt(context.Context, string, time.Duration, int64) (bool, error)
	Attempts(context.Context, string) (int64, error)
	ResetAttempts(context.Context, string) error
}

type storedMemoryVerification struct {
	value     string
	expiredAt time.Time
}

type storedMemoryVerificationAttempt struct {
	count     int64
	expiredAt time.Time
}

type memoryVerificationStore struct {
	mu       sync.Mutex
	values   map[string]storedMemoryVerification
	attempts map[string]storedMemoryVerificationAttempt
	capacity int
	closed   bool
	done     chan struct{}
	stopped  chan struct{}
}

func NewMemoryVerificationStore() *memoryVerificationStore {
	return newMemoryVerificationStore(defaultVerificationCapacity, defaultVerificationCleanupInterval)
}

func newMemoryVerificationStore(capacity int, cleanupInterval time.Duration) *memoryVerificationStore {
	if capacity <= 0 || cleanupInterval <= 0 {
		panic("verification capacity and cleanup interval must be positive")
	}
	s := &memoryVerificationStore{
		values:   make(map[string]storedMemoryVerification),
		attempts: make(map[string]storedMemoryVerificationAttempt),
		capacity: capacity,
		done:     make(chan struct{}),
		stopped:  make(chan struct{}),
	}
	go s.cleanExpired(cleanupInterval)
	return s
}

func (s *memoryVerificationStore) Put(ctx context.Context, key, value string, ttl time.Duration) error {
	if ttl <= 0 {
		return errors.New("invalid Verification TTL")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.checkLocked(ctx); err != nil {
		return err
	}
	now := time.Now()
	if _, exists := s.values[key]; !exists && len(s.values) >= s.capacity {
		s.removeExpiredLocked(now)
		if len(s.values) >= s.capacity {
			return ErrVerificationUnavailable
		}
	}
	s.values[key] = storedMemoryVerification{value: value, expiredAt: now.Add(ttl)}
	return nil
}

func (s *memoryVerificationStore) Get(ctx context.Context, key string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.checkLocked(ctx); err != nil {
		return "", err
	}
	current, ok := s.values[key]
	if !ok || !current.expiredAt.After(time.Now()) {
		delete(s.values, key)
		return "", ErrVerificationInvalid
	}
	return current.value, nil
}

func (s *memoryVerificationStore) Take(ctx context.Context, key string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.checkLocked(ctx); err != nil {
		return "", err
	}
	current, ok := s.values[key]
	delete(s.values, key)
	if !ok || !current.expiredAt.After(time.Now()) {
		return "", ErrVerificationInvalid
	}
	return current.value, nil
}

func (s *memoryVerificationStore) Attempt(ctx context.Context, key string, ttl time.Duration, maxAttempts int64) (bool, error) {
	if ttl < time.Millisecond || ttl%time.Millisecond != 0 || maxAttempts <= 0 {
		return false, errors.New("invalid Verification rate limit")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.checkLocked(ctx); err != nil {
		return false, err
	}
	now := time.Now()
	current, ok := s.attempts[key]
	if !ok || !current.expiredAt.After(now) {
		delete(s.attempts, key)
		if len(s.attempts) >= s.capacity {
			s.removeExpiredLocked(now)
			if len(s.attempts) >= s.capacity {
				return false, ErrVerificationUnavailable
			}
		}
		current = storedMemoryVerificationAttempt{expiredAt: now.Add(ttl)}
	}
	current.count++
	s.attempts[key] = current
	return current.count <= maxAttempts, nil
}

func (s *memoryVerificationStore) Attempts(ctx context.Context, key string) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.checkLocked(ctx); err != nil {
		return 0, err
	}
	current, ok := s.attempts[key]
	if !ok || !current.expiredAt.After(time.Now()) {
		delete(s.attempts, key)
		return 0, nil
	}
	return current.count, nil
}

func (s *memoryVerificationStore) ResetAttempts(ctx context.Context, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.checkLocked(ctx); err != nil {
		return err
	}
	delete(s.attempts, key)
	return nil
}

func (s *memoryVerificationStore) Close() error {
	s.mu.Lock()
	if !s.closed {
		s.closed = true
		s.values = nil
		s.attempts = nil
		close(s.done)
	}
	s.mu.Unlock()
	<-s.stopped
	return nil
}

func (s *memoryVerificationStore) checkLocked(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.closed {
		return errVerificationStoreClosed
	}
	return nil
}

func (s *memoryVerificationStore) cleanExpired(interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	defer close(s.stopped)
	for {
		select {
		case <-s.done:
			return
		case now := <-ticker.C:
			s.mu.Lock()
			s.removeExpiredLocked(now)
			s.mu.Unlock()
		}
	}
}

func (s *memoryVerificationStore) removeExpiredLocked(now time.Time) {
	for key, current := range s.values {
		if !current.expiredAt.After(now) {
			delete(s.values, key)
		}
	}
	for key, current := range s.attempts {
		if !current.expiredAt.After(now) {
			delete(s.attempts, key)
		}
	}
}
{{- if .Computed.enable_redis_final }}

type verificationRedisClient interface {
	Set(context.Context, string, interface{}, time.Duration) *redis.StatusCmd
	Get(context.Context, string) *redis.StringCmd
	GetDel(context.Context, string) *redis.StringCmd
	Eval(context.Context, string, []string, ...interface{}) *redis.Cmd
}

type redisVerificationStore struct{ client verificationRedisClient }

func NewRedisVerificationStore(client verificationRedisClient) VerificationStateStore {
	return &redisVerificationStore{client: client}
}

func (s *redisVerificationStore) Put(ctx context.Context, key, value string, ttl time.Duration) error {
	return s.client.Set(ctx, "verification:"+key, value, ttl).Err()
}

func (s *redisVerificationStore) Get(ctx context.Context, key string) (string, error) {
	value, err := s.client.Get(ctx, "verification:"+key).Result()
	if errors.Is(err, redis.Nil) {
		return "", ErrVerificationInvalid
	}
	return value, err
}

func (s *redisVerificationStore) Take(ctx context.Context, key string) (string, error) {
	value, err := s.client.GetDel(ctx, "verification:"+key).Result()
	if errors.Is(err, redis.Nil) {
		return "", ErrVerificationInvalid
	}
	return value, err
}

func (s *redisVerificationStore) Attempt(ctx context.Context, key string, ttl time.Duration, maxAttempts int64) (bool, error) {
	if ttl < time.Millisecond || ttl%time.Millisecond != 0 || maxAttempts <= 0 {
		return false, errors.New("invalid Verification rate limit")
	}
	count, err := rds.IncrementWindow(ctx, s.client, "verification:attempt:"+key, ttl)
	if err != nil {
		return false, err
	}
	return count <= maxAttempts, nil
}

func (s *redisVerificationStore) Attempts(ctx context.Context, key string) (int64, error) {
	value, err := s.client.Get(ctx, "verification:attempt:"+key).Result()
	if errors.Is(err, redis.Nil) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	count, err := strconv.ParseInt(value, 10, 64)
	if err != nil {
		return 0, err
	}
	return count, nil
}

func (s *redisVerificationStore) ResetAttempts(ctx context.Context, key string) error {
	_, err := s.client.GetDel(ctx, "verification:attempt:"+key).Result()
	if errors.Is(err, redis.Nil) {
		return nil
	}
	return err
}
{{- end }}
