# ADR-0004: `scrapesnap` is stdlib-only and is not the scrape reader

**Status**: Accepted
**Date**: 2026-12-02
**Deciders**: phillipg

## Recommendation

The shared background-snapshot core for exporters is the `scrapesnap` package of `x`
(`github.com/phillipgreenii/x/scrapesnap`). The package, and its `scrapetest` test helper, MUST
depend on the standard library only. `x` MUST NOT gain `client_golang` through `scrapesnap`.

## Context

Exporters in this workspace each carried a private copy of the same idea: a collector runs off the
scrape path, publishes its last good value, and the scrape only reads that value. The copies
(an atomic pointer in one, a wall-clock "due" check in another, a single-flight bounded collector in
a third) differ in small, bug-prone ways, and a scrape that waits on a collector, inline or behind a
lock the collector holds, goes silent exactly when the collector wedges and its stale-data alert is
needed.

`scrapesnap` holds the common core: `Holder`, `Poller` (single-flight, per-attempt timeout,
last-good kept, wall-clock "due", atomic `Freshness`), `Bounded` and `WriteFreshness`. The
`otelsnap` subpackage registers the same freshness series as OpenTelemetry instruments and uses only
the OTel modules `x` already requires. `scrapetest` is the test helper that proves a scrape returns
while a collector is held.

Separately, `x` has no Prometheus scrape reader. `docs/observability-adoption-gaps.md` records that
adding one would pull `client_golang` and the OTel Prometheus exporter into `x`, and that this was
"deliberately not added without sign-off". That decision is still open (tracked as the open decision
on a `client_golang` scrape reader in `x`).

## Decision

1. `scrapesnap` and `scrapesnap/scrapetest` import the standard library only. `scrapesnap/otelsnap`
   imports the OTel metric API and SDK modules that `x` already requires, and nothing else.
2. `scrapesnap` does not read or serve a scrape. A daemon that uses `client_golang` reads
   `Poller.Freshness` from a `prometheus.NewGaugeFunc`, about four lines, so `x` needs no dependency
   on `client_golang`. A daemon with a hand-written handler uses `WriteFreshness`.
3. The scrape reader stays an independent decision. Nothing here makes it more or less likely, and
   nothing here may be cited as sign-off for it.

## Consequences

- A consumer that wants Prometheus-native histograms or registries keeps its own `client_golang`
  dependency; `scrapesnap` does not remove that need.
- `Freshness.Errors` counts every failed attempt, abandoned ones included, and the abandoned attempt's
  late result is discarded. A consumer that needs a different count wraps its collect function.
- `scrapetest` MUST NOT run inside a `testing/synctest` bubble (a goroutine waiting on a
  `sync.Mutex` is not durably blocked there, so a lock-coupled scrape would hang the bubble instead
  of failing it). The `Poller`'s own timing tests do use `synctest`.
