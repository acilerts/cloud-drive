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

	"github.com/acilerts/cloud-drive/internal/resilience"
)

const ownerID = "bbbbbbbbbbbbbbbbbbbbbbbb"

func testUsers(url string) *UsersClient {
	c := resilience.New(resilience.Config{
		Name: "users", RequestTimeout: 500 * time.Millisecond, MaxAttempts: 1, FailureThreshold: 100,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	return NewUsersClient(url, "tajna", c)
}

func TestProfile(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/internal/users/"+ownerID+"/profile" || r.Header.Get("X-Internal-Token") != "tajna" {
			http.Error(w, "bad", http.StatusBadRequest)
			return
		}
		_, _ = io.WriteString(w, `{"id":"`+ownerID+`","firstName":"Ana","lastName":"Anić","email":"ana@example.com"}`)
	}))
	defer srv.Close()

	info, err := testUsers(srv.URL).Profile(context.Background(), ownerID)
	if err != nil || info.DisplayName() != "Ana Anić" {
		t.Fatalf("info=%+v err=%v", info, err)
	}
}

func TestProfileErrors(t *testing.T) {
	notFound := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer notFound.Close()
	if _, err := testUsers(notFound.URL).Profile(context.Background(), ownerID); !errors.Is(err, ErrUserNotFound) {
		t.Fatalf("očekivano ErrUserNotFound, dobijeno %v", err)
	}

	if _, err := testUsers("http://127.0.0.1:1").Profile(context.Background(), "../etc/passwd"); err == nil {
		t.Fatal("neispravan ID mora biti odbijen pre slanja zahteva")
	}

	down := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	url := down.URL
	down.Close()
	if _, err := testUsers(url).Profile(context.Background(), ownerID); !errors.Is(err, resilience.ErrUnavailable) {
		t.Fatalf("ugašen servis mora dati ErrUnavailable, dobijeno %v", err)
	}
}
