package main

import (
	"context"
	"net/http"
	"sort"

	"github.com/acilerts/cloud-drive/internal/platform"
)

const maxSharedRoots = 5000

func mergeRoots(lists ...[]string) []string {
	set := map[string]bool{}
	for _, l := range lists {
		for _, id := range l {
			if objectIDPattern.MatchString(id) {
				set[id] = true
			}
		}
	}
	out := make([]string, 0, len(set))
	for id := range set {
		out = append(out, id)
	}
	sort.Strings(out)
	if len(out) > maxSharedRoots {
		out = out[:maxSharedRoots]
	}
	return out
}

func (s *Store) SharedRoots(ctx context.Context, uid string) ([]string, error) {
	queries := []string{
		`MATCH (:User {id: $uid})-[:HAS_ACCESS]->(r:Resource) RETURN collect(DISTINCT r.id) AS ids`,
		`MATCH (:User {id: $uid})-[:MEMBER_OF]->(:Group)-[:HAS_ACCESS]->(r:Resource) RETURN collect(DISTINCT r.id) AS ids`,
	}
	var lists [][]string
	for _, q := range queries {
		res, err := s.read(ctx, q, map[string]any{"uid": uid})
		if err != nil {
			return nil, err
		}
		if len(res.Records) > 0 {
			lists = append(lists, toStrings(field(res.Records[0], "ids")))
		}
	}
	return mergeRoots(lists...), nil
}

func (s *Server) handleInternalSharedRoots(w http.ResponseWriter, r *http.Request) {
	uid := r.URL.Query().Get("userId")
	if !objectIDPattern.MatchString(uid) {
		platform.WriteError(w, http.StatusBadRequest, "invalid parameters")
		return
	}
	ctx, cancel := s.ctx(r)
	defer cancel()
	ids, err := s.store.SharedRoots(ctx, uid)
	if err != nil {
		s.internalError(w, "shared roots failed", err)
		return
	}
	platform.WriteJSON(w, http.StatusOK, map[string]any{"ids": ids})
}
