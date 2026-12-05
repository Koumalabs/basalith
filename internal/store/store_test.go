package store

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/testenv"
)

const testPassword = "a-long-password-here"

func openStore(t *testing.T) (*Store, *testenv.Stack, context.Context) {
	t.Helper()
	s := testenv.StartStack(t)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	t.Cleanup(cancel)
	st, err := Open(ctx, s.AdminDSN)
	require.NoError(t, err)
	t.Cleanup(st.Close)
	return st, s, ctx
}

func TestOpen_CreatesDatabaseIdempotent(t *testing.T) {
	s := testenv.StartStack(t)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	var wg sync.WaitGroup
	errs := make([]error, 2)
	stores := make([]*Store, 2)
	for i := range errs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			stores[i], errs[i] = Open(ctx, s.AdminDSN)
		}()
	}
	wg.Wait()
	for i := range errs {
		require.NoError(t, errs[i], "Open concurrent n°%d", i)
		defer stores[i].Close()
	}
	third, err := Open(ctx, s.AdminDSN)
	require.NoError(t, err)
	defer third.Close()

	admin, err := pgxpool.New(ctx, s.AdminDSN)
	require.NoError(t, err)
	defer admin.Close()
	var can bool
	require.NoError(t, admin.QueryRow(ctx,
		`SELECT has_database_privilege('public', 'basalith', 'CONNECT')`).Scan(&can))
	require.False(t, can)
}

func TestAdmins(t *testing.T) {
	st, _, ctx := openStore(t)

	has, err := st.HasAdmin(ctx)
	require.NoError(t, err)
	require.False(t, has, "no account")
	require.NoError(t, st.CreateAdmin(ctx, "  Admin@Example.com ", testPassword))
	has, err = st.HasAdmin(ctx)
	require.NoError(t, err)
	require.True(t, has)
	a, err := st.AdminByEmail(ctx, "admin@example.com")
	require.NoError(t, err)
	require.Equal(t, "admin@example.com", a.Email)
	require.NotZero(t, a.ID)
	require.True(t, strings.HasPrefix(a.PasswordHash, "$argon2id$"))
	require.NotContains(t, a.PasswordHash, testPassword)

	require.ErrorIs(t, st.CreateAdmin(ctx, "ADMIN@EXAMPLE.COM", testPassword), ErrAdminExists)
	_, err = st.AdminByEmail(ctx, "unknown@example.com")
	require.ErrorIs(t, err, ErrAdminNotFound)

	require.Error(t, st.CreateAdmin(ctx, "no-at-sign", testPassword))
	require.Error(t, st.CreateAdmin(ctx, "court@example.com", "court"))

	require.ErrorIs(t, st.SetAdminPassword(ctx, "unknown@example.com", testPassword), ErrAdminNotFound)
}

func newAdmin(t *testing.T, ctx context.Context, st *Store, email string) Admin {
	t.Helper()
	require.NoError(t, st.CreateAdmin(ctx, email, testPassword))
	a, err := st.AdminByEmail(ctx, email)
	require.NoError(t, err)
	return a
}

func TestSessions_Expiry(t *testing.T) {
	st, _, ctx := openStore(t)
	a := newAdmin(t, ctx, st, "exp@example.com")
	base := time.Now().UTC().Truncate(time.Second)
	clock := base
	st.now = func() time.Time { return clock }

	token, csrf, err := st.CreateSession(ctx, a.ID)
	require.NoError(t, err)
	require.NotEmpty(t, csrf)
	sess, err := st.LookupSession(ctx, token, true)
	require.NoError(t, err)
	require.Equal(t, a.ID, sess.AdminID)
	require.Equal(t, "exp@example.com", sess.Email)
	require.Equal(t, csrf, sess.CSRF)
	require.True(t, sess.ExpiresAt.After(base))

	// Inactivity of 12 h 1 min.
	clock = base.Add(12*time.Hour + time.Minute)
	_, err = st.LookupSession(ctx, token, true)
	require.ErrorIs(t, err, ErrSessionNotFound)
	require.Zero(t, countSessions(t, ctx, st))

	// Activity every 11 h: holds up to 7 days, then expires.
	clock = base
	token, _, err = st.CreateSession(ctx, a.ID)
	require.NoError(t, err)
	for h := 11; h <= 7*24-1; h += 11 {
		clock = base.Add(time.Duration(h) * time.Hour)
		_, err = st.LookupSession(ctx, token, true)
		require.NoError(t, err, "at +%d h", h)
	}
	clock = base.Add(7*24*time.Hour + time.Minute)
	_, err = st.LookupSession(ctx, token, true)
	require.ErrorIs(t, err, ErrSessionNotFound)
	require.Zero(t, countSessions(t, ctx, st))
}

func TestSessions_DeleteAndInvalidToken(t *testing.T) {
	st, _, ctx := openStore(t)
	a := newAdmin(t, ctx, st, "del@example.com")
	token, _, err := st.CreateSession(ctx, a.ID)
	require.NoError(t, err)
	require.NoError(t, st.DeleteSession(ctx, token))
	_, err = st.LookupSession(ctx, token, true)
	require.ErrorIs(t, err, ErrSessionNotFound)
	require.NoError(t, st.DeleteSession(ctx, token))

	for _, bad := range []string{"", "abc", "!!!", strings.Repeat("A", 44), strings.Repeat("A", 43) + "="} {
		_, err = st.LookupSession(ctx, bad, true)
		require.ErrorIs(t, err, ErrSessionNotFound, bad)
	}
}

func TestSessions_CreateDeletesExpired(t *testing.T) {
	st, _, ctx := openStore(t)
	a := newAdmin(t, ctx, st, "purge@example.com")
	base := time.Now().UTC().Truncate(time.Second)
	clock := base
	st.now = func() time.Time { return clock }
	_, _, err := st.CreateSession(ctx, a.ID)
	require.NoError(t, err)
	clock = base.Add(13 * time.Hour)
	_, _, err = st.CreateSession(ctx, a.ID)
	require.NoError(t, err)
	require.Equal(t, 1, countSessions(t, ctx, st))
}

func TestSessions_TokenNotStored(t *testing.T) {
	st, _, ctx := openStore(t)
	a := newAdmin(t, ctx, st, "tok@example.com")
	token, csrf, err := st.CreateSession(ctx, a.ID)
	require.NoError(t, err)
	require.NotEqual(t, token, csrf)

	rows, err := st.pool.Query(ctx, `SELECT s::text FROM sessions s`)
	require.NoError(t, err)
	defer rows.Close()
	n := 0
	for rows.Next() {
		var row string
		require.NoError(t, rows.Scan(&row))
		require.NotContains(t, row, token)
		n++
	}
	require.NoError(t, rows.Err())
	require.Equal(t, 1, n)
}

func TestSetAdminPassword_RevokesSessions(t *testing.T) {
	st, _, ctx := openStore(t)
	a := newAdmin(t, ctx, st, "rev@example.com")
	other := newAdmin(t, ctx, st, "other@example.com")
	token, _, err := st.CreateSession(ctx, a.ID)
	require.NoError(t, err)
	otherToken, _, err := st.CreateSession(ctx, other.ID)
	require.NoError(t, err)

	require.NoError(t, st.SetAdminPassword(ctx, "REV@example.com", "another-password-here"))
	_, err = st.LookupSession(ctx, token, true)
	require.ErrorIs(t, err, ErrSessionNotFound)
	_, err = st.LookupSession(ctx, otherToken, true)
	require.NoError(t, err)

	got, err := st.AdminByEmail(ctx, "rev@example.com")
	require.NoError(t, err)
	require.NotEqual(t, a.PasswordHash, got.PasswordHash)
	require.Error(t, st.SetAdminPassword(ctx, "rev@example.com", "court"))
}

func countSessions(t *testing.T, ctx context.Context, st *Store) int {
	t.Helper()
	var n int
	require.NoError(t, st.pool.QueryRow(ctx, `SELECT count(*) FROM sessions`).Scan(&n))
	return n
}

func lastSeen(t *testing.T, ctx context.Context, st *Store) time.Time {
	t.Helper()
	var ts time.Time
	require.NoError(t, st.pool.QueryRow(ctx, `SELECT last_seen_at FROM sessions`).Scan(&ts))
	return ts.UTC()
}

func TestSessions_PollDoesNotTouch(t *testing.T) {
	st, _, ctx := openStore(t)
	a := newAdmin(t, ctx, st, "poll@example.com")
	base := time.Now().UTC().Truncate(time.Second)
	clock := base
	st.now = func() time.Time { return clock }
	token, _, err := st.CreateSession(ctx, a.ID)
	require.NoError(t, err)

	// Poll: last_seen_at does not advance.
	clock = base.Add(time.Hour)
	_, err = st.LookupSession(ctx, token, false)
	require.NoError(t, err)
	require.True(t, lastSeen(t, ctx, st).Equal(base), "poll: last_seen_at = %v", lastSeen(t, ctx, st))

	// Normal request: last_seen_at advances.
	clock = base.Add(2 * time.Hour)
	_, err = st.LookupSession(ctx, token, true)
	require.NoError(t, err)
	require.True(t, lastSeen(t, ctx, st).Equal(clock), "request: last_seen_at = %v", lastSeen(t, ctx, st))

	// Polls only for more than 12 h: the session expires anyway.
	for h := 3; h <= 14; h++ {
		clock = base.Add(time.Duration(h) * time.Hour)
		_, err = st.LookupSession(ctx, token, false)
		require.NoError(t, err, "at +%d h", h)
	}
	clock = base.Add(14*time.Hour + time.Minute)
	_, err = st.LookupSession(ctx, token, false)
	require.ErrorIs(t, err, ErrSessionNotFound)
	require.Zero(t, countSessions(t, ctx, st))
}
