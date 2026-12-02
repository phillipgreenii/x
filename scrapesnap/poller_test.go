package scrapesnap_test

import (
	"bytes"
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/phillipgreenii/x/scrapesnap"
	"github.com/phillipgreenii/x/scrapesnap/scrapetest"
)

func startPoller[T any](t *testing.T, p *scrapesnap.Poller[T]) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Add(1)
	go func() { defer wg.Done(); p.Run(ctx) }()
	t.Cleanup(func() { cancel(); wg.Wait() })
}

func TestPollerLoadDoesNotWaitForARunningCollect(t *testing.T) {
	g := scrapetest.NewGate(t, scrapetest.HoldFrom(2))
	p := scrapesnap.NewPoller(func(ctx context.Context) (int, error) {
		return 7, g.Hold(ctx)
	}, scrapesnap.Options{Interval: 5 * time.Millisecond, Timeout: time.Hour})
	startPoller(t, p)

	scrapetest.CollectNotBlocked(t, func(context.Context) ([]string, error) {
		if _, ok := p.Holder().Load(); !ok {
			return nil, errors.New("no snapshot")
		}
		return []string{"demo_value"}, nil
	}, g, scrapetest.WantSeries("demo_value"))
}

func TestPollerTimeoutKeepsLastGoodAndRecordsFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var calls atomic.Int32
		hold := make(chan struct{})
		p := scrapesnap.NewPoller(func(context.Context) (int, error) {
			calls.Add(1)
			<-hold // ignores its context
			return 99, nil
		}, scrapesnap.Options{Interval: time.Second, Timeout: 500 * time.Millisecond})
		p.Holder().Store(5)

		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() { p.Run(ctx); close(done) }()

		time.Sleep(3 * time.Second)
		synctest.Wait()
		f := p.Freshness()
		if n := calls.Load(); n != 1 {
			t.Errorf("collect called %d times over three intervals, want 1", n)
		}
		if v, _ := p.Holder().Load(); v != 5 {
			t.Errorf("value = %d, want the last good 5", v)
		}
		if !f.LastSuccess.IsZero() || f.ConsecutiveFailures != 1 || f.Errors != 1 {
			t.Errorf("freshness = %+v, want no success, 1 consecutive failure, 1 error", f)
		}
		cancel()
		<-done
		close(hold) // release the abandoned attempt before the bubble returns
		synctest.Wait()
		if v, _ := p.Holder().Load(); v != 5 {
			t.Errorf("late result was published: value = %d", v)
		}
	})
}

func TestPollerPublishesSuccessAndKeepsLastGoodOnError(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var n atomic.Int32
		p := scrapesnap.NewPoller(func(ctx context.Context) (int, error) {
			switch n.Add(1) {
			case 1:
				return 10, nil
			case 2:
				return 0, errors.New("boom")
			case 3: // honours its context
				<-ctx.Done()
				return 0, ctx.Err()
			default:
				return 40, nil
			}
		}, scrapesnap.Options{Interval: time.Second, Timeout: 300 * time.Millisecond})
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() { p.Run(ctx); close(done) }()

		synctest.Wait()
		f := p.Freshness()
		if v, ok := p.Holder().Load(); !ok || v != 10 || f.LastSuccess.IsZero() || f.ConsecutiveFailures != 0 {
			t.Fatalf("after success: value=%d ok=%v freshness=%+v", v, ok, f)
		}
		first := f.LastSuccess

		time.Sleep(time.Second)
		synctest.Wait()
		f = p.Freshness()
		if v, _ := p.Holder().Load(); v != 10 || !f.LastSuccess.Equal(first) || f.ConsecutiveFailures != 1 || f.Errors != 1 {
			t.Fatalf("after error: value=%d freshness=%+v", v, f)
		}

		time.Sleep(1500 * time.Millisecond) // the third attempt starts at 2s and times out at 2.3s
		synctest.Wait()
		f = p.Freshness()
		if v, _ := p.Holder().Load(); v != 10 || f.ConsecutiveFailures != 2 || f.Errors != 2 {
			t.Fatalf("after ctx-honouring timeout: value=%d freshness=%+v", v, f)
		}

		time.Sleep(time.Second)
		synctest.Wait()
		f = p.Freshness()
		if v, _ := p.Holder().Load(); v != 40 || f.ConsecutiveFailures != 0 || f.Errors != 2 || !f.LastSuccess.After(first) {
			t.Fatalf("after recovery: value=%d freshness=%+v", v, f)
		}
		cancel()
		<-done
	})
}

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *fakeClock) add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

// A wall-clock jump longer than the interval (a sleep and wake) triggers a
// collection on the next check; a snapshot taken before it is not fresh.
func TestPollerCollectsAfterWallClockJump(t *testing.T) {
	clk := &fakeClock{t: time.Unix(1000, 0)}
	calls := make(chan struct{}, 10)
	p := scrapesnap.NewPoller(func(context.Context) (int, error) {
		calls <- struct{}{}
		return 1, nil
	}, scrapesnap.Options{Interval: 10 * time.Minute, CheckEvery: 2 * time.Millisecond, Now: clk.Now})
	startPoller(t, p)

	wait := func(want bool, msg string) {
		t.Helper()
		select {
		case <-calls:
			if !want {
				t.Fatal("unexpected collection: " + msg)
			}
		case <-time.After(time.Second):
			if want {
				t.Fatal("no collection: " + msg)
			}
		}
	}
	wait(true, "startup")
	wait(false, "within the interval")
	clk.add(11 * time.Minute)
	wait(true, "after a wall-clock jump past the interval")
}

func TestPollerDefaults(t *testing.T) {
	p := scrapesnap.NewPoller(func(context.Context) (int, error) { return 1, nil }, scrapesnap.Options{})
	if f := p.Freshness(); !f.LastAttempt.IsZero() {
		t.Fatalf("fresh poller: %+v", f)
	}
	if _, ok := p.Holder().Load(); ok {
		t.Fatal("Load before any publish reported a value")
	}
	// A zero Interval defaults to one minute and still collects at once.
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() { p.Run(ctx); close(done) }()
		synctest.Wait()
		if v, ok := p.Holder().Load(); !ok || v != 1 {
			t.Errorf("value = %d, %v", v, ok)
		}
		cancel()
		<-done
	})
}

func TestWriteFreshnessGolden(t *testing.T) {
	var b bytes.Buffer
	before := scrapesnap.Freshness{LastAttempt: time.Unix(1700000000, 500_000_000), LastDuration: 1500 * time.Millisecond, ConsecutiveFailures: 1, Errors: 1}
	if err := scrapesnap.WriteFreshness(&b, "demo", before); err != nil {
		t.Fatal(err)
	}
	const wantBefore = `# HELP demo_last_attempt_timestamp_seconds Unix time of the latest collect attempt.
# TYPE demo_last_attempt_timestamp_seconds gauge
demo_last_attempt_timestamp_seconds 1700000000.5
# HELP demo_collect_duration_seconds Wall time of the latest collect attempt.
# TYPE demo_collect_duration_seconds gauge
demo_collect_duration_seconds 1.5
# HELP demo_collect_errors_total Failed collect attempts, including abandoned ones.
# TYPE demo_collect_errors_total counter
demo_collect_errors_total 1
`
	if b.String() != wantBefore {
		t.Errorf("before first success:\n%s\nwant:\n%s", b.String(), wantBefore)
	}

	b.Reset()
	after := before
	after.LastSuccess = time.Unix(1700000001, 0)
	if err := scrapesnap.WriteFreshness(&b, "demo", after); err != nil {
		t.Fatal(err)
	}
	const wantLine = "demo_last_success_timestamp_seconds 1700000001\n"
	if !bytes.Contains(b.Bytes(), []byte(wantLine)) {
		t.Errorf("after first success, missing %q in:\n%s", wantLine, b.String())
	}
}

type failWriter struct{}

func (failWriter) Write([]byte) (int, error) { return 0, errors.New("closed") }

func TestWriteFreshnessReportsWriteError(t *testing.T) {
	if err := scrapesnap.WriteFreshness(failWriter{}, "demo", scrapesnap.Freshness{}); err == nil {
		t.Fatal("want the write error")
	}
}

func TestBoundedServesLastGoodOnTimeout(t *testing.T) {
	var calls atomic.Int32
	hold := make(chan struct{})
	b := scrapesnap.NewBounded(20*time.Millisecond, func(context.Context) (int, error) {
		switch calls.Add(1) {
		case 1:
			return 1, nil
		case 2:
			<-hold // ignores ctx: outlives the timeout
			return 2, nil
		default:
			return 3, nil
		}
	})
	if v, err := b.Get(); err != nil || v != 1 {
		t.Fatalf("first Get = %d, %v", v, err)
	}
	if v, err := b.Get(); err != nil || v != 1 {
		t.Fatalf("Get during a hung call = %d, %v, want last good 1", v, err)
	}
	if v, err := b.Get(); err != nil || v != 1 || calls.Load() != 2 {
		t.Fatalf("Get joining the flight = %d, %v, calls=%d, want 1 and 2 calls", v, err, calls.Load())
	}
	close(hold)
	deadline := time.Now().Add(2 * time.Second)
	for {
		v, err := b.Get()
		if err == nil && v >= 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("never recovered: %d, %v", v, err)
		}
	}
}

func TestBoundedErrorsBeforeFirstGoodValue(t *testing.T) {
	hold := make(chan struct{})
	t.Cleanup(func() { close(hold) })
	b := scrapesnap.NewBounded(10*time.Millisecond, func(context.Context) (int, error) { <-hold; return 1, nil })
	if _, err := b.Get(); err == nil {
		t.Fatal("want a timeout error before any good value")
	}
	wantErr := errors.New("down")
	b2 := scrapesnap.NewBounded(time.Second, func(context.Context) (int, error) { return 0, wantErr })
	if _, err := b2.Get(); !errors.Is(err, wantErr) {
		t.Fatalf("err = %v, want %v", err, wantErr)
	}
}
