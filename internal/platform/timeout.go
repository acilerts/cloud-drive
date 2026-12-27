package platform

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"time"
)

type timeoutWriter struct {
	mu       sync.Mutex
	dst      http.ResponseWriter
	header   http.Header
	wrote    bool
	timedOut bool
}

func (t *timeoutWriter) Header() http.Header { return t.header }

func (t *timeoutWriter) writeHeaderLocked(code int) {
	if t.timedOut || t.wrote {
		return
	}
	t.wrote = true
	dst := t.dst.Header()
	for k, v := range t.header {
		dst[k] = v
	}
	t.dst.WriteHeader(code)
}

func (t *timeoutWriter) WriteHeader(code int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.writeHeaderLocked(code)
}

func (t *timeoutWriter) Write(b []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.timedOut {
		return 0, http.ErrHandlerTimeout
	}
	t.writeHeaderLocked(http.StatusOK)
	return t.dst.Write(b)
}

func (t *timeoutWriter) Flush() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.timedOut {
		return
	}
	t.writeHeaderLocked(http.StatusOK)
	if f, ok := t.dst.(http.Flusher); ok {
		f.Flush()
	}
}

func Timeout(d time.Duration, logger *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), d)
		defer cancel()

		tw := &timeoutWriter{dst: w, header: make(http.Header)}
		done := make(chan struct{})
		panicked := make(chan any, 1)

		go func() {
			defer func() {
				if p := recover(); p != nil {
					panicked <- p
				}
			}()
			next.ServeHTTP(tw, r.WithContext(ctx))
			close(done)
		}()

		select {
		case p := <-panicked:
			panic(p)
		case <-done:
			tw.mu.Lock()
			tw.writeHeaderLocked(http.StatusOK)
			tw.mu.Unlock()
		case <-ctx.Done():
			tw.mu.Lock()
			defer tw.mu.Unlock()
			alreadyStarted := tw.wrote
			tw.timedOut = true
			if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return
			}
			logger.Warn("request timed out, handler context canceled",
				"method", r.Method, "path", r.URL.Path, "timeout", d.String(),
				"responseAlreadyStarted", alreadyStarted)
			if !alreadyStarted {
				WriteError(w, http.StatusServiceUnavailable, "request timed out")
			}
		}
	})
}
