package web

import (
	"math"
	"sync"
	"time"
)

const (
	readsPerMinute, readBurst   = 300, 60
	writesPerMinute, writeBurst = 60, 20
	// badLoginsPerMinute counts for the whole server. Valid links are never
	// refused for it: behind a tunnel or a proxy everybody has the same address,
	// and anyone could lock the owner out with wrong links.
	badLoginsPerMinute = 60
	// maxBuckets is when the limiter forgets those who may do everything again.
	maxBuckets = 256
)

// limiter allows each key a number of requests per minute, and a few of them at
// once.
type limiter struct {
	perSecond, burst float64
	now              func() time.Time

	mu      sync.Mutex
	buckets map[string]bucket
}

type bucket struct {
	tokens float64
	at     time.Time
}

func newLimiter(perMinute, burst int, now func() time.Time) *limiter {
	return &limiter{
		perSecond: float64(perMinute) / 60, burst: float64(burst), now: now, buckets: make(map[string]bucket),
	}
}

// allow takes one request of key. When there is none left, wait tells when.
func (l *limiter) allow(key string) (wait time.Duration, ok bool) {
	now := l.now()
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.buckets) >= maxBuckets {
		for other, bucket := range l.buckets {
			if l.filled(bucket, now) >= l.burst {
				delete(l.buckets, other)
			}
		}
	}
	tokens := l.burst
	if known, exists := l.buckets[key]; exists {
		tokens = l.filled(known, now)
	}
	if tokens < 1 {
		return time.Duration((1 - tokens) / l.perSecond * float64(time.Second)), false
	}
	l.buckets[key] = bucket{tokens: tokens - 1, at: now}
	return 0, true
}

func (l *limiter) filled(b bucket, now time.Time) float64 {
	return min(l.burst, b.tokens+max(now.Sub(b.at).Seconds(), 0)*l.perSecond)
}

// seconds rounds a wait up for the Retry-After header.
func seconds(wait time.Duration) int { return max(int(math.Ceil(wait.Seconds())), 1) }

// maxListsAtOnce bounds the lists of links that are read at the same time. One
// takes several megabytes until its links are known.
const maxListsAtOnce = 4

// listWait is what a browser is told that has to try again.
const listWait = 2 * time.Second

// listCounter bounds the lists of links that are being read: one per user, so
// that nobody can take the places of the others, and a few for everybody.
type listCounter struct {
	mu    sync.Mutex
	users map[int64]bool
}

func (c *listCounter) enter(user int64) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.users[user] || len(c.users) >= maxListsAtOnce {
		return false
	}
	if c.users == nil {
		c.users = make(map[int64]bool)
	}
	c.users[user] = true
	return true
}

func (c *listCounter) leave(user int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.users, user)
}

const (
	maxStreamsPerSession = 4
	maxStreams           = 64
)

// streamCounter bounds the open event streams. Browsers open only six
// connections per address, so with more streams no tab could load anything.
type streamCounter struct {
	mu       sync.Mutex
	total    int
	sessions map[string]int
}

func (c *streamCounter) enter(session string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.total >= maxStreams || c.sessions[session] >= maxStreamsPerSession {
		return false
	}
	if c.sessions == nil {
		c.sessions = make(map[string]int)
	}
	c.total++
	c.sessions[session]++
	return true
}

func (c *streamCounter) leave(session string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.total--
	if c.sessions[session]--; c.sessions[session] <= 0 {
		delete(c.sessions, session)
	}
}
