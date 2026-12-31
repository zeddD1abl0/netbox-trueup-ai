package web

import (
	"sync"
	"time"
)

// Limit is a token-bucket limit: Rate tokens per second, with Burst tokens
// available at once.
type Limit struct {
	Rate  float64
	Burst int
}

// defaultLimits are the per-route limits. Live edit (step 41) adds its own.
var defaultLimits = map[string]Limit{
	// Ten theme changes a minute per client address.
	"theme": {Rate: 10.0 / 60.0, Burst: 10},
	// Ten sign-in attempts a minute per client address, and five per
	// (address, username) per fifteen minutes, whichever runs out first
	// (docs/handoff/state/step30/decisions.md §7).
	"signin_ip":   {Rate: 10.0 / 60.0, Burst: 10},
	"signin_user": {Rate: 5.0 / (15.0 * 60.0), Burst: 5},
	// Ten OpenID Connect sign-in starts and callbacks a minute per client
	// address.
	"oidc_start":    {Rate: 10.0 / 60.0, Burst: 10},
	"oidc_callback": {Rate: 10.0 / 60.0, Burst: 10},
}

// Limiter is an in-process token-bucket rate limiter keyed by route and
// subject, such as a client address or a session. It is single-node: M6
// moves rate limits to shared state so that they apply across replicas.
type Limiter struct {
	mu      sync.Mutex
	limits  map[string]Limit
	buckets map[string]*bucket
	now     func() time.Time
	ttl     time.Duration
	max     int
	lastGC  time.Time
}

type bucket struct {
	tokens float64
	last   time.Time
}

// NewLimiter returns a limiter with the given per-route limits. now returns
// the current time; nil means time.Now. A nil or empty limits map uses
// defaultLimits.
func NewLimiter(limits map[string]Limit, now func() time.Time) *Limiter {
	if len(limits) == 0 {
		limits = defaultLimits
	}
	if now == nil {
		now = time.Now
	}
	return &Limiter{
		limits:  limits,
		buckets: map[string]*bucket{},
		now:     now,
		ttl:     10 * time.Minute,
		max:     10000,
		lastGC:  now(),
	}
}

// Allow takes one token for route and subject. When the bucket is empty it
// returns false and how long until a token is available.
func (l *Limiter) Allow(route, subject string) (bool, time.Duration) {
	limit, ok := l.limits[route]
	if !ok || limit.Rate <= 0 || limit.Burst <= 0 {
		return true, 0
	}
	key := route + "|" + subject
	now := l.now()

	l.mu.Lock()
	defer l.mu.Unlock()

	l.gcLocked(now)
	b := l.buckets[key]
	if b == nil {
		if len(l.buckets) >= l.max {
			l.evictOldestLocked()
		}
		b = &bucket{tokens: float64(limit.Burst), last: now}
		l.buckets[key] = b
	}
	if elapsed := now.Sub(b.last).Seconds(); elapsed > 0 {
		b.tokens += elapsed * limit.Rate
		if b.tokens > float64(limit.Burst) {
			b.tokens = float64(limit.Burst)
		}
		b.last = now
	}
	if b.tokens >= 1 {
		b.tokens--
		return true, 0
	}
	wait := time.Duration((1 - b.tokens) / limit.Rate * float64(time.Second))
	if wait < time.Millisecond {
		wait = time.Millisecond
	}
	return false, wait
}

// gcLocked removes buckets idle for longer than ttl, at most once a minute.
func (l *Limiter) gcLocked(now time.Time) {
	if now.Sub(l.lastGC) < time.Minute {
		return
	}
	l.lastGC = now
	for key, b := range l.buckets {
		if now.Sub(b.last) > l.ttl {
			delete(l.buckets, key)
		}
	}
}

// evictOldestLocked removes the least recently used bucket, so that a flood
// of distinct keys can't grow the map without bound.
func (l *Limiter) evictOldestLocked() {
	var oldestKey string
	var oldest time.Time
	for key, b := range l.buckets {
		if oldestKey == "" || b.last.Before(oldest) {
			oldestKey, oldest = key, b.last
		}
	}
	if oldestKey != "" {
		delete(l.buckets, oldestKey)
	}
}
