package otellog_test

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/phillipgreenii/x/otelsetup/otellog"
	"go.opentelemetry.io/otel/trace"
	collogs "go.opentelemetry.io/proto/otlp/collector/logs/v1"
	"google.golang.org/protobuf/proto"
)

type receiver struct {
	srv  *httptest.Server
	mu   sync.Mutex
	reqs []*collogs.ExportLogsServiceRequest
}

func newReceiver(t *testing.T) *receiver { return newReceiverAt(t, "/v1/logs") }

// newReceiverAt fails any request whose path is not wantPath.
func newReceiverAt(t *testing.T, wantPath string) *receiver {
	r := &receiver{}
	r.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path != wantPath {
			t.Errorf("request path = %q, want %q", req.URL.Path, wantPath)
			http.NotFound(w, req)
			return
		}
		b, _ := io.ReadAll(req.Body)
		var msg collogs.ExportLogsServiceRequest
		if err := proto.Unmarshal(b, &msg); err != nil {
			t.Errorf("decode: %v", err)
		}
		r.mu.Lock()
		r.reqs = append(r.reqs, &msg)
		r.mu.Unlock()
		w.Header().Set("Content-Type", "application/x-protobuf")
	}))
	t.Cleanup(r.srv.Close)
	return r
}

func TestRecordReachesCollectorWithTraceCorrelation(t *testing.T) {
	r := newReceiver(t)
	logs, err := otellog.New(context.Background(), otellog.Config{
		Endpoint: r.srv.URL, ServiceName: "svc", Version: "1.2.3",
	})
	if err != nil {
		t.Fatal(err)
	}
	tid, _ := trace.TraceIDFromHex("0102030405060708090a0b0c0d0e0f10")
	sid, _ := trace.SpanIDFromHex("a1a2a3a4a5a6a7a8")
	ctx := trace.ContextWithSpanContext(context.Background(), trace.NewSpanContext(trace.SpanContextConfig{
		TraceID: tid, SpanID: sid, TraceFlags: trace.FlagsSampled,
	}))

	slog.New(logs.Handler).With("a", "b").WarnContext(ctx, "hello", "n", 7)
	if err := logs.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.reqs) != 1 {
		t.Fatalf("got %d export requests, want 1", len(r.reqs))
	}
	rl := r.reqs[0].ResourceLogs[0]
	var svc string
	for _, kv := range rl.Resource.Attributes {
		if kv.Key == "service.name" {
			svc = kv.Value.GetStringValue()
		}
	}
	if svc != "svc" {
		t.Errorf("service.name = %q", svc)
	}
	rec := rl.ScopeLogs[0].LogRecords[0]
	if rec.Body.GetStringValue() != "hello" {
		t.Errorf("body = %v", rec.Body)
	}
	if rec.SeverityText != "WARN" {
		t.Errorf("severity = %q", rec.SeverityText)
	}
	if trace.TraceID(rec.TraceId) != tid || trace.SpanID(rec.SpanId) != sid {
		t.Errorf("trace correlation lost: trace %x span %x", rec.TraceId, rec.SpanId)
	}
	attrs := map[string]string{}
	for _, kv := range rec.Attributes {
		attrs[kv.Key] = kv.Value.String()
	}
	if len(attrs) != 2 {
		t.Errorf("attributes = %v, want a and n", attrs)
	}
}

func TestEmptyEndpointIsNoop(t *testing.T) {
	logs, err := otellog.New(context.Background(), otellog.Config{ServiceName: "svc"})
	if err != nil {
		t.Fatal(err)
	}
	slog.New(logs.Handler).Info("dropped")
	if err := logs.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestEndpointShapesPostToV1Logs(t *testing.T) {
	cases := []struct {
		name, suffix, wantPath string
	}{
		{"no path", "", "/v1/logs"},
		{"trailing slash", "/", "/v1/logs"},
		{"path prefix", "/otel", "/otel/v1/logs"},
		{"path prefix with trailing slash", "/otel/", "/otel/v1/logs"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := newReceiverAt(t, tc.wantPath)
			logs, err := otellog.New(context.Background(), otellog.Config{
				Endpoint: r.srv.URL + tc.suffix, ServiceName: "svc",
			})
			if err != nil {
				t.Fatal(err)
			}
			slog.New(logs.Handler).Info("x")
			if err := logs.Shutdown(context.Background()); err != nil {
				t.Fatal(err)
			}
			r.mu.Lock()
			defer r.mu.Unlock()
			if len(r.reqs) != 1 {
				t.Fatalf("got %d export requests, want 1", len(r.reqs))
			}
		})
	}
}

func TestBareHostPortPostsToV1Logs(t *testing.T) {
	r := newReceiver(t)
	logs, err := otellog.New(context.Background(), otellog.Config{
		Endpoint: strings.TrimPrefix(r.srv.URL, "http://"), ServiceName: "svc",
	})
	if err != nil {
		t.Fatal(err)
	}
	slog.New(logs.Handler).Info("x")
	if err := logs.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.reqs) != 1 {
		t.Fatalf("got %d export requests, want 1", len(r.reqs))
	}
}
