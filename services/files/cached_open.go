package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
)

func (handler *Handler) openFile(ctx context.Context, ownerID, fileID bson.ObjectID) (*File, *FileVersion, io.ReadCloser, error) {
	if handler.cache == nil {
		return handler.service.OpenFile(ctx, ownerID, fileID)
	}
	return handler.service.openFileCached(ctx, handler.cache, ownerID, fileID)
}

func (service *Service) openFileCached(ctx context.Context, cache *ContentCache, ownerID, fileID bson.ObjectID) (*File, *FileVersion, io.ReadCloser, error) {
	if service.objectStore == nil {
		return nil, nil, nil, errors.New("object storage is not configured")
	}
	objectReader, ok := service.objectStore.(ObjectReader)
	if !ok {
		return nil, nil, nil, errors.New("object storage does not support reading")
	}
	if ownerID.IsZero() || fileID.IsZero() {
		return nil, nil, nil, ErrFileNotFound
	}

	file, err := service.repository.FindFileByID(ctx, fileID, ownerID)
	if err != nil {
		if errors.Is(err, mongo.ErrNoDocuments) {
			return nil, nil, nil, ErrFileNotFound
		}
		return nil, nil, nil, fmt.Errorf("find file: %w", err)
	}
	version, err := service.repository.FindLatestFileVersion(ctx, fileID)
	if err != nil {
		if errors.Is(err, mongo.ErrNoDocuments) {
			return nil, nil, nil, ErrFileNotFound
		}
		return nil, nil, nil, fmt.Errorf("find latest file version: %w", err)
	}
	if version.VersionNumber != file.CurrentVersion {
		return nil, nil, nil, errors.New("file version metadata is inconsistent")
	}

	hot := cache.NoteAccess(ctx, file.ID.Hex())
	if data, hit := cache.Get(ctx, version.ObjectKey, version.SizeBytes); hit {
		cache.logger.Info("file cache", "result", "hit", "fileId", file.ID.Hex())
		return file, version, io.NopCloser(bytes.NewReader(data)), nil
	}

	content, err := objectReader.Open(ctx, version.ObjectKey)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("open file content: %w", err)
	}
	if !hot || version.SizeBytes <= 0 || version.SizeBytes > cache.cfg.MaxFileBytes {
		return file, version, content, nil
	}

	data, err := io.ReadAll(io.LimitReader(content, cache.cfg.MaxFileBytes+1))
	_ = content.Close()
	if err != nil {
		return nil, nil, nil, fmt.Errorf("read file content: %w", err)
	}
	if int64(len(data)) > cache.cfg.MaxFileBytes {
		return nil, nil, nil, errors.New("stored object is larger than its metadata claims")
	}
	if int64(len(data)) == version.SizeBytes {
		cache.Put(ctx, version.ObjectKey, data)
		cache.logger.Info("file cache", "result", "stored", "fileId", file.ID.Hex())
	}
	return file, version, io.NopCloser(bytes.NewReader(data)), nil
}
