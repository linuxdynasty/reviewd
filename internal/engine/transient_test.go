package engine

import (
	"errors"
	"fmt"
	"testing"
	"time"
)

func TestClassifyTransientStderr(t *testing.T) {
	now := time.Date(2026, 11, 26, 3, 0, 0, 0, time.UTC)
	quota := "agent loop failed: model failed: API error 429 [request_id=x]: Subscription quota exhausted. Your usage window resets at 2026-11-26T03:36:31Z. (rate_limit_error)"
	after, ok := classifyTransient(quota, now)
	if !ok {
		t.Fatal("quota stderr not classified transient")
	}
	if after < 36*time.Minute || after > 37*time.Minute {
		t.Errorf("RetryAfter = %v, want until the stated reset (~36m31s)", after)
	}
	if _, ok := classifyTransient("engine returned garbage", now); ok {
		t.Error("ordinary failure classified transient")
	}
	if _, ok := classifyTransient("server overloaded, try later", now); !ok {
		t.Error("overloaded stderr not classified transient")
	}
	if _, ok := classifyTransient("Subscription quota exhausted.", now); !ok {
		t.Error("quota-only stderr not classified transient")
	}
}

func TestIsTransientSeesThroughWrapping(t *testing.T) {
	err := fmt.Errorf("review: %w", &TransientError{RetryAfter: time.Minute, Msg: "quota"})
	after, ok := IsTransient(err)
	if !ok || after != time.Minute {
		t.Errorf("IsTransient = %v, %v; want the wrapped retry delay", after, ok)
	}
	if _, ok := IsTransient(errors.New("boom")); ok {
		t.Error("plain error reported transient")
	}
}
