// Package scrapetest proves that a metrics scrape does not wait on a
// collector. A test holds the collector (or the fake store it reads) behind a
// Gate, starts the background loop, and asks ScrapeNotBlocked or
// CollectNotBlocked to scrape while the gate is held: a scrape that depends
// on the held call, inline or behind a lock the held collector owns, cannot
// return, so it cannot pass.
//
// The package is standard-library only. It MUST NOT run inside a
// testing/synctest bubble: a goroutine waiting on a sync.Mutex is not
// durably blocked there, so a lock-coupled scrape would hang the bubble
// instead of failing it.
package scrapetest

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
)

// Gate holds the calls of a fake collector or fake store read.
type Gate struct {
	holdFrom  int32
	ignoreCtx bool
	calls     atomic.Int32
	entered   chan struct{}
	enterOnce sync.Once
	release   chan struct{}
	relOnce   sync.Once
}

// GateOption configures NewGate.
type GateOption func(*Gate)

// HoldFrom lets calls before the nth (1-based) pass through, so a first
// success can be published before the hold. The default is 1.
func HoldFrom(n int) GateOption { return func(g *Gate) { g.holdFrom = int32(n) } }

// IgnoreContext makes a held call ignore its context and wait only for the
// release (a starved git that does not honour cancellation).
func IgnoreContext() GateOption { return func(g *Gate) { g.ignoreCtx = true } }

// NewGate returns a Gate. t.Cleanup releases it, so a held goroutine never
// outlives the test.
func NewGate(t testing.TB, opts ...GateOption) *Gate {
	g := &Gate{holdFrom: 1, entered: make(chan struct{}), release: make(chan struct{})}
	for _, o := range opts {
		o(g)
	}
	t.Cleanup(g.Release)
	return g
}

// Hold is what the fake collector or fake store read calls. Calls before the
// HoldFrom-th return nil at once. A later call closes Entered and blocks until
// Release, or until ctx ends (returning ctx.Err()) unless IgnoreContext was set.
func (g *Gate) Hold(ctx context.Context) error {
	if g.calls.Add(1) < g.holdFrom {
		return nil
	}
	g.enterOnce.Do(func() { close(g.entered) })
	if g.ignoreCtx {
		<-g.release
		return nil
	}
	select {
	case <-g.release:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Entered is closed when the first held call arrives.
func (g *Gate) Entered() <-chan struct{} { return g.entered }

// Release lets every held call, and every later call, proceed. It is safe to
// call more than once.
func (g *Gate) Release() { g.relOnce.Do(func() { close(g.release) }) }
