package httpapi

import (
	"net"
	"net/http"
	"sync"
	"time"
)

// rateLimiter is a fixed-window in-memory limiter keyed by client IP and
// route. It protects authentication endpoints from credential stuffing and
// token enumeration. It is per-process state: sufficient for a single
// instance, and reset on restart.
type rateLimiter struct {
	mu     sync.Mutex
	hits   map[string][]time.Time
	limit  int
	window time.Duration
}

func newRateLimiter(limit int, window time.Duration) *rateLimiter {
	return &rateLimiter{hits: map[string][]time.Time{}, limit: limit, window: window}
}

// authRateLimit caps each client IP to 30 requests per minute per auth route.
const (
	authRateLimit  = 30
	authRateWindow = time.Minute
)

func (l *rateLimiter) allow(key string) bool {
	now := time.Now()
	l.mu.Lock()
	defer l.mu.Unlock()

	cutoff := now.Add(-l.window)
	recent := l.hits[key][:0]
	for _, at := range l.hits[key] {
		if at.After(cutoff) {
			recent = append(recent, at)
		}
	}
	if len(recent) >= l.limit {
		l.hits[key] = recent
		return false
	}
	l.hits[key] = append(recent, now)
	return true
}

// limitAuth rejects requests above the per-IP per-route budget with a
// rate_limited envelope.
func (a *api) limitAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if a.limiter != nil && !a.limiter.allow(clientIP(r)+"\x00"+r.URL.Path) {
			WriteError(w, r, a.logger, RateLimited("Too many requests. Please try again later."))
			return
		}
		next.ServeHTTP(w, r)
	})
}

// clientIP keys the limiter on the direct peer address. X-Forwarded-For is
// deliberately ignored: it is client-controlled and would let a caller rotate
// identities to evade the per-IP budget.
func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}
