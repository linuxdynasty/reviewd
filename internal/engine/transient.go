package engine

import (
	"errors"
	"regexp"
	"strings"
	"time"
)

// TransientError is an engine failure that says nothing about the pull
// request being reviewed: a subscription quota, a provider rate limit, or
// an overloaded backend. The poller must not count it against the head's
// attempts, or an outage burns every waiting head's retries and the heads
// merge unreviewed when service returns.
type TransientError struct {
	// RetryAfter is how long to wait before the next attempt: until the
	// reset the provider stated, when it stated one.
	RetryAfter time.Duration
	// Msg is the engine's failure message.
	Msg string
}

// Error returns the engine's failure message.
func (e *TransientError) Error() string { return e.Msg }

// IsTransient reports whether err is or wraps a TransientError, and how
// long to wait before retrying.
func IsTransient(err error) (time.Duration, bool) {
	var te *TransientError
	if errors.As(err, &te) {
		return te.RetryAfter, true
	}
	return 0, false
}

// defaultTransientBackoff paces retries when the provider states no reset.
const defaultTransientBackoff = 5 * time.Minute

// maxTransientBackoff caps a parsed reset so a bogus far-future timestamp
// in engine stderr cannot stall the daemon for days.
const maxTransientBackoff = 2 * time.Hour

var transientMarkers = []string{"quota", "rate_limit", "rate limit", "overloaded", "too many requests", "error 429"}

var resetPattern = regexp.MustCompile(`resets at ([0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\.[0-9]+)?(?:Z|[+-][0-9]{2}:[0-9]{2}))`)

// classifyTransient reports whether engine stderr describes a transient
// provider failure, and how long to wait before retrying.
func classifyTransient(stderr string, now time.Time) (time.Duration, bool) {
	lower := strings.ToLower(stderr)
	transient := false
	for _, m := range transientMarkers {
		if strings.Contains(lower, m) {
			transient = true
			break
		}
	}
	if !transient {
		return 0, false
	}
	if m := resetPattern.FindStringSubmatch(stderr); m != nil {
		if reset, err := time.Parse(time.RFC3339, m[1]); err == nil {
			if d := reset.Sub(now); d > 0 {
				return min(d, maxTransientBackoff), true
			}
		}
	}
	return defaultTransientBackoff, true
}
