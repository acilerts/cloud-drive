package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/acilerts/cloud-drive/internal/platform"
	"github.com/acilerts/cloud-drive/internal/resilience"
)

func main() {
	logger, closeLog, err := platform.NewLogger("sharing")
	if err != nil {
		fmt.Fprintln(os.Stderr, "logger:", err)
		os.Exit(1)
	}
	defer closeLog.Close()

	if err := run(logger); err != nil {
		logger.Error("sharing service stopped", "error", err)
		closeLog.Close()
		os.Exit(1)
	}
}

func run(logger *slog.Logger) error {
	port := platform.Default("SHARING_PORT", "8083")
	neo4jURI, err := platform.Required("NEO4J_URI")
	if err != nil {
		return err
	}
	neo4jPassword, err := platform.Required("NEO4J_PASSWORD")
	if err != nil {
		return err
	}
	natsURL, err := platform.Required("NATS_URL")
	if err != nil {
		return err
	}
	usersURL, err := platform.Required("USERS_SERVICE_URL")
	if err != nil {
		return err
	}
	pubPath, err := platform.Required("JWT_PUBLIC_KEY_FILE")
	if err != nil {
		return err
	}
	internalToken, err := platform.Required("INTERNAL_API_TOKEN")
	if err != nil {
		return err
	}
	if len(internalToken) < 32 {
		return fmt.Errorf("INTERNAL_API_TOKEN must be at least 32 characters")
	}
	neo4jUser := platform.Default("NEO4J_USER", "neo4j")
	neo4jDB := platform.Default("NEO4J_DATABASE", "neo4j")
	requestTimeout, err := platform.Duration("REQUEST_TIMEOUT", "30s")
	if err != nil {
		return err
	}

	jwtPub, err := platform.LoadPublicKey(pubPath)
	if err != nil {
		return fmt.Errorf("load jwt public key: %w", err)
	}
	rcfg, err := resilience.ConfigFromEnv("users")
	if err != nil {
		return err
	}
	rcfg.Logger = logger

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	shutdownTracing, err := platform.InitTracing(ctx, "sharing", logger)
	if err != nil {
		return err
	}
	defer func() {
		c, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = shutdownTracing(c)
	}()

	store, err := OpenStore(ctx, logger, neo4jURI, neo4jUser, neo4jPassword, neo4jDB)
	if err != nil {
		return err
	}
	defer store.Close(context.Background())

	app := &Server{
		store:         store,
		users:         NewUsersClient(usersURL, internalToken, resilience.New(rcfg)),
		logger:        logger,
		jwtPub:        jwtPub,
		internalToken: internalToken,
	}
	go app.RunBus(ctx, natsURL)

	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", platform.HealthHandler("sharing", store.Ping))
	app.Routes(mux)

	srv := &http.Server{
		Addr:              ":" + port,
		Handler:           platform.TraceHandler("users", platform.Recover(logger, platform.Timeout(requestTimeout, logger, mux))),
		ReadHeaderTimeout: 5 * time.Second,
	}

	serverErr := make(chan error, 1)
	go func() {
		logger.Info("sharing service listening", "port", port)
		serverErr <- platform.ListenAndServe(srv)
	}()

	select {
	case err := <-serverErr:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	case <-ctx.Done():
		logger.Info("shutting down")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return srv.Shutdown(shutdownCtx)
	}
	return nil
}
