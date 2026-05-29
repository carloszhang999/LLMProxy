package ratelimit

import (
	"fmt"
	"hash/fnv"
	"math"
	"sync"
	"time"
)

const defaultCleanupInterval = 10 * time.Minute
const defaultBucketTTL = 30 * time.Minute
const numShards = 32

type RateLimiter interface {
	AllowN(key string, maxTokens, rate int64, n int64) (allowed bool, remaining int64, retryAfter time.Duration, err error)
	Remaining(key string) (int64, error)
	IncrementConcurrent(key string) (int64, error)
	DecrementConcurrent(key string) error
	Close()
}

type shard struct {
	mu      sync.RWMutex
	buckets map[string]*tokenBucket
}

type concurrentShard struct {
	mu      sync.RWMutex
	entries map[string]*concurrentEntry
}

type MemoryRateLimiter struct {
	shards     [numShards]shard
	concShards [numShards]concurrentShard
	stopCh     chan struct{}
	closeOnce  sync.Once
}

type tokenBucket struct {
	tokens     float64
	maxTokens  float64
	rate       float64
	lastUpdate time.Time
	lastAccess time.Time
}

type concurrentEntry struct {
	count      int64
	lastAccess time.Time
}

func NewMemoryRateLimiter() RateLimiter {
	m := &MemoryRateLimiter{
		stopCh: make(chan struct{}),
	}
	for i := range numShards {
		m.shards[i].buckets = make(map[string]*tokenBucket)
		m.concShards[i].entries = make(map[string]*concurrentEntry)
	}
	go m.cleanupLoop()
	return m
}

func shardIndex(key string) int {
	h := fnv.New32a()
	_, _ = h.Write([]byte(key))
	return int(h.Sum32() % numShards)
}

func (m *MemoryRateLimiter) cleanupLoop() {
	ticker := time.NewTicker(defaultCleanupInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			m.cleanup()
		case <-m.stopCh:
			return
		}
	}
}

func (m *MemoryRateLimiter) cleanup() {
	now := time.Now()

	for i := range numShards {
		m.shards[i].mu.Lock()
		for k, b := range m.shards[i].buckets {
			if now.Sub(b.lastAccess) > defaultBucketTTL {
				delete(m.shards[i].buckets, k)
			}
		}
		m.shards[i].mu.Unlock()

		m.concShards[i].mu.Lock()
		for k, e := range m.concShards[i].entries {
			if e.count == 0 && now.Sub(e.lastAccess) > defaultBucketTTL {
				delete(m.concShards[i].entries, k)
			}
		}
		m.concShards[i].mu.Unlock()
	}
}

func (m *MemoryRateLimiter) Close() {
	m.closeOnce.Do(func() {
		close(m.stopCh)
	})
}

func (m *MemoryRateLimiter) AllowN(key string, maxTokens, rate int64, n int64) (bool, int64, time.Duration, error) {
	s := &m.shards[shardIndex(key)]
	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now()
	bucket, ok := s.buckets[key]
	if !ok {
		bucket = &tokenBucket{
			tokens: float64(maxTokens), maxTokens: float64(maxTokens),
			rate: float64(rate), lastUpdate: now, lastAccess: now,
		}
		s.buckets[key] = bucket
	}

	bucket.lastAccess = now
	elapsed := now.Sub(bucket.lastUpdate).Seconds()
	newTokens := bucket.tokens + elapsed*bucket.rate
	if newTokens > bucket.maxTokens {
		newTokens = bucket.maxTokens
	}

	if newTokens >= float64(n) {
		bucket.tokens = newTokens - float64(n)
		bucket.lastUpdate = now
		return true, int64(math.Ceil(bucket.tokens)), 0, nil
	}

	deficit := float64(n) - newTokens
	retryAfter := time.Duration(deficit/bucket.rate) * time.Second
	if retryAfter < time.Second {
		retryAfter = time.Second
	}

	bucket.tokens = newTokens
	bucket.lastUpdate = now
	return false, int64(math.Ceil(bucket.tokens)), retryAfter, nil
}

func (m *MemoryRateLimiter) Remaining(key string) (int64, error) {
	s := &m.shards[shardIndex(key)]
	s.mu.RLock()
	defer s.mu.RUnlock()
	bucket, ok := s.buckets[key]
	if !ok {
		return 0, fmt.Errorf("key 不存在")
	}
	return int64(math.Ceil(bucket.tokens)), nil
}

func (m *MemoryRateLimiter) IncrementConcurrent(key string) (int64, error) {
	s := &m.concShards[shardIndex(key)]
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.entries[key]
	if !ok {
		entry = &concurrentEntry{lastAccess: time.Now()}
		s.entries[key] = entry
	}
	entry.count++
	entry.lastAccess = time.Now()
	return entry.count, nil
}

func (m *MemoryRateLimiter) DecrementConcurrent(key string) error {
	s := &m.concShards[shardIndex(key)]
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.entries[key]
	if ok && entry.count > 0 {
		entry.count--
		entry.lastAccess = time.Now()
	}
	return nil
}

func (m *MemoryRateLimiter) getBucket(key string) (*tokenBucket, bool) {
	s := &m.shards[shardIndex(key)]
	s.mu.RLock()
	defer s.mu.RUnlock()
	b, ok := s.buckets[key]
	return b, ok
}

func (m *MemoryRateLimiter) getConcurrentEntry(key string) (*concurrentEntry, bool) {
	s := &m.concShards[shardIndex(key)]
	s.mu.RLock()
	defer s.mu.RUnlock()
	e, ok := s.entries[key]
	return e, ok
}
