package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"mime"
	"strings"
	"sync"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/acilerts/cloud-drive/internal/events"
)

type ProjNode struct {
	ID          string
	Kind        string
	OwnerID     string
	ParentID    string
	Name        string
	ContentType string
}

type ReadModel interface {
	UpsertNode(ctx context.Context, n ProjNode) error
	SetVersionSize(ctx context.Context, fileID string, version int, size int64) error
	RenameNode(ctx context.Context, id, name string) error
	DeleteSubtree(ctx context.Context, id string) error
	AddDownload(ctx context.Context, eventID, userID, fileID string, at time.Time) error
	SetUserShare(ctx context.Context, userID, resourceID string, present bool) error
	SetGroupShare(ctx context.Context, groupID, resourceID string, present bool) error
	UpsertGroup(ctx context.Context, groupID string) error
	SetMember(ctx context.Context, groupID, userID string, present bool) error
	DeleteGroup(ctx context.Context, groupID string) error
}

type EventSource interface {
	EventsAfter(ctx context.Context, after bson.ObjectID, limit int) ([]StoredEvent, error)
	Checkpoint(ctx context.Context) (bson.ObjectID, error)
	SaveCheckpoint(ctx context.Context, id bson.ObjectID) error
	ResetProjections(ctx context.Context) error
}

func baseType(ct string) string {
	ct = strings.TrimSpace(ct)
	if ct == "" {
		return "unknown"
	}
	if mt, _, err := mime.ParseMediaType(ct); err == nil {
		return strings.ToLower(mt)
	}
	if i := strings.Index(ct, ";"); i >= 0 {
		ct = ct[:i]
	}
	return strings.ToLower(strings.TrimSpace(ct))
}

type Projector struct {
	logger *slog.Logger
	src    EventSource
	model  ReadModel
	mu     sync.Mutex
}

func (p *Projector) CatchUp(ctx context.Context) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	last, err := p.src.Checkpoint(ctx)
	if err != nil {
		return 0, err
	}
	total := 0
	for {
		batch, err := p.src.EventsAfter(ctx, last, 200)
		if err != nil {
			return total, err
		}
		if len(batch) == 0 {
			return total, nil
		}
		for _, e := range batch {
			if err := p.apply(ctx, e); err != nil {
				if !errors.Is(err, events.ErrPermanent) {
					return total, fmt.Errorf("apply event %s: %w", e.EventID, err)
				}
				p.logger.Error("projection skipped an invalid event", "eventId", e.EventID, "error", err)
			}
			last = e.ID
			total++
		}
		if err := p.src.SaveCheckpoint(ctx, last); err != nil {
			return total, err
		}
	}
}

func (p *Projector) Rebuild(ctx context.Context) (int, error) {
	p.mu.Lock()
	err := p.src.ResetProjections(ctx)
	p.mu.Unlock()
	if err != nil {
		return 0, err
	}
	return p.CatchUp(ctx)
}

func (p *Projector) Run(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
			if _, err := p.CatchUp(cctx); err != nil {
				p.logger.Warn("projection catch-up failed, will retry", "error", err)
			}
			cancel()
		}
	}
}

func (p *Projector) apply(ctx context.Context, e StoredEvent) error {
	data := []byte(e.Payload)
	m := p.model
	switch e.Type {
	case events.SubjNodeCreated:
		ev, err := events.Decode[events.NodeCreated](data)
		if err != nil {
			return err
		}
		if err := m.UpsertNode(ctx, ProjNode{ID: ev.NodeID, Kind: ev.Kind, OwnerID: ev.OwnerID,
			ParentID: ev.ParentID, Name: ev.Name, ContentType: baseType(ev.ContentType)}); err != nil {
			return err
		}
		if ev.Kind == events.KindFile {
			return m.SetVersionSize(ctx, ev.NodeID, 1, ev.SizeBytes)
		}
	case events.SubjVersionUploaded:
		ev, err := events.Decode[events.VersionUploaded](data)
		if err != nil {
			return err
		}
		return m.SetVersionSize(ctx, ev.FileID, ev.Version, ev.SizeBytes)
	case events.SubjNodeRenamed:
		ev, err := events.Decode[events.NodeRenamed](data)
		if err != nil {
			return err
		}
		return m.RenameNode(ctx, ev.NodeID, ev.Name)
	case events.SubjNodeDeleted:
		ev, err := events.Decode[events.NodeDeleted](data)
		if err != nil {
			return err
		}
		return m.DeleteSubtree(ctx, ev.NodeID)
	case events.SubjFileDownloaded:
		ev, err := events.Decode[events.FileDownloaded](data)
		if err != nil {
			return err
		}
		return m.AddDownload(ctx, e.EventID, ev.UserID, ev.FileID, e.OccurredAt)
	case events.SubjShareCreated, events.SubjShareRevoked:
		present := e.Type == events.SubjShareCreated
		var grantee, resource string
		if present {
			ev, err := events.Decode[events.ShareCreated](data)
			if err != nil {
				return err
			}
			grantee, resource = ev.GranteeID, ev.ResourceID
			return p.setShare(ctx, ev.GranteeType, grantee, resource, present)
		}
		ev, err := events.Decode[events.ShareRevoked](data)
		if err != nil {
			return err
		}
		grantee, resource = ev.GranteeID, ev.ResourceID
		return p.setShare(ctx, ev.GranteeType, grantee, resource, present)
	case events.SubjGroupCreated:
		ev, err := events.Decode[events.GroupCreated](data)
		if err != nil {
			return err
		}
		return m.UpsertGroup(ctx, ev.GroupID)
	case events.SubjGroupDeleted:
		ev, err := events.Decode[events.GroupDeleted](data)
		if err != nil {
			return err
		}
		return m.DeleteGroup(ctx, ev.GroupID)
	case events.SubjMemberAdded, events.SubjMemberRemoved:
		ev, err := events.Decode[events.MemberChanged](data)
		if err != nil {
			return err
		}
		return m.SetMember(ctx, ev.GroupID, ev.MemberID, e.Type == events.SubjMemberAdded)
	}
	return nil
}

func (p *Projector) setShare(ctx context.Context, granteeType, grantee, resource string, present bool) error {
	switch granteeType {
	case "user":
		return p.model.SetUserShare(ctx, grantee, resource, present)
	case "group":
		return p.model.SetGroupShare(ctx, grantee, resource, present)
	}
	return events.Permanent(fmt.Errorf("unknown grantee type %q", granteeType))
}
