package main

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/acilerts/cloud-drive/internal/resilience"
)

func TestWriteIfUnavailable(t *testing.T) {
	wrapped := fmt.Errorf("reserve storage quota: %w",
		fmt.Errorf("request quota reservation: %w", resilience.ErrUnavailable))

	rec := httptest.NewRecorder()
	if !writeIfUnavailable(rec, wrapped) {
		t.Fatal("očekivano da je greška prepoznata")
	}
	if rec.Code != http.StatusServiceUnavailable || rec.Header().Get("Retry-After") == "" {
		t.Fatalf("code=%d retry-after=%q", rec.Code, rec.Header().Get("Retry-After"))
	}

	rec = httptest.NewRecorder()
	if writeIfUnavailable(rec, errors.New("kvota prekoračena")) || rec.Body.Len() != 0 {
		t.Fatal("poslovna greška ne sme da bude pretvorena u 503")
	}
}
