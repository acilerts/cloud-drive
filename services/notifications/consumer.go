package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/acilerts/cloud-drive/internal/events"
	"github.com/acilerts/cloud-drive/internal/resilience"
	"github.com/gocql/gocql"
)

const (
	maxRecipients = 500
	defaultName   = "Korisnik"
)

type Sink interface {
	CreateWithID(ctx context.Context, n *Notification) error
}

type AudienceSource interface {
	Audience(ctx context.Context, resourceID string) (ownerID string, userIDs []string, err error)
}

type NameSource interface {
	Name(ctx context.Context, userID string) string
}

type Consumer struct {
	logger   *slog.Logger
	sink     Sink
	audience AudienceSource
	names    NameSource
}

type nameResolver struct {
	users  *UsersClient
	logger *slog.Logger
}

func (n *nameResolver) Name(ctx context.Context, userID string) string {
	name, err := resilience.WithFallback(
		func() (string, error) { return n.users.DisplayName(ctx, userID) },
		func(cause error) (string, error) {
			n.logger.Warn("users service unavailable, using default display name", "error", cause)
			return defaultName, nil
		},
	)
	if err != nil || strings.TrimSpace(name) == "" {
		return defaultName
	}
	return clip(name, 100)
}

func notificationID(eventID, userID string, at time.Time) gocql.UUID {
	u := gocql.UUIDFromTime(at)
	sum := sha256.Sum256([]byte(eventID + "|" + userID))
	copy(u[8:], sum[:8])
	u[8] = (u[8] & 0x3f) | 0x80
	return u
}

func sanitize(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
}

func clip(s string, max int) string {
	s = strings.TrimSpace(sanitize(s))
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	r := []rune(s)
	return string(r[:max-1]) + "…"
}

func checkMeta(m events.Meta) error {
	if m.EventID == "" || len(m.EventID) > 64 {
		return events.Permanent(errors.New("missing or invalid eventId"))
	}
	if m.OccurredAt.IsZero() || m.OccurredAt.After(time.Now().Add(5*time.Minute)) {
		return events.Permanent(errors.New("missing or invalid occurredAt"))
	}
	return nil
}

func (c *Consumer) Handle(ctx context.Context, subject string, data []byte) error {
	switch subject {
	case events.SubjShareCreated:
		ev, err := events.Decode[events.ShareCreated](data)
		if err != nil {
			return err
		}
		return c.onShareCreated(ctx, ev)
	case events.SubjNodeCreated:
		ev, err := events.Decode[events.NodeCreated](data)
		if err != nil {
			return err
		}
		return c.onNodeCreated(ctx, ev)
	case events.SubjVersionUploaded:
		ev, err := events.Decode[events.VersionUploaded](data)
		if err != nil {
			return err
		}
		return c.onVersionUploaded(ctx, ev)
	}
	return events.Permanent(fmt.Errorf("unexpected subject %s", subject))
}

func (c *Consumer) onShareCreated(ctx context.Context, ev events.ShareCreated) error {
	if err := checkMeta(ev.Meta); err != nil {
		return err
	}
	if !userIDPattern.MatchString(ev.ResourceID) || !userIDPattern.MatchString(ev.OwnerID) {
		return events.Permanent(errors.New("invalid share.created event"))
	}
	recipients := c.recipients(ev.RecipientIDs, ev.OwnerID)
	if len(recipients) == 0 {
		return nil
	}
	noun := "datoteka"
	if ev.ResourceKind == events.KindFolder {
		noun = "folder"
	}
	owner := c.names.Name(ctx, ev.OwnerID)
	msg := fmt.Sprintf("Podeljeno sa vama: %s „%s“ (vlasnik: %s).", noun, clip(ev.ResourceName, 120), owner)
	return c.notify(ctx, ev.Meta, recipients, "share", "Novo deljenje", msg, ev.ResourceID)
}

func (c *Consumer) onNodeCreated(ctx context.Context, ev events.NodeCreated) error {
	if err := checkMeta(ev.Meta); err != nil {
		return err
	}
	if !userIDPattern.MatchString(ev.NodeID) || !userIDPattern.MatchString(ev.OwnerID) ||
		(ev.ParentID != "" && !userIDPattern.MatchString(ev.ParentID)) {
		return events.Permanent(errors.New("invalid node.created event"))
	}
	if ev.Kind != events.KindFile || ev.ParentID == "" {
		return nil
	}
	_, ids, err := c.audience.Audience(ctx, ev.ParentID)
	if err != nil {
		return fmt.Errorf("audience of %s: %w", ev.ParentID, err)
	}
	recipients := c.recipients(ids, ev.OwnerID)
	if len(recipients) == 0 {
		return nil
	}
	msg := fmt.Sprintf("Dodata je datoteka „%s“.", clip(ev.Name, 120))
	return c.notify(ctx, ev.Meta, recipients, "new_file",
		"Nova datoteka u podeljenom folderu", msg, ev.NodeID)
}

func (c *Consumer) onVersionUploaded(ctx context.Context, ev events.VersionUploaded) error {
	if err := checkMeta(ev.Meta); err != nil {
		return err
	}
	if !userIDPattern.MatchString(ev.FileID) || !userIDPattern.MatchString(ev.OwnerID) {
		return events.Permanent(errors.New("invalid version.uploaded event"))
	}
	if ev.Version <= 1 {
		return nil
	}
	_, ids, err := c.audience.Audience(ctx, ev.FileID)
	if err != nil {
		return fmt.Errorf("audience of %s: %w", ev.FileID, err)
	}
	recipients := c.recipients(ids, ev.OwnerID)
	if len(recipients) == 0 {
		return nil
	}
	msg := fmt.Sprintf("Datoteka „%s“ ima novu verziju (v%d).", clip(ev.Name, 120), ev.Version)
	return c.notify(ctx, ev.Meta, recipients, "new_version", "Nova verzija datoteke", msg, ev.FileID)
}

func (c *Consumer) recipients(ids []string, exclude ...string) []string {
	skip := map[string]bool{}
	for _, e := range exclude {
		skip[e] = true
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		if !userIDPattern.MatchString(id) || skip[id] || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
		if len(out) == maxRecipients {
			c.logger.Warn("recipient list truncated", "max", maxRecipients)
			break
		}
	}
	return out
}

func (c *Consumer) notify(ctx context.Context, m events.Meta, recipients []string,
	kind, title, message, resourceID string) error {
	for _, uid := range recipients {
		n := &Notification{
			UserID:     uid,
			ID:         notificationID(m.EventID, uid, m.OccurredAt),
			Kind:       kind,
			Title:      title,
			Message:    message,
			ResourceID: resourceID,
		}
		if err := c.sink.CreateWithID(ctx, n); err != nil {
			return fmt.Errorf("create notification: %w", err)
		}
	}
	c.logger.Info("notifications created", "type", kind, "recipients", len(recipients), "eventId", m.EventID)
	return nil
}

func (c *Consumer) Run(ctx context.Context, natsURL string) {
	subjects := []string{events.SubjShareCreated, events.SubjNodeCreated, events.SubjVersionUploaded}
	for ctx.Err() == nil {
		bus, err := events.Connect(ctx, natsURL, "notifications", c.logger)
		if err == nil {
			var stop func()
			stop, err = bus.Subscribe(ctx, "notifications", subjects, c.Handle)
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
