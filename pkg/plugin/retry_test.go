package plugin

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestRetryRetriesTransientErrors(t *testing.T) {
	attempts := 0
	err := retry(context.Background(), RetryConfig{Attempts: 3, Initial: time.Millisecond, Max: time.Millisecond}, func() error {
		attempts++
		if attempts < 3 {
			return errors.New("service unavailable")
		}
		return nil
	})
	if err != nil {
		t.Fatalf("retry failed: %v", err)
	}
	if attempts != 3 {
		t.Fatalf("attempts = %d, want 3", attempts)
	}
}

func TestRetryDoesNotRetryNotFound(t *testing.T) {
	attempts := 0
	err := retry(context.Background(), RetryConfig{Attempts: 3, Initial: time.Millisecond, Max: time.Millisecond}, func() error {
		attempts++
		return ErrNotFound
	})
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
	if attempts != 1 {
		t.Fatalf("attempts = %d, want 1", attempts)
	}
}
