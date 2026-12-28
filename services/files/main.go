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
	logger, closeLog, err := platform.NewLogger("files")
	if err != nil {
		fmt.Fprintln(os.Stderr, "logger:", err)
		os.Exit(1)
	}
	defer closeLog.Close()

	if err := run(logger); err != nil {
		logger.Error("files service stopped", "error", err)
		closeLog.Close()
		os.Exit(1)
	}
}

func run(logger *slog.Logger) error {
	port, err := platform.Required("FILES_PORT")
	if err != nil {
		return err
	}

	mongoURI, err := platform.Required("MONGO_URI")
	if err != nil {
		return err
	}

	publicKeyPath, err := platform.Required("JWT_PUBLIC_KEY_FILE")
	if err != nil {
		return err
	}

	dbName := platform.Default("FILES_MONGO_DB", "files")

	publicKey, err := platform.LoadPublicKey(publicKeyPath)
	if err != nil {
		return fmt.Errorf("load jwt public key: %w", err)
	}

	ctx, stop := signal.NotifyContext(
		context.Background(),
		os.Interrupt,
		syscall.SIGTERM,
	)
	defer stop()

	shutdownTracing, err := platform.InitTracing(ctx, "files", logger)
	if err != nil {
		return err
	}
	defer func() {
		c, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = shutdownTracing(c)
	}()

	minioEndpoint, err := platform.Required("MINIO_ENDPOINT")
	if err != nil {
		return err
	}

	minioAccessKey, err := platform.Required("MINIO_ACCESS_KEY")
	if err != nil {
		return err
	}

	minioSecretKey, err := platform.Required("MINIO_SECRET_KEY")
	if err != nil {
		return err
	}

	minioBucket := platform.Default("MINIO_BUCKET", "cloud-drive")

	usersServiceURL, err := platform.Required("USERS_SERVICE_URL")
	if err != nil {
		return err
	}

	internalAPIToken, err := platform.Required("INTERNAL_API_TOKEN")
	if err != nil {
		return err
	}

	objectStore, err := NewObjectStore(
		ctx,
		minioEndpoint,
		minioAccessKey,
		minioSecretKey,
		minioBucket,
	)
	if err != nil {
		return fmt.Errorf("initialize object storage: %w", err)
	}

	client, err := mongo.Connect(
		options.Client().ApplyURI(mongoURI),
	)
	if err != nil {
		return fmt.Errorf("mongo connect: %w", err)
	}

	defer func() {
		disconnectCtx, cancel := context.WithTimeout(
			context.Background(),
			5*time.Second,
		)
		defer cancel()

		_ = client.Disconnect(disconnectCtx)
	}()

	pingCtx, cancelPing := context.WithTimeout(ctx, 5*time.Second)
	defer cancelPing()

	if err := client.Ping(pingCtx, readpref.Primary()); err != nil {
		return fmt.Errorf("mongo ping: %w", err)
	}

	repository := NewRepository(client.Database(dbName))

	indexCtx, cancelIndex := context.WithTimeout(ctx, 10*time.Second)
	defer cancelIndex()

	if err := repository.EnsureIndexes(indexCtx); err != nil {
		return fmt.Errorf("ensure indexes: %w", err)
	}

	quotaClient := NewQuotaClient(usersServiceURL, internalAPIToken)

	service := NewServiceWithDependencies(repository, objectStore, quotaClient)
	handler := NewHandler(service, publicKey)
	if err := setupIntegrations(ctx, logger, handler, internalAPIToken); err != nil {
		return err
	}

	if err := setupCache(ctx, logger, handler); err != nil {
		return err
	}

	if err := setupSearch(ctx, logger, handler); err != nil {
		return err
	}

	mux := http.NewServeMux()

	mux.HandleFunc(
		"GET /health",
		platform.HealthHandler("files", func(ctx context.Context) error {
			return client.Ping(ctx, readpref.Primary())
		}),
	)

	handler.Routes(mux)

	requestTimeout, err := platform.Duration("REQUEST_TIMEOUT", "5m")
	if err != nil {
		return err
	}

	server := &http.Server{
		Addr:              ":" + port,
		Handler:           platform.TraceHandler("files", platform.LogOutcomes(logger, publicKey, platform.Recover(logger, platform.Timeout(requestTimeout, logger, mux)))),
		ReadHeaderTimeout: 5 * time.Second,
	}

	serverError := make(chan error, 1)

	go func() {
		logger.Info("files service listening", "port", port)
		serverError <- platform.ListenAndServe(server)
	}()

	select {
	case err := <-serverError:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}

	case <-ctx.Done():
		logger.Info("shutting down files service")
	}

	shutdownCtx, cancelShutdown := context.WithTimeout(
		context.Background(),
		5*time.Second,
	)
	defer cancelShutdown()

	if err := server.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("shutdown files server: %w", err)
	}

	return nil
}
