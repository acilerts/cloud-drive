package resilience

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func quietConfig() Config {
	return Config{
		Name:             "test",
		RequestTimeout:   500 * time.Millisecond,
		FailureThreshold: 3,
		OpenTimeout:      time.Hour,
		MaxAttempts:      1,
		Logger:           slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
}

func doGet(c *Client, url string) (*http.Response, error) {
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	return c.Do(req)
}

func TestClientOpensCircuitAfterServerErrors(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	c := New(quietConfig())
	for i := 0; i < 3; i++ {
		resp, err := doGet(c, srv.URL)
		if err != nil {
			t.Fatalf("poziv %d: %v", i, err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusInternalServerError {
			t.Fatalf("status=%d, očekivano 500 (odgovor se vraća pozivaocu)", resp.StatusCode)
		}
	}
	_, err := doGet(c, srv.URL)
	if !errors.Is(err, ErrCircuitOpen) || !errors.Is(err, ErrUnavailable) {
		t.Fatalf("očekivan otvoren breaker, dobijeno %v", err)
	}
	if hits.Load() != 3 {
		t.Fatalf("server je pogođen %d puta, očekivano 3 (4. poziv ne sme da stigne)", hits.Load())
	}
}

func TestClientErrors4xxDoNotOpenCircuit(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusConflict)
	}))
	defer srv.Close()

	c := New(quietConfig())
	for i := 0; i < 10; i++ {
		resp, err := doGet(c, srv.URL)
		if err != nil {
			t.Fatalf("poziv %d: %v", i, err)
		}
		resp.Body.Close()
	}
}

func TestClientServerDown(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	url := srv.URL
	srv.Close()

	c := New(quietConfig())
	for i := 0; i < 3; i++ {
		_, err := doGet(c, url)
		if !errors.Is(err, ErrUnavailable) || errors.Is(err, ErrCircuitOpen) {
			t.Fatalf("poziv %d: očekivano ErrUnavailable bez otvorenog breaker-a, dobijeno %v", i, err)
		}
	}
	if _, err := doGet(c, url); !errors.Is(err, ErrCircuitOpen) {
		t.Fatalf("očekivan otvoren breaker, dobijeno %v", err)
	}
}

func TestClientRequestTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
		}
	}))
	defer srv.Close()

	cfg := quietConfig()
	cfg.RequestTimeout = 50 * time.Millisecond
	c := New(cfg)

	start := time.Now()
	_, err := doGet(c, srv.URL)
	if !errors.Is(err, ErrUnavailable) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("očekivan timeout, dobijeno %v", err)
	}
	if time.Since(start) > time.Second {
		t.Fatalf("timeout je trajao predugo: %v", time.Since(start))
	}
}

func TestClientCallerCancelIsNotAFailure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	cfg := quietConfig()
	cfg.FailureThreshold = 1
	c := New(cfg)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL, nil)
	_, err := c.Do(req)
	if err == nil || errors.Is(err, ErrUnavailable) {
		t.Fatalf("očekivana greška otkazivanja bez ErrUnavailable, dobijeno %v", err)
	}

	resp, err := doGet(c, srv.URL)
	if err != nil {
		t.Fatalf("otkazan poziv ne sme da otvori breaker: %v", err)
	}
	resp.Body.Close()
}

func TestClientBodyReadableAfterDo(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "zdravo")
	}))
	defer srv.Close()

	c := New(quietConfig())
	resp, err := doGet(c, srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil || string(body) != "zdravo" {
		t.Fatalf("telo=%q err=%v", body, err)
	}
}

func TestClientDoesNotFollowRedirects(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/negde-drugde", http.StatusFound)
	}))
	defer srv.Close()

	c := New(quietConfig())
	resp, err := doGet(c, srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("status=%d, očekivano 302", resp.StatusCode)
	}
}

func TestWithFallback(t *testing.T) {
	unavailable := fmt.Errorf("poziv: %w", ErrUnavailable)

	v, err := WithFallback(
		func() (string, error) { return "", unavailable },
		func(error) (string, error) { return "rezerva", nil },
	)
	if err != nil || v != "rezerva" {
		t.Fatalf("očekivan fallback, v=%q err=%v", v, err)
	}

	business := errors.New("kvota prekoračena")
	_, err = WithFallback(
		func() (string, error) { return "", business },
		func(error) (string, error) { t.Fatal("fallback se ne sme pozvati za poslovnu grešku"); return "", nil },
	)
	if !errors.Is(err, business) {
		t.Fatalf("očekivana poslovna greška, dobijeno %v", err)
	}

	v, err = WithFallback(
		func() (string, error) { return "glavno", nil },
		func(error) (string, error) { t.Fatal("fallback se ne sme pozvati"); return "", nil },
	)
	if err != nil || v != "glavno" {
		t.Fatalf("v=%q err=%v", v, err)
	}
}

func TestConfigFromEnv(t *testing.T) {
	t.Setenv("HTTP_REQUEST_TIMEOUT", "250ms")
	cfg, err := ConfigFromEnv("users")
	if err != nil || cfg.RequestTimeout != 250*time.Millisecond {
		t.Fatalf("cfg=%+v err=%v", cfg, err)
	}

	t.Setenv("BREAKER_FAILURE_THRESHOLD", "abc")
	if _, err := ConfigFromEnv("users"); err == nil {
		t.Fatal("očekivana greška za neispravnu vrednost")
	}
}
