package main

import (
	"context"
	"net/http"
	"time"

	"github.com/acilerts/cloud-drive/internal/platform"
)

func (s *Server) handleStats(w http.ResponseWriter, r *http.Request) {
	claims, ok := platform.Authenticate(w, r, s.jwtPub, s.logger)
	if !ok {
		return
	}
	if !objectIDRe.MatchString(claims.Subject) {
		s.logger.Warn("access denied", "reason", "bad_subject")
		platform.WriteError(w, http.StatusUnauthorized, "invalid or expired token")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()

	if _, err := s.proj.CatchUp(ctx); err != nil {
		s.logger.Warn("projection catch-up failed, serving data that may be slightly stale", "error", err)
	}
	stats, err := s.pstore.Stats(ctx, claims.Subject)
	if err != nil {
		s.logger.Error("compute stats failed", "error", err)
		platform.WriteError(w, http.StatusInternalServerError, "internal error")
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	platform.WriteJSON(w, http.StatusOK, stats)
}

func (s *Server) handleRebuild(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	n, err := s.proj.Rebuild(ctx)
	if err != nil {
		s.logger.Error("rebuild failed", "error", err)
		platform.WriteError(w, http.StatusInternalServerError, "internal error")
		return
	}
	s.logger.Info("analytics projections rebuilt", "eventsApplied", n)
	platform.WriteJSON(w, http.StatusOK, map[string]any{"rebuilt": true, "eventsApplied": n})
}
