package main

import (
	"errors"
	"net/http"
	"strings"

	"github.com/acilerts/cloud-drive/internal/platform"
	"go.mongodb.org/mongo-driver/v2/bson"
)

type profileDTO struct {
	ID        string `json:"id"`
	FirstName string `json:"firstName"`
	LastName  string `json:"lastName"`
	Email     string `json:"email"`
}

func profileOf(u *User) profileDTO {
	return profileDTO{ID: u.ID.Hex(), FirstName: u.FirstName, LastName: u.LastName, Email: u.Email}
}

func (s *Server) LookupRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /internal/users/lookup",
		platform.RequireInternal(s.internalToken, s.logger, s.handleInternalLookup))
	mux.HandleFunc("GET /internal/users/{id}/profile",
		platform.RequireInternal(s.internalToken, s.logger, s.handleInternalProfile))
}

func (s *Server) handleInternalLookup(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Email string `json:"email"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		s.logger.Warn("validation failed", "endpoint", "internal_lookup", "reason", "invalid_json")
		platform.WriteError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	email := strings.ToLower(strings.TrimSpace(req.Email))
	if validateEmail(email) != "" {
		s.logger.Warn("validation failed", "endpoint", "internal_lookup", "reason", "bad_email")
		platform.WriteError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	user, err := s.store.FindUserByEmail(r.Context(), email)
	if errors.Is(err, ErrNotFound) || (err == nil && user.Status != StatusActive) {
		platform.WriteError(w, http.StatusNotFound, "user not found")
		return
	}
	if err != nil {
		s.internalError(w, "lookup failed", err)
		return
	}
	platform.WriteJSON(w, http.StatusOK, profileOf(user))
}

func (s *Server) handleInternalProfile(w http.ResponseWriter, r *http.Request) {
	id, err := bson.ObjectIDFromHex(r.PathValue("id"))
	if err != nil {
		platform.WriteError(w, http.StatusBadRequest, "invalid id")
		return
	}
	user, err := s.store.FindUserByID(r.Context(), id)
	if errors.Is(err, ErrNotFound) {
		platform.WriteError(w, http.StatusNotFound, "user not found")
		return
	}
	if err != nil {
		s.internalError(w, "profile lookup failed", err)
		return
	}
	platform.WriteJSON(w, http.StatusOK, profileOf(user))
}
