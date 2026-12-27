package resilience

import (
	"errors"
	"testing"
	"time"
)

func TestBreakerLifecycle(t *testing.T) {
	now := time.Unix(1000, 0)
	b := newBreaker(3, 10*time.Second, nil)
	b.now = func() time.Time { return now }

	for i := 0; i < 3; i++ {
		probe, err := b.allow()
		if err != nil || probe {
			t.Fatalf("poziv %d: probe=%v err=%v", i, probe, err)
		}
		b.record(outcomeFailure, probe)
	}
	if _, err := b.allow(); !errors.Is(err, ErrCircuitOpen) {
		t.Fatalf("očekivan otvoren breaker, dobijeno %v", err)
	}

	now = now.Add(11 * time.Second)
	probe, err := b.allow()
	if err != nil || !probe {
		t.Fatalf("očekivan probni poziv, probe=%v err=%v", probe, err)
	}
	if _, err := b.allow(); !errors.Is(err, ErrCircuitOpen) {
		t.Fatalf("drugi poziv u half-open mora biti odbijen, dobijeno %v", err)
	}

	b.record(outcomeFailure, probe)
	if _, err := b.allow(); !errors.Is(err, ErrCircuitOpen) {
		t.Fatalf("očekivan ponovo otvoren breaker, dobijeno %v", err)
	}

	now = now.Add(11 * time.Second)
	probe, err = b.allow()
	if err != nil || !probe {
		t.Fatalf("očekivan probni poziv, probe=%v err=%v", probe, err)
	}
	b.record(outcomeSuccess, probe)
	probe, err = b.allow()
	if err != nil || probe {
		t.Fatalf("očekivan zatvoren breaker, probe=%v err=%v", probe, err)
	}
}

func TestBreakerCountsOnlyConsecutiveFailures(t *testing.T) {
	b := newBreaker(3, time.Hour, nil)
	for _, o := range []outcome{outcomeFailure, outcomeFailure, outcomeSuccess, outcomeFailure, outcomeFailure} {
		probe, err := b.allow()
		if err != nil {
			t.Fatalf("breaker se otvorio prerano: %v", err)
		}
		b.record(o, probe)
	}
	if _, err := b.allow(); err != nil {
		t.Fatalf("2 uzastopna neuspeha ne smeju da otvore breaker: %v", err)
	}
}

func TestBreakerIgnoredProbeAllowsNextProbe(t *testing.T) {
	now := time.Unix(1000, 0)
	b := newBreaker(1, time.Second, nil)
	b.now = func() time.Time { return now }

	probe, _ := b.allow()
	b.record(outcomeFailure, probe)
	now = now.Add(2 * time.Second)

	probe, err := b.allow()
	if err != nil || !probe {
		t.Fatalf("očekivan probni poziv: probe=%v err=%v", probe, err)
	}
	b.record(outcomeIgnored, probe)

	probe, err = b.allow()
	if err != nil || !probe {
		t.Fatalf("posle ignorisanog probnog poziva mora da prođe novi: probe=%v err=%v", probe, err)
	}
}
