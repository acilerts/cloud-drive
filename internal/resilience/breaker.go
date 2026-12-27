package resilience

import (
	"sync"
	"time"
)

type breakerState int

const (
	stateClosed breakerState = iota
	stateOpen
	stateHalfOpen
)

func (s breakerState) String() string {
	switch s {
	case stateClosed:
		return "closed"
	case stateOpen:
		return "open"
	default:
		return "half-open"
	}
}

type outcome int

const (
	outcomeSuccess outcome = iota
	outcomeFailure
	outcomeIgnored
)

type breaker struct {
	mu        sync.Mutex
	threshold int
	openFor   time.Duration
	now       func() time.Time
	onChange  func(from, to string)

	state    breakerState
	failures int
	openedAt time.Time
	probing  bool
}

func newBreaker(threshold int, openFor time.Duration, onChange func(from, to string)) *breaker {
	return &breaker{threshold: threshold, openFor: openFor, now: time.Now, onChange: onChange}
}

func (b *breaker) setState(to breakerState) {
	if b.state == to {
		return
	}
	from := b.state
	b.state = to
	if b.onChange != nil {
		b.onChange(from.String(), to.String())
	}
}

func (b *breaker) open() {
	b.openedAt = b.now()
	b.failures = 0
	b.setState(stateOpen)
}

func (b *breaker) allow() (probe bool, err error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	switch b.state {
	case stateClosed:
		return false, nil
	case stateOpen:
		if b.now().Sub(b.openedAt) < b.openFor {
			return false, ErrCircuitOpen
		}
		b.setState(stateHalfOpen)
		b.probing = true
		return true, nil
	default:
		if b.probing {
			return false, ErrCircuitOpen
		}
		b.probing = true
		return true, nil
	}
}

func (b *breaker) record(o outcome, probe bool) {
	b.mu.Lock()
	defer b.mu.Unlock()

	switch b.state {
	case stateClosed:
		if probe {
			return
		}
		switch o {
		case outcomeSuccess:
			b.failures = 0
		case outcomeFailure:
			b.failures++
			if b.failures >= b.threshold {
				b.open()
			}
		}
	case stateHalfOpen:
		if !probe {
			return
		}
		b.probing = false
		switch o {
		case outcomeSuccess:
			b.failures = 0
			b.setState(stateClosed)
		case outcomeFailure:
			b.open()
		}
	}
}
