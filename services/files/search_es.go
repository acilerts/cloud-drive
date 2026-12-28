package main

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/acilerts/cloud-drive/internal/events"
	"github.com/acilerts/cloud-drive/internal/platform"
	"github.com/acilerts/cloud-drive/internal/resilience"
)

func (handler *Handler) sharedRoots(ctx context.Context, userID string) ([]string, bool) {
	lister, ok := handler.sharing.(RootsLister)
	if !ok {
		return nil, false
	}
	ids, err := lister.SharedRoots(ctx, userID)
	if err != nil {
		return nil, false
	}
	return ids, true
}

func (handler *Handler) searchIndexed(ctx context.Context, userID bson.ObjectID, query string) (map[string]any, bool) {
	if handler.index == nil {
		return nil, false
	}
	roots, sharedOK := handler.sharedRoots(ctx, userID.Hex())
	docs, err := handler.index.Search(ctx, userID.Hex(), roots, query, 100)
	if err != nil {
		return nil, false
	}
	folders, files, shared := splitHits(userID.Hex(), docs)
	return map[string]any{
		"folders": folders, "files": files, "shared": shared,
		"sharedAvailable": sharedOK, "engine": "elasticsearch",
	}, true
}

func (handler *Handler) search(w http.ResponseWriter, r *http.Request) {
	userID, err := handler.authenticate(r)
	if err != nil {
		platform.WriteError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	query := strings.TrimSpace(r.URL.Query().Get("q"))
	if query == "" || utf8.RuneCountInString(query) > maxSearchQueryLen {
		platform.WriteError(w, http.StatusBadRequest, "invalid search query")
		return
	}
	if out, ok := handler.searchIndexed(r.Context(), userID, query); ok {
		platform.WriteJSON(w, http.StatusOK, out)
		return
	}
	handler.searchMongo(w, r)
}

func setupSearch(ctx context.Context, logger *slog.Logger, handler *Handler) error {
	esURL := platform.Default("ELASTICSEARCH_URL", "")
	if esURL == "" {
		logger.Info("elasticsearch disabled (ELASTICSEARCH_URL not set), using mongo search")
		return nil
	}
	natsURL, err := platform.Required("NATS_URL")
	if err != nil {
		return err
	}
	cfg, err := resilience.ConfigFromEnv("elasticsearch")
	if err != nil {
		return err
	}
	cfg.Logger = logger
	client := NewESClient(esURL, platform.Default("ES_INDEX", "cloud-drive-nodes"), resilience.New(cfg))
	handler.index = client
	go runIndexer(ctx, logger, client, natsURL)
	return nil
}

func runIndexer(ctx context.Context, logger *slog.Logger, client *ESClient, natsURL string) {
	x := &Indexer{logger: logger, idx: client}
	subjects := []string{events.SubjNodeCreated, events.SubjNodeRenamed,
		events.SubjVersionUploaded, events.SubjNodeDeleted}
	for ctx.Err() == nil {
		ictx, cancel := context.WithTimeout(ctx, 10*time.Second)
		err := client.EnsureIndex(ictx)
		cancel()
		if err == nil {
			var bus *events.Bus
			if bus, err = events.Connect(ctx, natsURL, "files-indexer", logger); err == nil {
				var stop func()
				if stop, err = bus.Subscribe(ctx, "files-indexer", subjects, x.Handle); err == nil {
					logger.Info("search indexer running")
					<-ctx.Done()
					stop()
					bus.Close()
					return
				}
				bus.Close()
			}
		}
		logger.Warn("search indexer not ready, retrying", "error", err)
		select {
		case <-ctx.Done():
			return
		case <-time.After(5 * time.Second):
		}
	}
}
