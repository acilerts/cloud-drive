package main

import (
	"context"
	"errors"
	"log/slog"
	"sync/atomic"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/acilerts/cloud-drive/internal/platform"
)

type CacheConfig struct {
	Addr         string
	Password     string
	HotThreshold int64
	HotWindow    time.Duration
	TTL          time.Duration
	MaxFileBytes int64
}

func cacheConfigFromEnv() (cfg CacheConfig, enabled bool, err error) {
	addr := platform.Default("REDIS_ADDR", "")
	if addr == "" {
		return CacheConfig{}, false, nil
	}
	threshold, err := platform.Int("CACHE_HOT_THRESHOLD", 3)
	if err != nil {
		return CacheConfig{}, false, err
	}
	window, err := platform.Duration("CACHE_HOT_WINDOW", "10m")
	if err != nil {
		return CacheConfig{}, false, err
	}
	ttl, err := platform.Duration("CACHE_TTL", "30m")
	if err != nil {
		return CacheConfig{}, false, err
	}
	maxKB, err := platform.Int("CACHE_MAX_FILE_KB", 5120)
	if err != nil {
		return CacheConfig{}, false, err
	}
	return CacheConfig{
		Addr:         addr,
		Password:     platform.Default("REDIS_PASSWORD", ""),
		HotThreshold: int64(threshold),
		HotWindow:    window,
		TTL:          ttl,
		MaxFileBytes: int64(maxKB) * 1024,
	}, true, nil
}

type ContentCache struct {
	rdb      *redis.Client
	logger   *slog.Logger
	cfg      CacheConfig
	lastWarn atomic.Int64
}

func NewContentCache(cfg CacheConfig, logger *slog.Logger) *ContentCache {
	rdb := redis.NewClient(&redis.Options{
		Addr:         cfg.Addr,
		Password:     cfg.Password,
		DialTimeout:  300 * time.Millisecond,
		ReadTimeout:  500 * time.Millisecond,
		WriteTimeout: 500 * time.Millisecond,
		MaxRetries:   1,
	})
	return &ContentCache{rdb: rdb, logger: logger, cfg: cfg}
}

func (c *ContentCache) Close() error { return c.rdb.Close() }

func (c *ContentCache) warn(msg string, err error) {
	now := time.Now().Unix()
	if prev := c.lastWarn.Load(); now-prev >= 30 && c.lastWarn.CompareAndSwap(prev, now) {
		c.logger.Warn(msg, "error", err)
	}
}

func (c *ContentCache) NoteAccess(ctx context.Context, fileID string) bool {
	key := "hits:" + fileID
	pipe := c.rdb.TxPipeline()
	pipe.SetNX(ctx, key, 0, c.cfg.HotWindow)
	incr := pipe.Incr(ctx, key)
	if _, err := pipe.Exec(ctx); err != nil {
		c.warn("cache unavailable (access counter)", err)
		return false
	}
	return incr.Val() >= c.cfg.HotThreshold
}

func (c *ContentCache) Get(ctx context.Context, objectKey string, wantSize int64) ([]byte, bool) {
	key := "obj:" + objectKey
	data, err := c.rdb.Get(ctx, key).Bytes()
	if errors.Is(err, redis.Nil) {
		return nil, false
	}
	if err != nil {
		c.warn("cache unavailable (read)", err)
		return nil, false
	}
	if int64(len(data)) != wantSize {
		_ = c.rdb.Del(ctx, key).Err()
		c.logger.Warn("cache entry size mismatch, entry dropped")
		return nil, false
	}
	return data, true
}

func (c *ContentCache) Put(ctx context.Context, objectKey string, data []byte) {
	if int64(len(data)) > c.cfg.MaxFileBytes {
		return
	}
	if err := c.rdb.Set(ctx, "obj:"+objectKey, data, c.cfg.TTL).Err(); err != nil {
		c.warn("cache unavailable (write)", err)
	}
}
