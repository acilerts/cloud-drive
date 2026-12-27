package main

import (
	"errors"
	"net/http"

	"github.com/acilerts/cloud-drive/internal/platform"
	"github.com/acilerts/cloud-drive/internal/resilience"
)

func writeIfUnavailable(w http.ResponseWriter, err error) bool {
	if !errors.Is(err, resilience.ErrUnavailable) {
		return false
	}
	w.Header().Set("Retry-After", "10")
	platform.WriteError(w, http.StatusServiceUnavailable,
		"a required service is temporarily unavailable, try again later")
	return true
}
