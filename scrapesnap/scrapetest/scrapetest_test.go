package scrapetest_test

import (
	"context"
	"fmt"
	"net/http"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/phillipgreenii/x/scrapesnap/scrapetest"
)

// recorder is a testing.TB that records failures instead of failing the real
// test, and ends the calling goroutine on Fatalf like the real one.
type recorder struct {
	testing.TB
	mu     sync.Mutex
	failed bool
	msgs   []string
}

func (r *recorder) record(s string) {
	r.mu.Lock()
	r.failed = true
	r.msgs = append(r.msgs, s)
	r.mu.Unlock()
}
func (r *recorder) Errorf(f string, a ...any) { r.record(fmt.Sprintf(f, a...)) }
func (r *recorder) Fatalf(f string, a ...any) { r.record(fmt.Sprintf(f, a...)); runtime.Goexit() }
func (r *recorder) FailNow()                  { r.mu.Lock(); r.failed = true; r.mu.Unlock(); runtime.Goexit() }
func (r *recorder) Failed() bool              { r.mu.Lock(); defer r.mu.Unlock(); return r.failed }
func (r *recorder) text() string              { r.mu.Lock(); defer r.mu.Unlock(); return strings.Join(r.msgs, "\n") }

// run executes f against a recorder and reports whether it failed and why.
func run(t *testing.T, f func(rec *recorder)) (failed bool, msgs string) {
	t.Helper()
	rec := &recorder{TB: t}
	done := make(chan struct{})
	go func() { defer close(done); f(rec) }()
	<-done
	return rec.Failed(), rec.text()
}

// fixture is a collector loop plus a store the handler reads.
type fixture struct {
	g *scrapetest.Gate

	mu    sync.Mutex // the "store" lock
	value string
}

const (
	freshness = "demo_last_success_timestamp_seconds"
)

func (f *fixture) get() string { f.mu.Lock(); defer f.mu.Unlock(); return f.value }

// loop is the background collector: its first call publishes "v1"; a later
// call holds the gate and, once released, publishes "v2".
func (f *fixture) loop(ctx context.Context, hold func(context.Context) error, lockWhileHeld bool) {
	for i := 0; i < 2; i++ {
		if lockWhileHeld && i == 1 {
			f.mu.Lock()
			_ = hold(ctx)
			f.value = "v2"
			f.mu.Unlock()
			return
		}
		_ = hold(ctx)
		f.mu.Lock()
		f.value = fmt.Sprintf("v%d", i+1)
		f.mu.Unlock()
	}
}

func body(v string) string { return freshness + " 123\ndemo_value " + v + "\n" }

func handlers(f *fixture) map[string]http.Handler {
	return map[string]http.Handler{
		// reads the published value only
		"holder": http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprint(w, body(f.get()))
		}),
		// runs the gated collect inline
		"inline": http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = f.g.Hold(context.Background())
			fmt.Fprint(w, body("inline"))
		}),
		// waits on a mutex the held collector owns
		"lock": http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprint(w, body(f.get()))
		}),
	}
}

func newFixture(t testing.TB, opts ...scrapetest.GateOption) *fixture {
	return &fixture{g: scrapetest.NewGate(t, opts...)}
}

func TestScrapeNotBlocked(t *testing.T) {
	guard := scrapetest.WithHangGuard(300 * time.Millisecond)

	t.Run("a passes for a Holder-backed handler", func(t *testing.T) {
		failed, msgs := run(t, func(rec *recorder) {
			f := newFixture(rec, scrapetest.HoldFrom(2))
			go f.loop(context.Background(), f.g.Hold, false)
			scrapetest.ScrapeNotBlocked(rec, handlers(f)["holder"], "/metrics", f.g, guard,
				scrapetest.WantSeries(freshness), scrapetest.WantAfterRelease("demo_value v2"))
		})
		if failed {
			t.Fatalf("want pass, got:\n%s", msgs)
		}
	})

	t.Run("b fails for a handler that calls the gated collect inline", func(t *testing.T) {
		failed, msgs := run(t, func(rec *recorder) {
			f := newFixture(rec, scrapetest.HoldFrom(2))
			go f.loop(context.Background(), f.g.Hold, false)
			scrapetest.ScrapeNotBlocked(rec, handlers(f)["inline"], "/metrics", f.g, guard,
				scrapetest.WantSeries(freshness))
		})
		if !failed || !strings.Contains(msgs, "did not return") {
			t.Fatalf("want a hang failure, got failed=%v:\n%s", failed, msgs)
		}
	})

	t.Run("c fails for a handler that waits on a mutex the held collector owns", func(t *testing.T) {
		failed, msgs := run(t, func(rec *recorder) {
			f := newFixture(rec, scrapetest.HoldFrom(2))
			go f.loop(context.Background(), f.g.Hold, true)
			scrapetest.ScrapeNotBlocked(rec, handlers(f)["lock"], "/metrics", f.g, guard,
				scrapetest.WantSeries(freshness))
		})
		if !failed || !strings.Contains(msgs, "did not return") {
			t.Fatalf("want a hang failure, got failed=%v:\n%s", failed, msgs)
		}
	})

	t.Run("d fails when the gate is never entered", func(t *testing.T) {
		failed, msgs := run(t, func(rec *recorder) {
			f := newFixture(rec)
			scrapetest.ScrapeNotBlocked(rec, handlers(f)["holder"], "/metrics", f.g, guard,
				scrapetest.WantSeries(freshness))
		})
		const want = "gate never entered: the collector runs only when scraped (coupled), or the test did not start the background loop"
		if !failed || !strings.Contains(msgs, want) {
			t.Fatalf("want %q, got failed=%v:\n%s", want, failed, msgs)
		}
	})

	t.Run("e fails when no WantBody is given", func(t *testing.T) {
		failed, msgs := run(t, func(rec *recorder) {
			f := newFixture(rec, scrapetest.HoldFrom(2))
			scrapetest.ScrapeNotBlocked(rec, handlers(f)["holder"], "/metrics", f.g, guard)
		})
		if !failed || !strings.Contains(msgs, "WantBody or WantSeries is required") {
			t.Fatalf("got failed=%v:\n%s", failed, msgs)
		}
	})

	t.Run("f fails when WantAfterRelease never appears", func(t *testing.T) {
		failed, msgs := run(t, func(rec *recorder) {
			f := newFixture(rec, scrapetest.HoldFrom(2))
			go f.loop(context.Background(), f.g.Hold, false)
			scrapetest.ScrapeNotBlocked(rec, handlers(f)["holder"], "/metrics", f.g, guard,
				scrapetest.WantSeries(freshness), scrapetest.WantAfterRelease("demo_value never"))
		})
		if !failed || !strings.Contains(msgs, "after release the scrape never showed") {
			t.Fatalf("got failed=%v:\n%s", failed, msgs)
		}
	})

	t.Run("g HoldFrom(2) serves last_success while held", func(t *testing.T) {
		failed, msgs := run(t, func(rec *recorder) {
			f := newFixture(rec, scrapetest.HoldFrom(2))
			go f.loop(context.Background(), f.g.Hold, false)
			scrapetest.ScrapeNotBlocked(rec, handlers(f)["holder"], "/metrics", f.g, guard,
				scrapetest.WantBody(freshness+" 123", "demo_value v1"))
		})
		if failed {
			t.Fatalf("want pass, got:\n%s", msgs)
		}
	})

	t.Run("h IgnoreContext with a bounded handler passes", func(t *testing.T) {
		failed, msgs := run(t, func(rec *recorder) {
			f := newFixture(rec, scrapetest.HoldFrom(2), scrapetest.IgnoreContext())
			go f.loop(context.Background(), f.g.Hold, false)
			// A bounded handler: it waits on a worker for at most 30 ms
			// (a tenth of the guard), then serves the last good value.
			h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				worker := make(chan struct{})
				go func() { _ = f.g.Hold(r.Context()); close(worker) }()
				select {
				case <-worker:
				case <-time.After(30 * time.Millisecond):
				}
				fmt.Fprint(w, body(f.get()))
			})
			scrapetest.ScrapeNotBlocked(rec, h, "/metrics", f.g, guard,
				scrapetest.WithRequest(func(r *http.Request) { r.Header.Set("X-Prometheus-Scrape-Timeout-Seconds", "0.03") }),
				scrapetest.WantSeries(freshness))
		})
		if failed {
			t.Fatalf("want pass, got:\n%s", msgs)
		}
	})

	t.Run("a non-200 scrape fails", func(t *testing.T) {
		failed, msgs := run(t, func(rec *recorder) {
			f := newFixture(rec, scrapetest.HoldFrom(2))
			go f.loop(context.Background(), f.g.Hold, false)
			h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Error(w, "x", 503) })
			scrapetest.ScrapeNotBlocked(rec, h, "/metrics", f.g, guard, scrapetest.WantBody("x"))
		})
		if !failed || !strings.Contains(msgs, "status 503") {
			t.Fatalf("got failed=%v:\n%s", failed, msgs)
		}
	})

	t.Run("a missing series fails", func(t *testing.T) {
		failed, msgs := run(t, func(rec *recorder) {
			f := newFixture(rec, scrapetest.HoldFrom(2))
			go f.loop(context.Background(), f.g.Hold, false)
			scrapetest.ScrapeNotBlocked(rec, handlers(f)["holder"], "/metrics", f.g, guard,
				scrapetest.WantSeries("demo_missing"), scrapetest.WantBody("absent"))
		})
		if !failed || !strings.Contains(msgs, `series "demo_missing"`) || !strings.Contains(msgs, `"absent"`) {
			t.Fatalf("got failed=%v:\n%s", failed, msgs)
		}
	})
}

func TestCollectNotBlocked(t *testing.T) {
	guard := scrapetest.WithHangGuard(300 * time.Millisecond)
	names := []string{freshness, "demo_value"}

	t.Run("a passes for a Holder-backed reader", func(t *testing.T) {
		failed, msgs := run(t, func(rec *recorder) {
			f := newFixture(rec, scrapetest.HoldFrom(2))
			go f.loop(context.Background(), f.g.Hold, false)
			scrapetest.CollectNotBlocked(rec, func(context.Context) ([]string, error) {
				return append([]string{}, names...), nil
			}, f.g, guard, scrapetest.WantSeries(freshness),
				scrapetest.WantAfterRelease("demo_value"))
		})
		if failed {
			t.Fatalf("want pass, got:\n%s", msgs)
		}
	})

	t.Run("b fails for a reader that calls the gated collect inline", func(t *testing.T) {
		failed, msgs := run(t, func(rec *recorder) {
			f := newFixture(rec, scrapetest.HoldFrom(2))
			go f.loop(context.Background(), f.g.Hold, false)
			scrapetest.CollectNotBlocked(rec, func(ctx context.Context) ([]string, error) {
				_ = f.g.Hold(context.Background())
				return names, nil
			}, f.g, guard, scrapetest.WantSeries(freshness))
		})
		if !failed || !strings.Contains(msgs, "did not return") {
			t.Fatalf("got failed=%v:\n%s", failed, msgs)
		}
	})

	t.Run("c fails for a reader that waits on a mutex the held collector owns", func(t *testing.T) {
		failed, msgs := run(t, func(rec *recorder) {
			f := newFixture(rec, scrapetest.HoldFrom(2))
			go f.loop(context.Background(), f.g.Hold, true)
			scrapetest.CollectNotBlocked(rec, func(context.Context) ([]string, error) {
				_ = f.get()
				return names, nil
			}, f.g, guard, scrapetest.WantSeries(freshness))
		})
		if !failed || !strings.Contains(msgs, "did not return") {
			t.Fatalf("got failed=%v:\n%s", failed, msgs)
		}
	})

	t.Run("d fails when the gate is never entered", func(t *testing.T) {
		failed, msgs := run(t, func(rec *recorder) {
			f := newFixture(rec)
			scrapetest.CollectNotBlocked(rec, func(context.Context) ([]string, error) { return names, nil },
				f.g, guard, scrapetest.WantSeries(freshness))
		})
		if !failed || !strings.Contains(msgs, "gate never entered: the collector runs only when scraped (coupled), or the test did not start the background loop") {
			t.Fatalf("got failed=%v:\n%s", failed, msgs)
		}
	})

	t.Run("e fails when no WantBody or WantSeries is given", func(t *testing.T) {
		failed, _ := run(t, func(rec *recorder) {
			f := newFixture(rec, scrapetest.HoldFrom(2))
			scrapetest.CollectNotBlocked(rec, func(context.Context) ([]string, error) { return names, nil }, f.g, guard)
		})
		if !failed {
			t.Fatal("want failure")
		}
	})

	t.Run("f fails when WantAfterRelease never appears", func(t *testing.T) {
		failed, msgs := run(t, func(rec *recorder) {
			f := newFixture(rec, scrapetest.HoldFrom(2))
			go f.loop(context.Background(), f.g.Hold, false)
			scrapetest.CollectNotBlocked(rec, func(context.Context) ([]string, error) { return names, nil },
				f.g, guard, scrapetest.WantBody(freshness), scrapetest.WantAfterRelease("never"))
		})
		if !failed || !strings.Contains(msgs, "after release the scrape never showed") {
			t.Fatalf("got failed=%v:\n%s", failed, msgs)
		}
	})

	t.Run("g a collect error fails", func(t *testing.T) {
		failed, msgs := run(t, func(rec *recorder) {
			f := newFixture(rec, scrapetest.HoldFrom(2))
			go f.loop(context.Background(), f.g.Hold, false)
			scrapetest.CollectNotBlocked(rec, func(context.Context) ([]string, error) { return nil, fmt.Errorf("broken") },
				f.g, guard, scrapetest.WantBody("x"))
		})
		if !failed || !strings.Contains(msgs, "broken") {
			t.Fatalf("got failed=%v:\n%s", failed, msgs)
		}
	})

	t.Run("h IgnoreContext with a bounded reader passes", func(t *testing.T) {
		failed, msgs := run(t, func(rec *recorder) {
			f := newFixture(rec, scrapetest.HoldFrom(2), scrapetest.IgnoreContext())
			go f.loop(context.Background(), f.g.Hold, false)
			scrapetest.CollectNotBlocked(rec, func(context.Context) ([]string, error) {
				worker := make(chan struct{})
				go func() { _ = f.g.Hold(context.Background()); close(worker) }()
				select {
				case <-worker:
				case <-time.After(30 * time.Millisecond):
				}
				return names, nil
			}, f.g, guard, scrapetest.WantSeries(freshness))
		})
		if failed {
			t.Fatalf("want pass, got:\n%s", msgs)
		}
	})
}

func TestGateHoldHonoursContextUnlessIgnored(t *testing.T) {
	g := scrapetest.NewGate(t)
	ctx, cancel := context.WithCancel(context.Background())
	errc := make(chan error, 1)
	go func() { errc <- g.Hold(ctx) }()
	<-g.Entered()
	cancel()
	if err := <-errc; err == nil {
		t.Fatal("held call ignored its cancelled context")
	}
	g.Release()
	g.Release() // idempotent
	if err := g.Hold(context.Background()); err != nil {
		t.Fatalf("Hold after release = %v", err)
	}
}
