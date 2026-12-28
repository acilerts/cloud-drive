package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"

	"github.com/acilerts/cloud-drive/internal/resilience"
)

type RootsLister interface {
	SharedRoots(ctx context.Context, userID string) ([]string, error)
}

func (c *SharingClient) SharedRoots(ctx context.Context, userID string) ([]string, error) {
	q := url.Values{"userId": {userID}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/internal/shared-roots?"+q.Encode(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-Internal-Token", c.token)
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("shared roots: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 500 {
		return nil, fmt.Errorf("sharing service returned HTTP %d: %w", resp.StatusCode, resilience.ErrUnavailable)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("sharing service returned HTTP %d", resp.StatusCode)
	}
	var out struct {
		IDs []string `json:"ids"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out); err != nil {
		return nil, fmt.Errorf("decode shared roots: %w", err)
	}
	return out.IDs, nil
}
