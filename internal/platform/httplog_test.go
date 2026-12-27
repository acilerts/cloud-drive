package platform

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func jsonLogger(buf *bytes.Buffer) *slog.Logger {
	return slog.New(slog.NewJSONHandler(buf, &slog.HandlerOptions{ReplaceAttr: redactAttr}))
}

func TestLogOutcomes(t *testing.T) {
	tests := []struct {
		status          int
		auth            string
		wantMsg, reason string
	}{
		{401, "", "access denied", "missing_token"},
		{401, "Bearer nesto", "access denied", "invalid_or_expired_token"},
		{403, "", "access denied", "forbidden"},
		{400, "", "validation failed", "rejected_input"},
		{413, "", "validation failed", "rejected_input"},
		{500, "", "request failed", ""},
		{200, "", "", ""},
		{404, "", "", ""},
	}
	for _, tc := range tests {
		var buf bytes.Buffer
		h := LogOutcomes(jsonLogger(&buf), nil, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(tc.status)
		}))
		req := httptest.NewRequest(http.MethodGet, "/files?q=poverljivo", nil)
		if tc.auth != "" {
			req.Header.Set("Authorization", tc.auth)
		}
		h.ServeHTTP(httptest.NewRecorder(), req)
		out := buf.String()

		if tc.wantMsg == "" {
			if out != "" {
				t.Errorf("status %d ne sme da se loguje: %s", tc.status, out)
			}
			continue
		}
		if !strings.Contains(out, tc.wantMsg) || (tc.reason != "" && !strings.Contains(out, tc.reason)) {
			t.Errorf("status %d: log=%s", tc.status, out)
		}
		if strings.Contains(out, "poverljivo") || strings.Contains(out, "nesto") {
			t.Errorf("parametri upita i token ne smeju u log: %s", out)
		}
	}
}

func TestRecoverDoesNotLeakPanicDetails(t *testing.T) {
	var buf bytes.Buffer
	h := Recover(jsonLogger(&buf), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		panic("tajna-poruka-panike")
	}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/x", nil))

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status=%d", rec.Code)
	}
	out := buf.String()
	if !strings.Contains(out, "panic recovered") {
		t.Fatalf("panika mora da bude zabeležena: %s", out)
	}
	if strings.Contains(out, "tajna-poruka-panike") || strings.Contains(out, "goroutine") ||
		strings.Contains(rec.Body.String(), "tajna-poruka-panike") {
		t.Fatalf("sadržaj panike ni stack trace ne smeju da procure: log=%s body=%s", out, rec.Body.String())
	}
}

func TestIsTLSError(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer srv.Close()

	client := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: x509.NewCertPool()}}}
	_, err := client.Get(srv.URL)
	if !IsTLSError(err) {
		t.Fatalf("nepoznat CA mora da bude prepoznat kao TLS greška: %v", err)
	}

	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	url := plain.URL
	plain.Close()
	if _, err := http.Get(url); IsTLSError(err) {
		t.Fatalf("odbijena veza nije TLS greška: %v", err)
	}
	if IsTLSError(nil) {
		t.Fatal("nil nije TLS greška")
	}
}
