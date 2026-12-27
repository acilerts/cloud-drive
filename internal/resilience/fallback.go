package resilience

import "errors"

func WithFallback[T any](primary func() (T, error), fallback func(cause error) (T, error)) (T, error) {
	v, err := primary()
	if err == nil || !errors.Is(err, ErrUnavailable) {
		return v, err
	}
	return fallback(err)
}
