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

type ShareEntry struct {
	ShareID      string `json:"shareId"`
	GranteeType  string `json:"granteeType"`
	GranteeID    string `json:"granteeId"`
	GranteeLabel string `json:"granteeLabel"`
	At           string `json:"at"`
}

type ShareLister interface {
	SharesOf(ctx context.Context, ownerID, resourceID string) ([]ShareEntry, error)
}

func (c *SharingClient) SharesOf(ctx context.Context, ownerID, resourceID string) ([]ShareEntry, error) {
	q := url.Values{"ownerId": {ownerID}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		c.baseURL+"/internal/resources/"+url.PathEscape(resourceID)+"/shares?"+q.Encode(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-Internal-Token", c.token)
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("list shares: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 500 {
		return nil, fmt.Errorf("sharing service returned HTTP %d: %w", resp.StatusCode, resilience.ErrUnavailable)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("sharing service returned HTTP %d", resp.StatusCode)
	}
	var out struct {
		Shares []ShareEntry `json:"shares"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out); err != nil {
		return nil, fmt.Errorf("decode shares response: %w", err)
	}
	return out.Shares, nil
}
