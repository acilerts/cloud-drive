package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/acilerts/cloud-drive/internal/events"
)

var (
	objectIDRe = regexp.MustCompile(`^[0-9a-f]{24}$`)
	groupIDRe  = regexp.MustCompile(`^[0-9a-f]{32}$`)
)

const maxPayload = 16 << 10

type Sink interface {
	Append(ctx context.Context, e *StoredEvent) error
}

type Consumer struct {
	logger *slog.Logger
	sink   Sink
}

func clean(s string, max int) string {
	s = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s))
	if utf8.RuneCountInString(s) > max {
		r := []rune(s)
		s = string(r[:max-1]) + "…"
	}
	return s
}

type fields struct {
	meta      events.Meta
	actor     string
	subject   string
	subjectRe *regexp.Regexp
	kind      string
	name      string
	detail    string
}

func finish(subject string, f fields) (*StoredEvent, error) {
	if f.meta.EventID == "" || len(f.meta.EventID) > 64 {
		return nil, events.Permanent(errors.New("missing or invalid eventId"))
	}
	if f.meta.OccurredAt.IsZero() || f.meta.OccurredAt.After(time.Now().Add(5*time.Minute)) {
		return nil, events.Permanent(errors.New("missing or invalid occurredAt"))
	}
	if !objectIDRe.MatchString(f.actor) || !f.subjectRe.MatchString(f.subject) {
		return nil, events.Permanent(errors.New("invalid actor or subject id"))
	}
	switch f.kind {
	case "", events.KindFile, events.KindFolder, "group":
	default:
		return nil, events.Permanent(errors.New("invalid subject kind"))
	}
	return &StoredEvent{
		EventID: f.meta.EventID, Type: subject, ActorID: f.actor, SubjectID: f.subject,
		SubjectKind: f.kind, SubjectName: clean(f.name, 255), Detail: clean(f.detail, 50),
		OccurredAt: f.meta.OccurredAt.UTC(),
	}, nil
}

func normalize(subject string, data []byte) (*StoredEvent, error) {
	switch subject {
	case events.SubjNodeCreated:
		ev, err := events.Decode[events.NodeCreated](data)
		if err != nil {
			return nil, err
		}
		return finish(subject, fields{meta: ev.Meta, actor: ev.OwnerID, subject: ev.NodeID,
			subjectRe: objectIDRe, kind: ev.Kind, name: ev.Name})
	case events.SubjNodeRenamed:
		ev, err := events.Decode[events.NodeRenamed](data)
		if err != nil {
			return nil, err
		}
		return finish(subject, fields{meta: ev.Meta, actor: ev.OwnerID, subject: ev.NodeID,
			subjectRe: objectIDRe, name: ev.Name})
	case events.SubjNodeDeleted:
		ev, err := events.Decode[events.NodeDeleted](data)
		if err != nil {
			return nil, err
		}
		return finish(subject, fields{meta: ev.Meta, actor: ev.OwnerID, subject: ev.NodeID,
			subjectRe: objectIDRe, kind: ev.Kind})
	case events.SubjVersionUploaded:
		ev, err := events.Decode[events.VersionUploaded](data)
		if err != nil {
			return nil, err
		}
		if ev.Version < 1 || ev.Version > 1_000_000 {
			return nil, events.Permanent(errors.New("invalid version number"))
		}
		return finish(subject, fields{meta: ev.Meta, actor: ev.OwnerID, subject: ev.FileID,
			subjectRe: objectIDRe, kind: events.KindFile, name: ev.Name,
			detail: fmt.Sprintf("v%d", ev.Version)})
	case events.SubjFileDownloaded:
		ev, err := events.Decode[events.FileDownloaded](data)
		if err != nil {
			return nil, err
		}
		return finish(subject, fields{meta: ev.Meta, actor: ev.UserID, subject: ev.FileID,
			subjectRe: objectIDRe, kind: events.KindFile})
	case events.SubjShareCreated:
		ev, err := events.Decode[events.ShareCreated](data)
		if err != nil {
			return nil, err
		}
		return finish(subject, fields{meta: ev.Meta, actor: ev.OwnerID, subject: ev.ResourceID,
			subjectRe: objectIDRe, kind: ev.ResourceKind, name: ev.ResourceName, detail: ev.GranteeType})
	case events.SubjShareRevoked:
		ev, err := events.Decode[events.ShareRevoked](data)
		if err != nil {
			return nil, err
		}
		return finish(subject, fields{meta: ev.Meta, actor: ev.OwnerID, subject: ev.ResourceID,
			subjectRe: objectIDRe, detail: ev.GranteeType})
	case events.SubjGroupCreated:
		ev, err := events.Decode[events.GroupCreated](data)
		if err != nil {
			return nil, err
		}
		return finish(subject, fields{meta: ev.Meta, actor: ev.OwnerID, subject: ev.GroupID,
			subjectRe: groupIDRe, kind: "group", name: ev.Name})
	case events.SubjGroupDeleted:
		ev, err := events.Decode[events.GroupDeleted](data)
		if err != nil {
			return nil, err
		}
		return finish(subject, fields{meta: ev.Meta, actor: ev.OwnerID, subject: ev.GroupID,
			subjectRe: groupIDRe, kind: "group"})
	case events.SubjMemberAdded, events.SubjMemberRemoved:
		ev, err := events.Decode[events.MemberChanged](data)
		if err != nil {
			return nil, err
		}
		return finish(subject, fields{meta: ev.Meta, actor: ev.OwnerID, subject: ev.GroupID,
			subjectRe: groupIDRe, kind: "group"})
	}
	return nil, events.Permanent(fmt.Errorf("unexpected subject %s", subject))
}

func (c *Consumer) Handle(ctx context.Context, subject string, data []byte) error {
	if len(data) > maxPayload || !utf8.Valid(data) {
		return events.Permanent(errors.New("event too large or not valid UTF-8"))
	}
	e, err := normalize(subject, data)
	if err != nil {
		return err
	}
	e.Payload = string(data)
	if err := c.sink.Append(ctx, e); err != nil {
		return fmt.Errorf("append event: %w", err)
	}
	return nil
}

func (c *Consumer) Run(ctx context.Context, natsURL string) {
	for ctx.Err() == nil {
		bus, err := events.Connect(ctx, natsURL, "analytics", c.logger)
		if err == nil {
			var stop func()
			stop, err = bus.Subscribe(ctx, "analytics", []string{"events.>"}, c.Handle)
			if err == nil {
				c.logger.Info("event bus connected")
				<-ctx.Done()
				stop()
				bus.Close()
				return
			}
			bus.Close()
		}
		c.logger.Warn("event bus not ready, retrying", "error", err)
		select {
		case <-ctx.Done():
			return
		case <-time.After(5 * time.Second):
		}
	}
}
