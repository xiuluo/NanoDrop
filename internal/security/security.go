package security

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	CookieName     = "DUMBDROP_PIN"
	MaxPINAttempts = 5
	LockoutPeriod  = 15 * time.Minute
)

type pinState struct {
	fails       int
	lockedUntil time.Time
	seenAt      time.Time
}

type PINManager struct {
	pin      string
	digest   [32]byte
	token    string
	mu       sync.Mutex
	attempts map[string]*pinState
}

func NewPINManager(pin string) *PINManager {
	pm := &PINManager{pin: pin, attempts: make(map[string]*pinState)}
	if pin != "" {
		pm.digest = sha256.Sum256([]byte(pin))
		mac := hmac.New(sha256.New, []byte(pin))
		mac.Write([]byte("dumbdrop-session-v2"))
		pm.token = hex.EncodeToString(mac.Sum(nil))
	}
	return pm
}

func (p *PINManager) Required() bool      { return p.pin != "" }
func (p *PINManager) Length() int         { return utf8.RuneCountInString(p.pin) }
func (p *PINManager) CookieToken() string { return p.token }

func (p *PINManager) Verify(clientIP, submitted string) (bool, bool, time.Duration) {
	if !p.Required() {
		return true, false, 0
	}
	now := time.Now()
	p.mu.Lock()
	if st := p.attempts[clientIP]; st != nil && now.Before(st.lockedUntil) {
		wait := time.Until(st.lockedUntil)
		p.mu.Unlock()
		return false, true, wait
	}
	p.mu.Unlock()

	cand := sha256.Sum256([]byte(submitted))
	ok := subtle.ConstantTimeCompare(p.digest[:], cand[:]) == 1

	p.mu.Lock()
	defer p.mu.Unlock()
	if ok {
		delete(p.attempts, clientIP)
		return true, false, 0
	}
	st := p.attempts[clientIP]
	if st == nil {
		st = &pinState{}
		p.attempts[clientIP] = st
	}
	st.fails++
	st.seenAt = now
	if st.fails >= MaxPINAttempts {
		st.lockedUntil = now.Add(LockoutPeriod)
		st.fails = 0
		return false, true, LockoutPeriod
	}
	return false, false, 0
}

func (p *PINManager) IsAuthenticated(r *http.Request) bool {
	if !p.Required() {
		return true
	}
	c, err := r.Cookie(CookieName)
	return err == nil && c.Value != "" && subtle.ConstantTimeCompare([]byte(c.Value), []byte(p.token)) == 1
}

func (p *PINManager) Cleanup() {
	now := time.Now()
	p.mu.Lock()
	defer p.mu.Unlock()
	for ip, st := range p.attempts {
		if now.After(st.lockedUntil) && now.Sub(st.seenAt) > 2*LockoutPeriod {
			delete(p.attempts, ip)
		}
	}
}

type tokenBucket struct {
	avail float64
	at    time.Time
}

type RateLimiter struct {
	perSec  float64
	cap     float64
	mu      sync.Mutex
	entries map[string]*tokenBucket
}

func NewRateLimiter(limit int, window time.Duration) *RateLimiter {
	return &RateLimiter{
		perSec:  float64(limit) / window.Seconds(),
		cap:     float64(limit),
		entries: make(map[string]*tokenBucket),
	}
}

func (rl *RateLimiter) Allow(key string) bool {
	now := time.Now()
	rl.mu.Lock()
	defer rl.mu.Unlock()

	b, ok := rl.entries[key]
	if !ok {
		rl.entries[key] = &tokenBucket{avail: rl.cap - 1, at: now}
		return true
	}
	b.avail = min(rl.cap, b.avail+now.Sub(b.at).Seconds()*rl.perSec)
	b.at = now
	if b.avail < 1 {
		return false
	}
	b.avail--
	return true
}

func (rl *RateLimiter) Cleanup(maxIdle time.Duration) {
	now := time.Now()
	rl.mu.Lock()
	defer rl.mu.Unlock()
	for k, b := range rl.entries {
		if now.Sub(b.at) > maxIdle {
			delete(rl.entries, k)
		}
	}
}

func ClientIP(r *http.Request, trustProxy bool, trustedCIDRs []*net.IPNet) string {
	peer, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		peer = r.RemoteAddr
	}
	if !trustProxy {
		return peer
	}
	if len(trustedCIDRs) > 0 {
		ip := net.ParseIP(peer)
		trusted := ip != nil
		if trusted {
			trusted = false
			for _, cidr := range trustedCIDRs {
				if cidr.Contains(ip) {
					trusted = true
					break
				}
			}
		}
		if !trusted {
			return peer
		}
	}
	if xff := strings.TrimSpace(r.Header.Get("X-Forwarded-For")); xff != "" {
		first, _, _ := strings.Cut(xff, ",")
		if ip := strings.TrimSpace(first); net.ParseIP(ip) != nil {
			return ip
		}
	}
	if xri := strings.TrimSpace(r.Header.Get("X-Real-IP")); xri != "" && net.ParseIP(xri) != nil {
		return xri
	}
	return peer
}
