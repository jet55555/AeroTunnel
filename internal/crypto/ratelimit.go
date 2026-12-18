package crypto

import (
	"net"
	"strings"
	"sync"
	"time"
)

type loginBucket struct {
	fails       int
	firstFailAt time.Time
	lockedUntil time.Time
}

// LoginLimiter protects Web management login endpoints against brute-force password guessing.
type LoginLimiter struct {
	mu          sync.Mutex
	maxFails    int
	window      time.Duration
	lockout     time.Duration
	buckets     map[string]*loginBucket
	lastCleanup time.Time
}

func NewLoginLimiter(maxFails int, window, lockout time.Duration) *LoginLimiter {
	if maxFails <= 0 {
		maxFails = 5
	}
	if window <= 0 {
		window = 10 * time.Minute
	}
	if lockout <= 0 {
		lockout = 15 * time.Minute
	}
	return &LoginLimiter{
		maxFails:    maxFails,
		window:      window,
		lockout:     lockout,
		buckets:     make(map[string]*loginBucket),
		lastCleanup: time.Now(),
	}
}

func extractClientIP(remoteAddr string) string {
	remoteAddr = strings.TrimSpace(remoteAddr)
	if h, _, err := net.SplitHostPort(remoteAddr); err == nil && h != "" {
		return h
	}
	return remoteAddr
}

// Check returns (allowed, retryAfterSeconds) before verifying credentials.
func (l *LoginLimiter) Check(remoteAddr string) (bool, int) {
	ip := extractClientIP(remoteAddr)
	now := time.Now()

	l.mu.Lock()
	defer l.mu.Unlock()

	if now.Sub(l.lastCleanup) > 5*time.Minute && len(l.buckets) > 64 {
		l.cleanupLocked(now)
	}

	b, ok := l.buckets[ip]
	if !ok {
		return true, 0
	}
	if !b.lockedUntil.IsZero() && now.Before(b.lockedUntil) {
		sec := int(b.lockedUntil.Sub(now).Seconds()) + 1
		return false, sec
	}
	if !b.lockedUntil.IsZero() && !now.Before(b.lockedUntil) {
		delete(l.buckets, ip)
		return true, 0
	}
	return true, 0
}

// RecordFailure increments failure count for remoteAddr and triggers lockout if maxFails reached.
func (l *LoginLimiter) RecordFailure(remoteAddr string) (locked bool, retryAfterSec int) {
	ip := extractClientIP(remoteAddr)
	now := time.Now()

	l.mu.Lock()
	defer l.mu.Unlock()

	if len(l.buckets) > 4096 {
		l.cleanupLocked(now)
	}

	b, ok := l.buckets[ip]
	if !ok || now.Sub(b.firstFailAt) > l.window {
		b = &loginBucket{fails: 1, firstFailAt: now}
		l.buckets[ip] = b
	} else {
		b.fails++
	}
	if b.fails >= l.maxFails {
		b.lockedUntil = now.Add(l.lockout)
		return true, int(l.lockout.Seconds())
	}
	return false, 0
}

// RecordSuccess clears any accumulated failure history for remoteAddr.
func (l *LoginLimiter) RecordSuccess(remoteAddr string) {
	ip := extractClientIP(remoteAddr)
	l.mu.Lock()
	delete(l.buckets, ip)
	l.mu.Unlock()
}

func (l *LoginLimiter) cleanupLocked(now time.Time) {
	l.lastCleanup = now
	for ip, b := range l.buckets {
		if (!b.lockedUntil.IsZero() && now.After(b.lockedUntil)) ||
			(b.lockedUntil.IsZero() && now.Sub(b.firstFailAt) > l.window) {
			delete(l.buckets, ip)
		}
	}
}
