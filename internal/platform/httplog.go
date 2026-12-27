package platform

import (
	"crypto/ed25519"
	"fmt"
	"log/slog"
	"net/http"
)

func Recover(logger *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if p := recover(); p != nil {
				if p == http.ErrAbortHandler {
					panic(p)
				}
				logger.Error("panic recovered", "method", r.Method, "path", r.URL.Path,
					"panicType", fmt.Sprintf("%T", p))
				WriteError(w, http.StatusInternalServerError, "internal error")
			}
		}()
		next.ServeHTTP(w, r)
	})
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (s *statusWriter) WriteHeader(code int) {
	if s.status == 0 {
		s.status = code
	}
	s.ResponseWriter.WriteHeader(code)
}

func (s *statusWriter) Write(b []byte) (int, error) {
	if s.status == 0 {
		s.status = http.StatusOK
	}
	return s.ResponseWriter.Write(b)
}

func (s *statusWriter) Flush() {
	if f, ok := s.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (s *statusWriter) Unwrap() http.ResponseWriter { return s.ResponseWriter }

func LogOutcomes(logger *slog.Logger, pub ed25519.PublicKey, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sw := &statusWriter{ResponseWriter: w}
		next.ServeHTTP(sw, r)

		status := sw.status
		if status < 400 {
			return
		}
		attrs := []any{"method", r.Method, "path", r.URL.Path, "status", status}
		raw, hasToken := BearerToken(r)
		if hasToken && pub != nil {
			if claims, err := VerifyToken(pub, raw); err == nil {
				attrs = append(attrs, "userId", claims.Subject)
			}
		}
		switch {
		case status == http.StatusUnauthorized:
			reason := "missing_token"
			if hasToken {
				reason = "invalid_or_expired_token"
			}
			logger.Warn("access denied", append(attrs, "reason", reason)...)
		case status == http.StatusForbidden:
			logger.Warn("access denied", append(attrs, "reason", "forbidden")...)
		case status == http.StatusBadRequest || status == http.StatusRequestEntityTooLarge ||
			status == http.StatusUnsupportedMediaType || status == http.StatusUnprocessableEntity:
			logger.Warn("validation failed", append(attrs, "reason", "rejected_input")...)
		case status >= 500:
			logger.Error("request failed", attrs...)
		}
	})
}
