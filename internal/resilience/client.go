package resilience

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"time"

	"github.com/acilerts/cloud-drive/internal/platform"
)

var (
	ErrUnavailable = errors.New("service unavailable")
	ErrCircuitOpen = errors.New("circuit breaker open")
)

type Config struct {
	Name                  string
	RequestTimeout        time.Duration
	DialTimeout           time.Duration
	TLSHandshakeTimeout   time.Duration
	ResponseHeaderTimeout time.Duration
	IdleConnTimeout       time.Duration
	MaxIdleConnsPerHost   int
	FailureThreshold      int
	OpenTimeout           time.Duration
	TLSConfig             *tls.Config
	Logger                *slog.Logger
}

func DefaultConfig(name string) Config {
	return Config{
		Name:                name,
		RequestTimeout:      5 * time.Second,
		DialTimeout:         2 * time.Second,
		TLSHandshakeTimeout: 2 * time.Second,
		IdleConnTimeout:     90 * time.Second,
		MaxIdleConnsPerHost: 10,
		FailureThreshold:    5,
		OpenTimeout:         10 * time.Second,
	}
}

func ConfigFromEnv(name string) (Config, error) {
	cfg := DefaultConfig(name)
	var err error
	if cfg.RequestTimeout, err = platform.Duration("HTTP_REQUEST_TIMEOUT", "5s"); err != nil {
		return Config{}, err
	}
	if cfg.FailureThreshold, err = platform.Int("BREAKER_FAILURE_THRESHOLD", 5); err != nil {
		return Config{}, err
	}
	if cfg.OpenTimeout, err = platform.Duration("BREAKER_OPEN_TIMEOUT", "10s"); err != nil {
		return Config{}, err
	}
	if cfg.TLSConfig, err = platform.ClientTLSFromEnv(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

type Client struct {
	cfg     Config
	http    *http.Client
	breaker *breaker
}

func New(cfg Config) *Client {
	def := DefaultConfig(cfg.Name)
	if cfg.Name == "" {
		cfg.Name = "upstream"
	}
	if cfg.RequestTimeout <= 0 {
		cfg.RequestTimeout = def.RequestTimeout
	}
	if cfg.DialTimeout <= 0 {
		cfg.DialTimeout = def.DialTimeout
	}
	if cfg.TLSHandshakeTimeout <= 0 {
		cfg.TLSHandshakeTimeout = def.TLSHandshakeTimeout
	}
	if cfg.ResponseHeaderTimeout <= 0 {
		cfg.ResponseHeaderTimeout = cfg.RequestTimeout
	}
	if cfg.IdleConnTimeout <= 0 {
		cfg.IdleConnTimeout = def.IdleConnTimeout
	}
	if cfg.MaxIdleConnsPerHost <= 0 {
		cfg.MaxIdleConnsPerHost = def.MaxIdleConnsPerHost
	}
	if cfg.FailureThreshold <= 0 {
		cfg.FailureThreshold = def.FailureThreshold
	}
	if cfg.OpenTimeout <= 0 {
		cfg.OpenTimeout = def.OpenTimeout
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}

	transport := &http.Transport{
		DialContext:           (&net.Dialer{Timeout: cfg.DialTimeout, KeepAlive: 30 * time.Second}).DialContext,
		TLSClientConfig:       cfg.TLSConfig,
		TLSHandshakeTimeout:   cfg.TLSHandshakeTimeout,
		ResponseHeaderTimeout: cfg.ResponseHeaderTimeout,
		IdleConnTimeout:       cfg.IdleConnTimeout,
		MaxIdleConnsPerHost:   cfg.MaxIdleConnsPerHost,
		ForceAttemptHTTP2:     cfg.TLSConfig != nil,
	}

	logger, name := cfg.Logger, cfg.Name
	return &Client{
		cfg: cfg,
		http: &http.Client{
			Transport:     transport,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		breaker: newBreaker(cfg.FailureThreshold, cfg.OpenTimeout, func(from, to string) {
			logger.Warn("circuit breaker state changed", "service", name, "from", from, "to", to)
		}),
	}
}

func (c *Client) Do(req *http.Request) (*http.Response, error) {
	probe, err := c.breaker.allow()
	if err != nil {
		return nil, fmt.Errorf("%w (%s): %w", ErrUnavailable, c.cfg.Name, err)
	}

	parent := req.Context()
	ctx, cancel := context.WithTimeout(parent, c.cfg.RequestTimeout)
	resp, err := c.http.Do(req.WithContext(ctx))
	if err != nil {
		cancel()
		if parent.Err() != nil {
			c.breaker.record(outcomeIgnored, probe)
			return nil, err
		}
		c.breaker.record(outcomeFailure, probe)
		return nil, fmt.Errorf("%w (%s): %w", ErrUnavailable, c.cfg.Name, err)
	}

	if resp.StatusCode >= 500 {
		c.breaker.record(outcomeFailure, probe)
	} else {
		c.breaker.record(outcomeSuccess, probe)
	}
	resp.Body = &cancelBody{ReadCloser: resp.Body, cancel: cancel}
	return resp, nil
}

type cancelBody struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (b *cancelBody) Close() error {
	err := b.ReadCloser.Close()
	b.cancel()
	return err
}
