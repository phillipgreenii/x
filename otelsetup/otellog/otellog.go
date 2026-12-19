// Package otellog adds an OTLP/HTTP log export bridge for slog: records
// logged through the returned slog.Handler are exported to a collector, with
// the trace and span ids of the context passed to the *Context logging methods
// (InfoContext and so on) attached for correlation.
//
// It is a separate subpackage on purpose: otlploghttp, sdk/log and the otelslog
// bridge are recorded in the go.mod/go.sum of only those consumers that import
// this package (x ADR 0002's pruned-module-graph finding), never of a consumer
// that imports otelsetup alone.
//
// New is a Null Object factory like otelsetup.Init: with an empty Endpoint it
// returns a handler that drops records and touches no network. It installs no
// global LoggerProvider. The handler composes with jsonllogger.Fanout to log to
// stderr and the collector at once.
package otellog

import (
	"context"
	"fmt"
	"log/slog"
	neturl "net/url"
	"strings"
	"time"

	"go.opentelemetry.io/contrib/bridges/otelslog"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlplog/otlploghttp"
	lognoop "go.opentelemetry.io/otel/log/noop"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	"go.opentelemetry.io/otel/sdk/resource"
	semconv "go.opentelemetry.io/otel/semconv/v1.40.0"
)

// Config identifies the service and the collector.
type Config struct {
	// Endpoint of the OTLP/HTTP collector: "host:port" (plain HTTP) or a base
	// URL such as "http://127.0.0.1:4318". Empty means no export.
	Endpoint string
	// ServiceName is the service.name resource attribute.
	ServiceName string
	// Version is the service.version resource attribute.
	Version string
	// Scope is the instrumentation scope name; empty means ServiceName.
	Scope string
	// ExportInterval is how often the batch processor flushes; zero keeps the
	// SDK default (1 s). Shutdown always flushes.
	ExportInterval time.Duration
}

// Logs is the result of New.
type Logs struct {
	// Handler is the slog handler to log through (or hand to Fanout).
	Handler slog.Handler

	shutdown func(context.Context) error
}

// Shutdown flushes buffered records and releases the exporter. It is safe on
// the no-op and bounded by ctx.
func (l *Logs) Shutdown(ctx context.Context) error {
	if l.shutdown == nil {
		return nil
	}
	return l.shutdown(ctx)
}

// New builds the bridge for cfg.
func New(ctx context.Context, cfg Config) (*Logs, error) {
	scope := cfg.Scope
	if scope == "" {
		scope = cfg.ServiceName
	}
	if cfg.Endpoint == "" {
		return &Logs{Handler: otelslog.NewHandler(scope, otelslog.WithLoggerProvider(lognoop.NewLoggerProvider()))}, nil
	}
	url := cfg.Endpoint
	if !strings.Contains(url, "://") {
		url = "http://" + url
	}
	u, err := neturl.Parse(url)
	if err != nil {
		return nil, fmt.Errorf("otellog: endpoint %q: %w", cfg.Endpoint, err)
	}
	// Endpoint is a base URL: the signal path is appended to any path prefix,
	// because WithEndpointURL would use the URL's own path as the full path.
	eopts := []otlploghttp.Option{
		otlploghttp.WithEndpoint(u.Host),
		otlploghttp.WithURLPath(strings.TrimSuffix(u.Path, "/") + "/v1/logs"),
	}
	if u.Scheme == "http" {
		eopts = append(eopts, otlploghttp.WithInsecure())
	}
	exp, err := otlploghttp.New(ctx, eopts...)
	if err != nil {
		return nil, fmt.Errorf("otellog: exporter: %w", err)
	}
	res, err := resource.New(ctx, resource.WithAttributes(
		semconv.ServiceName(cfg.ServiceName),
		attribute.String("service.version", cfg.Version),
	))
	if err != nil {
		return nil, fmt.Errorf("otellog: resource: %w", err)
	}
	var bopts []sdklog.BatchProcessorOption
	if cfg.ExportInterval > 0 {
		bopts = append(bopts, sdklog.WithExportInterval(cfg.ExportInterval))
	}
	lp := sdklog.NewLoggerProvider(
		sdklog.WithResource(res),
		sdklog.WithProcessor(sdklog.NewBatchProcessor(exp, bopts...)),
	)
	return &Logs{
		Handler:  otelslog.NewHandler(scope, otelslog.WithLoggerProvider(lp)),
		shutdown: lp.Shutdown,
	}, nil
}
