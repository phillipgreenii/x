package scrapetest

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

const neverEntered = "gate never entered: the collector runs only when scraped (coupled), or the test did not start the background loop"

type config struct {
	guard        time.Duration
	request      func(*http.Request)
	body         []string
	series       []string
	afterRelease []string
}

// Option configures ScrapeNotBlocked and CollectNotBlocked.
type Option func(*config)

// WithHangGuard sets the deadline that turns "never returned" into a failure
// (default 10 s). Only failing runs wait for it. A bounded handler's test
// SHOULD set its own bound to at most a tenth of the guard.
func WithHangGuard(d time.Duration) Option { return func(c *config) { c.guard = d } }

// WithRequest edits the scrape request (ScrapeNotBlocked only), for example to
// add X-Prometheus-Scrape-Timeout-Seconds: 0.5.
func WithRequest(f func(*http.Request)) Option { return func(c *config) { c.request = f } }

// WantBody requires each substring in the scrape body (ScrapeNotBlocked) or in
// the series names joined by newlines (CollectNotBlocked) while the gate is
// held. At least one of WantBody and WantSeries is required.
func WantBody(substr ...string) Option {
	return func(c *config) { c.body = append(c.body, substr...) }
}

// WantSeries requires each series name in the scrape or collect result while
// the gate is held, so a wedged collector still shows its stale last_success
// series and a stale-data alert can fire. A name matches a body line that
// equals it or starts with it followed by a space or "{"; for
// CollectNotBlocked it matches a returned name that equals it.
func WantSeries(names ...string) Option {
	return func(c *config) { c.series = append(c.series, names...) }
}

// WantAfterRelease releases the gate after the verdict and polls (within the
// guard) until the scrape shows every substring, proving that the gated
// dependency feeds the scrape.
func WantAfterRelease(substr ...string) Option {
	return func(c *config) { c.afterRelease = append(c.afterRelease, substr...) }
}

func newConfig(t testing.TB, opts []Option) *config {
	t.Helper()
	c := &config{guard: 10 * time.Second}
	for _, o := range opts {
		o(c)
	}
	if len(c.body) == 0 && len(c.series) == 0 {
		t.Fatalf("scrapetest: WantBody or WantSeries is required: assert that the previous freshness series is still served")
	}
	return c
}

// result is what one scrape returned.
type result struct {
	status int // 0 for CollectNotBlocked
	body   string
	err    error
}

// verdict runs one scrape while the gate is held and fails the test unless it
// returns within the guard and meets every want.
func verdict(t testing.TB, g *Gate, c *config, scrape func(context.Context) result) {
	t.Helper()
	defer g.Release()

	timer := time.NewTimer(c.guard)
	defer timer.Stop()
	select {
	case <-g.Entered():
	case <-timer.C:
		t.Fatalf("scrapetest: %s", neverEntered)
	}

	ctx, cancel := context.WithTimeout(context.Background(), c.guard)
	defer cancel()
	done := make(chan result, 1)
	go func() { done <- scrape(ctx) }()

	var r result
	select {
	case r = <-done:
	case <-timer.C:
		t.Fatalf("scrapetest: the scrape did not return within %s while the gate was held: it waits on the gated dependency", c.guard)
	}
	check(t, c, r)

	if len(c.afterRelease) == 0 {
		return
	}
	g.Release()
	for {
		r = scrape(ctx)
		if r.err == nil && containsAll(r.body, c.afterRelease) {
			return
		}
		if ctx.Err() != nil {
			t.Fatalf("scrapetest: after release the scrape never showed %q within %s; last body:\n%s", c.afterRelease, c.guard, r.body)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func check(t testing.TB, c *config, r result) {
	t.Helper()
	if r.err != nil {
		t.Fatalf("scrapetest: the scrape failed while the gate was held: %v", r.err)
	}
	if r.status != 0 && r.status != http.StatusOK {
		t.Fatalf("scrapetest: the scrape returned status %d, want 200; body:\n%s", r.status, r.body)
	}
	bad := false
	for _, s := range c.body {
		if !strings.Contains(r.body, s) {
			bad = true
			t.Errorf("scrapetest: the scrape does not contain %q; body:\n%s", s, r.body)
		}
	}
	for _, name := range c.series {
		if !hasSeries(r.body, name) {
			bad = true
			t.Errorf("scrapetest: the scrape does not serve series %q; body:\n%s", name, r.body)
		}
	}
	if bad {
		t.FailNow()
	}
}

func hasSeries(body, name string) bool {
	return slices.ContainsFunc(strings.Split(body, "\n"), func(l string) bool {
		return l == name || strings.HasPrefix(l, name+" ") || strings.HasPrefix(l, name+"{")
	})
}

func containsAll(body string, subs []string) bool {
	return !slices.ContainsFunc(subs, func(s string) bool { return !strings.Contains(body, s) })
}

// ScrapeNotBlocked asserts that h answers GET path while g is held. It waits
// for g to be entered (the test starts the background loop first), runs the
// scrape, and passes only if the scrape returns 200 with the wanted series
// while the gate is still held. See the package comment and the Option
// functions.
func ScrapeNotBlocked(t testing.TB, h http.Handler, path string, g *Gate, opts ...Option) {
	t.Helper()
	c := newConfig(t, opts)
	verdict(t, g, c, func(ctx context.Context) result {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, path, nil)
		if err != nil {
			return result{err: err}
		}
		if c.request != nil {
			c.request(req)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		b, err := io.ReadAll(rec.Result().Body)
		return result{status: rec.Code, body: string(b), err: err}
	})
}

// CollectNotBlocked is ScrapeNotBlocked for an in-process reader: collect
// returns the series names a scrape would show (otelsnap.Names for an OTel
// reader).
func CollectNotBlocked(t testing.TB, collect func(context.Context) ([]string, error), g *Gate, opts ...Option) {
	t.Helper()
	c := newConfig(t, opts)
	verdict(t, g, c, func(ctx context.Context) result {
		names, err := collect(ctx)
		return result{body: strings.Join(names, "\n"), err: err}
	})
}
