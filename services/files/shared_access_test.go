package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/acilerts/cloud-drive/internal/resilience"
)

const (
	idRequester = "aaaaaaaaaaaaaaaaaaaaaaaa"
	idOwner     = "bbbbbbbbbbbbbbbbbbbbbbbb"
	idFile      = "cccccccccccccccccccccccc"
)

type fakeChecker struct {
	res AccessResult
	err error
}

func (f fakeChecker) Access(context.Context, string, string) (AccessResult, error) {
	return f.res, f.err
}

func oid(t *testing.T, s string) bson.ObjectID {
	t.Helper()
	id, err := bson.ObjectIDFromHex(s)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestResolveSharedOwner(t *testing.T) {
	requester, file := oid(t, idRequester), oid(t, idFile)
	boom := errors.New("boom")
	tests := []struct {
		name    string
		checker AccessChecker
		wantErr error
	}{
		{"podeljeno", fakeChecker{res: AccessResult{Allowed: true, Found: true, OwnerID: idOwner}}, nil},
		{"nije podeljeno", fakeChecker{res: AccessResult{Allowed: false, Found: true, OwnerID: idOwner}}, errNoAccess},
		{"nepoznat vlasnik", fakeChecker{res: AccessResult{Allowed: true, Found: true}}, errNoAccess},
		{"ja sam vlasnik", fakeChecker{res: AccessResult{Allowed: true, Found: true, OwnerID: idRequester}}, errNoAccess},
		{"Sharing nije konfigurisan", nil, errNoAccess},
		{"greška se prosleđuje", fakeChecker{err: boom}, boom},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h := &Handler{sharing: tc.checker}
			owner, err := h.resolveSharedOwner(context.Background(), requester, file)
			if tc.wantErr == nil {
				if err != nil || owner != oid(t, idOwner) {
					t.Fatalf("owner=%v err=%v", owner, err)
				}
				return
			}
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("err=%v, očekivano %v", err, tc.wantErr)
			}
		})
	}

	h := &Handler{sharing: fakeChecker{res: AccessResult{Allowed: true, OwnerID: "nije-id"}}}
	if _, err := h.resolveSharedOwner(context.Background(), requester, file); err == nil || errors.Is(err, errNoAccess) {
		t.Fatalf("neispravan ID vlasnika mora biti greška, a ne 'nema pristupa': %v", err)
	}
}

func testSharingClient(url string) *SharingClient {
	c := resilience.New(resilience.Config{
		Name: "sharing", RequestTimeout: 500 * time.Millisecond, MaxAttempts: 1, FailureThreshold: 100,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	return NewSharingClient(url, "tajna", c)
}

func TestSharingClientAccess(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/internal/access" || r.Header.Get("X-Internal-Token") != "tajna" ||
			r.URL.Query().Get("userId") != idRequester || r.URL.Query().Get("resourceId") != idFile {
			http.Error(w, "bad", http.StatusBadRequest)
			return
		}
		_, _ = io.WriteString(w, `{"allowed":true,"found":true,"ownerId":"`+idOwner+`"}`)
	}))
	defer srv.Close()

	res, err := testSharingClient(srv.URL).Access(context.Background(), idRequester, idFile)
	if err != nil || !res.Allowed || !res.Found || res.OwnerID != idOwner {
		t.Fatalf("res=%+v err=%v", res, err)
	}
}

func TestSharingClientUnavailable(t *testing.T) {
	down := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	url := down.URL
	down.Close()
	if _, err := testSharingClient(url).Access(context.Background(), idRequester, idFile); !errors.Is(err, resilience.ErrUnavailable) {
		t.Fatalf("ugašen servis mora dati ErrUnavailable, dobijeno %v", err)
	}

	broken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer broken.Close()
	if _, err := testSharingClient(broken.URL).Access(context.Background(), idRequester, idFile); !errors.Is(err, resilience.ErrUnavailable) {
		t.Fatalf("HTTP 500 mora dati ErrUnavailable, dobijeno %v", err)
	}
}

func TestEmitWithoutPublisherIsSafe(t *testing.T) {
	h := &Handler{}
	ctx := context.Background()
	h.emitDownloaded(ctx, idFile, idRequester, idOwner)
	h.emitRenamed(ctx, idFile, idOwner, "novo.txt")
	h.emitNodeCreated(ctx, idFile, "file", idOwner, nil, "a.txt", 1, "text/plain")
}
