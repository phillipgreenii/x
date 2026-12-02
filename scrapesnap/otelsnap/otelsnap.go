// Package otelsnap registers scrapesnap freshness as OpenTelemetry
// instruments, and reads instrument names back for scrapetest.
package otelsnap

import (
	"context"
	"sort"

	"github.com/phillipgreenii/x/scrapesnap"
	"go.opentelemetry.io/otel/metric"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

// RegisterFreshness registers the four freshness series on meter, each named
// exactly as scrapesnap.WriteFreshness names it:
//
//	<ns>_last_attempt_timestamp_seconds   Float64ObservableGauge
//	<ns>_last_success_timestamp_seconds   Float64ObservableGauge (not observed before the first success)
//	<ns>_collect_duration_seconds         Float64ObservableGauge
//	<ns>_collect_errors_total             Int64ObservableCounter
//
// src is called once per collection from the SDK's callback and MUST NOT
// block; pass a Poller's Freshness method.
func RegisterFreshness(meter metric.Meter, ns string, src func() scrapesnap.Freshness) (metric.Registration, error) {
	attempt, err := meter.Float64ObservableGauge(ns+"_last_attempt_timestamp_seconds",
		metric.WithUnit("s"), metric.WithDescription("Unix time of the latest collect attempt."))
	if err != nil {
		return nil, err
	}
	success, err := meter.Float64ObservableGauge(ns+"_last_success_timestamp_seconds",
		metric.WithUnit("s"), metric.WithDescription("Unix time of the latest successful collect."))
	if err != nil {
		return nil, err
	}
	dur, err := meter.Float64ObservableGauge(ns+"_collect_duration_seconds",
		metric.WithUnit("s"), metric.WithDescription("Wall time of the latest collect attempt."))
	if err != nil {
		return nil, err
	}
	errs, err := meter.Int64ObservableCounter(ns+"_collect_errors_total",
		metric.WithDescription("Failed collect attempts, including abandoned ones."))
	if err != nil {
		return nil, err
	}
	return meter.RegisterCallback(func(_ context.Context, o metric.Observer) error {
		f := src()
		o.ObserveFloat64(attempt, float64(f.LastAttempt.UnixNano())/1e9)
		if !f.LastSuccess.IsZero() {
			o.ObserveFloat64(success, float64(f.LastSuccess.UnixNano())/1e9)
		}
		o.ObserveFloat64(dur, f.LastDuration.Seconds())
		o.ObserveInt64(errs, int64(f.Errors))
		return nil
	}, attempt, success, dur, errs)
}

// Names returns a collect function for scrapetest.CollectNotBlocked: each
// call runs reader.Collect and returns the sorted instrument names it
// produced, exactly as registered (for example "x_collect_errors_total").
func Names(reader *sdkmetric.ManualReader) func(context.Context) ([]string, error) {
	return func(ctx context.Context) ([]string, error) {
		var rm metricdata.ResourceMetrics
		if err := reader.Collect(ctx, &rm); err != nil {
			return nil, err
		}
		var names []string
		for _, sm := range rm.ScopeMetrics {
			for _, m := range sm.Metrics {
				names = append(names, m.Name)
			}
		}
		sort.Strings(names)
		return names, nil
	}
}
