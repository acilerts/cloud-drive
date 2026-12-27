package main

import (
	"context"

	"github.com/acilerts/cloud-drive/internal/events"
)

func (handler *Handler) emitVersion(ctx context.Context, fileID, ownerID, name string, version int, size int64) {
	handler.publisher.Publish(ctx, events.SubjVersionUploaded,
		&events.VersionUploaded{FileID: fileID, OwnerID: ownerID, Name: name, Version: version, SizeBytes: size})
}
