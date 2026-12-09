// Package cache provides a bounded, thread-safe in-memory TTL cache
// implementing domain.CacheStore without external dependencies.
package cache

import (
	"context"
	"sync"
	"sync/atomic"
	"time"
)

const defaultMaxEntries = 1000

type cacheEntry struct {
	value     string
	expiresAt time.Time
	createdAt time.Time
}

// MemoryCache implements domain.CacheStore in process memory with TTL expiration
// and a bounded entry cap.
type MemoryCache struct {
	mu         sync.RWMutex
	entries    map[string]cacheEntry
	maxEntries int
	epoch      atomic.Int64
}

// NewMemoryCache creates a MemoryCache capped at maxEntries and starts a
// background cleanup goroutine that stops when ctx is cancelled.
func NewMemoryCache(ctx context.Context, maxEntries int) *MemoryCache {
	if maxEntries <= 0 {
		maxEntries = defaultMaxEntries
	}

	c := &MemoryCache{
		entries:    make(map[string]cacheEntry),
		maxEntries: maxEntries,
	}
	c.epoch.Store(1)

	if ctx != nil {
		go func() {
			ticker := time.NewTicker(10 * time.Minute)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					c.cleanupExpired()
				}
			}
		}()
	}

	return c
}

// Get retrieves a cached value by key. Returns "" on miss or expiration.
func (c *MemoryCache) Get(_ context.Context, key string) (string, error) {
	now := time.Now()

	c.mu.RLock()
	entry, ok := c.entries[key]
	c.mu.RUnlock()
	if !ok {
		return "", nil
	}

	if !entry.expiresAt.IsZero() && now.After(entry.expiresAt) {
		c.mu.Lock()
		if cur, exists := c.entries[key]; exists && !cur.expiresAt.IsZero() && now.After(cur.expiresAt) {
			delete(c.entries, key)
		}
		c.mu.Unlock()
		return "", nil
	}

	return entry.value, nil
}

// Set stores a key-value pair with optional TTL (0 means no expiration).
func (c *MemoryCache) Set(_ context.Context, key, value string, ttl time.Duration) error {
	now := time.Now()
	var exp time.Time
	if ttl > 0 {
		exp = now.Add(ttl)
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	if _, exists := c.entries[key]; !exists && len(c.entries) >= c.maxEntries {
		c.evictLocked(now)
	}

	c.entries[key] = cacheEntry{
		value:     value,
		expiresAt: exp,
		createdAt: now,
	}
	return nil
}

// Delete removes a key from the cache.
func (c *MemoryCache) Delete(_ context.Context, key string) error {
	c.mu.Lock()
	delete(c.entries, key)
	c.mu.Unlock()
	return nil
}

// Epoch returns the active invalidation generation counter.
func (c *MemoryCache) Epoch() int64 {
	if c == nil {
		return 1
	}
	return c.epoch.Load()
}

// BumpEpoch increments the generation counter and purges existing entries
// so document, model, or prompt updates immediately invalidate cached answers.
func (c *MemoryCache) BumpEpoch() int64 {
	if c == nil {
		return 1
	}
	next := c.epoch.Add(1)
	c.Clear()
	return next
}

// Clear deletes all entries currently held in the cache.
func (c *MemoryCache) Clear() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.entries = make(map[string]cacheEntry)
	c.mu.Unlock()
}

func (c *MemoryCache) cleanupExpired() {
	now := time.Now()
	c.mu.Lock()
	for k, e := range c.entries {
		if !e.expiresAt.IsZero() && now.After(e.expiresAt) {
			delete(c.entries, k)
		}
	}
	c.mu.Unlock()
}

func (c *MemoryCache) evictLocked(now time.Time) {
	for k, e := range c.entries {
		if !e.expiresAt.IsZero() && now.After(e.expiresAt) {
			delete(c.entries, k)
		}
	}
	if len(c.entries) < c.maxEntries {
		return
	}

	var oldestKey string
	var oldestTime time.Time
	first := true
	for k, e := range c.entries {
		if first || e.createdAt.Before(oldestTime) {
			oldestKey = k
			oldestTime = e.createdAt
			first = false
		}
	}
	if !first {
		delete(c.entries, oldestKey)
	}
}
