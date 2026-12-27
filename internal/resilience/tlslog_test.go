package resilience

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestTLSFailureIsLogged(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer srv.Close()

	var buf bytes.Buffer
	cfg := quietConfig()
	cfg.Logger = slog.New(slog.NewJSONHandler(&buf, nil))
	cfg.TLSConfig = &tls.Config{RootCAs: x509.NewCertPool()}

	_, err := doGet(New(cfg), srv.URL)
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("očekivano ErrUnavailable, dobijeno %v", err)
	}
	if !strings.Contains(buf.String(), "backend tls connection failed") {
		t.Fatalf("TLS neuspeh mora da bude zabeležen: %s", buf.String())
	}
}
