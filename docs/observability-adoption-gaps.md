# Observability adoption gaps: `jsonllogger` and `otelsetup`

Source: the 2026-11-11 pg-apps deep review (findings XO-05, XO-09, XO-14) and operator ruling
(Phillip, 2026-11-11): "option (a), fill gaps first, then adopt per app."

## What x gained for this

| Gap found                                                                   | Now in x                                                                                                      |
| --------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------- |
| Only a per-app XDG file; no stderr or injected writer                       | `jsonllogger.NewHandler`, `NewLogger`, `New(..., WithWriter(w))`                                              |
| No `service` field to tell processes apart on a shared stderr file          | `WithService`                                                                                                 |
| No level control                                                            | `WithLevel` (accepts a `*slog.LevelVar`)                                                                      |
| Four JSONL dialects (`ts`/`event`, `file_id`, ...)                          | `WithKeyRenames` keeps an existing dialect while migrating                                                    |
| File not rotation-safe, no size cap                                         | `RotatingFile` (reopens after rename or delete) and `WithMaxBytes`                                            |
| Log plus OTLP bridge fan-out hand-written in router and desk                | `jsonllogger.Fanout`                                                                                          |
| Each app copies a goroutine-safe capture buffer for tests                   | `jsonllogger/jsonlloggertest` (`Buffer`, `Records`, `New`)                                                    |
| No shared restart, build-info or shutdown signals (XO-06, XO-09)            | `otelsetup.RegisterCommonSignals` and `CommonSignals.ObserveShutdown`                                         |
| No Prometheus scrape reader (`otelsetup.Init` was OTLP push and spool only) | `otelsetup/otelprom.New`: MeterProvider plus `/metrics` handler; same histogram buckets and catalog as `Init` |
| No OTLP log export bridge (router and desk carried their own)               | `otelsetup/otellog.New`: OTLP/HTTP `slog.Handler` with trace correlation; composes with `jsonllogger.Fanout`  |

## Dependency decision (agent decision, 2026-12-17; reversible, the operator may overturn it)

x takes both new dependency sets, each in its own subpackage so a consumer importing only `otelsetup`
records none of them in its `go.mod`/`go.sum` (x ADR 0002's pruned-module-graph finding, re-verified with a throwaway
consumer: zero matches for prometheus, otlploghttp or otelslog after `go mod tidy`; importing `otelprom` and `otellog` adds them).
Basis: the 2026-11-11 ruling ("option (a), fill gaps first, then adopt per app") already chose filling
these gaps, and pg-router, pg-desk, ccpool, pg-task-focus and host-activity already carry the same modules, so the workspace gains no
new third-party code. Pins: `otelsetup/otelprom` uses `exporters/prometheus v0.56.0` and `client_golang v1.24.1`;
`otelsetup/otellog` uses `otlploghttp v0.22.0` and `otelslog v0.20.1`, all matching pg-router and pg-desk and resolving without
changing x's `go` directive or the `otel` v1.46.0 pin (`otelslog v0.21.1` would bump otel to v1.48.0). Reversal is a `go.mod` revert.

## Still missing in x

- `daemon.Run(name, opts, body)` Template Method (XO-14), event-log writer with rotation, status endpoint.

## Per-app gap list and adoption beads proposed

| App (repo)                          | Gaps closed by x now                                      | Still blocks full adoption                                          |
| ----------------------------------- | --------------------------------------------------------- | ------------------------------------------------------------------- |
| pg-router (nix-agent-support)       | writer, service, level, Fanout, shutdown signals          | `otelprom` and `otellog` now exist; adopt them; keep `eventlog`     |
| pg-router handlers                  | service field, stderr writer, test buffer                 | none; call `NewLogger(os.Stderr, WithService)`                      |
| pg-connector daemons (github, jira) | rotation, size cap, service, key renames                  | `logs` has typed `stateLine` rows and three files; map to slog      |
| pg-desk                             | writer, Fanout, level, service                            | adopt `otelprom` and `otellog`                                      |
| pg-claude-code-recorder             | renames (`ts`, `event`, `file_id`, `generation`), service | hand-rolled metrics registry replaced by `otelprom`                 |
| ccpool, pg-keep-awake, work-report  | none specific                                             | delete the copied `telemetry` package; use `otelprom` and `otellog` |
