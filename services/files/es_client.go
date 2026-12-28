package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/acilerts/cloud-drive/internal/resilience"
)

type NodeDoc struct {
	ID        string    `json:"id"`
	Kind      string    `json:"kind"`
	OwnerID   string    `json:"ownerId"`
	Name      string    `json:"name"`
	ParentID  string    `json:"parentId,omitempty"`
	Ancestors []string  `json:"ancestors"`
	Version   int       `json:"version,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

type NodeIndex interface {
	Index(ctx context.Context, doc NodeDoc) error
	Get(ctx context.Context, id string) (*NodeDoc, error)
	Rename(ctx context.Context, id, name string, at time.Time) (bool, error)
	SetVersion(ctx context.Context, id string, version int, at time.Time) (bool, error)
	Delete(ctx context.Context, id string) error
	Search(ctx context.Context, userID string, roots []string, text string, size int) ([]NodeDoc, error)
}

const indexDefinition = `{
  "settings": {
    "index": {"max_ngram_diff": 8, "number_of_shards": 1, "number_of_replicas": 0},
    "analysis": {
      "tokenizer": {
        "word_split": {"type": "pattern", "pattern": "[^\\p{L}\\p{N}]+"},
        "ngram_tok": {"type": "ngram", "min_gram": 2, "max_gram": 10, "token_chars": ["letter", "digit"]}
      },
      "analyzer": {
        "name_words": {"type": "custom", "tokenizer": "word_split", "filter": ["lowercase", "asciifolding"]},
        "name_ngram": {"type": "custom", "tokenizer": "ngram_tok", "filter": ["lowercase", "asciifolding"]}
      }
    }
  },
  "mappings": {
    "properties": {
      "id": {"type": "keyword"},
      "kind": {"type": "keyword"},
      "ownerId": {"type": "keyword"},
      "parentId": {"type": "keyword"},
      "ancestors": {"type": "keyword"},
      "version": {"type": "integer"},
      "name": {
        "type": "text", "analyzer": "name_words",
        "fields": {"ngram": {"type": "text", "analyzer": "name_ngram", "search_analyzer": "name_words"}}
      },
      "createdAt": {"type": "date"},
      "updatedAt": {"type": "date"}
    }
  }
}`

type ESClient struct {
	baseURL string
	index   string
	http    *resilience.Client
}

func NewESClient(baseURL, index string, c *resilience.Client) *ESClient {
	return &ESClient{baseURL: strings.TrimRight(baseURL, "/"), index: index, http: c}
}

func snippet(b []byte) string {
	s := strings.TrimSpace(string(b))
	if len(s) > 200 {
		s = strings.ToValidUTF8(s[:200], "") + "…"
	}
	return s
}

func (c *ESClient) docPath(id string) string {
	return "/" + c.index + "/_doc/" + url.PathEscape(id)
}

func (c *ESClient) do(ctx context.Context, method, path string, body any) (int, []byte, error) {
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return 0, nil, err
		}
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(resilience.Idempotent(ctx), method, c.baseURL+path, rdr)
	if err != nil {
		return 0, nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, nil, fmt.Errorf("elasticsearch: %w", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return resp.StatusCode, nil, err
	}
	if resp.StatusCode >= 500 {
		return resp.StatusCode, data, fmt.Errorf("elasticsearch returned HTTP %d: %w", resp.StatusCode, resilience.ErrUnavailable)
	}
	return resp.StatusCode, data, nil
}

func (c *ESClient) EnsureIndex(ctx context.Context) error {
	status, _, err := c.do(ctx, http.MethodHead, "/"+c.index, nil)
	if err != nil {
		return err
	}
	if status == http.StatusOK {
		return nil
	}
	if status != http.StatusNotFound {
		return fmt.Errorf("check index: HTTP %d", status)
	}
	status, data, err := c.do(ctx, http.MethodPut, "/"+c.index, json.RawMessage(indexDefinition))
	if err != nil {
		return err
	}
	if status == http.StatusBadRequest && strings.Contains(string(data), "resource_already_exists_exception") {
		return nil
	}
	if status != http.StatusOK {
		return fmt.Errorf("create index: HTTP %d: %s", status, snippet(data))
	}
	return nil
}

func (c *ESClient) Index(ctx context.Context, doc NodeDoc) error {
	status, data, err := c.do(ctx, http.MethodPut, c.docPath(doc.ID)+"?refresh=true", doc)
	if err != nil {
		return err
	}
	if status != http.StatusOK && status != http.StatusCreated {
		return fmt.Errorf("index document: HTTP %d: %s", status, snippet(data))
	}
	return nil
}

func (c *ESClient) Get(ctx context.Context, id string) (*NodeDoc, error) {
	status, data, err := c.do(ctx, http.MethodGet, c.docPath(id), nil)
	if err != nil {
		return nil, err
	}
	if status == http.StatusNotFound {
		return nil, nil
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("get document: HTTP %d: %s", status, snippet(data))
	}
	var out struct {
		Source NodeDoc `json:"_source"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("decode document: %w", err)
	}
	return &out.Source, nil
}

func (c *ESClient) update(ctx context.Context, id string, fields map[string]any) (bool, error) {
	status, data, err := c.do(ctx, http.MethodPost,
		"/"+c.index+"/_update/"+url.PathEscape(id)+"?refresh=true", map[string]any{"doc": fields})
	if err != nil {
		return false, err
	}
	switch status {
	case http.StatusOK:
		return true, nil
	case http.StatusNotFound:
		return false, nil
	}
	return false, fmt.Errorf("update document: HTTP %d: %s", status, snippet(data))
}

func (c *ESClient) Rename(ctx context.Context, id, name string, at time.Time) (bool, error) {
	return c.update(ctx, id, map[string]any{"name": name, "updatedAt": at.UTC()})
}

func (c *ESClient) SetVersion(ctx context.Context, id string, version int, at time.Time) (bool, error) {
	return c.update(ctx, id, map[string]any{"version": version, "updatedAt": at.UTC()})
}

func (c *ESClient) Delete(ctx context.Context, id string) error {
	status, data, err := c.do(ctx, http.MethodDelete, c.docPath(id)+"?refresh=true", nil)
	if err != nil {
		return err
	}
	if status != http.StatusOK && status != http.StatusNotFound {
		return fmt.Errorf("delete document: HTTP %d: %s", status, snippet(data))
	}
	q := map[string]any{"query": map[string]any{"term": map[string]any{"ancestors": id}}}
	status, data, err = c.do(ctx, http.MethodPost,
		"/"+c.index+"/_delete_by_query?refresh=true&conflicts=proceed", q)
	if err != nil {
		return err
	}
	if status != http.StatusOK && status != http.StatusNotFound {
		return fmt.Errorf("delete descendants: HTTP %d: %s", status, snippet(data))
	}
	return nil
}

func (c *ESClient) Search(ctx context.Context, userID string, roots []string, text string, size int) ([]NodeDoc, error) {
	status, data, err := c.do(ctx, http.MethodPost, "/"+c.index+"/_search", buildSearchQuery(userID, roots, text, size))
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("search: HTTP %d: %s", status, snippet(data))
	}
	var out struct {
		Hits struct {
			Hits []struct {
				Source NodeDoc `json:"_source"`
			} `json:"hits"`
		} `json:"hits"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("decode search response: %w", err)
	}
	docs := make([]NodeDoc, 0, len(out.Hits.Hits))
	for _, h := range out.Hits.Hits {
		docs = append(docs, h.Source)
	}
	return docs, nil
}
