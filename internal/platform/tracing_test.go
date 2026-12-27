package platform

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func TestInitTracingDisabledWithoutEndpoint(t *testing.T) {
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
	shutdown, err := InitTracing(context.Background(), "test", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil || shutdown == nil {
		t.Fatalf("shutdown=%v err=%v", shutdown != nil, err)
	}
	if err := shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestTracePropagatesOverHTTP(t *testing.T) {
	rec := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec))
	prevTP, prevProp := otel.GetTracerProvider(), otel.GetTextMapPropagator()
	otel.SetTracerProvider(tp)
	otel.SetTextMapPropagator(propagation.TraceContext{})
	defer func() { otel.SetTracerProvider(prevTP); otel.SetTextMapPropagator(prevProp) }()

	seen := make(chan string, 1)
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen <- r.Header.Get("Traceparent")
	}))
	defer backend.Close()

	front := httptest.NewServer(TraceHandler("front", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		req, _ := http.NewRequestWithContext(r.Context(), http.MethodGet, backend.URL, nil)
		resp, err := (&http.Client{Transport: TraceTransport(http.DefaultTransport)}).Do(req)
		if err == nil {
			resp.Body.Close()
		}
	})))
	defer front.Close()

	resp, err := http.Get(front.URL + "/files")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()

	select {
	case tp := <-seen:
		if tp == "" {
			t.Fatal("backend nije dobio traceparent")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("backend nije pozvan")
	}

	var spans []sdktrace.ReadOnlySpan
	for i := 0; i < 40; i++ {
		if spans = rec.Ended(); len(spans) >= 2 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if len(spans) < 2 {
		t.Fatalf("očekivana najmanje 2 spana (server i klijent), dobijeno %d", len(spans))
	}
	trace := spans[0].SpanContext().TraceID()
	for _, s := range spans {
		if s.SpanContext().TraceID() != trace {
			t.Fatal("svi spanovi jednog zahteva moraju pripadati istom tragu")
		}
	}
}

func TestTraceHandlerSkipsHealth(t *testing.T) {
	rec := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec))
	prev := otel.GetTracerProvider()
	otel.SetTracerProvider(tp)
	defer otel.SetTracerProvider(prev)

	h := TraceHandler("svc", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/health", nil))
	time.Sleep(100 * time.Millisecond)
	if n := len(rec.Ended()); n != 0 {
		t.Fatalf("health ne sme da pravi span, dobijeno %d", n)
	}
}
