package main

import (
	"context"
	"log/slog"

	"github.com/acilerts/cloud-drive/internal/platform"
	"github.com/acilerts/cloud-drive/internal/resilience"
)

func startConsumer(ctx context.Context, logger *slog.Logger, store *Store, internalToken string) error {
	natsURL, err := platform.Required("NATS_URL")
	if err != nil {
		return err
	}
	usersURL, err := platform.Required("USERS_SERVICE_URL")
	if err != nil {
		return err
	}
	sharingURL, err := platform.Required("SHARING_SERVICE_URL")
	if err != nil {
		return err
	}

	usersCfg, err := resilience.ConfigFromEnv("users")
	if err != nil {
		return err
	}
	usersCfg.Logger = logger
	sharingCfg, err := resilience.ConfigFromEnv("sharing")
	if err != nil {
		return err
	}
	sharingCfg.Logger = logger

	users := &UsersClient{p: newPeer(usersURL, internalToken, resilience.New(usersCfg))}
	sharing := &SharingClient{p: newPeer(sharingURL, internalToken, resilience.New(sharingCfg))}

	consumer := &Consumer{
		logger:   logger,
		sink:     store,
		audience: sharing,
		names:    &nameResolver{users: users, logger: logger},
	}
	go consumer.Run(ctx, natsURL)
	return nil
}
