package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/acilerts/cloud-drive/internal/resilience"
)

var ErrResourceUnknown = errors.New("resource unknown to sharing service")

type peer struct {
	baseURL string
	token   string
	http    *resilience.Client
}

func newPeer(baseURL, token string, c *resilience.Client) *peer {
	return &peer{baseURL: strings.TrimRight(baseURL, "/"), token: token, http: c}
}

func (p *peer) getJSON(ctx context.Context, path string, dst any) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.baseURL+path, nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("X-Internal-Token", p.token)

	resp, err := p.http.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return resp.StatusCode, nil
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(dst); err != nil {
		return resp.StatusCode, fmt.Errorf("decode response: %w", err)
	}
	return resp.StatusCode, nil
}

type SharingClient struct{ p *peer }

func (c *SharingClient) Audience(ctx context.Context, resourceID string) (string, []string, error) {
	var out struct {
		OwnerID string   `json:"ownerId"`
		UserIDs []string `json:"userIds"`
	}
	status, err := c.p.getJSON(ctx, "/internal/resources/"+url.PathEscape(resourceID)+"/audience", &out)
	if err != nil {
		return "", nil, err
	}
	switch status {
	case http.StatusOK:
		return out.OwnerID, out.UserIDs, nil
	case http.StatusNotFound:
		return "", nil, ErrResourceUnknown
	default:
		return "", nil, fmt.Errorf("sharing service returned HTTP %d", status)
	}
}

type UsersClient struct{ p *peer }

func (c *UsersClient) DisplayName(ctx context.Context, userID string) (string, error) {
	var out struct {
		FirstName string `json:"firstName"`
		LastName  string `json:"lastName"`
	}
	status, err := c.p.getJSON(ctx, "/internal/users/"+url.PathEscape(userID)+"/profile", &out)
	if err != nil {
		return "", err
	}
	switch status {
	case http.StatusOK:
		return strings.TrimSpace(out.FirstName + " " + out.LastName), nil
	case http.StatusNotFound:
		return "", ErrResourceUnknown
	default:
		return "", fmt.Errorf("users service returned HTTP %d", status)
	}
}
