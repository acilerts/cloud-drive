package main

import (
	"net/http"

	"github.com/acilerts/cloud-drive/internal/platform"
)

func (s *Server) handleInternalResourceShares(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	owner := r.URL.Query().Get("ownerId")
	if !objectIDPattern.MatchString(id) || !objectIDPattern.MatchString(owner) {
		platform.WriteError(w, http.StatusBadRequest, "invalid parameters")
		return
	}
	ctx, cancel := s.ctx(r)
	defer cancel()
	rows, err := s.store.SharesByOwner(ctx, owner, id)
	if err != nil {
		s.internalError(w, "list resource shares failed", err)
		return
	}
	platform.WriteJSON(w, http.StatusOK, map[string]any{"shares": rows})
}
