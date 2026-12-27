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

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/acilerts/cloud-drive/internal/resilience"
)

var errNoAccess = errors.New("no access to resource")

type AccessResult struct {
	Allowed bool
	Found   bool
	OwnerID string
}

type AccessChecker interface {
	Access(ctx context.Context, userID, resourceID string) (AccessResult, error)
}

type SharingClient struct {
	baseURL string
	token   string
	http    *resilience.Client
}

func NewSharingClient(baseURL, token string, c *resilience.Client) *SharingClient {
	return &SharingClient{baseURL: strings.TrimRight(baseURL, "/"), token: token, http: c}
}

func (c *SharingClient) Access(ctx context.Context, userID, resourceID string) (AccessResult, error) {
	q := url.Values{"userId": {userID}, "resourceId": {resourceID}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		c.baseURL+"/internal/access?"+q.Encode(), nil)
	if err != nil {
		return AccessResult{}, err
	}
	req.Header.Set("X-Internal-Token", c.token)

	resp, err := c.http.Do(req)
	if err != nil {
		return AccessResult{}, fmt.Errorf("check access: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 500 {
		return AccessResult{}, fmt.Errorf("sharing service returned HTTP %d: %w",
			resp.StatusCode, resilience.ErrUnavailable)
	}
	if resp.StatusCode != http.StatusOK {
		return AccessResult{}, fmt.Errorf("sharing service returned HTTP %d", resp.StatusCode)
	}
	var out struct {
		Allowed bool   `json:"allowed"`
		Found   bool   `json:"found"`
		OwnerID string `json:"ownerId"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&out); err != nil {
		return AccessResult{}, fmt.Errorf("decode access response: %w", err)
	}
	return AccessResult{Allowed: out.Allowed, Found: out.Found, OwnerID: out.OwnerID}, nil
}

func (handler *Handler) resolveSharedOwner(ctx context.Context, requester, fileID bson.ObjectID) (bson.ObjectID, error) {
	if handler.sharing == nil {
		return bson.ObjectID{}, errNoAccess
	}
	res, err := handler.sharing.Access(ctx, requester.Hex(), fileID.Hex())
	if err != nil {
		return bson.ObjectID{}, err
	}
	if !res.Allowed || res.OwnerID == "" {
		return bson.ObjectID{}, errNoAccess
	}
	owner, err := bson.ObjectIDFromHex(res.OwnerID)
	if err != nil {
		return bson.ObjectID{}, fmt.Errorf("sharing service returned an invalid owner id")
	}
	if owner == requester {
		return bson.ObjectID{}, errNoAccess
	}
	return owner, nil
}
