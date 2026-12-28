package main

import (
	"context"
	"errors"
	"sort"
	"strconv"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

type ProjStore struct {
	events      *mongo.Collection
	nodes       *mongo.Collection
	downloads   *mongo.Collection
	userShares  *mongo.Collection
	groupShares *mongo.Collection
	groups      *mongo.Collection
	state       *mongo.Collection
}

func NewProjStore(db *mongo.Database, eventStore *mongo.Collection) *ProjStore {
	return &ProjStore{
		events:      eventStore,
		nodes:       db.Collection("proj_nodes"),
		downloads:   db.Collection("proj_downloads"),
		userShares:  db.Collection("proj_user_shares"),
		groupShares: db.Collection("proj_group_shares"),
		groups:      db.Collection("proj_groups"),
		state:       db.Collection("proj_state"),
	}
}

func (s *ProjStore) EnsureIndexes(ctx context.Context) error {
	specs := []struct {
		c    *mongo.Collection
		keys bson.D
	}{
		{s.nodes, bson.D{{Key: "ownerId", Value: 1}, {Key: "kind", Value: 1}}},
		{s.nodes, bson.D{{Key: "parentId", Value: 1}}},
		{s.downloads, bson.D{{Key: "userId", Value: 1}, {Key: "fileId", Value: 1}}},
		{s.userShares, bson.D{{Key: "userId", Value: 1}}},
		{s.groupShares, bson.D{{Key: "groupId", Value: 1}}},
		{s.groups, bson.D{{Key: "members", Value: 1}}},
	}
	for _, sp := range specs {
		if _, err := sp.c.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: sp.keys}); err != nil {
			return err
		}
	}
	return nil
}

var upsert = options.UpdateOne().SetUpsert(true)

func (s *ProjStore) EventsAfter(ctx context.Context, after bson.ObjectID, limit int) ([]StoredEvent, error) {
	cur, err := s.events.Find(ctx, bson.M{"_id": bson.M{"$gt": after}},
		options.Find().SetSort(bson.D{{Key: "_id", Value: 1}}).SetLimit(int64(limit)))
	if err != nil {
		return nil, err
	}
	var out []StoredEvent
	if err := cur.All(ctx, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *ProjStore) Checkpoint(ctx context.Context) (bson.ObjectID, error) {
	var doc struct {
		LastID bson.ObjectID `bson:"lastId"`
	}
	err := s.state.FindOne(ctx, bson.M{"_id": "checkpoint"}).Decode(&doc)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return bson.ObjectID{}, nil
	}
	return doc.LastID, err
}

func (s *ProjStore) SaveCheckpoint(ctx context.Context, id bson.ObjectID) error {
	_, err := s.state.UpdateOne(ctx, bson.M{"_id": "checkpoint"},
		bson.M{"$set": bson.M{"lastId": id, "updatedAt": time.Now().UTC()}}, upsert)
	return err
}

func (s *ProjStore) ResetProjections(ctx context.Context) error {
	for _, c := range []*mongo.Collection{s.nodes, s.downloads, s.userShares, s.groupShares, s.groups, s.state} {
		if _, err := c.DeleteMany(ctx, bson.M{}); err != nil {
			return err
		}
	}
	return nil
}

func (s *ProjStore) UpsertNode(ctx context.Context, n ProjNode) error {
	_, err := s.nodes.UpdateOne(ctx, bson.M{"_id": n.ID}, bson.M{
		"$set": bson.M{"kind": n.Kind, "ownerId": n.OwnerID, "parentId": n.ParentID,
			"name": n.Name, "contentType": n.ContentType},
		"$setOnInsert": bson.M{"deleted": false},
	}, upsert)
	return err
}

func (s *ProjStore) SetVersionSize(ctx context.Context, fileID string, version int, size int64) error {
	_, err := s.nodes.UpdateOne(ctx, bson.M{"_id": fileID},
		bson.M{"$set": bson.M{"sizes." + strconv.Itoa(version): size}}, upsert)
	return err
}

func (s *ProjStore) RenameNode(ctx context.Context, id, name string) error {
	_, err := s.nodes.UpdateOne(ctx, bson.M{"_id": id}, bson.M{"$set": bson.M{"name": name}})
	return err
}

func (s *ProjStore) DeleteSubtree(ctx context.Context, id string) error {
	ids := []string{id}
	frontier := []string{id}
	for depth := 0; depth < 64 && len(frontier) > 0 && len(ids) < 100000; depth++ {
		kids, err := s.refs(ctx, bson.M{"parentId": bson.M{"$in": frontier}, "deleted": bson.M{"$ne": true}})
		if err != nil {
			return err
		}
		frontier = frontier[:0]
		for _, k := range kids {
			ids = append(ids, k.ID)
			frontier = append(frontier, k.ID)
		}
	}
	_, err := s.nodes.UpdateMany(ctx, bson.M{"_id": bson.M{"$in": ids}}, bson.M{"$set": bson.M{"deleted": true}})
	return err
}

func (s *ProjStore) AddDownload(ctx context.Context, eventID, userID, fileID string, at time.Time) error {
	_, err := s.downloads.UpdateOne(ctx, bson.M{"_id": eventID},
		bson.M{"$set": bson.M{"userId": userID, "fileId": fileID, "at": at}}, upsert)
	return err
}

func (s *ProjStore) SetUserShare(ctx context.Context, userID, resourceID string, present bool) error {
	id := userID + ":" + resourceID
	if !present {
		_, err := s.userShares.DeleteOne(ctx, bson.M{"_id": id})
		return err
	}
	_, err := s.userShares.UpdateOne(ctx, bson.M{"_id": id},
		bson.M{"$set": bson.M{"userId": userID, "resourceId": resourceID}}, upsert)
	return err
}

func (s *ProjStore) SetGroupShare(ctx context.Context, groupID, resourceID string, present bool) error {
	id := groupID + ":" + resourceID
	if !present {
		_, err := s.groupShares.DeleteOne(ctx, bson.M{"_id": id})
		return err
	}
	_, err := s.groupShares.UpdateOne(ctx, bson.M{"_id": id},
		bson.M{"$set": bson.M{"groupId": groupID, "resourceId": resourceID}}, upsert)
	return err
}

func (s *ProjStore) UpsertGroup(ctx context.Context, groupID string) error {
	_, err := s.groups.UpdateOne(ctx, bson.M{"_id": groupID},
		bson.M{"$setOnInsert": bson.M{"members": bson.A{}}}, upsert)
	return err
}

func (s *ProjStore) SetMember(ctx context.Context, groupID, userID string, present bool) error {
	if present {
		_, err := s.groups.UpdateOne(ctx, bson.M{"_id": groupID},
			bson.M{"$addToSet": bson.M{"members": userID}}, upsert)
		return err
	}
	_, err := s.groups.UpdateOne(ctx, bson.M{"_id": groupID}, bson.M{"$pull": bson.M{"members": userID}})
	return err
}

func (s *ProjStore) DeleteGroup(ctx context.Context, groupID string) error {
	if _, err := s.groups.DeleteOne(ctx, bson.M{"_id": groupID}); err != nil {
		return err
	}
	_, err := s.groupShares.DeleteMany(ctx, bson.M{"groupId": groupID})
	return err
}

type TypeCount struct {
	Type  string `json:"type"`
	Count int    `json:"count"`
}

type TopFile struct {
	FileID   string `json:"fileId"`
	Name     string `json:"name"`
	Accesses int    `json:"accesses"`
}

type Stats struct {
	StorageUsedBytes int64       `json:"storageUsedBytes"`
	FileCount        int         `json:"fileCount"`
	FilesByType      []TypeCount `json:"filesByType"`
	TopAccessed      []TopFile   `json:"topAccessed"`
	SharedWithMe     int         `json:"sharedWithMe"`
}

type FileRow struct {
	ID          string           `bson:"_id"`
	Name        string           `bson:"name"`
	ContentType string           `bson:"contentType"`
	Sizes       map[string]int64 `bson:"sizes"`
}

type accessCount struct {
	FileID string `bson:"_id"`
	N      int    `bson:"n"`
}

type nodeRef struct {
	ID      string `bson:"_id"`
	Kind    string `bson:"kind"`
	OwnerID string `bson:"ownerId"`
}

func summarize(files []FileRow) (int64, []TypeCount) {
	var total int64
	counts := map[string]int{}
	for _, f := range files {
		for _, sz := range f.Sizes {
			total += sz
		}
		t := f.ContentType
		if t == "" {
			t = "unknown"
		}
		counts[t]++
	}
	out := make([]TypeCount, 0, len(counts))
	for t, c := range counts {
		out = append(out, TypeCount{Type: t, Count: c})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Type < out[j].Type
	})
	return total, out
}

func pickTop(counts []accessCount, names map[string]string, n int) []TopFile {
	out := []TopFile{}
	for _, c := range counts {
		name, ok := names[c.FileID]
		if !ok {
			continue
		}
		out = append(out, TopFile{FileID: c.FileID, Name: name, Accesses: c.N})
		if len(out) == n {
			break
		}
	}
	return out
}

func (s *ProjStore) refs(ctx context.Context, filter bson.M) ([]nodeRef, error) {
	cur, err := s.nodes.Find(ctx, filter,
		options.Find().SetProjection(bson.M{"kind": 1, "ownerId": 1}).SetLimit(50000))
	if err != nil {
		return nil, err
	}
	var out []nodeRef
	if err := cur.All(ctx, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *ProjStore) Stats(ctx context.Context, userID string) (Stats, error) {
	cur, err := s.nodes.Find(ctx, bson.M{"ownerId": userID, "kind": "file", "deleted": bson.M{"$ne": true}},
		options.Find().SetLimit(100000))
	if err != nil {
		return Stats{}, err
	}
	var files []FileRow
	if err := cur.All(ctx, &files); err != nil {
		return Stats{}, err
	}
	total, byType := summarize(files)

	top, err := s.topAccessed(ctx, userID, 5)
	if err != nil {
		return Stats{}, err
	}
	shared, err := s.sharedCount(ctx, userID)
	if err != nil {
		return Stats{}, err
	}
	return Stats{StorageUsedBytes: total, FileCount: len(files), FilesByType: byType,
		TopAccessed: top, SharedWithMe: shared}, nil
}

func (s *ProjStore) topAccessed(ctx context.Context, userID string, n int) ([]TopFile, error) {
	cur, err := s.downloads.Aggregate(ctx, mongo.Pipeline{
		{{Key: "$match", Value: bson.M{"userId": userID}}},
		{{Key: "$group", Value: bson.M{"_id": "$fileId", "n": bson.M{"$sum": 1}}}},
		{{Key: "$sort", Value: bson.D{{Key: "n", Value: -1}, {Key: "_id", Value: 1}}}},
		{{Key: "$limit", Value: 50}},
	})
	if err != nil {
		return nil, err
	}
	var counts []accessCount
	if err := cur.All(ctx, &counts); err != nil {
		return nil, err
	}
	if len(counts) == 0 {
		return []TopFile{}, nil
	}
	ids := make([]string, 0, len(counts))
	for _, c := range counts {
		ids = append(ids, c.FileID)
	}
	ncur, err := s.nodes.Find(ctx, bson.M{"_id": bson.M{"$in": ids}, "kind": "file", "deleted": bson.M{"$ne": true}},
		options.Find().SetProjection(bson.M{"name": 1}))
	if err != nil {
		return nil, err
	}
	var rows []struct {
		ID   string `bson:"_id"`
		Name string `bson:"name"`
	}
	if err := ncur.All(ctx, &rows); err != nil {
		return nil, err
	}
	names := make(map[string]string, len(rows))
	for _, r := range rows {
		names[r.ID] = r.Name
	}
	return pickTop(counts, names, n), nil
}

func (s *ProjStore) sharedCount(ctx context.Context, userID string) (int, error) {
	roots := map[string]bool{}

	ucur, err := s.userShares.Find(ctx, bson.M{"userId": userID})
	if err != nil {
		return 0, err
	}
	var us []struct {
		ResourceID string `bson:"resourceId"`
	}
	if err := ucur.All(ctx, &us); err != nil {
		return 0, err
	}
	for _, u := range us {
		roots[u.ResourceID] = true
	}

	gcur, err := s.groups.Find(ctx, bson.M{"members": userID}, options.Find().SetProjection(bson.M{"_id": 1}))
	if err != nil {
		return 0, err
	}
	var gs []struct {
		ID string `bson:"_id"`
	}
	if err := gcur.All(ctx, &gs); err != nil {
		return 0, err
	}
	if len(gs) > 0 {
		groupIDs := make([]string, 0, len(gs))
		for _, g := range gs {
			groupIDs = append(groupIDs, g.ID)
		}
		scur, err := s.groupShares.Find(ctx, bson.M{"groupId": bson.M{"$in": groupIDs}})
		if err != nil {
			return 0, err
		}
		var gsh []struct {
			ResourceID string `bson:"resourceId"`
		}
		if err := scur.All(ctx, &gsh); err != nil {
			return 0, err
		}
		for _, g := range gsh {
			roots[g.ResourceID] = true
		}
	}
	if len(roots) == 0 {
		return 0, nil
	}

	ids := make([]string, 0, len(roots))
	for id := range roots {
		ids = append(ids, id)
	}
	start, err := s.refs(ctx, bson.M{"_id": bson.M{"$in": ids}, "deleted": bson.M{"$ne": true}})
	if err != nil {
		return 0, err
	}
	files := map[string]bool{}
	var frontier []string
	add := func(n nodeRef) {
		switch n.Kind {
		case "file":
			if n.OwnerID != userID {
				files[n.ID] = true
			}
		case "folder":
			frontier = append(frontier, n.ID)
		}
	}
	for _, n := range start {
		add(n)
	}
	visited := 0
	for depth := 0; depth < 64 && len(frontier) > 0 && visited < 20000; depth++ {
		current := frontier
		frontier = nil
		kids, err := s.refs(ctx, bson.M{"parentId": bson.M{"$in": current}, "deleted": bson.M{"$ne": true}})
		if err != nil {
			return 0, err
		}
		for _, k := range kids {
			visited++
			add(k)
		}
	}
	return len(files), nil
}
