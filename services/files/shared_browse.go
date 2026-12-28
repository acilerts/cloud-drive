package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/acilerts/cloud-drive/internal/platform"
	"github.com/acilerts/cloud-drive/internal/resilience"
)

const maxSearchQueryLen = 100

type SharedHit struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Kind    string `json:"kind"`
	OwnerID string `json:"ownerId"`
}

type SharedSearcher interface {
	SearchShared(ctx context.Context, userID, query string) ([]SharedHit, error)
}

func (c *SharingClient) SearchShared(ctx context.Context, userID, query string) ([]SharedHit, error) {
	q := url.Values{"userId": {userID}, "q": {query}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/internal/search?"+q.Encode(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-Internal-Token", c.token)
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("search shared: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 500 {
		return nil, fmt.Errorf("sharing service returned HTTP %d: %w", resp.StatusCode, resilience.ErrUnavailable)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("sharing service returned HTTP %d", resp.StatusCode)
	}
	var out struct {
		Items []SharedHit `json:"items"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out); err != nil {
		return nil, fmt.Errorf("decode search response: %w", err)
	}
	return out.Items, nil
}

func (handler *Handler) listSharedFolder(ctx context.Context, requester, folderID bson.ObjectID) (*FolderContents, error) {
	owner, err := handler.resolveSharedOwner(ctx, requester, folderID)
	if err != nil {
		if errors.Is(err, errNoAccess) {
			return nil, ErrParentNotFound
		}
		return nil, err
	}
	return handler.service.ListFolderContents(ctx, owner, &folderID)
}

func (handler *Handler) searchShared(ctx context.Context, requester bson.ObjectID, query string) ([]SharedHit, bool) {
	searcher, ok := handler.sharing.(SharedSearcher)
	if !ok {
		return []SharedHit{}, false
	}
	hits, err := searcher.SearchShared(ctx, requester.Hex(), query)
	if err != nil {
		return []SharedHit{}, false
	}
	if hits == nil {
		hits = []SharedHit{}
	}
	return hits, true
}

func (handler *Handler) listFolderContents(w http.ResponseWriter, r *http.Request) {
	ownerID, err := handler.authenticate(r)
	if err != nil {
		platform.WriteError(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	var parentID *bson.ObjectID
	if v := r.URL.Query().Get("parentId"); v != "" {
		id, err := bson.ObjectIDFromHex(v)
		if err != nil {
			platform.WriteError(w, http.StatusBadRequest, "invalid parentId")
			return
		}
		parentID = &id
	}

	contents, err := handler.service.ListFolderContents(r.Context(), ownerID, parentID)
	if errors.Is(err, ErrParentNotFound) && parentID != nil {
		contents, err = handler.listSharedFolder(r.Context(), ownerID, *parentID)
	}
	if err != nil {
		if writeIfUnavailable(w, err) {
			return
		}
		if errors.Is(err, ErrParentNotFound) {
			platform.WriteError(w, http.StatusNotFound, "parent folder not found")
			return
		}
		platform.WriteError(w, http.StatusInternalServerError, "could not list folder contents")
		return
	}
	platform.WriteJSON(w, http.StatusOK, contents)
}

func (handler *Handler) searchMongo(w http.ResponseWriter, r *http.Request) {
	ownerID, err := handler.authenticate(r)
	if err != nil {
		platform.WriteError(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	query := strings.TrimSpace(r.URL.Query().Get("q"))
	if utf8.RuneCountInString(query) > maxSearchQueryLen {
		platform.WriteError(w, http.StatusBadRequest, "invalid search query")
		return
	}

	results, err := handler.service.Search(r.Context(), ownerID, query)
	if err != nil {
		if errors.Is(err, ErrInvalidSearchQuery) {
			platform.WriteError(w, http.StatusBadRequest, "invalid search query")
			return
		}
		platform.WriteError(w, http.StatusInternalServerError, "could not search content")
		return
	}

	raw, err := json.Marshal(results)
	if err != nil {
		platform.WriteError(w, http.StatusInternalServerError, "could not search content")
		return
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		platform.WriteError(w, http.StatusInternalServerError, "could not search content")
		return
	}
	shared, available := handler.searchShared(r.Context(), ownerID, query)
	out["shared"] = shared
	out["sharedAvailable"] = available
	platform.WriteJSON(w, http.StatusOK, out)
}
