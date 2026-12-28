package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/acilerts/cloud-drive/internal/events"
)

var esIDRe = regexp.MustCompile(`^[0-9a-f]{24}$`)

const maxNesting = 64

func esValidName(s string) bool {
	n := utf8.RuneCountInString(s)
	if n < 1 || n > 255 {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

func occurred(m events.Meta) time.Time {
	if m.OccurredAt.IsZero() {
		return time.Now().UTC()
	}
	return m.OccurredAt.UTC()
}

type Indexer struct {
	logger *slog.Logger
	idx    NodeIndex
}

func (x *Indexer) Handle(ctx context.Context, subject string, data []byte) error {
	switch subject {
	case events.SubjNodeCreated:
		ev, err := events.Decode[events.NodeCreated](data)
		if err != nil {
			return err
		}
		return x.onCreated(ctx, ev)
	case events.SubjNodeRenamed:
		ev, err := events.Decode[events.NodeRenamed](data)
		if err != nil {
			return err
		}
		if !esIDRe.MatchString(ev.NodeID) || !esValidName(ev.Name) {
			return events.Permanent(errors.New("invalid node.renamed event"))
		}
		found, err := x.idx.Rename(ctx, ev.NodeID, ev.Name, occurred(ev.Meta))
		if err != nil {
			return fmt.Errorf("rename in index: %w", err)
		}
		if !found {
			x.logger.Warn("rename skipped, node is not indexed", "nodeId", ev.NodeID)
		}
		return nil
	case events.SubjVersionUploaded:
		ev, err := events.Decode[events.VersionUploaded](data)
		if err != nil {
			return err
		}
		if !esIDRe.MatchString(ev.FileID) || ev.Version < 1 || ev.Version > 1_000_000 {
			return events.Permanent(errors.New("invalid version.uploaded event"))
		}
		found, err := x.idx.SetVersion(ctx, ev.FileID, ev.Version, occurred(ev.Meta))
		if err != nil {
			return fmt.Errorf("update version in index: %w", err)
		}
		if !found {
			x.logger.Warn("version update skipped, node is not indexed", "nodeId", ev.FileID)
		}
		return nil
	case events.SubjNodeDeleted:
		ev, err := events.Decode[events.NodeDeleted](data)
		if err != nil {
			return err
		}
		if !esIDRe.MatchString(ev.NodeID) {
			return events.Permanent(errors.New("invalid node.deleted event"))
		}
		if err := x.idx.Delete(ctx, ev.NodeID); err != nil {
			return fmt.Errorf("delete from index: %w", err)
		}
		return nil
	}
	return events.Permanent(fmt.Errorf("unexpected subject %s", subject))
}

func (x *Indexer) onCreated(ctx context.Context, ev events.NodeCreated) error {
	if !esIDRe.MatchString(ev.NodeID) || !esIDRe.MatchString(ev.OwnerID) ||
		(ev.ParentID != "" && !esIDRe.MatchString(ev.ParentID)) ||
		(ev.Kind != events.KindFile && ev.Kind != events.KindFolder) || !esValidName(ev.Name) {
		return events.Permanent(errors.New("invalid node.created event"))
	}
	at := occurred(ev.Meta)
	doc := NodeDoc{
		ID: ev.NodeID, Kind: ev.Kind, OwnerID: ev.OwnerID, Name: ev.Name, ParentID: ev.ParentID,
		Ancestors: []string{}, CreatedAt: at, UpdatedAt: at,
	}
	if ev.Kind == events.KindFile {
		doc.Version = 1
	}
	if ev.ParentID != "" {
		parent, err := x.idx.Get(ctx, ev.ParentID)
		if err != nil {
			return fmt.Errorf("get parent: %w", err)
		}
		if parent == nil {
			return fmt.Errorf("parent %s is not indexed yet", ev.ParentID)
		}
		if parent.OwnerID != ev.OwnerID {
			return events.Permanent(errors.New("node and its parent have different owners"))
		}
		if len(parent.Ancestors) >= maxNesting {
			return events.Permanent(errors.New("folder nesting is too deep"))
		}
		doc.Ancestors = append(append([]string{}, parent.Ancestors...), parent.ID)
	}
	return x.idx.Index(ctx, doc)
}
