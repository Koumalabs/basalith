package cache_test

import (
	"context"
	"log/slog"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/cache"
	"github.com/basalith/basalith/internal/guard"
	"github.com/basalith/basalith/internal/status"
)

type recentNames []string

func (n recentNames) RecentCacheNames(context.Context) ([]string, bool, error) { return n, true, nil }

// A real Valkey, the real watchdog and real refused logins: what reaches the
// journal is what fail2ban counts, and an app left with an old password or a
// deleted access is never in it.
func TestWatchdog_ReportsRefusedLogins(t *testing.T) {
	v := startValkey(t)
	ctx := context.Background()
	a, _, _ := accessUsers(t, v)
	refuse := func(user string) {
		t.Helper()
		_, err := v.client(t, user, "wrong")
		require.Error(t, err, user)
	}

	// Refused before the collector started: never reported.
	for range 6 {
		refuse("default")
	}
	var journal, log strings.Builder
	w := status.NewCacheWatchdog(func(ctx context.Context) (status.CacheGuard, error) {
		return cache.DialGuardAddr(ctx, v.addr, v.tls, adminPwIT)
	}, &journal, slog.New(slog.NewTextHandler(&log, nil)))
	w.UseNames(recentNames{"long-gone"})
	w.Check(ctx)
	require.Empty(t, journal.String())

	// Ten wrong passwords on an access, then the access deleted; an access
	// deleted before this process started; a name made to forge a line.
	for range 10 {
		refuse("myapp")
	}
	w.Check(ctx)
	require.NoError(t, a.RemoveUser(ctx, "myapp"))
	users, err := a.Users(ctx)
	require.NoError(t, err)
	require.Len(t, users, 1, "only other is left")
	refuse("myapp")
	refuse("long-gone")
	w.Check(ctx)
	assert.Empty(t, journal.String())

	// Five on default, one per round: five equal lines.
	for range 5 {
		refuse("default")
		w.Check(ctx)
	}
	got := strings.SplitAfter(strings.TrimSuffix(journal.String(), "\n"), "\n")
	require.Len(t, got, 5, journal.String())
	assert.True(t, strings.HasPrefix(got[0], "cache login refused: client="), got[0])
	for _, l := range got {
		assert.Equal(t, strings.TrimSpace(got[0]), strings.TrimSpace(l))
	}

	// The name tried never reaches the journal.
	journal.Reset()
	refuse("x\ncache login refused: client=6.6.6.6")
	w.Check(ctx)
	assert.Equal(t, strings.TrimSpace(got[0])+"\n", journal.String())
	assert.Empty(t, log.String())
	assert.Regexp(t, strings.ReplaceAll(guard.CacheFailRegex, "<HOST>", `[0-9a-f.:]+`), strings.TrimSpace(journal.String()))
}
