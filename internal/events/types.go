package events

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

const (
	KindFile   = "file"
	KindFolder = "folder"
)

const (
	SubjNodeCreated     = "events.files.node.created"
	SubjNodeRenamed     = "events.files.node.renamed"
	SubjNodeDeleted     = "events.files.node.deleted"
	SubjVersionUploaded = "events.files.version.uploaded"
	SubjFileDownloaded  = "events.files.file.downloaded"

	SubjShareCreated  = "events.sharing.share.created"
	SubjShareRevoked  = "events.sharing.share.revoked"
	SubjGroupCreated  = "events.sharing.group.created"
	SubjGroupDeleted  = "events.sharing.group.deleted"
	SubjMemberAdded   = "events.sharing.member.added"
	SubjMemberRemoved = "events.sharing.member.removed"
)

func NewID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

type Meta struct {
	EventID    string    `json:"eventId"`
	OccurredAt time.Time `json:"occurredAt"`
}

func (m *Meta) Stamp() {
	if m.EventID == "" {
		m.EventID = NewID()
	}
	if m.OccurredAt.IsZero() {
		m.OccurredAt = time.Now().UTC()
	}
}

func (m *Meta) MetaID() string { return m.EventID }

type Event interface {
	Stamp()
	MetaID() string
}

type NodeCreated struct {
	Meta
	NodeID      string `json:"nodeId"`
	Kind        string `json:"kind"`
	OwnerID     string `json:"ownerId"`
	ParentID    string `json:"parentId,omitempty"`
	Name        string `json:"name"`
	SizeBytes   int64  `json:"sizeBytes,omitempty"`
	ContentType string `json:"contentType,omitempty"`
}

type NodeRenamed struct {
	Meta
	NodeID  string `json:"nodeId"`
	OwnerID string `json:"ownerId"`
	Name    string `json:"name"`
}

type NodeDeleted struct {
	Meta
	NodeID      string `json:"nodeId"`
	Kind        string `json:"kind"`
	OwnerID     string `json:"ownerId"`
	SizeBytes   int64  `json:"sizeBytes,omitempty"`
	ContentType string `json:"contentType,omitempty"`
}

type VersionUploaded struct {
	Meta
	FileID    string `json:"fileId"`
	OwnerID   string `json:"ownerId"`
	Name      string `json:"name"`
	Version   int    `json:"version"`
	SizeBytes int64  `json:"sizeBytes"`
}

type FileDownloaded struct {
	Meta
	FileID  string `json:"fileId"`
	UserID  string `json:"userId"`
	OwnerID string `json:"ownerId"`
}

type ShareCreated struct {
	Meta
	ShareID      string   `json:"shareId"`
	ResourceID   string   `json:"resourceId"`
	ResourceName string   `json:"resourceName"`
	ResourceKind string   `json:"resourceKind"`
	OwnerID      string   `json:"ownerId"`
	GranteeType  string   `json:"granteeType"`
	GranteeID    string   `json:"granteeId"`
	RecipientIDs []string `json:"recipientIds"`
}

type ShareRevoked struct {
	Meta
	ShareID     string `json:"shareId"`
	ResourceID  string `json:"resourceId"`
	OwnerID     string `json:"ownerId"`
	GranteeType string `json:"granteeType"`
	GranteeID   string `json:"granteeId"`
}

type GroupCreated struct {
	Meta
	GroupID string `json:"groupId"`
	OwnerID string `json:"ownerId"`
	Name    string `json:"name"`
}

type GroupDeleted struct {
	Meta
	GroupID string `json:"groupId"`
	OwnerID string `json:"ownerId"`
}

type MemberChanged struct {
	Meta
	GroupID  string `json:"groupId"`
	OwnerID  string `json:"ownerId"`
	MemberID string `json:"memberId"`
}

var ErrPermanent = errors.New("permanent event error")

func Permanent(err error) error { return fmt.Errorf("%w: %v", ErrPermanent, err) }

func Decode[T any](data []byte) (T, error) {
	var v T
	if err := json.NewDecoder(bytes.NewReader(data)).Decode(&v); err != nil {
		return v, Permanent(err)
	}
	return v, nil
}
