package resilience

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func retryConfig() Config {
	cfg := quietConfig()
	cfg.MaxAttempts = 3
	cfg.RetryBaseDelay = time.Millisecond
	cfg.RetryMaxDelay = 5 * time.Millisecond
	cfg.FailureThreshold = 100
	return cfg
}

func TestRetryGetUntilSuccess(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits.Add(1) < 3 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		fmt.Fprint(w, "ok")
	}))
	defer srv.Close()

	resp, err := doGet(New(retryConfig()), srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK || string(body) != "ok" || hits.Load() != 3 {
		t.Fatalf("status=%d body=%q hits=%d", resp.StatusCode, body, hits.Load())
	}
}

func TestPostIsNotRetried(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	req, _ := http.NewRequest(http.MethodPost, srv.URL, strings.NewReader("x"))
	resp, err := New(retryConfig()).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable || hits.Load() != 1 {
		t.Fatalf("status=%d hits=%d, očekivano 503 i 1 pokušaj", resp.StatusCode, hits.Load())
	}
}

func TestIdempotentPostIsRetriedWithBody(t *testing.T) {
	var hits, badBody atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if string(b) != "payload" {
			badBody.Add(1)
		}
		if hits.Add(1) < 3 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	ctx := Idempotent(context.Background())
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL, strings.NewReader("payload"))
	resp, err := New(retryConfig()).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || hits.Load() != 3 || badBody.Load() != 0 {
		t.Fatalf("status=%d hits=%d badBody=%d", resp.StatusCode, hits.Load(), badBody.Load())
	}
}

func TestNoRetryOn500(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	resp, err := doGet(New(retryConfig()), srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusInternalServerError || hits.Load() != 1 {
		t.Fatalf("status=%d hits=%d", resp.StatusCode, hits.Load())
	}
}

func TestRetryAfterDroppedConnection(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits.Add(1) < 3 {
			if conn, _, err := w.(http.Hijacker).Hijack(); err == nil {
				conn.Close()
			}
			return
		}
		fmt.Fprint(w, "ok")
	}))
	defer srv.Close()

	resp, err := doGet(New(retryConfig()), srv.URL)
	if err != nil {
		t.Fatalf("očekivan uspeh posle ponovnih pokušaja: %v", err)
	}
	resp.Body.Close()
	if hits.Load() < 3 {
		t.Fatalf("hits=%d, očekivano najmanje 3", hits.Load())
	}
}

func TestRetryStopsWhenCircuitOpens(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	cfg := retryConfig()
	cfg.FailureThreshold = 2
	cfg.MaxAttempts = 5
	_, err := doGet(New(cfg), srv.URL)
	if !errors.Is(err, ErrCircuitOpen) {
		t.Fatalf("očekivan otvoren breaker, dobijeno %v", err)
	}
	if hits.Load() != 2 {
		t.Fatalf("hits=%d, očekivano 2 (posle otvaranja breaker-a nema novih pokušaja)", hits.Load())
	}
}

func TestRetryStopsWhenCallerGivesUp(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	cfg := retryConfig()
	cfg.RetryBaseDelay = 500 * time.Millisecond
	cfg.RetryMaxDelay = 500 * time.Millisecond

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL, nil)

	start := time.Now()
	_, err := New(cfg).Do(req)
	if !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrUnavailable) {
		t.Fatalf("očekivan DeadlineExceeded bez ErrUnavailable, dobijeno %v", err)
	}
	if time.Since(start) > 300*time.Millisecond || hits.Load() != 1 {
		t.Fatalf("trajanje=%v hits=%d", time.Since(start), hits.Load())
	}
}

func TestBackoffStaysWithinBounds(t *testing.T) {
	base, max := 100*time.Millisecond, 400*time.Millisecond
	for attempt := 1; attempt <= 8; attempt++ {
		for i := 0; i < 50; i++ {
			d := backoff(attempt, base, max)
			if d > max || d < base/2 {
				t.Fatalf("attempt=%d delay=%v van granica", attempt, d)
			}
		}
	}
}
