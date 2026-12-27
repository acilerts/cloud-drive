package main

import (
	"context"
	"errors"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

func (s *Store) ExpireStaleReservations(ctx context.Context, olderThan time.Duration) (int, error) {
	cur, err := s.quotaReservations().Find(ctx,
		bson.M{"status": ReservationReserved},
		options.Find().SetLimit(500))
	if err != nil {
		return 0, err
	}
	var reserved []QuotaReservation
	if err := cur.All(ctx, &reserved); err != nil {
		return 0, err
	}

	cutoff := time.Now().UTC().Add(-olderThan)
	released := 0
	for _, r := range reserved {
		if !r.CreatedAt.Before(cutoff) {
			continue
		}
		err := s.ReleaseQuota(ctx, r.UserID, r.ID)
		switch {
		case err == nil:
			released++
		case errors.Is(err, ErrReservationInactive), errors.Is(err, ErrReservationNotFound):
			// Neko je u međuvremenu već potvrdio ili oslobodio rezervaciju: u redu.
		default:
			return released, err
		}
	}
	return released, nil
}

func (s *Server) RunReservationReaper(ctx context.Context, every, ttl time.Duration) {
	s.logger.Info("reservation reaper started", "every", every.String(), "ttl", ttl.String())
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			sweepCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
			n, err := s.store.ExpireStaleReservations(sweepCtx, ttl)
			cancel()
			if err != nil {
				s.logger.Error("reservation sweep failed", "error", err)
				continue
			}
			if n > 0 {
				s.logger.Warn("stale quota reservations released", "count", n)
			}
		}
	}
}
