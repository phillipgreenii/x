// Package otelprom adds a Prometheus scrape reader for daemons, the
// counterpart of otelsetup's OTLP push and spool transports.
//
// It is a separate subpackage on purpose: the OTel Prometheus exporter and
// client_golang are recorded in the go.mod/go.sum of only those consumers that
// import this package (x ADR 0002's pruned-module-graph finding), never of a
// consumer that imports otelsetup alone. otelprom imports otelsetup (for the
// default histogram buckets and the metrics catalog); otelsetup never imports
// otelprom.
//
// New builds a MeterProvider whose only reader is a pull reader that serves
// the Prometheus text format through Provider.Handler. Histograms get the same
// explicit second-based boundaries as otelsetup.Init (catalog Buckets win), so
// instrument names and buckets match the push path. WithInstrumentBuckets
// opts out of that for histograms the catalog does not name: the boundaries
// the caller gave the instrument (metric.WithExplicitBucketBoundaries) are
// kept. Names are translated by
// the exporter: "pn.command.duration" with unit "s" is exposed as
// pn_command_duration_seconds, and a monotonic counter gains a "_total" suffix.
// WithoutUnits and WithoutCounterSuffixes keep an adopter's existing names;
// WithoutScopeInfo and WithoutTargetInfo drop the scope and target_info series.
package otelprom

import (
	"fmt"
	"net/http"

	"github.com/phillipgreenii/x/otelsetup"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	otelprometheus "go.opentelemetry.io/otel/exporters/prometheus"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"
)

// Provider is a MeterProvider with a Prometheus scrape endpoint.
type Provider struct {
	// MeterProvider creates instruments; Shutdown it on exit.
	*sdkmetric.MeterProvider
	// Handler serves the scrape endpoint (mount it at /metrics).
	Handler http.Handler
	// Registry is the Prometheus registry the reader collects into; callers
	// MAY register further collectors on it.
	Registry *prometheus.Registry
}

type options struct {
	buckets          []float64
	instrumentAdvice bool
	res              *resource.Resource
	exporter         []otelprometheus.Option
}

// Option customizes New.
type Option func(*options)

// WithHistogramBuckets overrides the default histogram boundaries (seconds).
func WithHistogramBuckets(b []float64) Option { return func(o *options) { o.buckets = b } }

// WithInstrumentBuckets keeps the per-instrument bucket boundaries a caller
// declares with metric.WithExplicitBucketBoundaries for every histogram that
// is not named in otelsetup.Metrics, instead of forcing the default (or
// WithHistogramBuckets) boundaries on it. A histogram named in the catalog is
// unchanged: it keeps its catalog Buckets, or the default boundaries when its
// entry declares none. Without this option every histogram gets the forced
// boundaries, which override any instrument-level advice.
func WithInstrumentBuckets() Option { return func(o *options) { o.instrumentAdvice = true } }

// WithResource sets the resource (service.name and so on). Without it the
// SDK default resource is used.
func WithResource(r *resource.Resource) Option { return func(o *options) { o.res = r } }

// WithoutScopeInfo drops the otel_scope_name and otel_scope_version labels and
// the otel_scope_info series from the scrape output. It forwards the OTel
// Prometheus exporter option of the same name; by default they are present.
func WithoutScopeInfo() Option {
	return func(o *options) { o.exporter = append(o.exporter, otelprometheus.WithoutScopeInfo()) }
}

// WithoutTargetInfo drops the target_info series (the resource attributes)
// from the scrape output. It forwards the exporter option of the same name.
func WithoutTargetInfo() Option {
	return func(o *options) { o.exporter = append(o.exporter, otelprometheus.WithoutTargetInfo()) }
}

// WithoutUnits stops the exporter appending the unit to metric names, so
// pn.command.duration with unit "s" is exposed as pn_command_duration rather
// than pn_command_duration_seconds. It forwards the exporter option of the
// same name, for an adopter that must keep its existing names.
func WithoutUnits() Option {
	return func(o *options) { o.exporter = append(o.exporter, otelprometheus.WithoutUnits()) }
}

// WithoutCounterSuffixes stops the exporter appending "_total" to monotonic
// counters. It forwards the exporter option of the same name, for an adopter
// that must keep its existing names.
func WithoutCounterSuffixes() Option {
	return func(o *options) { o.exporter = append(o.exporter, otelprometheus.WithoutCounterSuffixes()) }
}

// New builds the provider and its scrape handler. It registers nothing in the
// global Prometheus registry and does not install a global MeterProvider.
func New(opts ...Option) (*Provider, error) {
	o := options{buckets: otelsetup.DefaultHistogramBuckets}
	for _, f := range opts {
		f(&o)
	}
	reg := prometheus.NewRegistry()
	reader, err := otelprometheus.New(append([]otelprometheus.Option{otelprometheus.WithRegisterer(reg)}, o.exporter...)...)
	if err != nil {
		return nil, fmt.Errorf("otelprom: exporter: %w", err)
	}
	mpOpts := []sdkmetric.Option{
		sdkmetric.WithReader(reader),
		sdkmetric.WithView(histogramView(o.buckets, o.instrumentAdvice)),
	}
	if o.res != nil {
		mpOpts = append(mpOpts, sdkmetric.WithResource(o.res))
	}
	return &Provider{
		MeterProvider: sdkmetric.NewMeterProvider(mpOpts...),
		Handler:       promhttp.HandlerFor(reg, promhttp.HandlerOpts{}),
		Registry:      reg,
	}, nil
}

// histogramView mirrors otelsetup's view: the default boundaries for every
// histogram, except one whose catalog entry declares its own Buckets. With
// keepAdvice, a histogram absent from the catalog is not matched at all, so
// the SDK uses the instrument's own boundary advice.
func histogramView(defaults []float64, keepAdvice bool) sdkmetric.View {
	return func(i sdkmetric.Instrument) (sdkmetric.Stream, bool) {
		if i.Kind != sdkmetric.InstrumentKindHistogram {
			return sdkmetric.Stream{}, false
		}
		b := defaults
		inCatalog := false
		for _, m := range otelsetup.Metrics {
			if m.Name != i.Name {
				continue
			}
			inCatalog = true
			if len(m.Buckets) > 0 {
				b = m.Buckets
			}
			break
		}
		if keepAdvice && !inCatalog {
			return sdkmetric.Stream{}, false
		}
		return sdkmetric.NewView(
			sdkmetric.Instrument{Kind: sdkmetric.InstrumentKindHistogram, Name: i.Name},
			sdkmetric.Stream{Aggregation: sdkmetric.AggregationExplicitBucketHistogram{Boundaries: b}},
		)(i)
	}
}
