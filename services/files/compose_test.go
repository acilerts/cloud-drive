package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/acilerts/cloud-drive/internal/resilience"
)

func TestComposeDetails(t *testing.T) {
	now := time.Now().UTC()
	file := &File{ID: oid(t, idFile), OwnerID: oid(t, idOwner), Name: "a.txt",
		CurrentVersion: 2, CreatedAt: now, UpdatedAt: now}
	version := &FileVersion{VersionNumber: 2, SizeBytes: 12, ContentType: "text/plain",
		ObjectKey: "tajni/kljuc", CreatedAt: now}
	shares := []ShareEntry{{ShareID: "s1", GranteeType: "group", GranteeID: "g1", GranteeLabel: "Tim"}}

	owner := composeDetails(file, version, true, shares, true)
	if owner.Sharing == nil || !owner.Sharing.Available || len(owner.Sharing.SharedWith) != 1 ||
		owner.File.Name != "a.txt" || owner.Version.Number != 2 || !owner.IsOwner {
		t.Fatalf("vlasnik: %+v", owner)
	}
	raw, err := json.Marshal(owner)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "tajni/kljuc") || strings.Contains(string(raw), "objectKey") {
		t.Fatalf("ključ objekta ne sme da izađe iz servisa: %s", raw)
	}

	fallback := composeDetails(file, version, true, nil, false)
	if fallback.Sharing == nil || fallback.Sharing.Available || fallback.File.Name != "a.txt" {
		t.Fatalf("fallback: %+v", fallback)
	}
	raw, _ = json.Marshal(fallback)
	if !strings.Contains(string(raw), `"sharedWith":[]`) {
		t.Fatalf("očekivan prazan niz: %s", raw)
	}

	recipient := composeDetails(file, version, false, shares, true)
	raw, _ = json.Marshal(recipient)
	if recipient.Sharing != nil || strings.Contains(string(raw), "Tim") || strings.Contains(string(raw), `"sharing"`) {
		t.Fatalf("primalac ne sme da vidi spisak deljenja: %s", raw)
	}
}

func TestSharesOf(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/internal/resources/"+idFile+"/shares" ||
			r.URL.Query().Get("ownerId") != idOwner || r.Header.Get("X-Internal-Token") != "tajna" {
			http.Error(w, "bad", http.StatusBadRequest)
			return
		}
		_, _ = io.WriteString(w, `{"shares":[{"shareId":"s1","granteeType":"user","granteeId":"u1","granteeLabel":"ben@example.com","at":"2026-12-12T10:00:00Z"}]}`)
	}))
	defer srv.Close()

	got, err := testSharingClient(srv.URL).SharesOf(context.Background(), idOwner, idFile)
	if err != nil || len(got) != 1 || got[0].GranteeLabel != "ben@example.com" {
		t.Fatalf("got=%+v err=%v", got, err)
	}
}

func TestSharesOfUnavailable(t *testing.T) {
	down := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	url := down.URL
	down.Close()
	if _, err := testSharingClient(url).SharesOf(context.Background(), idOwner, idFile); !errors.Is(err, resilience.ErrUnavailable) {
		t.Fatalf("ugašen servis mora dati ErrUnavailable, dobijeno %v", err)
	}

	broken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer broken.Close()
	if _, err := testSharingClient(broken.URL).SharesOf(context.Background(), idOwner, idFile); !errors.Is(err, resilience.ErrUnavailable) {
		t.Fatalf("HTTP 500 mora dati ErrUnavailable, dobijeno %v", err)
	}
}

func TestSharesOfFallbackInHandler(t *testing.T) {
	h := &Handler{sharing: fakeChecker{}}
	if shares, ok := h.sharesOf(context.Background(), idOwner, idFile); ok || shares != nil {
		t.Fatalf("bez podrške za spisak: očekivano (nil, false), dobijeno (%v, %v)", shares, ok)
	}
	if shares, ok := (&Handler{}).sharesOf(context.Background(), idOwner, idFile); ok || shares != nil {
		t.Fatal("bez Sharing-a: očekivano (nil, false)")
	}
}
