// Package scrapesnap holds the common core of a background-snapshot exporter:
// a collector runs off the scrape path, publishes its last good value into a
// Holder, and a scrape only ever reads that Holder.
//
// The package is standard-library only. It deliberately has no Prometheus
// client dependency: a client_golang user reads Poller.Freshness from a
// prometheus.NewGaugeFunc, and WriteFreshness writes the same series as
// Prometheus text for a hand-written handler. The otelsnap subpackage
// registers the same series as OpenTelemetry instruments, and the scrapetest
// subpackage proves that a scrape does not wait on a held collector.
package scrapesnap
