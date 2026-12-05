package auth

import (
	"net/netip"
	"strings"
	"sync"
	"time"
)

const (
	window     = 10 * time.Minute
	blockFor   = 15 * time.Minute
	ipLimit    = 5
	emailLimit = 10
	maxKeys    = 10000
	maxKeyLen  = 254
	fullRetry  = time.Minute
)

type entry struct {
	fails        []time.Time
	blockedUntil time.Time
}

// trim removes failures that left the sliding window.
func (e *entry) trim(now time.Time) {
	i := 0
	for i < len(e.fails) && now.Sub(e.fails[i]) > window {
		i++
	}
	e.fails = e.fails[i:]
}

func (e *entry) blocked(now time.Time) bool { return e.blockedUntil.After(now) }

// last returns the time of the entry's most recent activity.
func (e *entry) last() time.Time {
	t := e.blockedUntil
	if n := len(e.fails); n > 0 && e.fails[n-1].After(t) {
		t = e.fails[n-1]
	}
	return t
}

// Limiter limits login attempts per IP and per email, with sliding
// windows. IPs and emails each have their own table.
type Limiter struct {
	mu        sync.Mutex
	now       func() time.Time
	ips       map[string]*entry
	emails    map[string]*entry
	lastPurge time.Time
}

// NewLimiter creates a limiter. now lets tests inject a clock.
func NewLimiter(now func() time.Time) *Limiter {
	if now == nil {
		now = time.Now
	}
	return &Limiter{now: now, ips: map[string]*entry{}, emails: map[string]*entry{}}
}

// normIP groups IPv6 addresses by /64; IPv4 and unreadable strings are
// kept as they are.
func normIP(ip string) string {
	addr, err := netip.ParseAddr(ip)
	if err != nil {
		return truncate(ip)
	}
	addr = addr.WithZone("").Unmap()
	if addr.Is6() {
		if p, err := addr.Prefix(64); err == nil {
			return p.String()
		}
	}
	return addr.String()
}

func normEmail(email string) string {
	return truncate(strings.ToLower(strings.TrimSpace(email)))
}

func truncate(s string) string {
	if len(s) > maxKeyLen {
		return s[:maxKeyLen]
	}
	return s
}

// Attempt is atomic: if the IP or the email is blocked, it refuses and gives
// the remaining time; otherwise it records the attempt right away as a
// failure (which can trigger the block for the following callers) and
// allows it. Succeed then refunds the successful attempts. An empty email
// is not checked: only the IP is.
func (l *Limiter) Attempt(ip, email string) (ok bool, retryAfter time.Duration) {
	ip, email = normIP(ip), normEmail(email)
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	l.purge(now, false)

	if e := l.ips[ip]; e != nil && e.blocked(now) {
		retryAfter = e.blockedUntil.Sub(now)
	}
	if email != "" {
		if e := l.emails[email]; e != nil && e.blocked(now) {
			if d := e.blockedUntil.Sub(now); d > retryAfter {
				retryAfter = d
			}
		}
	}
	if retryAfter > 0 {
		return false, retryAfter
	}

	need := 0
	if l.ips[ip] == nil {
		need++
	}
	if email != "" && l.emails[email] == nil {
		need++
	}
	if !l.makeRoom(need, now) {
		return false, fullRetry // table full of blocked keys: refuse
	}
	l.record(l.ips, ip, ipLimit, now)
	if email != "" {
		l.record(l.emails, email, emailLimit, now)
	}
	return true, 0
}

// Succeed clears the failures of this IP and this email.
func (l *Limiter) Succeed(ip, email string) {
	ip, email = normIP(ip), normEmail(email)
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.ips, ip)
	if email != "" {
		delete(l.emails, email)
	}
}

func (l *Limiter) record(m map[string]*entry, key string, limit int, now time.Time) {
	e := m[key]
	if e == nil {
		e = &entry{}
		m[key] = e
	}
	e.trim(now)
	e.fails = append(e.fails, now)
	if len(e.fails) >= limit {
		e.blockedUntil = now.Add(blockFor)
		e.fails = nil
	}
}

// purge removes failures that left the window and entries that became empty.
// The full sweep is limited to once per second (unless forced):
// correctness does not depend on it, it only bounds memory.
func (l *Limiter) purge(now time.Time, force bool) {
	if !force && now.Sub(l.lastPurge) < time.Second && !now.Before(l.lastPurge) {
		return
	}
	l.lastPurge = now
	for _, m := range []map[string]*entry{l.ips, l.emails} {
		for k, e := range m {
			e.trim(now)
			if len(e.fails) == 0 && !e.blocked(now) {
				delete(m, k)
			}
		}
	}
}

// makeRoom frees room for need new keys. Order: expired or empty entries,
// then the oldest unblocked key. A blocked key is never removed: if
// everything is blocked, it returns false (fail closed).
func (l *Limiter) makeRoom(need int, now time.Time) bool {
	if len(l.ips)+len(l.emails)+need <= maxKeys {
		return true
	}
	l.purge(now, true)
	for len(l.ips)+len(l.emails)+need > maxKeys {
		var (
			oldest  time.Time
			oldestK string
			oldestM map[string]*entry
			found   bool
		)
		for _, m := range []map[string]*entry{l.ips, l.emails} {
			for k, e := range m {
				if e.blocked(now) {
					continue
				}
				if t := e.last(); !found || t.Before(oldest) {
					oldest, oldestK, oldestM, found = t, k, m, true
				}
			}
		}
		if !found {
			return false
		}
		delete(oldestM, oldestK)
	}
	return true
}
