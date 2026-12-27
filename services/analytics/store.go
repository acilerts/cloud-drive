package main

import (
	"context"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

type StoredEvent struct {
	ID          bson.ObjectID `bson:"_id"`
	EventID     string        `bson:"eventId"`
	Type        string        `bson:"type"`
	ActorID     string        `bson:"actorId"`
	SubjectID   string        `bson:"subjectId"`
	SubjectKind string        `bson:"subjectKind,omitempty"`
	SubjectName string        `bson:"subjectName,omitempty"`
	Detail      string        `bson:"detail,omitempty"`
	OccurredAt  time.Time     `bson:"occurredAt"`
	RecordedAt  time.Time     `bson:"recordedAt"`
	Payload     string        `bson:"payload"`
}

type Store struct{ events *mongo.Collection }

func NewStore(db *mongo.Database) *Store { return &Store{events: db.Collection("events")} }

func (s *Store) EnsureIndexes(ctx context.Context) error {
	_, err := s.events.Indexes().CreateMany(ctx, []mongo.IndexModel{
		{Keys: bson.D{{Key: "eventId", Value: 1}}, Options: options.Index().SetUnique(true)},
		{Keys: bson.D{{Key: "actorId", Value: 1}, {Key: "occurredAt", Value: -1}}},
		{Keys: bson.D{{Key: "subjectId", Value: 1}, {Key: "occurredAt", Value: -1}}},
	})
	return err
}

func (s *Store) Append(ctx context.Context, e *StoredEvent) error {
	e.ID = bson.NewObjectID()
	e.RecordedAt = time.Now().UTC()
	_, err := s.events.InsertOne(ctx, e)
	if mongo.IsDuplicateKeyError(err) {
		return nil
	}
	return err
}

func (s *Store) ListByActor(ctx context.Context, actor string, before time.Time, limit int) ([]StoredEvent, error) {
	filter := bson.M{"actorId": actor}
	if !before.IsZero() {
		filter["occurredAt"] = bson.M{"$lt": before}
	}
	cur, err := s.events.Find(ctx, filter, options.Find().
		SetSort(bson.D{{Key: "occurredAt", Value: -1}, {Key: "_id", Value: -1}}).
		SetLimit(int64(limit)))
	if err != nil {
		return nil, err
	}
	var out []StoredEvent
	if err := cur.All(ctx, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Store) LatestNames(ctx context.Context, ids []string) (map[string]string, error) {
	names := map[string]string{}
	if len(ids) == 0 {
		return names, nil
	}
	cur, err := s.events.Find(ctx,
		bson.M{"subjectId": bson.M{"$in": ids}, "subjectName": bson.M{"$exists": true, "$ne": ""}},
		options.Find().
			SetSort(bson.D{{Key: "occurredAt", Value: -1}}).
			SetLimit(2000).
			SetProjection(bson.M{"subjectId": 1, "subjectName": 1}))
	if err != nil {
		return nil, err
	}
	var rows []StoredEvent
	if err := cur.All(ctx, &rows); err != nil {
		return nil, err
	}
	for _, r := range rows {
		if _, seen := names[r.SubjectID]; !seen {
			names[r.SubjectID] = r.SubjectName
		}
	}
	return names, nil
}
