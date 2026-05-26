package auth

import (
	"net"
	"net/http"
	"sync"
	"time"
)

// RateLimiter is a simple in-memory token bucket per remote IP. It's
// designed for the auth endpoints — preventing brute force on /login
// and signup spam on /signup — not as a general-purpose API rate gate.
//
// Each IP gets a bucket of `burst` tokens that refills at `rate` per
// second. A request consumes one token; when the bucket is empty the
// handler returns 429 with a Retry-After header.
//
// Memory: buckets are cleaned up via a janitor goroutine. Constant
// memory under steady-state load — IPs not seen for an hour are evicted.
type RateLimiter struct {
	rate  float64       // tokens per second
	burst float64       // bucket capacity
	ttl   time.Duration // inactive bucket eviction window

	mu      sync.Mutex
	buckets map[string]*bucket

	stop chan struct{}
}

type bucket struct {
	tokens   float64
	updated  time.Time
	lastSeen time.Time
}

// NewRateLimiter constructs a per-IP limiter. Sensible defaults for
// /auth: 5 requests / 60s burst → unlocks ~1 attempt every 12s once
// the burst is spent.
func NewRateLimiter(ratePerSec, burst float64) *RateLimiter {
	rl := &RateLimiter{
		rate:    ratePerSec,
		burst:   burst,
		ttl:     time.Hour,
		buckets: make(map[string]*bucket),
		stop:    make(chan struct{}),
	}
	go rl.janitor()
	return rl
}

// Close stops the janitor goroutine. Safe to call multiple times.
func (rl *RateLimiter) Close() {
	select {
	case <-rl.stop:
	default:
		close(rl.stop)
	}
}

// Allow returns (true, 0) if the request is within budget, otherwise
// (false, retryAfter). retryAfter is the time until one token is
// available again.
func (rl *RateLimiter) Allow(key string) (bool, time.Duration) {
	now := time.Now()
	rl.mu.Lock()
	defer rl.mu.Unlock()
	b, ok := rl.buckets[key]
	if !ok {
		b = &bucket{tokens: rl.burst, updated: now}
		rl.buckets[key] = b
	}
	// Refill since last update.
	elapsed := now.Sub(b.updated).Seconds()
	if elapsed > 0 {
		b.tokens += elapsed * rl.rate
		if b.tokens > rl.burst {
			b.tokens = rl.burst
		}
		b.updated = now
	}
	b.lastSeen = now
	if b.tokens >= 1 {
		b.tokens--
		return true, 0
	}
	// Compute retry-after: how long until tokens >= 1.
	deficit := 1 - b.tokens
	retry := time.Duration(deficit/rl.rate*float64(time.Second)) + 100*time.Millisecond
	return false, retry
}

// Middleware applies the limiter to an HTTP handler. Uses RemoteAddr
// as the bucket key, falling back to the raw header when chi/RealIP
// has populated it.
func (rl *RateLimiter) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := remoteIP(r)
		if ok, retry := rl.Allow(key); !ok {
			w.Header().Set("Retry-After", retrySeconds(retry))
			writeErr(w, http.StatusTooManyRequests, "rate limit exceeded; retry later")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// MiddlewareKeyed applies the limiter using a caller-provided key
// extractor. When the extractor returns an empty string the request
// falls through ungated — useful when the limiter is only meant to
// apply to authenticated traffic.
//
// Used by the api binary to gate /api/{simulate,backtest,alerts/*}
// per JWT user id rather than per IP.
func (rl *RateLimiter) MiddlewareKeyed(keyFn func(*http.Request) string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			key := keyFn(r)
			if key == "" {
				next.ServeHTTP(w, r)
				return
			}
			if ok, retry := rl.Allow(key); !ok {
				w.Header().Set("Retry-After", retrySeconds(retry))
				writeErr(w, http.StatusTooManyRequests, "rate limit exceeded; retry later")
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// UserKeyOrIP returns the JWT user id when present (preferred) or the
// remote IP otherwise. Anonymous calls (when AUTH_ENABLED=false) get
// limited per IP, authenticated calls per user — so a noisy single
// account can't tie up the global pool.
func UserKeyOrIP(r *http.Request) string {
	if c, ok := FromContext(r.Context()); ok {
		return "u:" + strNum(c.UserID)
	}
	return "ip:" + remoteIP(r)
}

func (rl *RateLimiter) janitor() {
	t := time.NewTicker(5 * time.Minute)
	defer t.Stop()
	for {
		select {
		case <-rl.stop:
			return
		case now := <-t.C:
			rl.mu.Lock()
			for k, b := range rl.buckets {
				if now.Sub(b.lastSeen) > rl.ttl {
					delete(rl.buckets, k)
				}
			}
			rl.mu.Unlock()
		}
	}
}

func remoteIP(r *http.Request) string {
	// chi's RealIP middleware rewrites RemoteAddr in-place when a
	// trusted X-Forwarded-For header is present. Stripping the port
	// gives a stable per-IP key.
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func retrySeconds(d time.Duration) string {
	s := int(d.Seconds() + 0.5)
	if s < 1 {
		s = 1
	}
	return itoa(s)
}

// itoa for small positive ints, avoids strconv import in this file's
// tight allocation budget under burst load.
func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [10]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}
