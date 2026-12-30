package main

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/argon2"
)

// ---------- passwords (argon2id, OWASP parameters) ----------

const (
	argonMemory  = 19 * 1024 // KiB
	argonTime    = 2
	argonThreads = 1
	minPassword  = 10
	maxPassword  = 128
)

// hashing is limited to two at a time so a login flood cannot exhaust memory.
var argonSlots = make(chan struct{}, 2)

func derive(password string, salt []byte) []byte {
	argonSlots <- struct{}{}
	defer func() { <-argonSlots }()
	return argon2.IDKey([]byte(password), salt, argonTime, argonMemory, argonThreads, 32)
}

func hashPassword(password string) string {
	salt := make([]byte, 16)
	rand.Read(salt)
	enc := base64.RawStdEncoding.EncodeToString
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s", argon2.Version, argonMemory, argonTime, argonThreads, enc(salt), enc(derive(password, salt)))
}

func checkPassword(encoded, password string) bool {
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 {
		return false
	}
	salt, err1 := base64.RawStdEncoding.DecodeString(parts[4])
	want, err2 := base64.RawStdEncoding.DecodeString(parts[5])
	if err1 != nil || err2 != nil {
		return false
	}
	return subtle.ConstantTimeCompare(derive(password, salt), want) == 1
}

// dummyHash keeps login time the same whether or not the e-mail exists.
var dummyHash = sync.OnceValue(func() string { return hashPassword("not a real password") })

// ---------- rate limiting (token bucket, in memory) ----------

type bucket struct {
	tokens float64
	last   time.Time
}

type limiter struct {
	mu      sync.Mutex
	burst   float64
	refill  float64 // tokens per second
	buckets map[string]*bucket
}

const maxBuckets = 50_000

func newLimiter(burst int, per time.Duration) *limiter {
	return &limiter{burst: float64(burst), refill: float64(burst) / per.Seconds(), buckets: map[string]*bucket{}}
}

func (l *limiter) Allow(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	b := l.buckets[key]
	if b == nil {
		if len(l.buckets) >= maxBuckets {
			l.sweep(now)
			if len(l.buckets) >= maxBuckets {
				return false
			}
		}
		b = &bucket{tokens: l.burst, last: now}
		l.buckets[key] = b
	}
	b.tokens = min(l.burst, b.tokens+now.Sub(b.last).Seconds()*l.refill)
	b.last = now
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

// sweep forgets buckets that have refilled completely.
func (l *limiter) sweep(now time.Time) {
	for k, b := range l.buckets {
		if b.tokens+now.Sub(b.last).Seconds()*l.refill >= l.burst {
			delete(l.buckets, k)
		}
	}
}

func (l *limiter) Sweep() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.sweep(time.Now())
}

// clientIP identifies the visitor. IPv6 visitors are grouped by /64, the usual
// size of a single customer's network.
func (s *server) clientIP(r *http.Request) string {
	raw := ""
	if s.cfg.ClientIPHeader != "" {
		raw = strings.TrimSpace(r.Header.Get(s.cfg.ClientIPHeader))
	}
	if raw == "" {
		raw, _, _ = net.SplitHostPort(r.RemoteAddr)
	}
	addr, err := netip.ParseAddr(raw)
	if err != nil {
		return "unknown"
	}
	addr = addr.Unmap()
	if addr.Is6() {
		p, _ := addr.WithZone("").Prefix(64)
		return p.String()
	}
	return addr.String()
}

// ---------- headers ----------

func (s *server) securityHeaders(next http.Handler) http.Handler {
	script, frame := "'self'", "https://www.google.com" // the embedded maps
	if s.cfg.TurnstileKey != "" {
		script += " https://challenges.cloudflare.com"
		frame += " https://challenges.cloudflare.com"
	}
	// Inline style attributes come from the design; inline scripts and <style> blocks stay forbidden.
	csp := strings.Join([]string{
		"default-src 'none'", "script-src " + script, "frame-src " + frame,
		"style-src-elem 'self'", "style-src-attr 'unsafe-inline'", "style-src 'self' 'unsafe-inline'",
		"img-src 'self' data: blob:", "font-src 'self'", "media-src 'self'", "connect-src 'self'",
		"form-action 'self'", "base-uri 'none'", "frame-ancestors 'none'", "object-src 'none'",
	}, "; ")
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", csp)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer") // invitation links are secrets
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=(), payment=()")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		h.Set("X-Robots-Tag", "noindex, nofollow")
		if s.cfg.Production() {
			h.Set("Strict-Transport-Security", "max-age=31536000")
		}
		next.ServeHTTP(w, r)
	})
}

// ---------- Cloudflare Turnstile ----------

const turnstileURL = "https://challenges.cloudflare.com/turnstile/v0/siteverify"

var turnstileClient = &http.Client{Timeout: 8 * time.Second}

// human reports whether the submitted form carries a valid Turnstile token.
// It fails closed: if Cloudflare cannot be reached the form is refused.
func (s *server) human(ctx context.Context, r *http.Request, action string) (bool, error) {
	if s.cfg.TurnstileSecret == "" {
		return true, nil
	}
	token := r.PostFormValue("cf-turnstile-response")
	if token == "" || len(token) > 2048 {
		return false, nil
	}
	form := url.Values{"secret": {s.cfg.TurnstileSecret}, "response": {token}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.turnstileURL, strings.NewReader(form.Encode()))
	if err != nil {
		return false, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, err := turnstileClient.Do(req)
	if err != nil {
		return false, err
	}
	defer res.Body.Close()
	var out struct {
		Success  bool   `json:"success"`
		Hostname string `json:"hostname"`
		Action   string `json:"action"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(nil, res.Body, 64<<10)).Decode(&out); err != nil {
		return false, err
	}
	hostOK := s.cfg.host == "" || out.Hostname == s.cfg.host
	return out.Success && hostOK && out.Action == action, nil
}
