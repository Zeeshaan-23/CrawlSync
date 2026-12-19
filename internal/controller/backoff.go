package controller

import (
	"math"
	"math/rand/v2"
	"time"
)

const (
	// DefaultDomainDelay is the default minimum per-domain spacing (2 req/s).
	DefaultDomainDelay = 500 * time.Millisecond

	// DefaultMaxRetries is the default automatic retry budget per URL.
	DefaultMaxRetries = 3

	// DefaultBackoffBase is the initial base window for exponential backoff.
	DefaultBackoffBase = 1 * time.Second

	// DefaultBackoffMax caps exponential backoff and maximum tolerated Retry-After wait.
	DefaultBackoffMax = 60 * time.Second
)

// BackoffPolicy computes capped full-jitter exponential backoff delays and
// validates server-supplied Retry-After durations against the configured cap.
type BackoffPolicy struct {
	Base       time.Duration
	Max        time.Duration
	RandInt64N func(int64) int64
}

// DefaultBackoffPolicy returns the Phase 3 standard backoff policy
// (base=1s, max=60s, concurrency-safe math/rand/v2 RNG).
func DefaultBackoffPolicy() BackoffPolicy {
	return BackoffPolicy{
		Base:       DefaultBackoffBase,
		Max:        DefaultBackoffMax,
		RandInt64N: rand.Int64N,
	}
}

func (p BackoffPolicy) effectiveBounds() (time.Duration, time.Duration) {
	base := p.Base
	if base <= 0 {
		base = DefaultBackoffBase
	}
	maxBackoff := p.Max
	if maxBackoff <= 0 {
		maxBackoff = DefaultBackoffMax
	}
	if maxBackoff < base {
		maxBackoff = base
	}
	return base, maxBackoff
}

// ExceedsMax reports whether d strictly exceeds the policy's maximum backoff cap.
// Used to fail URLs immediately when a server requests Retry-After > 60s rather than clamping.
func (p BackoffPolicy) ExceedsMax(d time.Duration) bool {
	_, maxBackoff := p.effectiveBounds()
	return d > maxBackoff
}

// FullJitter computes a full-jitter exponential delay in [0, min(Max, Base * 2^attempt)].
// Negative attempts are clamped to 0, and large attempts saturate at Max without overflow.
func (p BackoffPolicy) FullJitter(attempt int) time.Duration {
	if attempt < 0 {
		attempt = 0
	}
	base, maxBackoff := p.effectiveBounds()

	window := base
	for i := 0; i < attempt; i++ {
		if window >= maxBackoff/2 {
			window = maxBackoff
			break
		}
		window *= 2
	}
	if window > maxBackoff {
		window = maxBackoff
	}
	if window <= 0 {
		return 0
	}

	randFn := p.RandInt64N
	if randFn == nil {
		randFn = rand.Int64N
	}

	upper := int64(window) + 1
	if upper <= 0 {
		upper = math.MaxInt64
	}
	return time.Duration(randFn(upper))
}
