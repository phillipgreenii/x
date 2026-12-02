package otelsnap_test

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/phillipgreenii/x/scrapesnap"
	"github.com/phillipgreenii/x/scrapesnap/otelsnap"
	"github.com/phillipgreenii/x/scrapesnap/scrapetest"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
)

func setup(t *testing.T, src func() scrapesnap.Freshness) func(context.Context) ([]string, error) {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = mp.Shutdown(context.Background()) })
	if _, err := otelsnap.RegisterFreshness(mp.Meter("test"), "demo", src); err != nil {
		t.Fatal(err)
	}
	return otelsnap.Names(reader)
}

func TestRegisterFreshnessRegistersFourSeries(t *testing.T) {
	f := scrapesnap.Freshness{LastAttempt: time.Unix(10, 0), LastSuccess: time.Unix(9, 0), LastDuration: time.Second, Errors: 2}
	names, err := setup(t, func() scrapesnap.Freshness { return f })(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"demo_collect_duration_seconds", "demo_collect_errors_total",
		"demo_last_attempt_timestamp_seconds", "demo_last_success_timestamp_seconds",
	}
	if !slices.Equal(names, want) {
		t.Fatalf("names = %v, want %v", names, want)
	}
}

func TestLastSuccessAbsentBeforeFirstSuccess(t *testing.T) {
	names, err := setup(t, func() scrapesnap.Freshness { return scrapesnap.Freshness{} })(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(names, "demo_last_success_timestamp_seconds") || len(names) != 3 {
		t.Fatalf("names = %v, want three series without last_success", names)
	}
}

func TestNamesUsableByCollectNotBlocked(t *testing.T) {
	p := scrapesnap.NewPoller(func(ctx context.Context) (int, error) { return 1, nil },
		scrapesnap.Options{Interval: time.Hour})
	collect := setup(t, p.Freshness)
	g := scrapetest.NewGate(t, scrapetest.HoldFrom(1))
	go func() { _ = g.Hold(context.Background()) }()
	scrapetest.CollectNotBlocked(t, collect, g,
		scrapetest.WantSeries("demo_collect_errors_total"))
}
