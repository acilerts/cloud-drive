package main

import (
	"context"
	"net/http"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/acilerts/cloud-drive/internal/platform"
)

type SearchHit struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Kind    string `json:"kind"`
	OwnerID string `json:"ownerId"`
}

func validSearchQuery(s string) bool {
	n := utf8.RuneCountInString(s)
	if n < 1 || n > 100 {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

const searchCypherTail = `
MATCH (r:Resource)-[:CHILD_OF*0..64]->(root)
WHERE r.ownerId IS NOT NULL AND r.ownerId <> $uid AND toLower(r.name) CONTAINS $q
RETURN DISTINCT r.id AS id, r.name AS name, r.kind AS kind, r.ownerId AS ownerId
LIMIT 100`

func (s *Store) SearchShared(ctx context.Context, uid, query string) ([]SearchHit, error) {
	params := map[string]any{"uid": uid, "q": strings.ToLower(query)}
	queries := []string{
		`MATCH (:User {id: $uid})-[:HAS_ACCESS]->(root:Resource)` + searchCypherTail,
		`MATCH (:User {id: $uid})-[:MEMBER_OF]->(:Group)-[:HAS_ACCESS]->(root:Resource)` + searchCypherTail,
	}
	seen := map[string]bool{}
	out := []SearchHit{}
	for _, q := range queries {
		res, err := s.read(ctx, q, params)
		if err != nil {
			return nil, err
		}
		for _, rec := range res.Records {
			id := asString(field(rec, "id"))
			if id == "" || seen[id] {
				continue
			}
			seen[id] = true
			out = append(out, SearchHit{
				ID: id, Name: asString(field(rec, "name")),
				Kind: asString(field(rec, "kind")), OwnerID: asString(field(rec, "ownerId")),
			})
		}
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	if len(out) > 100 {
		out = out[:100]
	}
	return out, nil
}

func (s *Server) handleInternalSearch(w http.ResponseWriter, r *http.Request) {
	uid := r.URL.Query().Get("userId")
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if !objectIDPattern.MatchString(uid) || !validSearchQuery(q) {
		platform.WriteError(w, http.StatusBadRequest, "invalid parameters")
		return
	}
	ctx, cancel := s.ctx(r)
	defer cancel()
	hits, err := s.store.SearchShared(ctx, uid, q)
	if err != nil {
		s.internalError(w, "shared search failed", err)
		return
	}
	platform.WriteJSON(w, http.StatusOK, map[string]any{"items": hits})
}
