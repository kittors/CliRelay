package management

import (
	"context"
	"fmt"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
)

const (
	// tenantAnswerTTL is how long a computed answer is reused. What these answers
	// are made of (account probes, minute buckets) changes over minutes, so a
	// fresher one would only differ by the noise of the moment.
	tenantAnswerTTL = 30 * time.Second

	// tenantAnswerBudget bounds one computation. It runs detached from the request
	// that triggered it (other callers are waiting on the same result), so a client
	// that went away neither wastes nor poisons it.
	tenantAnswerBudget = 20 * time.Second

	// tenantAnswerMaxTenants keeps the cache from growing with the number of
	// tenants that ever asked; expired entries are dropped past this size.
	tenantAnswerMaxTenants = 256
)

// tenantAnswerCache holds one answer per tenant for a short while and shares a
// running computation between the callers waiting for it.
type tenantAnswerCache[T any] struct {
	mu      sync.Mutex
	entries map[string]tenantAnswer[T]
	flight  singleflight.Group
}

type tenantAnswer[T any] struct {
	at       time.Time
	response T
}

// get returns the cached answer for the tenant if it is fresh, else computes
// one. Callers that arrive while a computation runs wait for it rather than
// starting their own.
func (c *tenantAnswerCache[T]) get(ctx context.Context, tenantID string, now time.Time, compute func(context.Context, time.Time) (T, error)) (T, error) {
	c.mu.Lock()
	if cached, ok := c.entries[tenantID]; ok && now.Sub(cached.at) < tenantAnswerTTL && !now.Before(cached.at) {
		c.mu.Unlock()
		return cached.response, nil
	}
	c.mu.Unlock()

	var none T
	resultCh := c.flight.DoChan(tenantID, func() (result any, err error) {
		// singleflight runs this on a goroutine of its own and re-raises a panic
		// there, where nothing (not the router's recovery) can catch it and the
		// whole process would go down. A bug in the computation must cost one
		// failed request instead.
		defer func() {
			if recovered := recover(); recovered != nil {
				result, err = nil, fmt.Errorf("panic while computing: %v", recovered)
			}
		}()
		runCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), tenantAnswerBudget)
		defer cancel()
		response, err := compute(runCtx, now)
		if err != nil {
			return nil, err
		}
		c.store(tenantID, now, response)
		return response, nil
	})
	select {
	case result := <-resultCh:
		if result.Err != nil {
			return none, result.Err
		}
		return result.Val.(T), nil
	case <-ctx.Done():
		return none, ctx.Err()
	}
}

func (c *tenantAnswerCache[T]) store(tenantID string, now time.Time, response T) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = make(map[string]tenantAnswer[T])
	}
	if len(c.entries) >= tenantAnswerMaxTenants {
		for id, cached := range c.entries {
			if now.Sub(cached.at) >= tenantAnswerTTL {
				delete(c.entries, id)
			}
		}
	}
	c.entries[tenantID] = tenantAnswer[T]{at: now, response: response}
}

// forget drops the tenant's answer, for a change that must show at once.
func (c *tenantAnswerCache[T]) forget(tenantID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.entries, tenantID)
}
