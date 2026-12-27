package main

import (
	"context"
	"log/slog"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/acilerts/cloud-drive/internal/events"
	"github.com/acilerts/cloud-drive/internal/platform"
	"github.com/acilerts/cloud-drive/internal/resilience"
)

type nodePublisher = *events.Publisher

func (handler *Handler) emitNodeCreated(ctx context.Context, nodeID, kind, ownerID string,
	parentID *bson.ObjectID, name string, size int64, contentType string) {
	ev := &events.NodeCreated{NodeID: nodeID, Kind: kind, OwnerID: ownerID,
		Name: name, SizeBytes: size, ContentType: contentType}
	if parentID != nil {
		ev.ParentID = parentID.Hex()
	}
	handler.publisher.Publish(ctx, events.SubjNodeCreated, ev)
}

func (handler *Handler) emitRenamed(ctx context.Context, nodeID, ownerID, name string) {
	handler.publisher.Publish(ctx, events.SubjNodeRenamed,
		&events.NodeRenamed{NodeID: nodeID, OwnerID: ownerID, Name: name})
}

func (handler *Handler) emitDownloaded(ctx context.Context, fileID, userID, ownerID string) {
	handler.publisher.Publish(ctx, events.SubjFileDownloaded,
		&events.FileDownloaded{FileID: fileID, UserID: userID, OwnerID: ownerID})
}

func setupIntegrations(ctx context.Context, logger *slog.Logger, handler *Handler, internalToken string) error {
	natsURL, err := platform.Required("NATS_URL")
	if err != nil {
		return err
	}
	sharingURL, err := platform.Required("SHARING_SERVICE_URL")
	if err != nil {
		return err
	}
	cfg, err := resilience.ConfigFromEnv("sharing")
	if err != nil {
		return err
	}
	cfg.Logger = logger

	handler.sharing = NewSharingClient(sharingURL, internalToken, resilience.New(cfg))
	pub := events.NewPublisher(logger)
	handler.publisher = pub
	go pub.Run(ctx, natsURL, "files")
	return nil
}
