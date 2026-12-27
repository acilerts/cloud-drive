package main

import (
	"context"

	"github.com/acilerts/cloud-drive/internal/resilience"
)

func (s *Server) rememberOwner(ctx context.Context, ownerID string) {
	info, err := resilience.WithFallback(
		func() (*UserInfo, error) { return s.users.Profile(ctx, ownerID) },
		func(cause error) (*UserInfo, error) {
			s.logger.Warn("owner name not refreshed, users service unavailable", "error", cause)
			return nil, nil
		},
	)
	if err != nil {
		s.logger.Warn("owner profile lookup failed", "error", err)
		return
	}
	if info == nil {
		return
	}
	if err := s.store.UpsertOwner(ctx, *info); err != nil {
		s.logger.Error("store owner name failed", "error", err)
	}
}
