package main

import (
	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/acilerts/cloud-drive/internal/events"
)

func buildSearchQuery(userID string, roots []string, text string, size int) map[string]any {
	access := []any{map[string]any{"term": map[string]any{"ownerId": userID}}}
	if len(roots) > 0 {
		access = append(access,
			map[string]any{"terms": map[string]any{"id": roots}},
			map[string]any{"terms": map[string]any{"ancestors": roots}})
	}
	nameMatch := []any{
		map[string]any{"match": map[string]any{"name": map[string]any{"query": text, "fuzziness": "AUTO"}}},
		map[string]any{"match": map[string]any{"name.ngram": map[string]any{"query": text}}},
	}
	return map[string]any{
		"size": size,
		"query": map[string]any{"bool": map[string]any{
			"filter": []any{map[string]any{"bool": map[string]any{"should": access, "minimum_should_match": 1}}},
			"must":   []any{map[string]any{"bool": map[string]any{"should": nameMatch, "minimum_should_match": 1}}},
		}},
	}
}

func splitHits(userID string, docs []NodeDoc) ([]Folder, []File, []SharedHit) {
	folders, files, shared := []Folder{}, []File{}, []SharedHit{}
	for _, d := range docs {
		id, err := bson.ObjectIDFromHex(d.ID)
		if err != nil {
			continue
		}
		owner, err := bson.ObjectIDFromHex(d.OwnerID)
		if err != nil {
			continue
		}
		if d.OwnerID != userID {
			shared = append(shared, SharedHit{ID: d.ID, Name: d.Name, Kind: d.Kind, OwnerID: d.OwnerID})
			continue
		}
		var parent *bson.ObjectID
		if d.ParentID != "" {
			if p, err := bson.ObjectIDFromHex(d.ParentID); err == nil {
				parent = &p
			}
		}
		switch d.Kind {
		case events.KindFolder:
			folders = append(folders, Folder{ID: id, OwnerID: owner, Name: d.Name, ParentID: parent,
				CreatedAt: d.CreatedAt, UpdatedAt: d.UpdatedAt})
		case events.KindFile:
			files = append(files, File{ID: id, OwnerID: owner, Name: d.Name, ParentID: parent,
				CurrentVersion: d.Version, CreatedAt: d.CreatedAt, UpdatedAt: d.UpdatedAt})
		}
	}
	return folders, files, shared
}
