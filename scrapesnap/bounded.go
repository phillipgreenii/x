package scrapesnap

import (
	"context"
	"fmt"
	"sync"
	"time"
)

// Bounded wraps a data function so a hung call cannot stretch its caller
// (Bulkhead with a Timeout). It is single-flight: a call that outlives the
// timeout keeps running in the background and later Gets join it instead of
// piling up. On timeout Get serves the last good value, or an error when
// there has been none yet.
type Bounded[T any] struct {
	timeout time.Duration
	fn      func(context.Context) (T, error)

	mu      sync.Mutex
	flight  chan struct{} // non-nil while a call runs; closed on completion
	last    T
	have    bool
	lastErr error
}

// NewBounded returns a Bounded around fn. fn receives a context that ends
// after timeout, but it MAY ignore it.
func NewBounded[T any](timeout time.Duration, fn func(context.Context) (T, error)) *Bounded[T] {
	return &Bounded[T]{timeout: timeout, fn: fn}
}

// Get returns the result of the in-flight call when it finishes within the
// timeout, otherwise the last good value (or an error before the first one).
// A call that finished with an error returns that error.
func (b *Bounded[T]) Get() (T, error) {
	b.mu.Lock()
	if b.flight == nil {
		flight := make(chan struct{})
		b.flight = flight
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), b.timeout)
			v, err := b.fn(ctx)
			cancel()
			b.mu.Lock()
			b.lastErr = err
			if err == nil {
				b.last, b.have = v, true
			}
			b.flight = nil
			b.mu.Unlock()
			close(flight)
		}()
	}
	flight := b.flight
	b.mu.Unlock()

	timer := time.NewTimer(b.timeout)
	defer timer.Stop()
	select {
	case <-flight:
		b.mu.Lock()
		defer b.mu.Unlock()
		if b.lastErr != nil {
			var zero T
			return zero, b.lastErr
		}
		return b.last, nil
	case <-timer.C:
		b.mu.Lock()
		defer b.mu.Unlock()
		if b.have {
			return b.last, nil
		}
		var zero T
		return zero, fmt.Errorf("scrapesnap: collect timed out after %s", b.timeout)
	}
}
