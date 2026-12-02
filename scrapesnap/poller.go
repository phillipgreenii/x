package scrapesnap

import (
	"context"
	"sync/atomic"
	"time"
)

// Options configures a Poller.
type Options struct {
	// Interval is the minimum wall time between the starts of two attempts;
	// zero means one minute.
	Interval time.Duration
	// Timeout bounds one attempt; zero means Interval.
	Timeout time.Duration
	// CheckEvery is how often Run judges whether an attempt is due; zero
	// means min(Interval, 30s).
	CheckEvery time.Duration
	// Now is the wall clock; nil means time.Now.
	Now func() time.Time
}

// Poller runs a collect function in the background and publishes each success
// to its Holder.
type Poller[T any] struct {
	collect func(context.Context) (T, error)
	opts    Options
	holder  *Holder[T]
	fresh   atomic.Pointer[Freshness]
}

// NewPoller returns a Poller that publishes into a new Holder. Seed the
// Holder (Holder().Store) before Run when a value must exist from the start.
func NewPoller[T any](collect func(context.Context) (T, error), opts Options) *Poller[T] {
	if opts.Interval <= 0 {
		opts.Interval = time.Minute
	}
	if opts.Timeout <= 0 {
		opts.Timeout = opts.Interval
	}
	if opts.CheckEvery <= 0 {
		opts.CheckEvery = min(opts.Interval, 30*time.Second)
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	p := &Poller[T]{collect: collect, opts: opts, holder: &Holder[T]{}}
	p.fresh.Store(&Freshness{})
	return p
}

// Holder returns the Holder the Poller publishes into.
func (p *Poller[T]) Holder() *Holder[T] { return p.holder }

// Freshness returns the current attempt history. It never blocks.
func (p *Poller[T]) Freshness() Freshness { return *p.fresh.Load() }

func (p *Poller[T]) update(f func(*Freshness)) {
	n := *p.fresh.Load()
	f(&n)
	p.fresh.Store(&n)
}

type outcome[T any] struct {
	v   T
	err error
}

// Run polls until ctx ends. The first attempt starts immediately.
//
// Each attempt runs collect under context.WithTimeout(Timeout). A success is
// published and the last good value is kept on a failure or timeout. Run is
// single-flight: an attempt that ignores its context is abandoned (counted as
// a failure, its late result discarded) but no new attempt starts until it
// returns. "Due" is judged on the wall clock: Now().Round(0) strips the
// monotonic reading, so a snapshot taken before a sleep is not treated as
// fresh after the wake.
func (p *Poller[T]) Run(ctx context.Context) {
	tick := time.NewTicker(p.opts.CheckEvery)
	defer tick.Stop()

	var (
		inflight  chan outcome[T] // non-nil while an attempt goroutine runs
		deadline  *time.Timer
		deadlineC <-chan time.Time
		cancelAtt context.CancelFunc
		abandoned bool
		began     time.Time
	)
	finish := func() {
		if deadline != nil {
			deadline.Stop()
		}
		deadlineC = nil
		if cancelAtt != nil {
			cancelAtt()
		}
		inflight = nil
		abandoned = false
	}
	defer func() {
		if inflight != nil {
			finish()
		}
	}()

	for {
		if inflight == nil && p.due() {
			began = p.opts.Now().Round(0)
			p.update(func(f *Freshness) { f.LastAttempt = began })
			actx, cancel := context.WithTimeout(ctx, p.opts.Timeout)
			cancelAtt = cancel
			ch := make(chan outcome[T], 1)
			inflight = ch
			deadline = time.NewTimer(p.opts.Timeout)
			deadlineC = deadline.C
			go func() {
				v, err := p.collect(actx)
				ch <- outcome[T]{v, err}
			}()
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-deadlineC:
			deadlineC = nil
			abandoned = true
			cancelAtt()
			d := p.opts.Now().Round(0).Sub(began)
			p.update(func(f *Freshness) {
				f.LastDuration = d
				f.ConsecutiveFailures++
				f.Errors++
			})
		case r := <-inflight:
			if !abandoned {
				end := p.opts.Now().Round(0)
				if r.err == nil {
					p.holder.Store(r.v)
				}
				p.update(func(f *Freshness) {
					f.LastDuration = end.Sub(began)
					if r.err != nil {
						f.ConsecutiveFailures++
						f.Errors++
						return
					}
					f.LastSuccess = end
					f.ConsecutiveFailures = 0
				})
			}
			finish()
		}
	}
}

func (p *Poller[T]) due() bool {
	last := p.fresh.Load().LastAttempt
	if last.IsZero() {
		return true
	}
	return p.opts.Now().Round(0).Sub(last) >= p.opts.Interval
}
