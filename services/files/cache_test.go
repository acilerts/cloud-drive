package main

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
)

func newMiniCache(t *testing.T) (*ContentCache, *miniredis.Miniredis) {
	t.Helper()
	mr := miniredis.RunT(t)
	c := NewContentCache(CacheConfig{
		Addr: mr.Addr(), HotThreshold: 3, HotWindow: time.Minute,
		TTL: time.Minute, MaxFileBytes: 1024,
	}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	t.Cleanup(func() { _ = c.Close() })
	return c, mr
}

func TestCacheBecomesHotAtThreshold(t *testing.T) {
	c, _ := newMiniCache(t)
	ctx := context.Background()
	for i, want := range []bool{false, false, true, true} {
		if got := c.NoteAccess(ctx, "file1"); got != want {
			t.Fatalf("pristup %d: hot=%v, očekivano %v", i+1, got, want)
		}
	}
	if c.NoteAccess(ctx, "file2") {
		t.Fatal("druga datoteka ne sme da nasledi tuđi brojač")
	}
}

func TestCacheHotWindowExpires(t *testing.T) {
	c, mr := newMiniCache(t)
	ctx := context.Background()
	c.NoteAccess(ctx, "f")
	c.NoteAccess(ctx, "f")
	mr.FastForward(2 * time.Minute)
	if c.NoteAccess(ctx, "f") {
		t.Fatal("posle isteka prozora datoteka više nije vruća")
	}
}

func TestCachePutGet(t *testing.T) {
	c, mr := newMiniCache(t)
	ctx := context.Background()
	data := []byte("sadrzaj datoteke")

	if _, ok := c.Get(ctx, "key", int64(len(data))); ok {
		t.Fatal("prazan keš ne sme da vrati pogodak")
	}
	c.Put(ctx, "key", data)
	got, ok := c.Get(ctx, "key", int64(len(data)))
	if !ok || string(got) != string(data) {
		t.Fatalf("got=%q ok=%v", got, ok)
	}

	if _, ok := c.Get(ctx, "key", int64(len(data))+1); ok {
		t.Fatal("unos sa pogrešnom veličinom ne sme da se vrati")
	}
	if mr.Exists("obj:key") {
		t.Fatal("neispravan unos mora biti obrisan iz Redis-a")
	}
}

func TestCacheTTLExpires(t *testing.T) {
	c, mr := newMiniCache(t)
	ctx := context.Background()
	c.Put(ctx, "k", []byte("x"))
	mr.FastForward(2 * time.Minute)
	if _, ok := c.Get(ctx, "k", 1); ok {
		t.Fatal("unos mora da istekne posle TTL-a")
	}
}

func TestCacheSkipsTooLargeFiles(t *testing.T) {
	c, mr := newMiniCache(t)
	c.Put(context.Background(), "big", []byte(strings.Repeat("a", 2000)))
	if mr.Exists("obj:big") {
		t.Fatal("datoteka veća od ograničenja ne sme da se kešira")
	}
}

func TestCacheSurvivesRedisOutage(t *testing.T) {
	c, mr := newMiniCache(t)
	mr.Close()
	ctx := context.Background()
	if c.NoteAccess(ctx, "f") {
		t.Fatal("bez Redis-a datoteka nije vruća")
	}
	if _, ok := c.Get(ctx, "k", 1); ok {
		t.Fatal("bez Redis-a nema pogodaka")
	}
	c.Put(ctx, "k", []byte("x"))
}

func TestCacheConfigFromEnv(t *testing.T) {
	t.Setenv("REDIS_ADDR", "")
	if _, enabled, err := cacheConfigFromEnv(); enabled || err != nil {
		t.Fatalf("bez REDIS_ADDR keš je isključen: enabled=%v err=%v", enabled, err)
	}

	t.Setenv("REDIS_ADDR", "redis:6379")
	cfg, enabled, err := cacheConfigFromEnv()
	if err != nil || !enabled || cfg.HotThreshold != 3 || cfg.MaxFileBytes != 5120*1024 {
		t.Fatalf("cfg=%+v enabled=%v err=%v", cfg, enabled, err)
	}

	t.Setenv("CACHE_HOT_THRESHOLD", "abc")
	if _, _, err := cacheConfigFromEnv(); err == nil {
		t.Fatal("neispravna vrednost mora biti greška")
	}
}
