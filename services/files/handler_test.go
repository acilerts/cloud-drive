package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"

	"bytes"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/acilerts/cloud-drive/internal/platform"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
)

func createTestHandler(t *testing.T) (*Handler, string) {
	t.Helper()

	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate test key: %v", err)
	}

	userID := bson.NewObjectID()

	token, err := platform.SignToken(
		privateKey,
		userID.Hex(),
		"user",
		time.Hour,
	)
	if err != nil {
		t.Fatalf("sign test token: %v", err)
	}

	return NewHandler(nil, publicKey), token
}

func TestCreateFolderWithoutAuthorization(t *testing.T) {
	handler := NewHandler(nil, nil)

	mux := http.NewServeMux()
	handler.Routes(mux)

	request := httptest.NewRequest(
		http.MethodPost,
		"/folders",
		strings.NewReader(`{"name":"Dokumenti"}`),
	)

	response := httptest.NewRecorder()
	mux.ServeHTTP(response, request)

	if response.Code != http.StatusUnauthorized {
		t.Errorf("expected status %d, got %d",
			http.StatusUnauthorized, response.Code)
	}
}

func TestCreateFolderWithInvalidAuthorizationScheme(t *testing.T) {
	handler := NewHandler(nil, nil)

	mux := http.NewServeMux()
	handler.Routes(mux)

	request := httptest.NewRequest(
		http.MethodPost,
		"/folders",
		strings.NewReader(`{"name":"Dokumenti"}`),
	)

	request.Header.Set("Authorization", "Basic some-token")

	response := httptest.NewRecorder()
	mux.ServeHTTP(response, request)

	if response.Code != http.StatusUnauthorized {
		t.Errorf("expected status %d, got %d",
			http.StatusUnauthorized, response.Code)
	}
}

func TestCreateFolderWithInvalidJSON(t *testing.T) {
	handler, token := createTestHandler(t)

	mux := http.NewServeMux()
	handler.Routes(mux)

	request := httptest.NewRequest(
		http.MethodPost,
		"/folders",
		strings.NewReader(`{"name":`),
	)
	request.Header.Set("Authorization", "Bearer "+token)

	response := httptest.NewRecorder()
	mux.ServeHTTP(response, request)

	if response.Code != http.StatusBadRequest {
		t.Errorf("expected status %d, got %d",
			http.StatusBadRequest, response.Code)
	}
}

func TestCreateFolderWithInvalidParentID(t *testing.T) {
	handler, token := createTestHandler(t)

	mux := http.NewServeMux()
	handler.Routes(mux)

	request := httptest.NewRequest(
		http.MethodPost,
		"/folders",
		strings.NewReader(`{"name":"Dokumenti","parentId":"nije-validan-id"}`),
	)
	request.Header.Set("Authorization", "Bearer "+token)

	response := httptest.NewRecorder()
	mux.ServeHTTP(response, request)

	if response.Code != http.StatusBadRequest {
		t.Errorf("expected status %d, got %d",
			http.StatusBadRequest, response.Code)
	}
}

func TestCreateFolderWithUnknownOwnerIDField(t *testing.T) {
	handler, token := createTestHandler(t)

	mux := http.NewServeMux()
	handler.Routes(mux)

	request := httptest.NewRequest(
		http.MethodPost,
		"/folders",
		strings.NewReader(`{"name":"Dokumenti","ownerId":"123456789012345678901234"}`),
	)
	request.Header.Set("Authorization", "Bearer "+token)

	response := httptest.NewRecorder()
	mux.ServeHTTP(response, request)

	if response.Code != http.StatusBadRequest {
		t.Errorf("expected status %d, got %d",
			http.StatusBadRequest, response.Code)
	}
}

type handlerTestRepository struct {
	folders      map[bson.ObjectID]*Folder
	files        map[bson.ObjectID]*File
	fileVersions map[bson.ObjectID]*FileVersion
}

func newHandlerTestRepository() *handlerTestRepository {
	return &handlerTestRepository{
		folders:      make(map[bson.ObjectID]*Folder),
		files:        make(map[bson.ObjectID]*File),
		fileVersions: make(map[bson.ObjectID]*FileVersion),
	}
}

func (repository *handlerTestRepository) CreateFolder(
	ctx context.Context,
	folder *Folder,
) error {
	repository.folders[folder.ID] = folder
	return nil
}

func (repository *handlerTestRepository) FindFolderByID(
	ctx context.Context,
	folderID bson.ObjectID,
	ownerID bson.ObjectID,
) (*Folder, error) {
	folder, exists := repository.folders[folderID]
	if !exists || folder.OwnerID != ownerID {
		return nil, mongo.ErrNoDocuments
	}

	return folder, nil
}

func (repository *handlerTestRepository) FindFolders(
	ctx context.Context,
	ownerID bson.ObjectID,
	parentID *bson.ObjectID,
) ([]Folder, error) {
	var folders []Folder

	for _, folder := range repository.folders {
		if folder.OwnerID != ownerID {
			continue
		}

		if parentID == nil {
			if folder.ParentID != nil {
				continue
			}
		} else {
			if folder.ParentID == nil || *folder.ParentID != *parentID {
				continue
			}
		}

		folders = append(folders, *folder)
	}

	return folders, nil
}

func (repository *handlerTestRepository) FindFiles(
	ctx context.Context,
	ownerID bson.ObjectID,
	parentID *bson.ObjectID,
) ([]File, error) {
	var files []File

	for _, file := range repository.files {
		if file.OwnerID != ownerID {
			continue
		}

		if parentID == nil {
			if file.ParentID != nil {
				continue
			}
		} else {
			if file.ParentID == nil || *file.ParentID != *parentID {
				continue
			}
		}

		files = append(files, *file)
	}

	return files, nil
}

func (repository *handlerTestRepository) SearchFolders(
	ctx context.Context,
	ownerID bson.ObjectID,
	query string,
) ([]Folder, error) {
	var folders []Folder

	query = strings.ToLower(query)

	for _, folder := range repository.folders {
		if folder.OwnerID != ownerID {
			continue
		}

		if strings.Contains(strings.ToLower(folder.Name), query) {
			folders = append(folders, *folder)
		}
	}

	return folders, nil
}

func (repository *handlerTestRepository) SearchFiles(
	ctx context.Context,
	ownerID bson.ObjectID,
	query string,
) ([]File, error) {
	var files []File

	query = strings.ToLower(query)

	for _, file := range repository.files {
		if file.OwnerID != ownerID {
			continue
		}

		if strings.Contains(strings.ToLower(file.Name), query) {
			files = append(files, *file)
		}
	}

	return files, nil
}

func (repository *handlerTestRepository) RenameFolder(
	ctx context.Context,
	folderID bson.ObjectID,
	ownerID bson.ObjectID,
	name string,
	updatedAt time.Time,
) error {
	folder, exists := repository.folders[folderID]
	if !exists || folder.OwnerID != ownerID {
		return mongo.ErrNoDocuments
	}

	folder.Name = name
	folder.UpdatedAt = updatedAt

	return nil
}

func (repository *handlerTestRepository) RenameFile(
	ctx context.Context,
	fileID bson.ObjectID,
	ownerID bson.ObjectID,
	name string,
	updatedAt time.Time,
) error {
	file, exists := repository.files[fileID]
	if !exists || file.OwnerID != ownerID {
		return mongo.ErrNoDocuments
	}

	file.Name = name
	file.UpdatedAt = updatedAt

	return nil
}

func (repository *handlerTestRepository) CreateFile(
	ctx context.Context,
	file *File,
) error {
	repository.files[file.ID] = file
	return nil
}

func (repository *handlerTestRepository) CreateFileVersion(
	ctx context.Context,
	version *FileVersion,
) error {
	repository.fileVersions[version.ID] = version
	return nil
}

func (repository *handlerTestRepository) DeleteFile(
	ctx context.Context,
	fileID bson.ObjectID,
	ownerID bson.ObjectID,
) error {
	file, exists := repository.files[fileID]
	if !exists || file.OwnerID != ownerID {
		return nil
	}

	delete(repository.files, fileID)
	return nil
}

func (repository *handlerTestRepository) DeleteFileAndVersions(
	ctx context.Context,
	fileID bson.ObjectID,
	ownerID bson.ObjectID,
) error {
	return repository.DeleteFile(ctx, fileID, ownerID)
}

func (repository *handlerTestRepository) FindFileByID(
	ctx context.Context,
	fileID bson.ObjectID,
	ownerID bson.ObjectID,
) (*File, error) {
	file, exists := repository.files[fileID]
	if !exists || file.OwnerID != ownerID {
		return nil, mongo.ErrNoDocuments
	}

	return file, nil
}

func (repository *handlerTestRepository) FindLatestFileVersion(
	ctx context.Context,
	fileID bson.ObjectID,
) (*FileVersion, error) {
	var latest *FileVersion

	for _, version := range repository.fileVersions {
		if version.FileID != fileID {
			continue
		}

		if latest == nil || version.VersionNumber > latest.VersionNumber {
			latest = version
		}
	}

	if latest == nil {
		return nil, mongo.ErrNoDocuments
	}

	return latest, nil
}

func (repository *handlerTestRepository) UpdateFileVersion(
	ctx context.Context,
	fileID bson.ObjectID,
	ownerID bson.ObjectID,
	expectedVersion int,
	newVersion int,
	updatedAt time.Time,
) error {
	file, exists := repository.files[fileID]
	if !exists || file.OwnerID != ownerID {
		return mongo.ErrNoDocuments
	}

	if file.CurrentVersion != expectedVersion {
		return errors.New("file version changed concurrently")
	}

	file.CurrentVersion = newVersion
	file.UpdatedAt = updatedAt

	return nil
}

func (repository *handlerTestRepository) DeleteFileVersion(
	ctx context.Context,
	fileID bson.ObjectID,
	versionNumber int,
) error {
	for versionID, version := range repository.fileVersions {
		if version.FileID == fileID && version.VersionNumber == versionNumber {
			delete(repository.fileVersions, versionID)
			return nil
		}
	}

	return nil
}

type handlerTestReadableStorage struct {
	objects map[string][]byte
}

func newHandlerTestReadableStorage() *handlerTestReadableStorage {
	return &handlerTestReadableStorage{
		objects: make(map[string][]byte),
	}
}

func (storage *handlerTestReadableStorage) Upload(
	ctx context.Context,
	objectKey string,
	reader io.Reader,
	size int64,
	contentType string,
) error {
	content, err := io.ReadAll(reader)
	if err != nil {
		return err
	}

	storage.objects[objectKey] = content
	return nil
}

func (storage *handlerTestReadableStorage) Delete(
	ctx context.Context,
	objectKey string,
) error {
	delete(storage.objects, objectKey)
	return nil
}

func (storage *handlerTestReadableStorage) Open(
	ctx context.Context,
	objectKey string,
) (io.ReadCloser, error) {
	content, exists := storage.objects[objectKey]
	if !exists {
		return nil, errors.New("object not found")
	}

	return io.NopCloser(bytes.NewReader(content)), nil
}

func TestCreateFolderSuccessfully(t *testing.T) {
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate test key: %v", err)
	}

	userID := bson.NewObjectID()

	token, err := platform.SignToken(
		privateKey,
		userID.Hex(),
		"user",
		time.Hour,
	)
	if err != nil {
		t.Fatalf("sign test token: %v", err)
	}

	repository := newHandlerTestRepository()
	service := NewService(repository)
	handler := NewHandler(service, publicKey)

	mux := http.NewServeMux()
	handler.Routes(mux)

	request := httptest.NewRequest(
		http.MethodPost,
		"/folders",
		strings.NewReader(`{"name":"Dokumenti"}`),
	)
	request.Header.Set("Authorization", "Bearer "+token)

	response := httptest.NewRecorder()
	mux.ServeHTTP(response, request)

	if response.Code != http.StatusCreated {
		t.Fatalf(
			"expected status %d, got %d: %s",
			http.StatusCreated,
			response.Code,
			response.Body.String(),
		)
	}

	var folder Folder

	if err := json.NewDecoder(response.Body).Decode(&folder); err != nil {
		t.Fatalf("decode response: %v", err)
	}

	if folder.ID.IsZero() {
		t.Error("expected folder ID to be generated")
	}

	if folder.OwnerID != userID {
		t.Error("folder owner does not match authenticated user")
	}

	if folder.Name != "Dokumenti" {
		t.Errorf("expected folder name Dokumenti, got %s", folder.Name)
	}

	if folder.ParentID != nil {
		t.Error("expected root folder to have no parent")
	}

	if _, exists := repository.folders[folder.ID]; !exists {
		t.Error("folder was not saved in repository")
	}
}

func TestCreateNestedFoldersThroughHTTP(t *testing.T) {
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate test key: %v", err)
	}

	userID := bson.NewObjectID()

	token, err := platform.SignToken(
		privateKey,
		userID.Hex(),
		"user",
		time.Hour,
	)
	if err != nil {
		t.Fatalf("sign test token: %v", err)
	}

	repository := newHandlerTestRepository()
	service := NewService(repository)
	handler := NewHandler(service, publicKey)

	mux := http.NewServeMux()
	handler.Routes(mux)

	createFolder := func(name string, parentID *bson.ObjectID) Folder {
		t.Helper()

		body := map[string]string{
			"name": name,
		}

		if parentID != nil {
			body["parentId"] = parentID.Hex()
		}

		requestBody, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal request: %v", err)
		}

		request := httptest.NewRequest(
			http.MethodPost,
			"/folders",
			strings.NewReader(string(requestBody)),
		)
		request.Header.Set("Authorization", "Bearer "+token)

		response := httptest.NewRecorder()
		mux.ServeHTTP(response, request)

		if response.Code != http.StatusCreated {
			t.Fatalf(
				"creating folder %s: expected status %d, got %d: %s",
				name,
				http.StatusCreated,
				response.Code,
				response.Body.String(),
			)
		}

		var folder Folder

		if err := json.NewDecoder(response.Body).Decode(&folder); err != nil {
			t.Fatalf("decode folder response: %v", err)
		}

		return folder
	}

	root := createFolder("Dokumenti", nil)
	child := createFolder("Fakultet", &root.ID)
	grandchild := createFolder("Projekti", &child.ID)

	if root.ParentID != nil {
		t.Error("root folder should not have a parent")
	}

	if child.ParentID == nil || *child.ParentID != root.ID {
		t.Error("child folder should reference root folder")
	}

	if grandchild.ParentID == nil || *grandchild.ParentID != child.ID {
		t.Error("grandchild folder should reference child folder")
	}

	if root.OwnerID != userID ||
		child.OwnerID != userID ||
		grandchild.OwnerID != userID {
		t.Error("all folders should belong to the authenticated user")
	}

	if len(repository.folders) != 3 {
		t.Errorf(
			"expected 3 folders in repository, got %d",
			len(repository.folders),
		)
	}
}

func TestCreateFolderWithAdminRole(t *testing.T) {
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate test key: %v", err)
	}

	adminID := bson.NewObjectID()

	token, err := platform.SignToken(
		privateKey,
		adminID.Hex(),
		"admin",
		time.Hour,
	)
	if err != nil {
		t.Fatalf("sign test token: %v", err)
	}

	handler := NewHandler(nil, publicKey)

	mux := http.NewServeMux()
	handler.Routes(mux)

	request := httptest.NewRequest(
		http.MethodPost,
		"/folders",
		strings.NewReader(`{"name":"Dokumenti"}`),
	)
	request.Header.Set("Authorization", "Bearer "+token)

	response := httptest.NewRecorder()
	mux.ServeHTTP(response, request)

	if response.Code != http.StatusUnauthorized {
		t.Errorf(
			"expected status %d, got %d",
			http.StatusUnauthorized,
			response.Code,
		)
	}
}

func TestListRootFoldersSuccessfully(t *testing.T) {
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate test key: %v", err)
	}

	userID := bson.NewObjectID()

	token, err := platform.SignToken(
		privateKey,
		userID.Hex(),
		"user",
		time.Hour,
	)
	if err != nil {
		t.Fatalf("sign test token: %v", err)
	}

	repository := newHandlerTestRepository()
	service := NewService(repository)

	_, err = service.CreateFolder(
		context.Background(), userID, "Dokumenti", nil,
	)
	if err != nil {
		t.Fatalf("create root folder: %v", err)
	}

	_, err = service.CreateFolder(
		context.Background(), userID, "Slike", nil,
	)
	if err != nil {
		t.Fatalf("create second root folder: %v", err)
	}

	handler := NewHandler(service, publicKey)
	mux := http.NewServeMux()
	handler.Routes(mux)

	request := httptest.NewRequest(http.MethodGet, "/folders", nil)
	request.Header.Set("Authorization", "Bearer "+token)

	response := httptest.NewRecorder()
	mux.ServeHTTP(response, request)

	if response.Code != http.StatusOK {
		t.Fatalf("expected status %d, got %d: %s",
			http.StatusOK, response.Code, response.Body.String())
	}

	var folders []Folder
	if err := json.NewDecoder(response.Body).Decode(&folders); err != nil {
		t.Fatalf("decode response: %v", err)
	}

	if len(folders) != 2 {
		t.Fatalf("expected 2 root folders, got %d", len(folders))
	}
}

func TestListChildFoldersSuccessfully(t *testing.T) {
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate test key: %v", err)
	}

	userID := bson.NewObjectID()

	token, err := platform.SignToken(
		privateKey,
		userID.Hex(),
		"user",
		time.Hour,
	)
	if err != nil {
		t.Fatalf("sign test token: %v", err)
	}

	repository := newHandlerTestRepository()
	service := NewService(repository)

	parent, err := service.CreateFolder(
		context.Background(), userID, "Dokumenti", nil,
	)
	if err != nil {
		t.Fatalf("create parent folder: %v", err)
	}

	_, err = service.CreateFolder(
		context.Background(), userID, "Fakultet", &parent.ID,
	)
	if err != nil {
		t.Fatalf("create child folder: %v", err)
	}

	handler := NewHandler(service, publicKey)
	mux := http.NewServeMux()
	handler.Routes(mux)

	request := httptest.NewRequest(
		http.MethodGet,
		"/folders?parentId="+parent.ID.Hex(),
		nil,
	)
	request.Header.Set("Authorization", "Bearer "+token)

	response := httptest.NewRecorder()
	mux.ServeHTTP(response, request)

	if response.Code != http.StatusOK {
		t.Fatalf("expected status %d, got %d: %s",
			http.StatusOK, response.Code, response.Body.String())
	}

	var folders []Folder
	if err := json.NewDecoder(response.Body).Decode(&folders); err != nil {
		t.Fatalf("decode response: %v", err)
	}

	if len(folders) != 1 {
		t.Fatalf("expected 1 child folder, got %d", len(folders))
	}

	if folders[0].Name != "Fakultet" {
		t.Errorf("expected folder Fakultet, got %s", folders[0].Name)
	}
}

func TestListFoldersWithoutAuthorization(t *testing.T) {
	publicKey, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate test key: %v", err)
	}

	repository := newHandlerTestRepository()
	service := NewService(repository)
	handler := NewHandler(service, publicKey)

	mux := http.NewServeMux()
	handler.Routes(mux)

	request := httptest.NewRequest(http.MethodGet, "/folders", nil)
	response := httptest.NewRecorder()

	mux.ServeHTTP(response, request)

	if response.Code != http.StatusUnauthorized {
		t.Fatalf("expected status %d, got %d",
			http.StatusUnauthorized, response.Code)
	}
}

func TestListFoldersWithInvalidParentID(t *testing.T) {
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate test key: %v", err)
	}

	userID := bson.NewObjectID()

	token, err := platform.SignToken(
		privateKey,
		userID.Hex(),
		"user",
		time.Hour,
	)
	if err != nil {
		t.Fatalf("sign test token: %v", err)
	}

	repository := newHandlerTestRepository()
	service := NewService(repository)
	handler := NewHandler(service, publicKey)

	mux := http.NewServeMux()
	handler.Routes(mux)

	request := httptest.NewRequest(
		http.MethodGet,
		"/folders?parentId=neispravan-id",
		nil,
	)
	request.Header.Set("Authorization", "Bearer "+token)

	response := httptest.NewRecorder()
	mux.ServeHTTP(response, request)

	if response.Code != http.StatusBadRequest {
		t.Fatalf("expected status %d, got %d",
			http.StatusBadRequest, response.Code)
	}
}

func newUploadRequest(
	t *testing.T,
	token string,
	filename string,
	content string,
	parentID string,
) *http.Request {
	t.Helper()

	var body bytes.Buffer
	writer := multipart.NewWriter(&body)

	filePart, err := writer.CreateFormFile("file", filename)
	if err != nil {
		t.Fatalf("create multipart file: %v", err)
	}

	if _, err := filePart.Write([]byte(content)); err != nil {
		t.Fatalf("write multipart file: %v", err)
	}

	if parentID != "" {
		if err := writer.WriteField("parentId", parentID); err != nil {
			t.Fatalf("write parentId: %v", err)
		}
	}

	if err := writer.Close(); err != nil {
		t.Fatalf("close multipart writer: %v", err)
	}

	request := httptest.NewRequest(
		http.MethodPost,
		"/files",
		&body,
	)
	request.Header.Set("Content-Type", writer.FormDataContentType())

	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}

	return request
}

func TestUploadFileThroughHTTPSuccessfully(t *testing.T) {
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate test key: %v", err)
	}

	userID := bson.NewObjectID()

	token, err := platform.SignToken(
		privateKey,
		userID.Hex(),
		"user",
		time.Hour,
	)
	if err != nil {
		t.Fatalf("sign test token: %v", err)
	}

	repository := newHandlerTestRepository()
	objectStore := newFakeObjectStorage()
	service := NewServiceWithDependencies(repository, objectStore, newFakeQuotaManager())
	handler := NewHandler(service, publicKey)

	mux := http.NewServeMux()
	handler.Routes(mux)

	content := "Sadrzaj test dokumenta"
	request := newUploadRequest(
		t,
		token,
		"dokument.txt",
		content,
		"",
	)

	response := httptest.NewRecorder()
	mux.ServeHTTP(response, request)

	if response.Code != http.StatusCreated {
		t.Fatalf(
			"expected status %d, got %d: %s",
			http.StatusCreated,
			response.Code,
			response.Body.String(),
		)
	}

	var file File
	if err := json.NewDecoder(response.Body).Decode(&file); err != nil {
		t.Fatalf("decode response: %v", err)
	}

	if file.ID.IsZero() {
		t.Error("expected file ID to be generated")
	}

	if file.OwnerID != userID {
		t.Error("file owner does not match authenticated user")
	}

	if file.Name != "dokument.txt" {
		t.Errorf("expected filename dokument.txt, got %s", file.Name)
	}

	if file.CurrentVersion != 1 {
		t.Errorf("expected current version 1, got %d", file.CurrentVersion)
	}

	if len(repository.files) != 1 {
		t.Errorf("expected 1 file in repository, got %d", len(repository.files))
	}

	if len(repository.fileVersions) != 1 {
		t.Fatalf(
			"expected 1 file version in repository, got %d",
			len(repository.fileVersions),
		)
	}

	var storedVersion *FileVersion
	for _, version := range repository.fileVersions {
		storedVersion = version
	}

	if storedVersion.FileID != file.ID {
		t.Errorf("file version references incorrect file ID")
	}

	if storedVersion.VersionNumber != 1 {
		t.Errorf(
			"expected version number 1, got %d",
			storedVersion.VersionNumber,
		)
	}

	if storedVersion.SizeBytes != int64(len(content)) {
		t.Errorf(
			"expected size %d, got %d",
			len(content),
			storedVersion.SizeBytes,
		)
	}

	if storedVersion.ContentType != "text/plain; charset=utf-8" {
		t.Errorf(
			"expected content type text/plain; charset=utf-8, got %s",
			storedVersion.ContentType,
		)
	}

	if storedVersion.ObjectKey == "" {
		t.Error("expected object key to be generated")
	}

	if _, exists := objectStore.objects[storedVersion.ObjectKey]; !exists {
		t.Error("expected file version object key to exist in object storage")
	}

	if len(objectStore.objects) != 1 {
		t.Fatalf("expected 1 object in storage, got %d", len(objectStore.objects))
	}

	var storedContent string
	for _, value := range objectStore.objects {
		storedContent = value
	}

	if storedContent != content {
		t.Errorf("stored content does not match uploaded content")
	}
}

func TestUploadFileTooLarge(t *testing.T) {
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate test key: %v", err)
	}

	userID := bson.NewObjectID()

	token, err := platform.SignToken(
		privateKey,
		userID.Hex(),
		"user",
		time.Hour,
	)
	if err != nil {
		t.Fatalf("sign test token: %v", err)
	}

	repository := newHandlerTestRepository()
	objectStore := newFakeObjectStorage()
	service := NewServiceWithDependencies(
		repository,
		objectStore,
		newFakeQuotaManager(),
	)
	handler := NewHandler(service, publicKey)

	mux := http.NewServeMux()
	handler.Routes(mux)

	content := string(bytes.Repeat([]byte("a"), maxUploadSize+1))

	request := newUploadRequest(
		t,
		token,
		"preveliki.txt",
		content,
		"",
	)

	response := httptest.NewRecorder()
	mux.ServeHTTP(response, request)

	if response.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf(
			"expected status %d, got %d: %s",
			http.StatusRequestEntityTooLarge,
			response.Code,
			response.Body.String(),
		)
	}

	if len(repository.files) != 0 {
		t.Errorf("expected no files in repository, got %d", len(repository.files))
	}

	if len(objectStore.objects) != 0 {
		t.Errorf("expected no objects in storage, got %d", len(objectStore.objects))
	}
}

func TestUploadFileWithoutAuthorization(t *testing.T) {
	handler := NewHandler(nil, nil)

	mux := http.NewServeMux()
	handler.Routes(mux)

	request := newUploadRequest(
		t,
		"",
		"dokument.txt",
		"sadrzaj",
		"",
	)

	response := httptest.NewRecorder()
	mux.ServeHTTP(response, request)

	if response.Code != http.StatusUnauthorized {
		t.Errorf(
			"expected status %d, got %d",
			http.StatusUnauthorized,
			response.Code,
		)
	}
}

func TestUploadFileWithInvalidParentID(t *testing.T) {
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate test key: %v", err)
	}

	userID := bson.NewObjectID()

	token, err := platform.SignToken(
		privateKey,
		userID.Hex(),
		"user",
		time.Hour,
	)
	if err != nil {
		t.Fatalf("sign test token: %v", err)
	}

	repository := newHandlerTestRepository()
	objectStore := newFakeObjectStorage()
	service := NewServiceWithDependencies(
		repository,
		objectStore,
		newFakeQuotaManager(),
	)
	handler := NewHandler(service, publicKey)

	mux := http.NewServeMux()
	handler.Routes(mux)

	request := newUploadRequest(
		t,
		token,
		"dokument.txt",
		"sadrzaj",
		"neispravan-id",
	)

	response := httptest.NewRecorder()
	mux.ServeHTTP(response, request)

	if response.Code != http.StatusBadRequest {
		t.Fatalf(
			"expected status %d, got %d: %s",
			http.StatusBadRequest,
			response.Code,
			response.Body.String(),
		)
	}

	if len(repository.files) != 0 {
		t.Errorf("expected no files in repository, got %d", len(repository.files))
	}

	if len(objectStore.objects) != 0 {
		t.Errorf("expected no objects in storage, got %d", len(objectStore.objects))
	}
}

func TestUploadFileIntoAnotherUsersFolder(t *testing.T) {
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate test key: %v", err)
	}

	userID := bson.NewObjectID()
	anotherUserID := bson.NewObjectID()

	token, err := platform.SignToken(
		privateKey,
		userID.Hex(),
		"user",
		time.Hour,
	)
	if err != nil {
		t.Fatalf("sign test token: %v", err)
	}

	repository := newHandlerTestRepository()

	foreignFolder := &Folder{
		ID:        bson.NewObjectID(),
		OwnerID:   anotherUserID,
		Name:      "Tudji folder",
		CreatedAt: time.Now(),
		UpdatedAt: time.Now(),
	}
	repository.folders[foreignFolder.ID] = foreignFolder

	objectStore := newFakeObjectStorage()
	service := NewServiceWithDependencies(repository, objectStore, newFakeQuotaManager())
	handler := NewHandler(service, publicKey)

	mux := http.NewServeMux()
	handler.Routes(mux)

	request := newUploadRequest(
		t,
		token,
		"dokument.txt",
		"sadrzaj",
		foreignFolder.ID.Hex(),
	)

	response := httptest.NewRecorder()
	mux.ServeHTTP(response, request)

	if response.Code != http.StatusNotFound {
		t.Fatalf(
			"expected status %d, got %d: %s",
			http.StatusNotFound,
			response.Code,
			response.Body.String(),
		)
	}

	if len(repository.files) != 0 {
		t.Errorf("expected no files in repository, got %d", len(repository.files))
	}

	if len(objectStore.objects) != 0 {
		t.Errorf("expected uploaded object to be removed, got %d objects", len(objectStore.objects))
	}
}

func TestUploadFileWithoutFile(t *testing.T) {
	handler, token := createTestHandler(t)

	mux := http.NewServeMux()
	handler.Routes(mux)

	var body bytes.Buffer
	writer := multipart.NewWriter(&body)

	if err := writer.WriteField("parentId", ""); err != nil {
		t.Fatalf("write parentId: %v", err)
	}

	if err := writer.Close(); err != nil {
		t.Fatalf("close multipart writer: %v", err)
	}

	request := httptest.NewRequest(
		http.MethodPost,
		"/files",
		&body,
	)
	request.Header.Set("Content-Type", writer.FormDataContentType())
	request.Header.Set("Authorization", "Bearer "+token)

	response := httptest.NewRecorder()
	mux.ServeHTTP(response, request)

	if response.Code != http.StatusBadRequest {
		t.Errorf(
			"expected status %d, got %d",
			http.StatusBadRequest,
			response.Code,
		)
	}
}

func TestUploadFileWithMultipleFiles(t *testing.T) {
	handler, token := createTestHandler(t)

	mux := http.NewServeMux()
	handler.Routes(mux)

	var body bytes.Buffer
	writer := multipart.NewWriter(&body)

	for _, filename := range []string{"prvi.txt", "drugi.txt"} {
		filePart, err := writer.CreateFormFile("file", filename)
		if err != nil {
			t.Fatalf("create multipart file: %v", err)
		}

		if _, err := filePart.Write([]byte("test content")); err != nil {
			t.Fatalf("write file content: %v", err)
		}
	}

	if err := writer.Close(); err != nil {
		t.Fatalf("close multipart writer: %v", err)
	}

	request := httptest.NewRequest(
		http.MethodPost,
		"/files",
		&body,
	)
	request.Header.Set("Content-Type", writer.FormDataContentType())
	request.Header.Set("Authorization", "Bearer "+token)

	response := httptest.NewRecorder()
	mux.ServeHTTP(response, request)

	if response.Code != http.StatusBadRequest {
		t.Fatalf(
			"expected status %d, got %d: %s",
			http.StatusBadRequest,
			response.Code,
			response.Body.String(),
		)
	}
}

func TestUploadFileVersionThroughHTTPSuccessfully(t *testing.T) {
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate test key: %v", err)
	}

	userID := bson.NewObjectID()

	token, err := platform.SignToken(
		privateKey,
		userID.Hex(),
		"user",
		time.Hour,
	)
	if err != nil {
		t.Fatalf("sign test token: %v", err)
	}

	repository := newHandlerTestRepository()
	objectStore := newFakeObjectStorage()
	service := NewServiceWithDependencies(
		repository,
		objectStore,
		newFakeQuotaManager(),
	)
	handler := NewHandler(service, publicKey)

	mux := http.NewServeMux()
	handler.Routes(mux)

	// First upload the original file.
	oldContent := "Originalni sadrzaj"
	request := newUploadRequest(
		t,
		token,
		"dokument.txt",
		oldContent,
		"",
	)

	response := httptest.NewRecorder()
	mux.ServeHTTP(response, request)

	if response.Code != http.StatusCreated {
		t.Fatalf(
			"initial upload: expected status %d, got %d: %s",
			http.StatusCreated,
			response.Code,
			response.Body.String(),
		)
	}

	var originalFile File
	if err := json.NewDecoder(response.Body).Decode(&originalFile); err != nil {
		t.Fatalf("decode original file: %v", err)
	}

	var originalVersion *FileVersion
	for _, version := range repository.fileVersions {
		originalVersion = version
	}

	if originalVersion == nil {
		t.Fatal("expected original file version")
	}

	oldObjectKey := originalVersion.ObjectKey

	// Upload a new version of the existing file.
	newContent := "Novi sadrzaj dokumenta"
	request = newUploadRequest(
		t,
		token,
		"dokument.txt",
		newContent,
		"",
	)

	request.URL.Path = "/files/" + originalFile.ID.Hex() + "/versions"

	response = httptest.NewRecorder()
	mux.ServeHTTP(response, request)

	if response.Code != http.StatusCreated {
		t.Fatalf(
			"version upload: expected status %d, got %d: %s",
			http.StatusCreated,
			response.Code,
			response.Body.String(),
		)
	}

	var updatedFile File
	if err := json.NewDecoder(response.Body).Decode(&updatedFile); err != nil {
		t.Fatalf("decode updated file: %v", err)
	}

	if updatedFile.ID != originalFile.ID {
		t.Error("file ID should remain unchanged")
	}

	if updatedFile.OwnerID != userID {
		t.Error("file owner should remain unchanged")
	}

	if updatedFile.CurrentVersion != 2 {
		t.Errorf(
			"expected current version 2, got %d",
			updatedFile.CurrentVersion,
		)
	}

	if len(repository.files) != 1 {
		t.Errorf(
			"expected 1 file in repository, got %d",
			len(repository.files),
		)
	}

	if len(repository.fileVersions) != 2 {
		t.Fatalf(
			"expected 2 file versions, got %d",
			len(repository.fileVersions),
		)
	}

	var newVersion *FileVersion

	for _, version := range repository.fileVersions {
		if version.VersionNumber == 2 {
			newVersion = version
			break
		}
	}

	if newVersion == nil {
		t.Fatal("expected second file version")
	}

	if newVersion.FileID != originalFile.ID {
		t.Error("new version references incorrect file ID")
	}

	if newVersion.SizeBytes != int64(len(newContent)) {
		t.Errorf(
			"expected size %d, got %d",
			len(newContent),
			newVersion.SizeBytes,
		)
	}

	if newVersion.ObjectKey == oldObjectKey {
		t.Error("new version should have a different object key")
	}

	if objectStore.objects[oldObjectKey] != oldContent {
		t.Error("original file content should remain unchanged")
	}

	if objectStore.objects[newVersion.ObjectKey] != newContent {
		t.Error("new file content was not stored correctly")
	}

	if len(objectStore.objects) != 2 {
		t.Errorf(
			"expected 2 objects in storage, got %d",
			len(objectStore.objects),
		)
	}
}

func TestUploadFileVersionRejectsAnotherUsersFile(t *testing.T) {
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate test key: %v", err)
	}

	userID := bson.NewObjectID()
	anotherUserID := bson.NewObjectID()

	token, err := platform.SignToken(
		privateKey,
		userID.Hex(),
		"user",
		time.Hour,
	)
	if err != nil {
		t.Fatalf("sign test token: %v", err)
	}

	repository := newHandlerTestRepository()
	objectStore := newFakeObjectStorage()

	now := time.Now().UTC()
	fileID := bson.NewObjectID()

	file := &File{
		ID:             fileID,
		OwnerID:        anotherUserID,
		Name:           "tudji-dokument.txt",
		CurrentVersion: 1,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	repository.files[fileID] = file

	version := &FileVersion{
		ID:            bson.NewObjectID(),
		FileID:        fileID,
		VersionNumber: 1,
		ObjectKey:     "originalni-objekat",
		SizeBytes:     10,
		ContentType:   "text/plain",
		CreatedAt:     now,
	}
	repository.fileVersions[version.ID] = version
	objectStore.objects[version.ObjectKey] = "old content"

	service := NewServiceWithDependencies(
		repository,
		objectStore,
		newFakeQuotaManager(),
	)
	handler := NewHandler(service, publicKey)

	mux := http.NewServeMux()
	handler.Routes(mux)

	request := newUploadRequest(
		t,
		token,
		"dokument.txt",
		"novi sadrzaj",
		"",
	)
	request.URL.Path = "/files/" + fileID.Hex() + "/versions"

	response := httptest.NewRecorder()
	mux.ServeHTTP(response, request)

	if response.Code != http.StatusNotFound {
		t.Fatalf(
			"expected status %d, got %d: %s",
			http.StatusNotFound,
			response.Code,
			response.Body.String(),
		)
	}

	if file.CurrentVersion != 1 {
		t.Errorf("expected current version 1, got %d", file.CurrentVersion)
	}

	if len(repository.fileVersions) != 1 {
		t.Errorf("expected 1 version, got %d", len(repository.fileVersions))
	}

	if len(objectStore.objects) != 1 {
		t.Errorf("expected original object only, got %d objects", len(objectStore.objects))
	}
}

func TestUploadFileVersionWithInvalidFileID(t *testing.T) {
	handler, token := createTestHandler(t)

	mux := http.NewServeMux()
	handler.Routes(mux)

	request := newUploadRequest(
		t,
		token,
		"dokument.txt",
		"novi sadrzaj",
		"",
	)
	request.URL.Path = "/files/neispravan-id/versions"

	response := httptest.NewRecorder()
	mux.ServeHTTP(response, request)

	if response.Code != http.StatusBadRequest {
		t.Fatalf(
			"expected status %d, got %d: %s",
			http.StatusBadRequest,
			response.Code,
			response.Body.String(),
		)
	}
}

func TestUploadFileVersionWithoutAuthorization(t *testing.T) {
	handler := NewHandler(nil, nil)

	mux := http.NewServeMux()
	handler.Routes(mux)

	request := httptest.NewRequest(
		http.MethodPost,
		"/files/"+bson.NewObjectID().Hex()+"/versions",
		nil,
	)

	response := httptest.NewRecorder()
	mux.ServeHTTP(response, request)

	if response.Code != http.StatusUnauthorized {
		t.Fatalf(
			"expected status %d, got %d",
			http.StatusUnauthorized,
			response.Code,
		)
	}
}

func TestUploadFileVersionWithoutFile(t *testing.T) {
	handler, token := createTestHandler(t)

	mux := http.NewServeMux()
	handler.Routes(mux)

	var body bytes.Buffer
	writer := multipart.NewWriter(&body)

	if err := writer.Close(); err != nil {
		t.Fatalf("close multipart writer: %v", err)
	}

	request := httptest.NewRequest(
		http.MethodPost,
		"/files/"+bson.NewObjectID().Hex()+"/versions",
		&body,
	)
	request.Header.Set("Content-Type", writer.FormDataContentType())
	request.Header.Set("Authorization", "Bearer "+token)

	response := httptest.NewRecorder()
	mux.ServeHTTP(response, request)

	if response.Code != http.StatusBadRequest {
		t.Fatalf(
			"expected status %d, got %d: %s",
			http.StatusBadRequest,
			response.Code,
			response.Body.String(),
		)
	}
}

func TestUploadFileVersionRejectsMultipleFiles(t *testing.T) {
	handler, token := createTestHandler(t)

	mux := http.NewServeMux()
	handler.Routes(mux)

	var body bytes.Buffer
	writer := multipart.NewWriter(&body)

	for _, filename := range []string{"prvi.txt", "drugi.txt"} {
		part, err := writer.CreateFormFile("file", filename)
		if err != nil {
			t.Fatalf("create form file: %v", err)
		}

		if _, err := part.Write([]byte("test content")); err != nil {
			t.Fatalf("write file content: %v", err)
		}
	}

	if err := writer.Close(); err != nil {
		t.Fatalf("close multipart writer: %v", err)
	}

	request := httptest.NewRequest(
		http.MethodPost,
		"/files/"+bson.NewObjectID().Hex()+"/versions",
		&body,
	)
	request.Header.Set("Content-Type", writer.FormDataContentType())
	request.Header.Set("Authorization", "Bearer "+token)

	response := httptest.NewRecorder()
	mux.ServeHTTP(response, request)

	if response.Code != http.StatusBadRequest {
		t.Fatalf(
			"expected status %d, got %d: %s",
			http.StatusBadRequest,
			response.Code,
			response.Body.String(),
		)
	}
}

func TestUploadFileVersionTooLarge(t *testing.T) {
	handler, token := createTestHandler(t)

	mux := http.NewServeMux()
	handler.Routes(mux)

	var body bytes.Buffer
	writer := multipart.NewWriter(&body)

	part, err := writer.CreateFormFile("file", "large.txt")
	if err != nil {
		t.Fatalf("create form file: %v", err)
	}

	content := bytes.Repeat([]byte("a"), maxUploadSize+1)
	if _, err := part.Write(content); err != nil {
		t.Fatalf("write file content: %v", err)
	}

	if err := writer.Close(); err != nil {
		t.Fatalf("close multipart writer: %v", err)
	}

	request := httptest.NewRequest(
		http.MethodPost,
		"/files/"+bson.NewObjectID().Hex()+"/versions",
		&body,
	)
	request.Header.Set("Content-Type", writer.FormDataContentType())
	request.Header.Set("Authorization", "Bearer "+token)

	response := httptest.NewRecorder()
	mux.ServeHTTP(response, request)

	if response.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf(
			"expected status %d, got %d: %s",
			http.StatusRequestEntityTooLarge,
			response.Code,
			response.Body.String(),
		)
	}
}

func TestListFolderContentsThroughHTTPSuccessfully(t *testing.T) {
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate test key: %v", err)
	}

	userID := bson.NewObjectID()
	parentID := bson.NewObjectID()

	token, err := platform.SignToken(
		privateKey,
		userID.Hex(),
		"user",
		time.Hour,
	)
	if err != nil {
		t.Fatalf("sign test token: %v", err)
	}

	repository := newHandlerTestRepository()

	now := time.Now().UTC()

	repository.folders[parentID] = &Folder{
		ID:        parentID,
		OwnerID:   userID,
		Name:      "Dokumenti",
		CreatedAt: now,
		UpdatedAt: now,
	}

	subfolderID := bson.NewObjectID()

	repository.folders[subfolderID] = &Folder{
		ID:        subfolderID,
		OwnerID:   userID,
		Name:      "Fakture",
		ParentID:  &parentID,
		CreatedAt: now,
		UpdatedAt: now,
	}

	fileID := bson.NewObjectID()

	repository.files[fileID] = &File{
		ID:             fileID,
		OwnerID:        userID,
		Name:           "racun.pdf",
		ParentID:       &parentID,
		CurrentVersion: 1,
		CreatedAt:      now,
		UpdatedAt:      now,
	}

	service := NewService(repository)
	handler := NewHandler(service, publicKey)

	mux := http.NewServeMux()
	handler.Routes(mux)

	request := httptest.NewRequest(
		http.MethodGet,
		"/folders/contents?parentId="+parentID.Hex(),
		nil,
	)
	request.Header.Set("Authorization", "Bearer "+token)

	response := httptest.NewRecorder()
	mux.ServeHTTP(response, request)

	if response.Code != http.StatusOK {
		t.Fatalf(
			"expected status %d, got %d: %s",
			http.StatusOK,
			response.Code,
			response.Body.String(),
		)
	}

	var contents FolderContents

	if err := json.NewDecoder(response.Body).Decode(&contents); err != nil {
		t.Fatalf("decode response: %v", err)
	}

	if len(contents.Folders) != 1 {
		t.Fatalf("expected 1 subfolder, got %d", len(contents.Folders))
	}

	if contents.Folders[0].Name != "Fakture" {
		t.Errorf("expected subfolder Fakture, got %s", contents.Folders[0].Name)
	}

	if len(contents.Files) != 1 {
		t.Fatalf("expected 1 file, got %d", len(contents.Files))
	}

	if contents.Files[0].Name != "racun.pdf" {
		t.Errorf("expected file racun.pdf, got %s", contents.Files[0].Name)
	}
}

func TestRenameFolderThroughHTTPSuccessfully(t *testing.T) {
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate test key: %v", err)
	}

	userID := bson.NewObjectID()
	folderID := bson.NewObjectID()
	now := time.Now().UTC()

	token, err := platform.SignToken(
		privateKey,
		userID.Hex(),
		"user",
		time.Hour,
	)
	if err != nil {
		t.Fatalf("sign test token: %v", err)
	}

	repository := newHandlerTestRepository()

	repository.folders[folderID] = &Folder{
		ID:        folderID,
		OwnerID:   userID,
		Name:      "Stari naziv",
		CreatedAt: now,
		UpdatedAt: now.Add(-time.Minute),
	}

	service := NewService(repository)
	handler := NewHandler(service, publicKey)

	mux := http.NewServeMux()
	handler.Routes(mux)

	request := httptest.NewRequest(
		http.MethodPatch,
		"/folders/"+folderID.Hex(),
		strings.NewReader(`{"name":"Novi naziv"}`),
	)
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Content-Type", "application/json")

	response := httptest.NewRecorder()
	mux.ServeHTTP(response, request)

	if response.Code != http.StatusNoContent {
		t.Fatalf(
			"expected status %d, got %d: %s",
			http.StatusNoContent,
			response.Code,
			response.Body.String(),
		)
	}

	folder := repository.folders[folderID]

	if folder.Name != "Novi naziv" {
		t.Errorf("expected folder name Novi naziv, got %s", folder.Name)
	}

	if !folder.UpdatedAt.After(now.Add(-time.Minute)) {
		t.Error("expected UpdatedAt to be updated")
	}

	if !folder.CreatedAt.Equal(now) {
		t.Error("expected CreatedAt to remain unchanged")
	}
}

func TestRenameFileThroughHTTPSuccessfully(t *testing.T) {
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate test key: %v", err)
	}

	userID := bson.NewObjectID()
	fileID := bson.NewObjectID()
	now := time.Now().UTC()

	token, err := platform.SignToken(
		privateKey,
		userID.Hex(),
		"user",
		time.Hour,
	)
	if err != nil {
		t.Fatalf("sign test token: %v", err)
	}

	repository := newHandlerTestRepository()

	repository.files[fileID] = &File{
		ID:             fileID,
		OwnerID:        userID,
		Name:           "stari-naziv.pdf",
		CurrentVersion: 2,
		CreatedAt:      now,
		UpdatedAt:      now.Add(-time.Minute),
	}

	service := NewService(repository)
	handler := NewHandler(service, publicKey)

	mux := http.NewServeMux()
	handler.Routes(mux)

	request := httptest.NewRequest(
		http.MethodPatch,
		"/files/"+fileID.Hex(),
		strings.NewReader(`{"name":"novi-naziv.pdf"}`),
	)
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Content-Type", "application/json")

	response := httptest.NewRecorder()
	mux.ServeHTTP(response, request)

	if response.Code != http.StatusNoContent {
		t.Fatalf(
			"expected status %d, got %d: %s",
			http.StatusNoContent,
			response.Code,
			response.Body.String(),
		)
	}

	file := repository.files[fileID]

	if file.Name != "novi-naziv.pdf" {
		t.Errorf("expected file name novi-naziv.pdf, got %s", file.Name)
	}

	if !file.UpdatedAt.After(now.Add(-time.Minute)) {
		t.Error("expected UpdatedAt to be updated")
	}

	if !file.CreatedAt.Equal(now) {
		t.Error("expected CreatedAt to remain unchanged")
	}

	if file.CurrentVersion != 2 {
		t.Errorf("expected CurrentVersion to remain 2, got %d", file.CurrentVersion)
	}
}

func TestRenameFolderThroughHTTPRejectsAnotherUsersFolder(t *testing.T) {
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate test key: %v", err)
	}

	userID := bson.NewObjectID()
	anotherUserID := bson.NewObjectID()
	folderID := bson.NewObjectID()
	now := time.Now().UTC()

	token, err := platform.SignToken(
		privateKey,
		userID.Hex(),
		"user",
		time.Hour,
	)
	if err != nil {
		t.Fatalf("sign test token: %v", err)
	}

	repository := newHandlerTestRepository()

	repository.folders[folderID] = &Folder{
		ID:        folderID,
		OwnerID:   anotherUserID,
		Name:      "Tudji folder",
		CreatedAt: now,
		UpdatedAt: now,
	}

	service := NewService(repository)
	handler := NewHandler(service, publicKey)

	mux := http.NewServeMux()
	handler.Routes(mux)

	request := httptest.NewRequest(
		http.MethodPatch,
		"/folders/"+folderID.Hex(),
		strings.NewReader(`{"name":"Promenjen naziv"}`),
	)
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Content-Type", "application/json")

	response := httptest.NewRecorder()
	mux.ServeHTTP(response, request)

	if response.Code != http.StatusNotFound {
		t.Fatalf(
			"expected status %d, got %d: %s",
			http.StatusNotFound,
			response.Code,
			response.Body.String(),
		)
	}

	if repository.folders[folderID].Name != "Tudji folder" {
		t.Error("folder belonging to another user was renamed")
	}
}

func TestRenameFileThroughHTTPRejectsAnotherUsersFile(t *testing.T) {
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate test key: %v", err)
	}

	userID := bson.NewObjectID()
	anotherUserID := bson.NewObjectID()
	fileID := bson.NewObjectID()
	now := time.Now().UTC()

	token, err := platform.SignToken(
		privateKey,
		userID.Hex(),
		"user",
		time.Hour,
	)
	if err != nil {
		t.Fatalf("sign test token: %v", err)
	}

	repository := newHandlerTestRepository()

	repository.files[fileID] = &File{
		ID:             fileID,
		OwnerID:        anotherUserID,
		Name:           "tudji-fajl.pdf",
		CurrentVersion: 1,
		CreatedAt:      now,
		UpdatedAt:      now,
	}

	service := NewService(repository)
	handler := NewHandler(service, publicKey)

	mux := http.NewServeMux()
	handler.Routes(mux)

	request := httptest.NewRequest(
		http.MethodPatch,
		"/files/"+fileID.Hex(),
		strings.NewReader(`{"name":"promenjen-fajl.pdf"}`),
	)
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Content-Type", "application/json")

	response := httptest.NewRecorder()
	mux.ServeHTTP(response, request)

	if response.Code != http.StatusNotFound {
		t.Fatalf(
			"expected status %d, got %d: %s",
			http.StatusNotFound,
			response.Code,
			response.Body.String(),
		)
	}

	if repository.files[fileID].Name != "tudji-fajl.pdf" {
		t.Error("file belonging to another user was renamed")
	}
}

func TestRenameFolderThroughHTTPRejectsInvalidName(t *testing.T) {
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate test key: %v", err)
	}

	userID := bson.NewObjectID()
	folderID := bson.NewObjectID()
	now := time.Now().UTC()

	token, err := platform.SignToken(
		privateKey,
		userID.Hex(),
		"user",
		time.Hour,
	)
	if err != nil {
		t.Fatalf("sign test token: %v", err)
	}

	repository := newHandlerTestRepository()

	repository.folders[folderID] = &Folder{
		ID:        folderID,
		OwnerID:   userID,
		Name:      "Originalni naziv",
		CreatedAt: now,
		UpdatedAt: now,
	}

	service := NewService(repository)
	handler := NewHandler(service, publicKey)

	mux := http.NewServeMux()
	handler.Routes(mux)

	request := httptest.NewRequest(
		http.MethodPatch,
		"/folders/"+folderID.Hex(),
		strings.NewReader(`{"name":"../"}`),
	)
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Content-Type", "application/json")

	response := httptest.NewRecorder()
	mux.ServeHTTP(response, request)

	if response.Code != http.StatusBadRequest {
		t.Fatalf(
			"expected status %d, got %d: %s",
			http.StatusBadRequest,
			response.Code,
			response.Body.String(),
		)
	}

	if repository.folders[folderID].Name != "Originalni naziv" {
		t.Error("folder name changed despite invalid input")
	}
}

func TestRenameFileThroughHTTPRejectsInvalidName(t *testing.T) {
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate test key: %v", err)
	}

	userID := bson.NewObjectID()
	fileID := bson.NewObjectID()
	now := time.Now().UTC()

	token, err := platform.SignToken(
		privateKey,
		userID.Hex(),
		"user",
		time.Hour,
	)
	if err != nil {
		t.Fatalf("sign test token: %v", err)
	}

	repository := newHandlerTestRepository()

	repository.files[fileID] = &File{
		ID:             fileID,
		OwnerID:        userID,
		Name:           "originalni-fajl.pdf",
		CurrentVersion: 1,
		CreatedAt:      now,
		UpdatedAt:      now,
	}

	service := NewService(repository)
	handler := NewHandler(service, publicKey)

	mux := http.NewServeMux()
	handler.Routes(mux)

	request := httptest.NewRequest(
		http.MethodPatch,
		"/files/"+fileID.Hex(),
		strings.NewReader(`{"name":"../"}`),
	)
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Content-Type", "application/json")

	response := httptest.NewRecorder()
	mux.ServeHTTP(response, request)

	if response.Code != http.StatusBadRequest {
		t.Fatalf(
			"expected status %d, got %d: %s",
			http.StatusBadRequest,
			response.Code,
			response.Body.String(),
		)
	}

	if repository.files[fileID].Name != "originalni-fajl.pdf" {
		t.Error("file name changed despite invalid input")
	}
}

func setupReadableFileTest(
	t *testing.T,
	contentType string,
	content []byte,
) (*Handler, string, bson.ObjectID, *handlerTestRepository) {
	t.Helper()

	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate test key: %v", err)
	}

	userID := bson.NewObjectID()

	token, err := platform.SignToken(
		privateKey,
		userID.Hex(),
		"user",
		time.Hour,
	)
	if err != nil {
		t.Fatalf("sign test token: %v", err)
	}

	repository := newHandlerTestRepository()
	storage := newHandlerTestReadableStorage()

	fileID := bson.NewObjectID()
	objectKey := "test/" + fileID.Hex()
	now := time.Now().UTC()

	file := &File{
		ID:             fileID,
		OwnerID:        userID,
		Name:           "test-file",
		CurrentVersion: 1,
		CreatedAt:      now,
		UpdatedAt:      now,
	}

	version := &FileVersion{
		ID:            bson.NewObjectID(),
		FileID:        fileID,
		VersionNumber: 1,
		ObjectKey:     objectKey,
		SizeBytes:     int64(len(content)),
		ContentType:   contentType,
		CreatedAt:     now,
	}

	repository.files[fileID] = file
	repository.fileVersions[version.ID] = version
	storage.objects[objectKey] = content

	service := NewServiceWithDependencies(
		repository,
		storage,
		newFakeQuotaManager(),
	)

	handler := NewHandler(service, publicKey)

	return handler, token, fileID, repository
}

func TestDownloadFileSuccessfully(t *testing.T) {
	content := []byte("Sadrzaj test dokumenta")

	handler, token, fileID, _ := setupReadableFileTest(
		t,
		"text/plain",
		content,
	)

	mux := http.NewServeMux()
	handler.Routes(mux)

	request := httptest.NewRequest(
		http.MethodGet,
		"/files/"+fileID.Hex()+"/download",
		nil,
	)
	request.Header.Set("Authorization", "Bearer "+token)

	response := httptest.NewRecorder()
	mux.ServeHTTP(response, request)

	if response.Code != http.StatusOK {
		t.Fatalf(
			"expected status %d, got %d: %s",
			http.StatusOK,
			response.Code,
			response.Body.String(),
		)
	}

	if !bytes.Equal(response.Body.Bytes(), content) {
		t.Error("downloaded content does not match original content")
	}

	if !strings.HasPrefix(
		response.Header().Get("Content-Disposition"),
		"attachment",
	) {
		t.Error("expected attachment Content-Disposition")
	}

	if response.Header().Get("Content-Type") != "text/plain" {
		t.Errorf(
			"unexpected Content-Type: %s",
			response.Header().Get("Content-Type"),
		)
	}

	if response.Header().Get("X-File-Version") != "1" {
		t.Error("expected file version metadata")
	}

	if response.Header().Get("X-File-ID") != fileID.Hex() {
		t.Error("expected file ID metadata")
	}
}

func TestPreviewTextFileSuccessfully(t *testing.T) {
	content := []byte("Tekst koji treba prikazati u browseru")

	handler, token, fileID, _ := setupReadableFileTest(
		t,
		"text/plain",
		content,
	)

	mux := http.NewServeMux()
	handler.Routes(mux)

	request := httptest.NewRequest(
		http.MethodGet,
		"/files/"+fileID.Hex()+"/preview",
		nil,
	)
	request.Header.Set("Authorization", "Bearer "+token)

	response := httptest.NewRecorder()
	mux.ServeHTTP(response, request)

	if response.Code != http.StatusOK {
		t.Fatalf(
			"expected status %d, got %d: %s",
			http.StatusOK,
			response.Code,
			response.Body.String(),
		)
	}

	if !bytes.Equal(response.Body.Bytes(), content) {
		t.Error("preview content does not match original content")
	}

	if !strings.HasPrefix(
		response.Header().Get("Content-Disposition"),
		"inline",
	) {
		t.Error("expected inline Content-Disposition")
	}
}

func TestPreviewImageFileSuccessfully(t *testing.T) {
	content := []byte{
		0x89, 0x50, 0x4E, 0x47,
		0x0D, 0x0A, 0x1A, 0x0A,
	}

	handler, token, fileID, _ := setupReadableFileTest(
		t,
		"image/png",
		content,
	)

	mux := http.NewServeMux()
	handler.Routes(mux)

	request := httptest.NewRequest(
		http.MethodGet,
		"/files/"+fileID.Hex()+"/preview",
		nil,
	)
	request.Header.Set("Authorization", "Bearer "+token)

	response := httptest.NewRecorder()
	mux.ServeHTTP(response, request)

	if response.Code != http.StatusOK {
		t.Fatalf(
			"expected status %d, got %d: %s",
			http.StatusOK,
			response.Code,
			response.Body.String(),
		)
	}

	if response.Header().Get("Content-Type") != "image/png" {
		t.Errorf(
			"expected image/png, got %s",
			response.Header().Get("Content-Type"),
		)
	}

	if !bytes.Equal(response.Body.Bytes(), content) {
		t.Error("image preview content does not match original content")
	}
}

func TestDownloadFileWithoutAuthorization(t *testing.T) {
	handler := NewHandler(nil, nil)

	mux := http.NewServeMux()
	handler.Routes(mux)

	request := httptest.NewRequest(
		http.MethodGet,
		"/files/"+bson.NewObjectID().Hex()+"/download",
		nil,
	)

	response := httptest.NewRecorder()
	mux.ServeHTTP(response, request)

	if response.Code != http.StatusUnauthorized {
		t.Fatalf(
			"expected status %d, got %d",
			http.StatusUnauthorized,
			response.Code,
		)
	}
}

func TestDownloadAnotherUsersFile(t *testing.T) {
	handler, token, fileID, repository := setupReadableFileTest(
		t,
		"text/plain",
		[]byte("privatan sadrzaj"),
	)

	anotherUserID := bson.NewObjectID()
	repository.files[fileID].OwnerID = anotherUserID

	mux := http.NewServeMux()
	handler.Routes(mux)

	request := httptest.NewRequest(
		http.MethodGet,
		"/files/"+fileID.Hex()+"/download",
		nil,
	)
	request.Header.Set("Authorization", "Bearer "+token)

	response := httptest.NewRecorder()
	mux.ServeHTTP(response, request)

	if response.Code != http.StatusNotFound {
		t.Fatalf(
			"expected status %d, got %d: %s",
			http.StatusNotFound,
			response.Code,
			response.Body.String(),
		)
	}
}

func TestPreviewUnsupportedFileType(t *testing.T) {
	handler, token, fileID, _ := setupReadableFileTest(
		t,
		"application/pdf",
		[]byte("PDF content"),
	)

	mux := http.NewServeMux()
	handler.Routes(mux)

	request := httptest.NewRequest(
		http.MethodGet,
		"/files/"+fileID.Hex()+"/preview",
		nil,
	)
	request.Header.Set("Authorization", "Bearer "+token)

	response := httptest.NewRecorder()
	mux.ServeHTTP(response, request)

	if response.Code != http.StatusUnsupportedMediaType {
		t.Fatalf(
			"expected status %d, got %d: %s",
			http.StatusUnsupportedMediaType,
			response.Code,
			response.Body.String(),
		)
	}
}

func TestPreviewFileWithoutAuthorization(t *testing.T) {
	handler, _, fileID, _ := setupReadableFileTest(
		t,
		"text/plain",
		[]byte("Preview authorization test."),
	)

	mux := http.NewServeMux()
	handler.Routes(mux)

	request := httptest.NewRequest(
		http.MethodGet,
		"/files/"+fileID.Hex()+"/preview",
		nil,
	)
	recorder := httptest.NewRecorder()

	mux.ServeHTTP(recorder, request)

	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf(
			"expected status %d, got %d",
			http.StatusUnauthorized,
			recorder.Code,
		)
	}
}

func TestPreviewAnotherUsersFile(t *testing.T) {
	handler, token, fileID, repository := setupReadableFileTest(
		t,
		"text/plain",
		[]byte("Another user's file."),
	)

	// Promenimo vlasnika datoteke tako da tokenizovani korisnik
	// više nije njen vlasnik.
	repository.files[fileID].OwnerID = bson.NewObjectID()

	mux := http.NewServeMux()
	handler.Routes(mux)

	request := httptest.NewRequest(
		http.MethodGet,
		"/files/"+fileID.Hex()+"/preview",
		nil,
	)
	request.Header.Set("Authorization", "Bearer "+token)

	recorder := httptest.NewRecorder()

	mux.ServeHTTP(recorder, request)

	if recorder.Code != http.StatusNotFound {
		t.Fatalf(
			"expected status %d, got %d",
			http.StatusNotFound,
			recorder.Code,
		)
	}
}

func TestSearchThroughHTTPSuccessfully(t *testing.T) {
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate test key: %v", err)
	}

	userID := bson.NewObjectID()

	token, err := platform.SignToken(
		privateKey,
		userID.Hex(),
		"user",
		time.Hour,
	)
	if err != nil {
		t.Fatalf("sign test token: %v", err)
	}

	repository := newHandlerTestRepository()

	folder := &Folder{
		ID:        bson.NewObjectID(),
		OwnerID:   userID,
		Name:      "Project Documents",
		CreatedAt: time.Now().UTC(),
		UpdatedAt: time.Now().UTC(),
	}

	file := &File{
		ID:        bson.NewObjectID(),
		OwnerID:   userID,
		Name:      "project-report.pdf",
		CreatedAt: time.Now().UTC(),
		UpdatedAt: time.Now().UTC(),
	}

	repository.folders[folder.ID] = folder
	repository.files[file.ID] = file

	service := NewService(repository)
	handler := NewHandler(service, publicKey)

	mux := http.NewServeMux()
	handler.Routes(mux)

	request := httptest.NewRequest(
		http.MethodGet,
		"/search?q=project",
		nil,
	)
	request.Header.Set("Authorization", "Bearer "+token)

	response := httptest.NewRecorder()
	mux.ServeHTTP(response, request)

	if response.Code != http.StatusOK {
		t.Fatalf(
			"expected status %d, got %d: %s",
			http.StatusOK,
			response.Code,
			response.Body.String(),
		)
	}

	var results SearchResults

	if err := json.NewDecoder(response.Body).Decode(&results); err != nil {
		t.Fatalf("decode search results: %v", err)
	}

	if len(results.Folders) != 1 {
		t.Fatalf("expected 1 folder, got %d", len(results.Folders))
	}

	if results.Folders[0].ID != folder.ID {
		t.Error("returned incorrect folder")
	}

	if len(results.Files) != 1 {
		t.Fatalf("expected 1 file, got %d", len(results.Files))
	}

	if results.Files[0].ID != file.ID {
		t.Error("returned incorrect file")
	}
}

func TestSearchRejectsUnauthenticatedUser(t *testing.T) {
	handler, _ := createTestHandler(t)

	repository := newHandlerTestRepository()
	handler.service = NewService(repository)

	mux := http.NewServeMux()
	handler.Routes(mux)

	request := httptest.NewRequest(
		http.MethodGet,
		"/search?q=project",
		nil,
	)

	response := httptest.NewRecorder()
	mux.ServeHTTP(response, request)

	if response.Code != http.StatusUnauthorized {
		t.Fatalf(
			"expected status %d, got %d",
			http.StatusUnauthorized,
			response.Code,
		)
	}
}

func TestSearchHandlerRejectsEmptyQuery(t *testing.T) {
	handler, token := createTestHandler(t)

	repository := newHandlerTestRepository()
	handler.service = NewService(repository)

	mux := http.NewServeMux()
	handler.Routes(mux)

	request := httptest.NewRequest(
		http.MethodGet,
		"/search?q=%20%20",
		nil,
	)
	request.Header.Set("Authorization", "Bearer "+token)

	response := httptest.NewRecorder()
	mux.ServeHTTP(response, request)

	if response.Code != http.StatusBadRequest {
		t.Fatalf(
			"expected status %d, got %d: %s",
			http.StatusBadRequest,
			response.Code,
			response.Body.String(),
		)
	}
}

func TestSearchDoesNotReturnAnotherUsersContent(t *testing.T) {
	handler, token := createTestHandler(t)

	claims, err := platform.VerifyToken(
		handler.publicKey,
		token,
	)
	if err != nil {
		t.Fatalf("verify test token: %v", err)
	}

	userID, err := bson.ObjectIDFromHex(claims.Subject)
	if err != nil {
		t.Fatalf("parse user ID: %v", err)
	}

	anotherUserID := bson.NewObjectID()

	repository := newHandlerTestRepository()

	ownFolder := &Folder{
		ID:      bson.NewObjectID(),
		OwnerID: userID,
		Name:    "Project Documents",
	}

	anotherUsersFolder := &Folder{
		ID:      bson.NewObjectID(),
		OwnerID: anotherUserID,
		Name:    "Project Private",
	}

	ownFile := &File{
		ID:      bson.NewObjectID(),
		OwnerID: userID,
		Name:    "project-report.pdf",
	}

	anotherUsersFile := &File{
		ID:      bson.NewObjectID(),
		OwnerID: anotherUserID,
		Name:    "project-secret.pdf",
	}

	repository.folders[ownFolder.ID] = ownFolder
	repository.folders[anotherUsersFolder.ID] = anotherUsersFolder
	repository.files[ownFile.ID] = ownFile
	repository.files[anotherUsersFile.ID] = anotherUsersFile

	handler.service = NewService(repository)

	mux := http.NewServeMux()
	handler.Routes(mux)

	request := httptest.NewRequest(
		http.MethodGet,
		"/search?q=project",
		nil,
	)
	request.Header.Set("Authorization", "Bearer "+token)

	response := httptest.NewRecorder()
	mux.ServeHTTP(response, request)

	if response.Code != http.StatusOK {
		t.Fatalf(
			"expected status %d, got %d: %s",
			http.StatusOK,
			response.Code,
			response.Body.String(),
		)
	}

	var results SearchResults
	if err := json.NewDecoder(response.Body).Decode(&results); err != nil {
		t.Fatalf("decode search results: %v", err)
	}

	if len(results.Folders) != 1 {
		t.Fatalf("expected 1 folder, got %d", len(results.Folders))
	}

	if results.Folders[0].ID != ownFolder.ID {
		t.Error("search returned another user's folder")
	}

	if len(results.Files) != 1 {
		t.Fatalf("expected 1 file, got %d", len(results.Files))
	}

	if results.Files[0].ID != ownFile.ID {
		t.Error("search returned another user's file")
	}
}
