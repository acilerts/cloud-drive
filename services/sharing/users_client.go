package main

import (
	"bytes"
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

var ErrUserNotFound = errors.New("user not found")

type UserInfo struct {
	ID        string `json:"id"`
	FirstName string `json:"firstName"`
	LastName  string `json:"lastName"`
	Email     string `json:"email"`
}

func (u UserInfo) DisplayName() string { return strings.TrimSpace(u.FirstName + " " + u.LastName) }

type UsersClient struct {
	baseURL string
	token   string
	http    *resilience.Client
}

func NewUsersClient(baseURL, token string, c *resilience.Client) *UsersClient {
	return &UsersClient{baseURL: strings.TrimRight(baseURL, "/"), token: token, http: c}
}

func (c *UsersClient) do(req *http.Request) (*UserInfo, error) {
	req.Header.Set("X-Internal-Token", c.token)
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("users service: %w", err)
	}
	defer resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusOK:
		var info UserInfo
		if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&info); err != nil {
			return nil, fmt.Errorf("decode user: %w", err)
		}
		if !objectIDPattern.MatchString(info.ID) {
			return nil, errors.New("users service returned an invalid user id")
		}
		return &info, nil
	case http.StatusNotFound:
		return nil, ErrUserNotFound
	default:
		return nil, fmt.Errorf("users service returned HTTP %d", resp.StatusCode)
	}
}

func (c *UsersClient) LookupByEmail(ctx context.Context, email string) (*UserInfo, error) {
	body, err := json.Marshal(map[string]string{"email": email})
	if err != nil {
		return nil, err
	}
	ctx = resilience.Idempotent(ctx)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		c.baseURL+"/internal/users/lookup", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	return c.do(req)
}

func (c *UsersClient) Profile(ctx context.Context, id string) (*UserInfo, error) {
	if !objectIDPattern.MatchString(id) {
		return nil, errors.New("invalid user id")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		c.baseURL+"/internal/users/"+url.PathEscape(id)+"/profile", nil)
	if err != nil {
		return nil, err
	}
	return c.do(req)
}
