package plugin

import (
	"context"
	"errors"
	"math/rand"
	"strings"
	"time"
)

var defaultRetry = RetryConfig{
	Attempts: 5,
	Initial:  300 * time.Millisecond,
	Max:      5 * time.Second,
}

func retry(ctx context.Context, cfg RetryConfig, fn func() error) error {
	if cfg.Attempts <= 0 {
		cfg.Attempts = defaultRetry.Attempts
	}
	if cfg.Initial <= 0 {
		cfg.Initial = defaultRetry.Initial
	}
	if cfg.Max <= 0 {
		cfg.Max = defaultRetry.Max
	}
	var last error
	delay := cfg.Initial
	for attempt := 1; attempt <= cfg.Attempts; attempt++ {
		err := fn()
		if err == nil {
			return nil
		}
		last = err
		if !isRetryable(err) || attempt == cfg.Attempts {
			return err
		}
		jitter := time.Duration(rand.Int63n(int64(delay / 2)))
		sleep := delay + jitter
		if sleep > cfg.Max {
			sleep = cfg.Max
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(sleep):
		}
		delay *= 2
		if delay > cfg.Max {
			delay = cfg.Max
		}
	}
	return last
}

func retryValue[T any](ctx context.Context, cfg RetryConfig, fn func() (T, error)) (T, error) {
	var out T
	err := retry(ctx, cfg, func() error {
		v, err := fn()
		if err == nil {
			out = v
		}
		return err
	})
	return out, err
}

func isRetryable(err error) bool {
	if err == nil || errors.Is(err, ErrNotFound) || errors.Is(err, ErrConflict) {
		return false
	}
	msg := strings.ToLower(err.Error())
	switch {
	case strings.Contains(msg, "too many requests"),
		strings.Contains(msg, "timeout"),
		strings.Contains(msg, "deadline exceeded"),
		strings.Contains(msg, "connection reset"),
		strings.Contains(msg, "connection refused"),
		strings.Contains(msg, "temporary"),
		strings.Contains(msg, "throttle"),
		strings.Contains(msg, "rate limit"),
		strings.Contains(msg, " 429"),
		strings.Contains(msg, " 500"),
		strings.Contains(msg, " 502"),
		strings.Contains(msg, " 503"),
		strings.Contains(msg, " 504"),
		strings.Contains(msg, "internalerror"),
		strings.Contains(msg, "service unavailable"):
		return true
	default:
		return false
	}
}
