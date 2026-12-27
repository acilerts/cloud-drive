package platform

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func quietLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func TestTimeoutPassesThroughFastHandler(t *testing.T) {
	h := Timeout(time.Second, quietLogger(), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Test", "da")
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, "gotovo")
	}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/x", nil))

	if rec.Code != http.StatusCreated || rec.Body.String() != "gotovo" || rec.Header().Get("X-Test") != "da" {
		t.Fatalf("code=%d body=%q header=%q", rec.Code, rec.Body.String(), rec.Header().Get("X-Test"))
	}
}

func TestTimeoutAnswersAndCancelsSlowHandler(t *testing.T) {
	observed := make(chan error, 1)
	h := Timeout(50*time.Millisecond, quietLogger(), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
			observed <- r.Context().Err()
		case <-time.After(5 * time.Second):
			observed <- nil
		}
	}))
	rec := httptest.NewRecorder()
	start := time.Now()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/x", nil))

	if time.Since(start) > time.Second {
		t.Fatalf("odgovor je kasnio %v", time.Since(start))
	}
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "timed out") {
		t.Fatalf("code=%d body=%q", rec.Code, rec.Body.String())
	}
	select {
	case err := <-observed:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("handler treba da vidi DeadlineExceeded, dobijeno %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("handler nije obavešten o isteku vremena (2.6.7)")
	}
}

func TestTimeoutAfterResponseStartedKeepsStatus(t *testing.T) {
	lateWrite := make(chan error, 1)
	h := Timeout(50*time.Millisecond, quietLogger(), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "pocetak")
		<-r.Context().Done()
		time.Sleep(50 * time.Millisecond)
		_, err := io.WriteString(w, "kasno")
		lateWrite <- err
	}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/x", nil))

	if rec.Code != http.StatusOK || rec.Body.String() != "pocetak" {
		t.Fatalf("code=%d body=%q", rec.Code, rec.Body.String())
	}
	select {
	case err := <-lateWrite:
		if !errors.Is(err, http.ErrHandlerTimeout) {
			t.Fatalf("kasni upis treba da vrati ErrHandlerTimeout, dobijeno %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("handler nije završio")
	}
}

func TestTimeoutPropagatesPanic(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("očekivan panic")
		}
	}()
	h := Timeout(time.Second, quietLogger(), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		panic("bum")
	}))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/x", nil))
}
