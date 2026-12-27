package main

import (
	"context"
	"fmt"
	"time"

	"github.com/acilerts/cloud-drive/internal/events"
)

func (s *Server) RunBus(ctx context.Context, natsURL string) {
	for ctx.Err() == nil {
		bus, err := events.Connect(ctx, natsURL, "sharing", s.logger)
		if err == nil {
			var stop func()
			stop, err = bus.Subscribe(ctx, "sharing",
				[]string{events.SubjNodeCreated, events.SubjNodeRenamed, events.SubjNodeDeleted},
				s.handleEvent)
			if err == nil {
				s.bus.Store(bus)
				s.logger.Info("event bus connected")
				<-ctx.Done()
				stop()
				s.bus.Store(nil)
				bus.Close()
				return
			}
			bus.Close()
		}
		s.logger.Warn("event bus not ready, retrying", "error", err)
		select {
		case <-ctx.Done():
			return
		case <-time.After(5 * time.Second):
		}
	}
}

func (s *Server) handleEvent(ctx context.Context, subject string, data []byte) error {
	switch subject {
	case events.SubjNodeCreated:
		ev, err := events.Decode[events.NodeCreated](data)
		if err != nil {
			return err
		}
		if !objectIDPattern.MatchString(ev.NodeID) || !objectIDPattern.MatchString(ev.OwnerID) ||
			(ev.ParentID != "" && !objectIDPattern.MatchString(ev.ParentID)) ||
			(ev.Kind != events.KindFile && ev.Kind != events.KindFolder) || !validNodeName(ev.Name) {
			return events.Permanent(fmt.Errorf("invalid node.created event %s", ev.EventID))
		}
		return s.store.UpsertNode(ctx, ev.NodeID, ev.Kind, ev.OwnerID, ev.ParentID, ev.Name)

	case events.SubjNodeRenamed:
		ev, err := events.Decode[events.NodeRenamed](data)
		if err != nil {
			return err
		}
		if !objectIDPattern.MatchString(ev.NodeID) || !validNodeName(ev.Name) {
			return events.Permanent(fmt.Errorf("invalid node.renamed event %s", ev.EventID))
		}
		return s.store.RenameNode(ctx, ev.NodeID, ev.Name)

	case events.SubjNodeDeleted:
		ev, err := events.Decode[events.NodeDeleted](data)
		if err != nil {
			return err
		}
		if !objectIDPattern.MatchString(ev.NodeID) {
			return events.Permanent(fmt.Errorf("invalid node.deleted event %s", ev.EventID))
		}
		return s.store.DeleteSubtree(ctx, ev.NodeID)
	}
	return events.Permanent(fmt.Errorf("unexpected subject %s", subject))
}
