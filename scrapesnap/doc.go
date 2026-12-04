// Package scrapesnap holds the common core of a background-snapshot exporter:
// a collector runs off the scrape path, publishes its last good value into a
// Holder, and a scrape only ever reads that Holder.
//
// Collecting and serving are independent: a scrape handler or gauge callback
// serves cached values only and never triggers or waits for collection, not
// even with a deadline. Live collection belongs in a Poller's background pass.
// The package deliberately offers no helper that waits on a collector from the
// request path.
//
// The package is standard-library only. It deliberately has no Prometheus
// client dependency: a client_golang user reads Poller.Freshness from a
// prometheus.NewGaugeFunc, and WriteFreshness writes the same series as
// Prometheus text for a hand-written handler. The otelsnap subpackage
// registers the same series as OpenTelemetry instruments, and the scrapetest
// subpackage proves that a scrape does not wait on a held collector.
package scrapesnap
