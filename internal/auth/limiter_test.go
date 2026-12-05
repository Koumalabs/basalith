package auth

import (
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

type fakeClock struct{ t time.Time }

func (c *fakeClock) now() time.Time          { return c.t }
func (c *fakeClock) advance(d time.Duration) { c.t = c.t.Add(d) }

func newTestLimiter() (*Limiter, *fakeClock) {
	c := &fakeClock{t: time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)}
	return NewLimiter(c.now), c
}

func TestLimiter_IPBlock(t *testing.T) {
	l, c := newTestLimiter()
	for i := 0; i < 5; i++ {
		ok, _ := l.Attempt("A", "x@example.com")
		assert.True(t, ok, "attempt %d", i+1)
		c.advance(time.Second)
	}
	ok, retry := l.Attempt("A", "x@example.com")
	assert.False(t, ok)
	assert.Greater(t, retry, 14*time.Minute-time.Second)
	assert.LessOrEqual(t, retry, 15*time.Minute)

	ok, _ = l.Attempt("B", "y@example.com")
	assert.True(t, ok)

	c.advance(16 * time.Minute)
	ok, _ = l.Attempt("A", "x@example.com")
	assert.True(t, ok)
}

func TestLimiter_EmailBlockAcrossIPs(t *testing.T) {
	l, _ := newTestLimiter()
	for i := 0; i < 10; i++ {
		ok, _ := l.Attempt(fmt.Sprintf("ip%d", i), "e@example.com")
		assert.True(t, ok)
	}
	ok, retry := l.Attempt("new-ip", "e@example.com")
	assert.False(t, ok)
	assert.Positive(t, retry)
	ok, _ = l.Attempt("new-ip", "other@example.com")
	assert.True(t, ok)
}

func TestLimiter_EmailNormalized(t *testing.T) {
	l, _ := newTestLimiter()
	variants := []string{"X@a.com", "x@a.com", " x@a.com", "x@A.com ", "\tX@a.com"}
	for i := 0; i < 10; i++ {
		ok, _ := l.Attempt(fmt.Sprintf("ip%d", i), variants[i%len(variants)])
		assert.True(t, ok)
	}
	ok, _ := l.Attempt("new-ip", "x@a.com")
	assert.False(t, ok, "variants share a single counter")
}

func TestLimiter_LongKeysTruncated(t *testing.T) {
	l, _ := newTestLimiter()
	long := string(make([]byte, 5000))
	ok, _ := l.Attempt("A", long)
	assert.True(t, ok)
	l.mu.Lock()
	for k := range l.emails {
		assert.LessOrEqual(t, len(k), maxKeyLen)
	}
	l.mu.Unlock()
}

func TestLimiter_IPv6Grouped(t *testing.T) {
	l, _ := newTestLimiter()
	for i := 0; i < 5; i++ {
		ok, _ := l.Attempt(fmt.Sprintf("2001:db8:1:2::%x", i+1), "")
		assert.True(t, ok)
	}
	ok, _ := l.Attempt("2001:db8:1:2:ffff::9", "")
	assert.False(t, ok, "same /64, same counter")
	ok, _ = l.Attempt("2001:db8:1:3::1", "")
	assert.True(t, ok, "other /64")
}

func TestLimiter_OldAttemptsExpire(t *testing.T) {
	l, c := newTestLimiter()
	for i := 0; i < 4; i++ {
		l.Attempt("A", "x@example.com")
	}
	c.advance(11 * time.Minute)
	for i := 0; i < 5; i++ {
		ok, _ := l.Attempt("A", "x@example.com")
		assert.True(t, ok, "attempts older than 10 min no longer count (%d)", i+1)
	}
	ok, _ := l.Attempt("A", "x@example.com")
	assert.False(t, ok)
}

func TestLimiter_Succeed(t *testing.T) {
	l, _ := newTestLimiter()
	for i := 0; i < 4; i++ {
		l.Attempt("A", "x@example.com")
	}
	l.Succeed("A", " X@example.com")
	for i := 0; i < 5; i++ {
		ok, _ := l.Attempt("A", "x@example.com")
		assert.True(t, ok)
	}
}

func TestLimiter_EmptyEmailAndNoCollision(t *testing.T) {
	l, _ := newTestLimiter()
	for i := 0; i < 10; i++ {
		l.Attempt("1.1.1.1", "")
	}
	ok, _ := l.Attempt("2.2.2.2", "")
	assert.True(t, ok, "an empty email does not create an email key")
	for i := 0; i < 5; i++ {
		l.Attempt("same", "other@example.com")
	}
	ok, _ = l.Attempt("zzz", "same")
	assert.True(t, ok)
}

func TestLimiter_Concurrent(t *testing.T) {
	l, _ := newTestLimiter()
	var okCount atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if ok, _ := l.Attempt("1.2.3.4", ""); ok {
				okCount.Add(1)
			}
		}()
	}
	wg.Wait()
	assert.EqualValues(t, 5, okCount.Load())
}

func TestLimiter_FullOfBlockedFailsClosed(t *testing.T) {
	l, _ := newTestLimiter()
	for i := 0; i < maxKeys; i++ {
		for j := 0; j < 5; j++ {
			l.Attempt(fmt.Sprintf("ip%d", i), "")
		}
	}
	ok, retry := l.Attempt("another-ip", "")
	assert.False(t, ok)
	assert.Equal(t, time.Minute, retry)
	ok, _ = l.Attempt("ip0", "")
	assert.False(t, ok)
}

func TestLimiter_BlockedKeySurvivesFlood(t *testing.T) {
	l, c := newTestLimiter()
	for j := 0; j < 5; j++ {
		l.Attempt("victim", "")
	}
	for i := 0; i < maxKeys+500; i++ {
		l.Attempt(fmt.Sprintf("ip%d", i), "")
		c.advance(time.Millisecond)
	}
	ok, _ := l.Attempt("victim", "")
	assert.False(t, ok, "a blocked key is never evicted")
	l.mu.Lock()
	n := len(l.ips) + len(l.emails)
	l.mu.Unlock()
	assert.LessOrEqual(t, n, maxKeys)
}

func TestLimiter_PurgeExpired(t *testing.T) {
	l, c := newTestLimiter()
	for i := 0; i < 100; i++ {
		l.Attempt(fmt.Sprintf("ip%d", i), "")
	}
	c.advance(30 * time.Minute)
	l.Attempt("z", "")
	l.mu.Lock()
	n := len(l.ips)
	l.mu.Unlock()
	assert.Equal(t, 1, n)
}
