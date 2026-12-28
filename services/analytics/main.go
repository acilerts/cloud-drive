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

	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
	"go.mongodb.org/mongo-driver/v2/mongo/readpref"

	"github.com/acilerts/cloud-drive/internal/platform"
)

func main() {
	logger, closeLog, err := platform.NewLogger("analytics")
	if err != nil {
		fmt.Fprintln(os.Stderr, "logger:", err)
		os.Exit(1)
	}
	defer closeLog.Close()

	if err := run(logger); err != nil {
		logger.Error("analytics service stopped", "error", err)
		closeLog.Close()
		os.Exit(1)
	}
}

func run(logger *slog.Logger) error {
	port := platform.Default("ANALYTICS_PORT", "8085")
	mongoURI, err := platform.Required("MONGO_URI")
	if err != nil {
		return err
	}
	natsURL, err := platform.Required("NATS_URL")
	if err != nil {
		return err
	}
	pubPath, err := platform.Required("JWT_PUBLIC_KEY_FILE")
	if err != nil {
		return err
	}
	dbName := platform.Default("ANALYTICS_MONGO_DB", "analytics")
	requestTimeout, err := platform.Duration("REQUEST_TIMEOUT", "30s")
	if err != nil {
		return err
	}
	jwtPub, err := platform.LoadPublicKey(pubPath)
	if err != nil {
		return fmt.Errorf("load jwt public key: %w", err)
	}

	internalToken, err := platform.Required("INTERNAL_API_TOKEN")
	if err != nil {
		return err
	}
	if len(internalToken) < 32 {
		return fmt.Errorf("INTERNAL_API_TOKEN must be at least 32 characters")
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	shutdownTracing, err := platform.InitTracing(ctx, "analytics", logger)
	if err != nil {
		return err
	}
	defer func() {
		c, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = shutdownTracing(c)
	}()

	client, err := mongo.Connect(options.Client().ApplyURI(mongoURI))
	if err != nil {
		return fmt.Errorf("mongo connect: %w", err)
	}
	defer func() {
		c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = client.Disconnect(c)
	}()

	store := NewStore(client.Database(dbName))
	idxCtx, cancelIdx := context.WithTimeout(ctx, 10*time.Second)
	defer cancelIdx()
	if err := store.EnsureIndexes(idxCtx); err != nil {
		return fmt.Errorf("ensure indexes: %w", err)
	}

	app := &Server{store: store, logger: logger, jwtPub: jwtPub, internalToken: internalToken}

	pstore := NewProjStore(client.Database(dbName), store.events)
	if err := pstore.EnsureIndexes(idxCtx); err != nil {
		return fmt.Errorf("ensure projection indexes: %w", err)
	}
	projector := &Projector{logger: logger, src: pstore, model: pstore}
	app.proj, app.pstore = projector, pstore
	go projector.Run(ctx, time.Second)

	consumer := &Consumer{logger: logger, sink: store}
	go consumer.Run(ctx, natsURL)

	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", platform.HealthHandler("analytics", func(ctx context.Context) error {
		return client.Ping(ctx, readpref.Primary())
	}))
	app.Routes(mux)

	srv := &http.Server{
		Addr:              ":" + port,
		Handler:           platform.TraceHandler("users", platform.Recover(logger, platform.Timeout(requestTimeout, logger, mux))),
		ReadHeaderTimeout: 5 * time.Second,
	}

	serverErr := make(chan error, 1)
	go func() {
		logger.Info("analytics service listening", "port", port)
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
