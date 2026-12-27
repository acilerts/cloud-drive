package main

import (
	"context"
	"log/slog"
)

func setupCache(ctx context.Context, logger *slog.Logger, handler *Handler) error {
	cfg, enabled, err := cacheConfigFromEnv()
	if err != nil {
		return err
	}
	if !enabled {
		logger.Info("content cache disabled (REDIS_ADDR not set)")
		return nil
	}
	cache := NewContentCache(cfg, logger)
	handler.cache = cache
	go func() {
		<-ctx.Done()
		_ = cache.Close()
	}()
	logger.Info("content cache enabled", "hotThreshold", cfg.HotThreshold,
		"window", cfg.HotWindow.String(), "ttl", cfg.TTL.String(), "maxFileBytes", cfg.MaxFileBytes)
	return nil
}
