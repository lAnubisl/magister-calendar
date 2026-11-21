package app

import (
	"context"
	"math/rand/v2"
	"net/http"
	"strconv"
	"time"
)

type RetryPolicy struct {
	MaxRetries          int
	BaseDelay, MaxDelay time.Duration
}
type retryContextKey struct{}

func retryPolicy(ctx context.Context) RetryPolicy {
	if policy, ok := ctx.Value(retryContextKey{}).(RetryPolicy); ok {
		return policy
	}
	return RetryPolicy{MaxRetries: 3, BaseDelay: 500 * time.Millisecond, MaxDelay: 30 * time.Second}
}
func retryDelay(policy RetryPolicy, attempt int, retryAfter string, now time.Time) time.Duration {
	delay := policy.BaseDelay * time.Duration(1<<attempt)
	if delay > policy.MaxDelay {
		delay = policy.MaxDelay
	}
	// Equal jitter avoids synchronized cron jobs retrying in lockstep.
	delay = delay/2 + time.Duration(rand.Float64()*float64(delay/2))
	if seconds, err := strconv.Atoi(retryAfter); err == nil && seconds >= 0 {
		if seconds > int(policy.MaxDelay/time.Second) {
			delay = policy.MaxDelay
		} else {
			delay = time.Duration(seconds) * time.Second
		}
	} else if deadline, err := http.ParseTime(retryAfter); err == nil && deadline.After(now) {
		delay = deadline.Sub(now)
	}
	if delay > policy.MaxDelay {
		delay = policy.MaxDelay
	}
	return delay
}
func waitRetry(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
