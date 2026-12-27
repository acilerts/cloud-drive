package main

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/acilerts/cloud-drive/internal/resilience"
)

type fakeSearcher struct {
	fakeChecker
	hits []SharedHit
	err  error
}

func (f fakeSearcher) SearchShared(context.Context, string, string) ([]SharedHit, error) {
	return f.hits, f.err
}

func TestListSharedFolderWithoutAccess(t *testing.T) {
	requester, folder := oid(t, idRequester), oid(t, idFile)

	h := &Handler{sharing: fakeChecker{res: AccessResult{Allowed: false, Found: true, OwnerID: idOwner}}}
	if _, err := h.listSharedFolder(context.Background(), requester, folder); !errors.Is(err, ErrParentNotFound) {
		t.Fatalf("bez pristupa očekivano ErrParentNotFound, dobijeno %v", err)
	}

	h = &Handler{}
	if _, err := h.listSharedFolder(context.Background(), requester, folder); !errors.Is(err, ErrParentNotFound) {
		t.Fatalf("bez Sharing-a očekivano ErrParentNotFound, dobijeno %v", err)
	}

	h = &Handler{sharing: fakeChecker{err: fmt.Errorf("x: %w", resilience.ErrUnavailable)}}
	if _, err := h.listSharedFolder(context.Background(), requester, folder); !errors.Is(err, resilience.ErrUnavailable) {
		t.Fatalf("pad Sharing-a mora da se prosledi kao ErrUnavailable (503), dobijeno %v", err)
	}
}

func TestSearchShared(t *testing.T) {
	requester := oid(t, idRequester)
	ctx := context.Background()

	h := &Handler{sharing: fakeSearcher{hits: []SharedHit{{ID: idFile, Name: "a.txt", Kind: "file", OwnerID: idOwner}}}}
	hits, ok := h.searchShared(ctx, requester, "a")
	if !ok || len(hits) != 1 || hits[0].Name != "a.txt" {
		t.Fatalf("hits=%+v ok=%v", hits, ok)
	}

	h = &Handler{sharing: fakeSearcher{err: resilience.ErrUnavailable}}
	hits, ok = h.searchShared(ctx, requester, "a")
	if ok || hits == nil || len(hits) != 0 {
		t.Fatalf("pad Sharing-a: očekivan prazan spisak i false, dobijeno %+v %v", hits, ok)
	}

	for _, h := range []*Handler{{sharing: fakeChecker{}}, {}} {
		if hits, ok := h.searchShared(ctx, requester, "a"); ok || hits == nil {
			t.Fatalf("bez podrške za pretragu: očekivan prazan spisak i false, dobijeno %+v %v", hits, ok)
		}
	}
}
