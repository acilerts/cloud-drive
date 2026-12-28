package main

import (
	"context"
	"crypto/ed25519"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/acilerts/cloud-drive/internal/platform"
)

type Server struct {
	store         *Store
	logger        *slog.Logger
	jwtPub        ed25519.PublicKey
	proj          *Projector
	pstore        *ProjStore
	internalToken string
}

func (s *Server) Routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /activity", s.handleActivity)
	mux.HandleFunc("GET /analytics/me", s.handleStats)
	mux.HandleFunc("POST /internal/analytics/rebuild",
		platform.RequireInternal(s.internalToken, s.logger, s.handleRebuild))
}

type activityDTO struct {
	ID          string    `json:"id"`
	Action      string    `json:"action"`
	Description string    `json:"description"`
	ResourceID  string    `json:"resourceId,omitempty"`
	Name        string    `json:"name,omitempty"`
	OccurredAt  time.Time `json:"occurredAt"`
}

func (s *Server) badParam(w http.ResponseWriter, reason string) {
	s.logger.Warn("validation failed", "endpoint", "activity", "reason", reason)
	platform.WriteError(w, http.StatusBadRequest, "invalid query parameter")
}

func (s *Server) handleActivity(w http.ResponseWriter, r *http.Request) {
	claims, ok := platform.Authenticate(w, r, s.jwtPub, s.logger)
	if !ok {
		return
	}
	if !objectIDRe.MatchString(claims.Subject) {
		s.logger.Warn("access denied", "reason", "bad_subject")
		platform.WriteError(w, http.StatusUnauthorized, "invalid or expired token")
		return
	}

	limit := 50
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 100 {
			s.badParam(w, "bad_limit")
			return
		}
		limit = n
	}
	var before time.Time
	if v := r.URL.Query().Get("before"); v != "" {
		t, err := time.Parse(time.RFC3339Nano, v)
		if err != nil {
			s.badParam(w, "bad_before")
			return
		}
		before = t
	}

	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	rows, err := s.store.ListByActor(ctx, claims.Subject, before, limit)
	if err != nil {
		s.logger.Error("list activity failed", "error", err)
		platform.WriteError(w, http.StatusInternalServerError, "internal error")
		return
	}

	var missing []string
	for _, e := range rows {
		if e.SubjectName == "" {
			missing = append(missing, e.SubjectID)
		}
	}
	names, err := s.store.LatestNames(ctx, missing)
	if err != nil {
		s.logger.Warn("resolving names failed, showing without names", "error", err)
		names = map[string]string{}
	}

	out := make([]activityDTO, 0, len(rows))
	for _, e := range rows {
		name := e.SubjectName
		if name == "" {
			name = names[e.SubjectID]
		}
		out = append(out, activityDTO{
			ID: e.EventID, Action: actionOf(e), Description: describe(e, name),
			ResourceID: e.SubjectID, Name: name, OccurredAt: e.OccurredAt,
		})
	}
	resp := map[string]any{"activities": out}
	if len(rows) == limit {
		resp["nextBefore"] = rows[len(rows)-1].OccurredAt.UTC().Format(time.RFC3339Nano)
	}
	platform.WriteJSON(w, http.StatusOK, resp)
}
