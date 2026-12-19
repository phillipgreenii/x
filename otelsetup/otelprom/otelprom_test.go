package otelprom_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/phillipgreenii/x/otelsetup"
	"github.com/phillipgreenii/x/otelsetup/otelprom"
	"github.com/prometheus/common/expfmt"
	"github.com/prometheus/common/model"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/sdk/resource"
	semconv "go.opentelemetry.io/otel/semconv/v1.40.0"
)

func scrape(t *testing.T, h http.Handler) string {
	t.Helper()
	srv := httptest.NewServer(h)
	defer srv.Close()
	resp, err := http.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return string(b)
}

func TestScrapeServesCatalogInstruments(t *testing.T) {
	p, err := otelprom.New(otelprom.WithResource(resource.NewSchemaless(semconv.ServiceName("svc"))))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = p.Shutdown(context.Background()) }()
	m := p.Meter("t")
	ctx := context.Background()

	for _, spec := range otelsetup.Metrics {
		switch spec.Kind {
		case "counter":
			c, _ := m.Int64Counter(spec.Name, metric.WithUnit(spec.Unit))
			c.Add(ctx, 2, metric.WithAttributes(attribute.String("k", "v")))
		case "histogram":
			h, _ := m.Float64Histogram(spec.Name, metric.WithUnit(spec.Unit))
			h.Record(ctx, 400)
		}
	}

	body := scrape(t, p.Handler)
	parser := expfmt.NewTextParser(model.UTF8Validation)
	fams, err := parser.TextToMetricFamilies(strings.NewReader(body))
	if err != nil {
		t.Fatalf("scrape is not valid Prometheus text: %v\n%s", err, body)
	}
	if _, ok := fams["nix_derivations_total"]; !ok {
		t.Errorf("counter nix.derivations not exposed as nix_derivations_total; got %v", keys(fams))
	}
	if _, ok := fams["pn_command_duration_seconds"]; !ok {
		t.Errorf("histogram pn.command.duration not exposed; got %v", keys(fams))
	}
	// pn.plan.builds declares catalog buckets: 400 is an exact le-inclusive edge.
	if !strings.Contains(body, `pn_plan_builds_bucket{`) || !strings.Contains(body, `le="400"} 1`) {
		t.Errorf("catalog buckets not applied to pn.plan.builds:\n%s", body)
	}
	if !strings.Contains(body, `le="0.01"`) {
		t.Errorf("default second-based buckets not applied:\n%s", body)
	}
}

func keys[V any](m map[string]V) []model.LabelValue {
	var out []model.LabelValue
	for k := range m {
		out = append(out, model.LabelValue(k))
	}
	return out
}

var adviceBounds = []float64{100, 3600000}

// recordAdvice records one value in a histogram that is not in the catalog,
// created with its own bucket advice, and returns the scrape body.
func recordAdvice(t *testing.T, opts ...otelprom.Option) string {
	t.Helper()
	p, err := otelprom.New(opts...)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = p.Shutdown(context.Background()) }()
	h, err := p.Meter("t").Float64Histogram("svc.latency", metric.WithUnit("ms"),
		metric.WithExplicitBucketBoundaries(adviceBounds...))
	if err != nil {
		t.Fatal(err)
	}
	h.Record(context.Background(), 150)
	// catalog histogram with its own buckets, plus advice that must lose.
	c, _ := p.Meter("t").Float64Histogram("pn.plan.builds", metric.WithUnit("{derivation}"),
		metric.WithExplicitBucketBoundaries(7, 8))
	c.Record(context.Background(), 400)
	return scrape(t, p.Handler)
}

func TestDefaultModeForcesDefaultBucketsOverAdvice(t *testing.T) {
	body := recordAdvice(t)
	if !strings.Contains(body, `svc_latency_milliseconds_bucket{`) || !strings.Contains(body, `le="0.01"`) {
		t.Errorf("default boundaries not forced:\n%s", body)
	}
	if strings.Contains(body, `svc_latency_milliseconds_bucket{le="100"`) {
		t.Errorf("caller advice leaked in default mode:\n%s", body)
	}
	if !strings.Contains(body, `pn_plan_builds_bucket{`) || !strings.Contains(body, `le="400"} 1`) {
		t.Errorf("catalog buckets lost in default mode:\n%s", body)
	}
}

func TestInstrumentBucketsKeepsAdviceForNonCatalogHistogram(t *testing.T) {
	body := recordAdvice(t, otelprom.WithInstrumentBuckets())
	if !strings.Contains(body, `le="100"`) || !strings.Contains(body, `le="3.6e+06"`) {
		t.Errorf("caller advice not kept:\n%s", body)
	}
	if strings.Contains(body, `svc_latency_milliseconds_bucket{le="0.01"`) {
		t.Errorf("default boundaries forced despite WithInstrumentBuckets:\n%s", body)
	}
}

func scrapeWith(t *testing.T, opts ...otelprom.Option) string {
	t.Helper()
	opts = append(opts, otelprom.WithResource(resource.NewSchemaless(semconv.ServiceName("svc"))))
	p, err := otelprom.New(opts...)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = p.Shutdown(context.Background()) }()
	c, _ := p.Meter("t").Int64Counter("nix.derivations", metric.WithUnit("s"))
	c.Add(context.Background(), 1)
	return scrape(t, p.Handler)
}

func TestScopeInfoPresentByDefault(t *testing.T) {
	body := scrapeWith(t)
	for _, want := range []string{"otel_scope_name=", "otel_scope_version", "otel_scope_info"} {
		if !strings.Contains(body, want) {
			t.Errorf("default scrape lacks %q:\n%s", want, body)
		}
	}
}

func TestWithoutScopeInfo(t *testing.T) {
	body := scrapeWith(t, otelprom.WithoutScopeInfo())
	for _, bad := range []string{"otel_scope_name", "otel_scope_version", "otel_scope_info"} {
		if strings.Contains(body, bad) {
			t.Errorf("scrape still has %q:\n%s", bad, body)
		}
	}
	if !strings.Contains(body, "nix_derivations") {
		t.Errorf("metric missing:\n%s", body)
	}
}

func TestTargetInfoPresentByDefaultAndDroppedWithout(t *testing.T) {
	if body := scrapeWith(t); !strings.Contains(body, "target_info") {
		t.Errorf("default scrape lacks target_info:\n%s", body)
	}
	if body := scrapeWith(t, otelprom.WithoutTargetInfo()); strings.Contains(body, "target_info") {
		t.Errorf("target_info present with WithoutTargetInfo:\n%s", body)
	}
}

func TestNameSuffixOptions(t *testing.T) {
	if body := scrapeWith(t); !strings.Contains(body, "nix_derivations_seconds_total") {
		t.Errorf("default names lack unit and _total suffixes:\n%s", body)
	}
	body := scrapeWith(t, otelprom.WithoutUnits(), otelprom.WithoutCounterSuffixes())
	if !strings.Contains(body, "nix_derivations{") || strings.Contains(body, "_total") || strings.Contains(body, "_seconds") {
		t.Errorf("suffixes not dropped:\n%s", body)
	}
}

func TestInstrumentBucketsCatalogHistogramKeepsCatalogBuckets(t *testing.T) {
	body := recordAdvice(t, otelprom.WithInstrumentBuckets())
	if !strings.Contains(body, `pn_plan_builds_bucket{`) || !strings.Contains(body, `le="400"} 1`) {
		t.Errorf("catalog buckets not applied in instrument mode:\n%s", body)
	}
	if strings.Contains(body, `pn_plan_builds_bucket{le="7"`) {
		t.Errorf("instrument advice overrode catalog buckets:\n%s", body)
	}
}
