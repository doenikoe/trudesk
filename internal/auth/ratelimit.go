package auth

import (
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

// RateLimiter implements a simple thread-safe fixed-window per-IP rate limiter
// with explicit TRUSTED_PROXIES support to prevent X-Forwarded-For spoofing.
type RateLimiter struct {
	mu             sync.Mutex
	maxAttempts    int
	window         time.Duration
	trustedNets    []*net.IPNet
	trustedIPs     map[string]struct{}
	attemptsByKey  map[string]*rateWindow
	nowFn          func() time.Time
}

type rateWindow struct {
	count   int
	resetAt time.Time
}

// NewRateLimiter creates a RateLimiter allowing maxAttempts per window.
// Only forwarded IP headers from trustedProxies (IPs or CIDRs) are trusted.
func NewRateLimiter(maxAttempts int, window time.Duration, trustedProxies []string) *RateLimiter {
	rl := &RateLimiter{
		maxAttempts:   maxAttempts,
		window:        window,
		trustedIPs:    make(map[string]struct{}),
		attemptsByKey: make(map[string]*rateWindow),
		nowFn:         time.Now,
	}
	for _, p := range trustedProxies {
		trimmed := strings.TrimSpace(p)
		if trimmed == "" {
			continue
		}
		if strings.Contains(trimmed, "/") {
			if _, ipNet, err := net.ParseCIDR(trimmed); err == nil {
				rl.trustedNets = append(rl.trustedNets, ipNet)
			}
			continue
		}
		rl.trustedIPs[trimmed] = struct{}{}
	}
	return rl
}

// ClientIP extracts the real client IP, trusting X-Forwarded-For / X-Real-IP
// only when the immediate remote peer is in TRUSTED_PROXIES.
func (rl *RateLimiter) ClientIP(r *http.Request) string {
	remoteHost := r.RemoteAddr
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		remoteHost = host
	}

	if rl.isTrustedProxy(remoteHost) {
		if xff := strings.TrimSpace(r.Header.Get("X-Forwarded-For")); xff != "" {
			parts := strings.Split(xff, ",")
			if first := strings.TrimSpace(parts[0]); first != "" {
				return first
			}
		}
		if xrip := strings.TrimSpace(r.Header.Get("X-Real-IP")); xrip != "" {
			return xrip
		}
	}

	return remoteHost
}

func (rl *RateLimiter) isTrustedProxy(ipStr string) bool {
	if _, ok := rl.trustedIPs[ipStr]; ok {
		return true
	}
	ip := net.ParseIP(ipStr)
	if ip == nil {
		return false
	}
	for _, n := range rl.trustedNets {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

// Allow reports whether a request for key is allowed within the current window.
func (rl *RateLimiter) Allow(key string) bool {
	rl.mu.Lock()
	defer rl.mu.Unlock()

	now := rl.nowFn()
	w, exists := rl.attemptsByKey[key]
	if !exists || now.After(w.resetAt) {
		rl.attemptsByKey[key] = &rateWindow{
			count:   1,
			resetAt: now.Add(rl.window),
		}
		return true
	}

	if w.count >= rl.maxAttempts {
		return false
	}
	w.count++
	return true
}

// Middleware rejects requests exceeding the limit with 429 Too Many Requests.
func (rl *RateLimiter) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := rl.ClientIP(r)
		if !rl.Allow(key) {
			http.Error(w, "Too Many Requests", http.StatusTooManyRequests)
			return
		}
		next.ServeHTTP(w, r)
	})
}
