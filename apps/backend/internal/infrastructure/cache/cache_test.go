package cache

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"
)

func TestMemoryCache_SetGetDelete(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	c := NewMemoryCache(ctx, 10)

	if err := c.Set(ctx, "k1", "v1", time.Minute); err != nil {
		t.Fatalf("Set failed: %v", err)
	}

	val, err := c.Get(ctx, "k1")
	if err != nil {
		t.Fatalf("Get failed: %v", err)
	}
	if val != "v1" {
		t.Errorf("expected v1, got %q", val)
	}

	if err := c.Delete(ctx, "k1"); err != nil {
		t.Fatalf("Delete failed: %v", err)
	}

	val, _ = c.Get(ctx, "k1")
	if val != "" {
		t.Errorf("expected empty after delete, got %q", val)
	}
}

func TestMemoryCache_TTLExpiration(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	c := NewMemoryCache(ctx, 10)
	_ = c.Set(ctx, "short", "value", 25*time.Millisecond)

	val, _ := c.Get(ctx, "short")
	if val != "value" {
		t.Fatalf("expected value before expiry, got %q", val)
	}

	time.Sleep(40 * time.Millisecond)

	val, _ = c.Get(ctx, "short")
	if val != "" {
		t.Errorf("expected empty after TTL expiration, got %q", val)
	}
}

func TestMemoryCache_BoundedEviction(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	c := NewMemoryCache(ctx, 2)
	_ = c.Set(ctx, "k1", "v1", time.Minute)
	time.Sleep(5 * time.Millisecond)
	_ = c.Set(ctx, "k2", "v2", time.Minute)
	time.Sleep(5 * time.Millisecond)
	_ = c.Set(ctx, "k3", "v3", time.Minute)

	v1, _ := c.Get(ctx, "k1")
	v2, _ := c.Get(ctx, "k2")
	v3, _ := c.Get(ctx, "k3")

	if v1 != "" {
		t.Errorf("expected oldest entry k1 to be evicted, got %q", v1)
	}
	if v2 != "v2" || v3 != "v3" {
		t.Errorf("expected k2 and k3 to remain, got k2=%q k3=%q", v2, v3)
	}
}

func TestMemoryCache_ConcurrentAccess(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	c := NewMemoryCache(ctx, 100)
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			key := fmt.Sprintf("key-%d", id)
			_ = c.Set(ctx, key, "val", time.Second)
			_, _ = c.Get(ctx, key)
		}(i)
	}
	wg.Wait()
}
