package telemetry

import (
	"context"
	"sync/atomic"
	"time"
)

// Cache shares snapshots between callers, so that many open browser tabs cause
// no more agent calls than one.
type Cache struct {
	Source
	host       *cached[Host]
	containers *cached[ContainerList]
	git        *cached[GitStatus]
	stacks     *cached[StackList]
	hardening  *cached[HardeningList]
	images     *cached[ImageUpdateList]
	firewall   *cached[Firewall]
	upgrade    *cached[SelfUpgrade]
}

// NewCache returns a cache that asks source again after maxAge.
func NewCache(source Source, maxAge time.Duration) *Cache {
	return &Cache{
		Source: source,
		host:   newCached(maxAge, source.Host), containers: newCached(maxAge, source.Containers),
		git: newCached(maxAge, source.Git), stacks: newCached(maxAge, source.Stacks),
		hardening: newCached(maxAge, source.Hardening), images: newCached(maxAge, source.ImageUpdates),
		firewall: newCached(maxAge, source.Firewall), upgrade: newCached(maxAge, source.SelfUpgrade),
	}
}

// Host implements Source.
func (c *Cache) Host(ctx context.Context) (Host, error) { return c.host.get(ctx) }

// Containers implements Source. Callers must not modify the result.
func (c *Cache) Containers(ctx context.Context) (ContainerList, error) { return c.containers.get(ctx) }

// Git implements Source.
func (c *Cache) Git(ctx context.Context) (GitStatus, error) { return c.git.get(ctx) }

// Stacks implements Source. Callers must not modify the result.
func (c *Cache) Stacks(ctx context.Context) (StackList, error) { return c.stacks.get(ctx) }

// Hardening implements Source. Callers must not modify the result.
func (c *Cache) Hardening(ctx context.Context) (HardeningList, error) { return c.hardening.get(ctx) }

// ImageUpdates implements Source. Callers must not modify the result.
func (c *Cache) ImageUpdates(ctx context.Context) (ImageUpdateList, error) { return c.images.get(ctx) }

// Firewall implements Source. Callers must not modify the result.
func (c *Cache) Firewall(ctx context.Context) (Firewall, error) { return c.firewall.get(ctx) }

// SelfUpgrade implements Source. Callers must not modify the result.
func (c *Cache) SelfUpgrade(ctx context.Context) (SelfUpgrade, error) { return c.upgrade.get(ctx) }

// Invalidate makes the next calls ask the source again, because an operation has
// changed the host.
func (c *Cache) Invalidate() {
	c.containers.stale.Store(true)
	c.git.stale.Store(true)
	c.stacks.stale.Store(true)
	c.hardening.stale.Store(true)
	c.images.stale.Store(true)
	c.firewall.stale.Store(true)
	c.upgrade.stale.Store(true)
}

type cached[T any] struct {
	maxAge time.Duration
	fetch  func(context.Context) (T, error)
	// lock is a mutex that callers can stop waiting for.
	lock  chan struct{}
	value T
	at    time.Time
	// stale tells that the value is outdated, whatever its age.
	stale atomic.Bool
}

func newCached[T any](maxAge time.Duration, fetch func(context.Context) (T, error)) *cached[T] {
	return &cached[T]{maxAge: maxAge, fetch: fetch, lock: make(chan struct{}, 1)}
}

// get returns the cached value or fetches a new one. Errors are not cached.
func (c *cached[T]) get(ctx context.Context) (T, error) {
	select {
	case c.lock <- struct{}{}:
		defer func() { <-c.lock }()
	case <-ctx.Done():
		var zero T
		return zero, ctx.Err()
	}
	// Reset before fetching, so that a change during the fetch counts as well.
	if !c.stale.Swap(false) && !c.at.IsZero() && time.Since(c.at) < c.maxAge {
		return c.value, nil
	}
	value, err := c.fetch(ctx)
	if err != nil {
		c.at = time.Time{}
		return value, err
	}
	c.value, c.at = value, time.Now()
	return value, nil
}
