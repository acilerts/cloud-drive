package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"

	"github.com/acilerts/cloud-drive/internal/platform"
)

type fileMetaDTO struct {
	ID             string    `json:"id"`
	OwnerID        string    `json:"ownerId"`
	Name           string    `json:"name"`
	ParentID       string    `json:"parentId,omitempty"`
	CurrentVersion int       `json:"currentVersion"`
	SHA256         string    `json:"sha256,omitempty"`
	CreatedAt      time.Time `json:"createdAt"`
	UpdatedAt      time.Time `json:"updatedAt"`
}

type versionDTO struct {
	Number      int       `json:"number"`
	SizeBytes   int64     `json:"sizeBytes"`
	ContentType string    `json:"contentType"`
	UploadedAt  time.Time `json:"uploadedAt"`
}

type sharingDTO struct {
	Available  bool         `json:"available"`
	SharedWith []ShareEntry `json:"sharedWith"`
}

type fileDetailsResponse struct {
	File    fileMetaDTO `json:"file"`
	Version versionDTO  `json:"version"`
	IsOwner bool        `json:"isOwner"`
	Sharing *sharingDTO `json:"sharing,omitempty"`
}

func composeDetails(file *File, version *FileVersion, isOwner bool, shares []ShareEntry, sharingOK bool) fileDetailsResponse {
	resp := fileDetailsResponse{
		File: fileMetaDTO{
			ID: file.ID.Hex(), OwnerID: file.OwnerID.Hex(), Name: file.Name,
			CurrentVersion: file.CurrentVersion, SHA256: file.SHA256,
			CreatedAt: file.CreatedAt, UpdatedAt: file.UpdatedAt,
		},
		Version: versionDTO{
			Number: version.VersionNumber, SizeBytes: version.SizeBytes,
			ContentType: version.ContentType, UploadedAt: version.CreatedAt,
		},
		IsOwner: isOwner,
	}
	if file.ParentID != nil {
		resp.File.ParentID = file.ParentID.Hex()
	}
	if isOwner {
		list := shares
		if !sharingOK || list == nil {
			list = []ShareEntry{}
		}
		resp.Sharing = &sharingDTO{Available: sharingOK, SharedWith: list}
	}
	return resp
}

func (service *Service) fileMeta(ctx context.Context, ownerID, fileID bson.ObjectID) (*File, *FileVersion, error) {
	if ownerID.IsZero() || fileID.IsZero() {
		return nil, nil, ErrFileNotFound
	}
	file, err := service.repository.FindFileByID(ctx, fileID, ownerID)
	if err != nil {
		if errors.Is(err, mongo.ErrNoDocuments) {
			return nil, nil, ErrFileNotFound
		}
		return nil, nil, fmt.Errorf("find file: %w", err)
	}
	version, err := service.repository.FindLatestFileVersion(ctx, fileID)
	if err != nil {
		if errors.Is(err, mongo.ErrNoDocuments) {
			return nil, nil, ErrFileNotFound
		}
		return nil, nil, fmt.Errorf("find latest file version: %w", err)
	}
	return file, version, nil
}

func (handler *Handler) sharesOf(ctx context.Context, ownerID, fileID string) ([]ShareEntry, bool) {
	lister, ok := handler.sharing.(ShareLister)
	if !ok {
		return nil, false
	}
	shares, err := lister.SharesOf(ctx, ownerID, fileID)
	if err != nil {
		return nil, false
	}
	return shares, true
}

func (handler *Handler) fileDetails(w http.ResponseWriter, r *http.Request) {
	userID, err := handler.authenticate(r)
	if err != nil {
		platform.WriteError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	fileID, err := bson.ObjectIDFromHex(r.PathValue("fileId"))
	if err != nil {
		platform.WriteError(w, http.StatusBadRequest, "invalid file ID")
		return
	}
	ctx := r.Context()

	isOwner := true
	file, version, err := handler.service.fileMeta(ctx, userID, fileID)
	if errors.Is(err, ErrFileNotFound) {
		sharedOwner, shareErr := handler.resolveSharedOwner(ctx, userID, fileID)
		switch {
		case shareErr == nil:
			isOwner = false
			file, version, err = handler.service.fileMeta(ctx, sharedOwner, fileID)
		case errors.Is(shareErr, errNoAccess):
		default:
			if writeIfUnavailable(w, shareErr) {
				return
			}
			platform.WriteError(w, http.StatusInternalServerError, "could not load file details")
			return
		}
	}
	if err != nil {
		if errors.Is(err, ErrFileNotFound) {
			platform.WriteError(w, http.StatusNotFound, "file not found")
			return
		}
		platform.WriteError(w, http.StatusInternalServerError, "could not load file details")
		return
	}

	var shares []ShareEntry
	sharingOK := false
	if isOwner {
		shares, sharingOK = handler.sharesOf(ctx, userID.Hex(), fileID.Hex())
	}
	w.Header().Set("Cache-Control", "private, no-store")
	platform.WriteJSON(w, http.StatusOK, composeDetails(file, version, isOwner, shares, sharingOK))
}
