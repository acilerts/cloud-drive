package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestClientKeyIgnoresForwardedFor(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/login", nil)
	r.RemoteAddr = "203.0.113.7:51234"
	r.Header.Set("X-Forwarded-For", "198.51.100.1, 10.0.0.1")
	if got := clientKey(r); got != "203.0.113.7" {
		t.Fatalf("ključ=%q, očekivano 203.0.113.7 (X-Forwarded-For se ignoriše)", got)
	}
}
