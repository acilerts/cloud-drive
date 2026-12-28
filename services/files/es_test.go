package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/acilerts/cloud-drive/internal/resilience"
)

func testESClient(url string) *ESClient {
	c := resilience.New(resilience.Config{
		Name: "elasticsearch", RequestTimeout: 500 * time.Millisecond, MaxAttempts: 1, FailureThreshold: 100,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	return NewESClient(url, "idx", c)
}

func TestBuildSearchQuery(t *testing.T) {
	raw, err := json.Marshal(buildSearchQuery("u1", []string{"r1", "r2"}, "izvestja", 50))
	if err != nil {
		t.Fatal(err)
	}
	s := string(raw)
	for _, want := range []string{
		`"ownerId":"u1"`, `"id":["r1","r2"]`, `"ancestors":["r1","r2"]`,
		`"fuzziness":"AUTO"`, `"name.ngram"`, `"query":"izvestja"`, `"size":50`,
	} {
		if !strings.Contains(s, want) {
			t.Errorf("upit ne sadrži %s: %s", want, s)
		}
	}
	if strings.Contains(s, "query_string") {
		t.Fatal("tekst korisnika ne sme ići u query_string")
	}

	raw, _ = json.Marshal(buildSearchQuery("u1", nil, "x", 10))
	if strings.Contains(string(raw), "ancestors") || strings.Contains(string(raw), `"terms"`) {
		t.Fatalf("bez korena ne sme biti terms uslova: %s", raw)
	}
}

func TestSplitHits(t *testing.T) {
	me, other := "aaaaaaaaaaaaaaaaaaaaaaaa", "bbbbbbbbbbbbbbbbbbbbbbbb"
	docs := []NodeDoc{
		{ID: "111111111111111111111111", Kind: "folder", OwnerID: me, Name: "Moj folder"},
		{ID: "222222222222222222222222", Kind: "file", OwnerID: me, Name: "moj.txt", ParentID: "111111111111111111111111", Version: 3},
		{ID: "333333333333333333333333", Kind: "file", OwnerID: other, Name: "tudji.txt"},
		{ID: "nije-id", Kind: "file", OwnerID: me, Name: "lose.txt"},
	}
	folders, files, shared := splitHits(me, docs)
	if len(folders) != 1 || len(files) != 1 || len(shared) != 1 {
		t.Fatalf("folders=%d files=%d shared=%d", len(folders), len(files), len(shared))
	}
	if files[0].CurrentVersion != 3 || files[0].ParentID == nil || shared[0].OwnerID != other {
		t.Fatalf("files=%+v shared=%+v", files, shared)
	}
}

func TestESClientRequests(t *testing.T) {
	type call struct{ method, path, query, body string }
	var calls []call
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		calls = append(calls, call{r.Method, r.URL.Path, r.URL.RawQuery, string(b)})
		switch {
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/missing"):
			w.WriteHeader(http.StatusNotFound)
		case r.Method == http.MethodGet:
			_, _ = io.WriteString(w, `{"_source":{"id":"p1","kind":"folder","ownerId":"o1","name":"Roditelj","ancestors":["a0"]}}`)
		case strings.HasSuffix(r.URL.Path, "/_search"):
			_, _ = io.WriteString(w, `{"hits":{"hits":[{"_source":{"id":"x1","kind":"file","ownerId":"o1","name":"a.txt","ancestors":[]}}]}}`)
		case strings.Contains(r.URL.Path, "/_update/gone"):
			w.WriteHeader(http.StatusNotFound)
		default:
			_, _ = io.WriteString(w, `{}`)
		}
	}))
	defer srv.Close()
	c := testESClient(srv.URL)
	ctx := context.Background()

	if err := c.Index(ctx, NodeDoc{ID: "n1", Kind: "file", OwnerID: "o1", Name: "a.txt", Ancestors: []string{}}); err != nil {
		t.Fatal(err)
	}
	if got := calls[0]; got.method != http.MethodPut || got.path != "/idx/_doc/n1" || got.query != "refresh=true" ||
		!strings.Contains(got.body, `"ownerId":"o1"`) {
		t.Fatalf("index: %+v", got)
	}

	doc, err := c.Get(ctx, "p1")
	if err != nil || doc == nil || doc.Name != "Roditelj" || len(doc.Ancestors) != 1 {
		t.Fatalf("doc=%+v err=%v", doc, err)
	}
	if doc, err := c.Get(ctx, "missing"); err != nil || doc != nil {
		t.Fatalf("nepostojeći dokument: doc=%+v err=%v", doc, err)
	}

	if ok, err := c.Rename(ctx, "n1", "novo.txt", time.Now()); err != nil || !ok {
		t.Fatalf("rename: ok=%v err=%v", ok, err)
	}
	if ok, err := c.Rename(ctx, "gone", "x", time.Now()); err != nil || ok {
		t.Fatalf("rename nepostojećeg: ok=%v err=%v", ok, err)
	}

	calls = nil
	if err := c.Delete(ctx, "n1"); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 2 || calls[0].method != http.MethodDelete ||
		calls[1].path != "/idx/_delete_by_query" || !strings.Contains(calls[1].body, `"ancestors":"n1"`) {
		t.Fatalf("brisanje čvora i potomaka: %+v", calls)
	}

	docs, err := c.Search(ctx, "o1", []string{"r1"}, "a", 10)
	if err != nil || len(docs) != 1 || docs[0].ID != "x1" {
		t.Fatalf("docs=%+v err=%v", docs, err)
	}
}

func TestESClientUnavailable(t *testing.T) {
	down := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	url := down.URL
	down.Close()
	if _, err := testESClient(url).Search(context.Background(), "u", nil, "a", 10); !errors.Is(err, resilience.ErrUnavailable) {
		t.Fatalf("ugašen servis mora dati ErrUnavailable, dobijeno %v", err)
	}

	broken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer broken.Close()
	if err := testESClient(broken.URL).Index(context.Background(), NodeDoc{ID: "n"}); !errors.Is(err, resilience.ErrUnavailable) {
		t.Fatalf("HTTP 503 mora dati ErrUnavailable, dobijeno %v", err)
	}
}

func TestSearchIndexedFallsBackWhenIndexFails(t *testing.T) {
	h := &Handler{index: failingIndex{}}
	if out, ok := h.searchIndexed(context.Background(), oid(t, idRequester), "a"); ok || out != nil {
		t.Fatal("kad ES ne radi, mora se preći na Mongo pretragu")
	}
	if out, ok := (&Handler{}).searchIndexed(context.Background(), oid(t, idRequester), "a"); ok || out != nil {
		t.Fatal("bez ES-a mora se preći na Mongo pretragu")
	}
}

type failingIndex struct{ NodeIndex }

func (failingIndex) Search(context.Context, string, []string, string, int) ([]NodeDoc, error) {
	return nil, resilience.ErrUnavailable
}
