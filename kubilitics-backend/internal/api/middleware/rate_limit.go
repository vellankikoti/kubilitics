package middleware

import (
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/time/rate"
)

// BE-FUNC-003: Per-IP rate limiting for frontend API calls.

const (
	// Standard API: 60 requests/minute per IP
	rateLimitStandardPerMin = 60
	rateLimitStandardBurst  = 60
	// GET requests: 120 requests/minute per IP
	rateLimitGetPerMin = 120
	rateLimitGetBurst  = 120
	// Exec/shell: 10 requests/minute per IP
	rateLimitExecPerMin = 10
	rateLimitExecBurst  = 10
)

type rateLimitTier int

const (
	tierExec rateLimitTier = iota
	tierGet
	tierStandard
)

func (t rateLimitTier) limiterConfig() (rate.Limit, int) {
	switch t {
	case tierExec:
		return rate.Limit(float64(rateLimitExecPerMin) / 60.0), rateLimitExecBurst
	case tierGet:
		return rate.Limit(float64(rateLimitGetPerMin) / 60.0), rateLimitGetBurst
	default:
		return rate.Limit(float64(rateLimitStandardPerMin) / 60.0), rateLimitStandardBurst
	}
}

func (t rateLimitTier) limitHeader() int {
	switch t {
	case tierExec:
		return rateLimitExecPerMin
	case tierGet:
		return rateLimitGetPerMin
	default:
		return rateLimitStandardPerMin
	}
}

// apiRateLimiter holds per-IP limiters per tier (BE-FUNC-003).
type limiterEntry struct {
	lim  *rate.Limiter
	seen time.Time
}

type apiRateLimiter struct {
	mu       sync.Mutex
	get      map[string]*limiterEntry
	standard map[string]*limiterEntry
	exec     map[string]*limiterEntry
	calls    uint64
}

var defaultAPIRateLimiter = &apiRateLimiter{
	get:      make(map[string]*limiterEntry),
	standard: make(map[string]*limiterEntry),
	exec:     make(map[string]*limiterEntry),
}

// limiterIdleTTL: entries unused this long are dropped (SEC-4). The per-IP
// maps previously only grew, so a client cycling source addresses leaked memory.
const limiterIdleTTL = 10 * time.Minute

func (l *apiRateLimiter) sweepLocked(now time.Time) {
	for _, m := range []map[string]*limiterEntry{l.get, l.standard, l.exec} {
		for k, e := range m {
			if now.Sub(e.seen) > limiterIdleTTL {
				delete(m, k)
			}
		}
	}
}

// peerIP returns the host part of the TCP peer address.
func peerIP(r *http.Request) net.IP {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	return net.ParseIP(strings.Trim(host, "[]"))
}

// trustedProxyNets are the peers allowed to supply X-Forwarded-For / X-Real-IP
// (SEC-4). Default: loopback and private ranges, i.e. an in-cluster ingress or
// a local reverse proxy. Override with KUBILITICS_TRUSTED_PROXIES (comma
// separated CIDRs; "none" trusts no proxy). Previously the headers were
// believed from ANY client, so an attacker could rotate a random
// X-Forwarded-For to dodge every limit, or send "127.0.0.1" to be exempted
// from rate limiting altogether.
var trustedProxyNets = parseTrustedProxies(os.Getenv("KUBILITICS_TRUSTED_PROXIES"))

func parseTrustedProxies(env string) []*net.IPNet {
	env = strings.TrimSpace(env)
	if strings.EqualFold(env, "none") {
		return nil
	}
	cidrs := []string{"127.0.0.0/8", "::1/128", "10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "fc00::/7"}
	if env != "" {
		cidrs = strings.Split(env, ",")
	}
	var out []*net.IPNet
	for _, c := range cidrs {
		if _, n, err := net.ParseCIDR(strings.TrimSpace(c)); err == nil {
			out = append(out, n)
		}
	}
	return out
}

func isTrustedProxy(ip net.IP) bool {
	if ip == nil {
		return false
	}
	for _, n := range trustedProxyNets {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

func getClientIP(r *http.Request) string {
	peer := peerIP(r)
	if isTrustedProxy(peer) {
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			first := xff
			if idx := strings.Index(xff, ","); idx > 0 {
				first = xff[:idx]
			}
			if ip := net.ParseIP(strings.TrimSpace(first)); ip != nil {
				return ip.String()
			}
		}
		if xri := r.Header.Get("X-Real-IP"); xri != "" {
			if ip := net.ParseIP(strings.TrimSpace(xri)); ip != nil {
				return ip.String()
			}
		}
	}
	if peer != nil {
		return peer.String()
	}
	return r.RemoteAddr
}

func tierForRequest(r *http.Request) rateLimitTier {
	path := r.URL.Path
	if path == "" {
		path = r.URL.RawPath
	}
	path = strings.ToLower(path)
	// Exec and shell endpoints: strictest limit
	if strings.Contains(path, "/exec") || strings.Contains(path, "/shell") || strings.Contains(path, "/kcli/exec") || strings.Contains(path, "/kcli/stream") {
		return tierExec
	}
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		return tierGet
	}
	return tierStandard
}

func (l *apiRateLimiter) getLimiter(ip string, t rateLimitTier) *rate.Limiter {
	limit, burst := t.limiterConfig()
	var m map[string]*limiterEntry
	switch t {
	case tierExec:
		m = l.exec
	case tierGet:
		m = l.get
	default:
		m = l.standard
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	l.calls++
	if l.calls%512 == 0 {
		l.sweepLocked(now)
	}
	if e, ok := m[ip]; ok {
		e.seen = now
		return e.lim
	}
	lim := rate.NewLimiter(limit, burst)
	m[ip] = &limiterEntry{lim: lim, seen: now}
	return lim
}

// isLoopback returns true for localhost/loopback IPs (127.x.x.x and ::1).
// Kubilitics is a desktop app — all traffic from 127.0.0.1 is the local
// frontend, not untrusted external clients. Loopback traffic is exempt from
// rate limiting so the UI polling loops never hit 429.
func isLoopback(ip string) bool {
	// Strip brackets from IPv6 (e.g. "[::1]" -> "::1")
	ip = strings.Trim(ip, "[]")
	if ip == "::1" || ip == "localhost" {
		return true
	}
	// 127.0.0.0/8
	return strings.HasPrefix(ip, "127.")
}

// RateLimit returns middleware that limits requests per IP (BE-FUNC-003).
// Excludes /health, /metrics, and loopback (127.x/::1 — desktop local traffic).
// Uses token bucket: 60/min standard, 120/min GET, 10/min exec/shell.
// Returns 429 with Retry-After and sets X-RateLimit-* headers.
func RateLimit() func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			path := r.URL.Path
			if path == "/health" || path == "/metrics" {
				next.ServeHTTP(w, r)
				return
			}
			// Exempt loopback: desktop frontend always connects from 127.0.0.1/::1
			if isLoopback(getClientIP(r)) {
				next.ServeHTTP(w, r)
				return
			}
			ip := getClientIP(r)
			tier := tierForRequest(r)
			limiter := defaultAPIRateLimiter.getLimiter(ip, tier)
			reservation := limiter.Reserve()
			if !reservation.OK() {
				// Burst exhausted and no token available
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("Retry-After", "60")
				w.Header().Set("X-RateLimit-Limit", strconv.Itoa(tier.limitHeader()))
				w.Header().Set("X-RateLimit-Remaining", "0")
				w.Header().Set("X-RateLimit-Reset", strconv.FormatInt(time.Now().Add(60*time.Second).Unix(), 10))
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(`{"error":"Too many requests. Please retry after 60 seconds."}`))
				return
			}
			delay := reservation.Delay()
			if delay > 0 {
				reservation.Cancel()
				retryAfter := int(delay.Seconds()) + 1
				if retryAfter > 60 {
					retryAfter = 60
				}
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
				w.Header().Set("X-RateLimit-Limit", strconv.Itoa(tier.limitHeader()))
				w.Header().Set("X-RateLimit-Remaining", "0")
				w.Header().Set("X-RateLimit-Reset", strconv.FormatInt(time.Now().Add(delay).Unix(), 10))
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(`{"error":"Too many requests. Please retry later."}`))
				return
			}
			// Request allowed: set rate limit headers (remaining tokens after this request)
			tokens := int(limiter.Tokens())
			if tokens < 0 {
				tokens = 0
			}
			w.Header().Set("X-RateLimit-Limit", strconv.Itoa(tier.limitHeader()))
			w.Header().Set("X-RateLimit-Remaining", strconv.Itoa(tokens))
			w.Header().Set("X-RateLimit-Reset", strconv.FormatInt(time.Now().Add(time.Minute).Unix(), 10))
			next.ServeHTTP(w, r)
		})
	}
}
