package status

import (
	"context"
	"errors"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/cache"
	"github.com/basalith/basalith/internal/guard"
	"github.com/basalith/basalith/internal/store"
)

// fakeNames answers like the store: the names of the recent accesses.
type fakeNames struct {
	names   []string
	partial bool // the memory does not cover 30 days yet
	err     error
	hang    bool
	n       int
}

func (f *fakeNames) RecentCacheNames(ctx context.Context) ([]string, bool, error) {
	f.n++
	if f.hang {
		<-ctx.Done()
		return nil, false, ctx.Err()
	}
	return f.names, !f.partial, f.err
}

func refusal(user, ip string) cache.RefusedLogin {
	r := cache.RefusedLogin{User: user}
	if ip != "" {
		r.Client = netip.MustParseAddr(ip)
	}
	return r
}

func replies(rounds ...[]cache.RefusedLogin) []loginReply {
	var out []loginReply
	for _, r := range rounds {
		out = append(out, loginReply{refused: r})
	}
	return out
}

func lines(ips ...string) string {
	var b strings.Builder
	for _, ip := range ips {
		b.WriteString(guard.CacheRefusalLine(netip.MustParseAddr(ip)))
	}
	return b.String()
}

// newLoginEnv: a watchdog past its first round, with a readable store.
func newLoginEnv(t *testing.T, g *fakeGuard, names *fakeNames) *wdEnv {
	t.Helper()
	e := newWdEnv(g)
	e.w.UseNames(names)
	g.logins = append([]loginReply{{}}, g.logins...)
	e.w.Check(context.Background())
	require.Empty(t, e.lines.String())
	return e
}

func TestLogins_UnknownNamesAreReported(t *testing.T) {
	names := &fakeNames{names: []string{"deleted"}}
	e := newLoginEnv(t, &fakeGuard{accesses: []string{"myapp"}, logins: replies([]cache.RefusedLogin{
		refusal("default", "203.0.113.1"),
		refusal("basalith-admin", "203.0.113.2"),
		refusal("nobody", "2001:db8::5"),
		refusal("myapp", "203.0.113.4"),
		refusal("deleted", "203.0.113.5"),
	})}, names)
	e.w.Check(context.Background())
	assert.Equal(t, lines("203.0.113.1", "203.0.113.2", "2001:db8::5"), e.lines.String())
	assert.Empty(t, e.log.String())

	// Nothing new: nothing written again.
	e.w.Check(context.Background())
	assert.Equal(t, 3, strings.Count(e.lines.String(), "\n"))
	assert.Equal(t, 1, names.n, "Postgres is asked only when a login was refused on an unknown name")
}

// An access deleted while the collector runs, before any pass wrote it.
func TestLogins_AccessSeenEarlier(t *testing.T) {
	g := &fakeGuard{accesses: []string{"myapp"}, logins: replies([]cache.RefusedLogin{refusal("myapp", "203.0.113.4")})}
	names := &fakeNames{}
	e := newLoginEnv(t, g, names)
	g.accesses = nil
	e.w.Check(context.Background())
	assert.Empty(t, e.lines.String())
	assert.Zero(t, names.n)
	assert.Contains(t, e.w.SeenNames(), "myapp")
}

// Past 30 days the process forgets a deleted access, like the store.
func TestLogins_AccessForgotten(t *testing.T) {
	g := &fakeGuard{logins: replies([]cache.RefusedLogin{refusal("old", "203.0.113.4")})}
	e := newLoginEnv(t, g, &fakeNames{})
	e.w.seen = map[string]time.Time{"old": time.Now().Add(-store.CacheNamesKept - time.Minute)}
	e.w.Check(context.Background())
	assert.Equal(t, lines("203.0.113.4"), e.lines.String())
	assert.Empty(t, e.w.SeenNames())
}

// The first read of a connection returns what piled up while nobody read:
// entries of any age, merged over 60 seconds. They are dropped.
func TestLogins_FirstReadOfAConnectionIsDropped(t *testing.T) {
	old := []cache.RefusedLogin{refusal("default", "203.0.113.1")}
	g := &fakeGuard{accesses: []string{"myapp"}, logins: replies(old, nil, old, old)}
	e := newWdEnv(g)
	e.w.UseNames(&fakeNames{})
	e.w.Check(context.Background())
	assert.Empty(t, e.lines.String(), "first connection")
	assert.Contains(t, e.w.SeenNames(), "myapp", "its accesses count all the same")
	e.w.Check(context.Background())

	g.pings, g.n = []error{errors.New("i/o timeout"), nil}, 0
	e.w.Check(context.Background())
	require.Equal(t, 1, g.closed)
	e.w.Check(context.Background())
	assert.Empty(t, e.lines.String(), "after a reconnection")
	e.w.Check(context.Background())
	assert.Equal(t, lines("203.0.113.1"), e.lines.String())
}

// A failed first read does not count as the first read.
func TestLogins_FirstReadFails(t *testing.T) {
	old := []cache.RefusedLogin{refusal("default", "203.0.113.1")}
	g := &fakeGuard{logins: []loginReply{{err: errors.New("boom")}, {refused: old}}}
	e := newWdEnv(g)
	e.w.UseNames(&fakeNames{})
	e.w.Check(context.Background())
	e.w.Check(context.Background())
	assert.Empty(t, e.lines.String())
	assert.Equal(t, 1, strings.Count(e.log.String(), "step=cache_logins"))
}

// Doubt bans nobody: without the names of the recent accesses, nothing says
// that a name was never one. One log line for the whole outage.
func TestLogins_NamesUnreadable(t *testing.T) {
	r := []cache.RefusedLogin{refusal("default", "203.0.113.1")}
	g := &fakeGuard{logins: replies(nil, r, r, r, r, r)}
	e := newWdEnv(g)
	e.w.Check(context.Background())
	e.w.Check(context.Background()) // Postgres not open yet
	names := &fakeNames{err: errors.New("database down")}
	e.w.UseNames(names)
	e.w.Check(context.Background())
	e.w.Check(context.Background())
	assert.Empty(t, e.lines.String())
	assert.Equal(t, 1, strings.Count(e.log.String(), "step=cache_logins"), e.log.String())
	assert.NotContains(t, e.log.String(), "203.0.113.1")

	names.err = nil
	e.w.Check(context.Background())
	assert.Equal(t, lines("203.0.113.1"), e.lines.String(), "the refusals of the outage are dropped")
	names.err = errors.New("database down again")
	e.w.Check(context.Background())
	assert.Equal(t, 2, strings.Count(e.log.String(), "step=cache_logins"))
}

// Postgres that hangs leaves the watchdog time for its own duty.
func TestLogins_NamesHang(t *testing.T) {
	g := &fakeGuard{logins: replies([]cache.RefusedLogin{refusal("default", "203.0.113.1")})}
	e := newLoginEnv(t, g, &fakeNames{hang: true})
	t0 := time.Now()
	e.w.Check(context.Background())
	assert.Less(t, time.Since(t0), 1500*time.Millisecond)
	assert.Empty(t, e.lines.String())
	g.pings, g.n = []error{cache.ErrBusy}, 0
	e.w.Check(context.Background())
	assert.Equal(t, store.CacheScriptKilled, e.w.Event())
}

func TestLogins_LocalClientsSkipped(t *testing.T) {
	names := &fakeNames{}
	e := newLoginEnv(t, &fakeGuard{logins: replies([]cache.RefusedLogin{
		refusal("default", ""), refusal("default", "127.0.0.1"), refusal("default", "::1"),
	})}, names)
	e.w.Check(context.Background())
	assert.Empty(t, e.lines.String())
	assert.Zero(t, names.n)
}

// One client that goes through many names is banned by five of them.
func TestLogins_FiveLinesPerAddress(t *testing.T) {
	var many []cache.RefusedLogin
	for range 8 {
		many = append(many, refusal("a", "203.0.113.1"))
	}
	many = append(many, refusal("b", "203.0.113.2"))
	e := newLoginEnv(t, &fakeGuard{logins: replies(many)}, &fakeNames{})
	e.w.Check(context.Background())
	assert.Equal(t, 5, strings.Count(e.lines.String(), "=203.0.113.1\n"))
	assert.Equal(t, 1, strings.Count(e.lines.String(), "=203.0.113.2\n"))
}

// While a script blocks Valkey the log is not read.
func TestLogins_NotReadWhileBusy(t *testing.T) {
	g := &fakeGuard{pings: []error{cache.ErrBusy}}
	e := newWdEnv(g)
	e.w.Check(context.Background())
	assert.Zero(t, g.reads)
	assert.Equal(t, store.CacheScriptKilled, e.w.Event())
}

// A script can start between the PING and the read: not a failure to log.
func TestLogins_BusyMeanwhile(t *testing.T) {
	e := newWdEnv(&fakeGuard{logins: []loginReply{{err: cache.ErrBusy}}})
	e.w.Check(context.Background())
	assert.Empty(t, e.log.String())
}

// Quiet rounds during an outage of Postgres do not end it: still one line.
func TestLogins_NamesUnreadableWithQuietRounds(t *testing.T) {
	r := []cache.RefusedLogin{refusal("default", "203.0.113.1")}
	g := &fakeGuard{logins: replies(r, nil, r, nil, r)}
	e := newLoginEnv(t, g, &fakeNames{err: errors.New("database down")})
	for range 5 {
		e.w.Check(context.Background())
	}
	assert.Equal(t, 1, strings.Count(e.log.String(), "step=cache_logins"), e.log.String())
}

// Valkey that refuses the read: one line, then again after a good read.
func TestLogins_ReadFails(t *testing.T) {
	bad := loginReply{err: errors.New("boom")}
	e := newLoginEnv(t, &fakeGuard{logins: []loginReply{bad, bad, {}, bad}}, &fakeNames{})
	for range 4 {
		e.w.Check(context.Background())
	}
	assert.Equal(t, 2, strings.Count(e.log.String(), "step=cache_logins"), e.log.String())
}

// After an update of a server whose cache was on, a name that could be an
// access deleted before it is in doubt for 30 days. A name no access can have
// is not.
func TestLogins_PartialMemory(t *testing.T) {
	e := newLoginEnv(t, &fakeGuard{logins: replies([]cache.RefusedLogin{
		refusal("default", "203.0.113.1"),
		refusal("basalith-admin", "203.0.113.2"),
		refusal("Root", "203.0.113.3"),
		refusal("", "203.0.113.4"),
		refusal("shop-production", "203.0.113.5"),
	})}, &fakeNames{partial: true})
	e.w.Check(context.Background())
	assert.Equal(t, lines("203.0.113.1", "203.0.113.2", "203.0.113.3", "203.0.113.4"), e.lines.String())
}
