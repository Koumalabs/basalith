package cacheaccess

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeAdmin is a Valkey in memory. Its fields are shared between the
// Services of a test (the lock is what serializes them, not the fake).
type fakeAdmin struct {
	mu    sync.Mutex
	users map[string]*fakeUser
	// calls: the methods called, in order.
	calls []string
	// counts: ClientCounts.
	counts map[string]int
	// errs: an error to return once by the named method.
	errs map[string]error
	// usersDelay widens the window between the existence check and the
	// create of two concurrent Creates.
	usersDelay time.Duration
}

type fakeUser struct {
	pw       string
	on       bool
	standard bool
	keys     int
}

func newFakeAdmin() *fakeAdmin {
	return &fakeAdmin{users: map[string]*fakeUser{}, errs: map[string]error{}, counts: map[string]int{}}
}

func (f *fakeAdmin) step(name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, name)
	if err, ok := f.errs[name]; ok {
		delete(f.errs, name)
		return err
	}
	return nil
}

func (f *fakeAdmin) called(name string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.calls {
		if c == name {
			return true
		}
	}
	return false
}

func (f *fakeAdmin) Users(ctx context.Context) ([]User, error) {
	if err := f.step("Users"); err != nil {
		return nil, err
	}
	f.mu.Lock()
	var out []User
	for n, u := range f.users {
		out = append(out, User{Name: n, On: u.on, Standard: u.standard})
	}
	delay := f.usersDelay
	f.mu.Unlock()
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	// the snapshot is taken: a delay here is the window two unlocked
	// Creates would both pass the existence check in
	time.Sleep(delay)
	return out, nil
}

func (f *fakeAdmin) ClientCounts(ctx context.Context) (map[string]int, error) {
	if err := f.step("ClientCounts"); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[string]int{}
	for k, v := range f.counts {
		out[k] = v
	}
	return out, nil
}

func (f *fakeAdmin) CreateUser(ctx context.Context, name, pw string) error {
	if err := f.step("CreateUser"); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.users[name] = &fakeUser{pw: pw, on: true, standard: true}
	return nil
}

func (f *fakeAdmin) ResetPassword(ctx context.Context, name, pw string) error {
	if err := f.step("ResetPassword"); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.users[name] = &fakeUser{pw: pw, on: true, standard: true}
	return nil
}

func (f *fakeAdmin) DisableUser(ctx context.Context, name string) error {
	if err := f.step("DisableUser"); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	u, ok := f.users[name]
	if !ok {
		return fmt.Errorf("%w: %s", ErrNotFound, name)
	}
	u.on, u.pw = false, ""
	return nil
}

func (f *fakeAdmin) DeleteKeys(ctx context.Context, name string) error {
	if err := f.step("DeleteKeys"); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if u, ok := f.users[name]; ok {
		u.keys = 0
	}
	return nil
}

func (f *fakeAdmin) RemoveUser(ctx context.Context, name string) error {
	if err := f.step("RemoveUser"); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.users, name)
	return nil
}

// fakeDates is the date table in memory.
type fakeDates struct {
	mu     sync.Mutex
	dates  map[string]time.Time
	err    error // returned by every method while set
	pruned [][]string
	now    time.Time
}

func newFakeDates() *fakeDates {
	return &fakeDates{dates: map[string]time.Time{}, now: time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)}
}

func (d *fakeDates) RecordCacheAccess(ctx context.Context, name string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.err != nil {
		return d.err
	}
	d.dates[name] = d.now
	return nil
}

func (d *fakeDates) CacheAccessDates(ctx context.Context) (map[string]time.Time, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.err != nil {
		return nil, d.err
	}
	out := map[string]time.Time{}
	for k, v := range d.dates {
		out[k] = v
	}
	return out, nil
}

func (d *fakeDates) ForgetCacheAccess(ctx context.Context, name string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.err != nil {
		return d.err
	}
	delete(d.dates, name)
	return nil
}

func (d *fakeDates) PruneCacheAccesses(ctx context.Context, keep []string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.err != nil {
		return d.err
	}
	d.pruned = append(d.pruned, append([]string(nil), keep...))
	return nil
}

// lockFile makes the lock file, as the installer layout does.
func lockFile(t *testing.T) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "cache.lock")
	require.NoError(t, os.WriteFile(p, nil, 0o660))
	return p
}

type fixture struct {
	admin *fakeAdmin
	dates *fakeDates
	lock  string
	logs  *bytes.Buffer
	svc   *Service
}

var settings = Settings{Host: "db.example.com", Port: 6380}

func newFixture(t *testing.T, s Settings) *fixture {
	t.Helper()
	fx := &fixture{admin: newFakeAdmin(), dates: newFakeDates(), lock: lockFile(t), logs: &bytes.Buffer{}}
	fx.svc = New(fx.admin, fx.dates, s, fx.lock, slog.New(slog.NewTextHandler(&syncWriter{w: fx.logs}, nil)))
	return fx
}

type syncWriter struct {
	mu sync.Mutex
	w  *bytes.Buffer
}

func (s *syncWriter) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.w.Write(p)
}

func logLines(b *bytes.Buffer) int {
	return strings.Count(b.String(), "\n")
}

func TestValidateName(t *testing.T) {
	for _, n := range []string{"shop-production", "a", "x_1"} {
		assert.NoError(t, ValidateName(n), n)
	}
	for _, n := range []string{"Shop", "1a", "a:b", "a*", strings.Repeat("a", 49)} {
		assert.ErrorIs(t, ValidateName(n), ErrInvalidName, n)
	}
	for _, n := range []string{"default", "basalith-x"} {
		assert.ErrorIs(t, ValidateName(n), ErrNameReserved, n)
	}
}

func TestCreate_Credentials(t *testing.T) {
	fx := newFixture(t, settings)
	c, err := fx.svc.Create(t.Context(), "shop")
	require.NoError(t, err)
	assert.Len(t, c.Password, 32)
	assert.Equal(t, "shop", c.Name)
	assert.Equal(t, "rediss://shop:"+c.Password+"@db.example.com:6380", c.URL)
	assert.Equal(t, "shop:", c.KeyPrefix)
	assert.Empty(t, c.CA)
	assert.False(t, c.SelfSigned)
	assert.Empty(t, c.Warning)
	assert.Equal(t, c.Password, fx.admin.users["shop"].pw)
	assert.Contains(t, fx.dates.dates, "shop")
}

func TestCreate_SelfSignedCA(t *testing.T) {
	s := settings
	s.SelfSigned = true
	s.CA = func(context.Context) []byte { return []byte("-----BEGIN CERTIFICATE-----\n") }
	fx := newFixture(t, s)
	c, err := fx.svc.Create(t.Context(), "shop")
	require.NoError(t, err)
	assert.Equal(t, "-----BEGIN CERTIFICATE-----\n", c.CA)
	assert.True(t, c.SelfSigned)
}

func TestCreate_SelfSignedNoCA(t *testing.T) {
	s := settings
	s.SelfSigned = true
	s.CA = func(context.Context) []byte { return nil }
	fx := newFixture(t, s)
	c, err := fx.svc.Create(t.Context(), "shop")
	require.NoError(t, err)
	assert.Empty(t, c.CA)
	assert.True(t, c.SelfSigned, "the mode says so even without the CA")
	assert.Equal(t, 1, logLines(fx.logs), fx.logs.String())
	assert.Contains(t, fx.logs.String(), "level=WARN")
	assert.NotContains(t, fx.logs.String(), c.Password)
}

func TestCreate_IPv6Host(t *testing.T) {
	s := settings
	s.Host = "2001:db8::1"
	fx := newFixture(t, s)
	c, err := fx.svc.Create(t.Context(), "shop")
	require.NoError(t, err)
	assert.Equal(t, "rediss://shop:"+c.Password+"@[2001:db8::1]:6380", c.URL)
}

func TestCreate_InvalidName(t *testing.T) {
	fx := newFixture(t, settings)
	_, err := fx.svc.Create(t.Context(), "Shop")
	assert.ErrorIs(t, err, ErrInvalidName)
	_, err = fx.svc.Create(t.Context(), "basalith-x")
	assert.ErrorIs(t, err, ErrNameReserved)
	assert.Empty(t, fx.admin.calls)
}

func TestCreate_Exists(t *testing.T) {
	fx := newFixture(t, settings)
	fx.admin.users["shop"] = &fakeUser{pw: "old", on: true, standard: true}
	_, err := fx.svc.Create(t.Context(), "shop")
	assert.ErrorIs(t, err, ErrExists)
	assert.Equal(t, "old", fx.admin.users["shop"].pw)
	assert.False(t, fx.admin.called("CreateUser"))
}

func TestCreate_RefusesInterruptedDelete(t *testing.T) {
	fx := newFixture(t, settings)
	fx.admin.users["shop"] = &fakeUser{on: false, standard: true}
	_, err := fx.svc.Create(t.Context(), "shop")
	assert.ErrorIs(t, err, ErrDeleting)
	assert.False(t, fx.admin.called("CreateUser"))
}

func TestCreate_DateStoreDown(t *testing.T) {
	fx := newFixture(t, settings)
	fx.dates.err = errors.New("postgres down")
	c, err := fx.svc.Create(t.Context(), "shop")
	require.NoError(t, err)
	assert.Len(t, c.Password, 32)
	assert.Equal(t, 1, logLines(fx.logs), fx.logs.String())
	assert.Contains(t, fx.logs.String(), "level=WARN")
}

func TestCreate_UserSetWarning(t *testing.T) {
	fx := newFixture(t, settings)
	fx.admin.errs["CreateUser"] = fmt.Errorf("%w: save the Valkey ACL file: %w", ErrUserSet, ErrReplied)
	c, err := fx.svc.Create(t.Context(), "shop")
	require.NoError(t, err)
	assert.Len(t, c.Password, 32)
	assert.Contains(t, c.Warning, "user file")
	assert.Contains(t, fx.dates.dates, "shop")
}

func TestCreate_Unavailable(t *testing.T) {
	fx := newFixture(t, settings)
	fx.admin.errs["Users"] = errors.New("dial unix /run/valkey.sock: connection refused")
	_, err := fx.svc.Create(t.Context(), "shop")
	assert.ErrorIs(t, err, ErrUnavailable)
	assert.False(t, fx.admin.called("CreateUser"))
}

func TestCreate_ConcurrentSameName(t *testing.T) {
	admin := newFakeAdmin()
	admin.usersDelay = 50 * time.Millisecond
	lock := lockFile(t)
	a := New(admin, newFakeDates(), settings, lock, nil)
	b := New(admin, newFakeDates(), settings, lock, nil)
	var wg sync.WaitGroup
	errs := make([]error, 2)
	pws := make([]string, 2)
	for i, s := range []*Service{a, b} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c, err := s.Create(t.Context(), "shop")
			errs[i], pws[i] = err, c.Password
		}()
	}
	wg.Wait()
	ok := 0
	for i, err := range errs {
		if err == nil {
			ok++
			assert.Equal(t, pws[i], admin.users["shop"].pw)
		} else {
			assert.ErrorIs(t, err, ErrExists)
		}
	}
	assert.Equal(t, 1, ok, "%v", errs)
}

func TestResetPassword(t *testing.T) {
	fx := newFixture(t, settings)
	fx.admin.users["shop"] = &fakeUser{pw: "old", on: true, standard: true}
	c, err := fx.svc.ResetPassword(t.Context(), "shop")
	require.NoError(t, err)
	assert.Len(t, c.Password, 32)
	assert.Equal(t, c.Password, fx.admin.users["shop"].pw)
	assert.Equal(t, "rediss://shop:"+c.Password+"@db.example.com:6380", c.URL)
	assert.Equal(t, "shop:", c.KeyPrefix)
}

func TestResetPassword_RefusesCustom(t *testing.T) {
	fx := newFixture(t, settings)
	fx.admin.users["hand"] = &fakeUser{pw: "old", on: true, standard: false}
	_, err := fx.svc.ResetPassword(t.Context(), "hand")
	assert.ErrorIs(t, err, ErrCustom)
	assert.False(t, fx.admin.called("ResetPassword"))
}

func TestResetPassword_RefusesOffAndMissing(t *testing.T) {
	fx := newFixture(t, settings)
	fx.admin.users["shop"] = &fakeUser{on: false, standard: true}
	_, err := fx.svc.ResetPassword(t.Context(), "shop")
	assert.ErrorIs(t, err, ErrDeleting)
	_, err = fx.svc.ResetPassword(t.Context(), "nope")
	assert.ErrorIs(t, err, ErrNotFound)
	assert.False(t, fx.admin.called("ResetPassword"))
}

func TestResetPassword_UserSetWarning(t *testing.T) {
	fx := newFixture(t, settings)
	fx.admin.users["shop"] = &fakeUser{pw: "old", on: true, standard: true}
	fx.admin.errs["ResetPassword"] = fmt.Errorf("%w: save the Valkey ACL file: %w", ErrUserSet, ErrReplied)
	c, err := fx.svc.ResetPassword(t.Context(), "shop")
	require.NoError(t, err)
	assert.Len(t, c.Password, 32)
	assert.Equal(t, warnResetUnsaved, c.Warning)
}

func TestResetPassword_ClientsKeptWarning(t *testing.T) {
	fx := newFixture(t, settings)
	fx.admin.users["shop"] = &fakeUser{pw: "old", on: true, standard: true}
	// the text says nothing of clients: the marker alone chooses
	fx.admin.errs["ResetPassword"] = fmt.Errorf("%w: %w: step 2: %w", ErrUserSet, ErrClientsKept, ErrReplied)
	c, err := fx.svc.ResetPassword(t.Context(), "shop")
	require.NoError(t, err)
	assert.Len(t, c.Password, 32)
	assert.Equal(t, warnResetClients, c.Warning)
}

// cancelAdmin cancels the caller's context inside a write, then lets the
// write end with err.
type cancelAdmin struct {
	*fakeAdmin
	cancel  context.CancelFunc
	err     error
	ctxDone bool
}

func (c *cancelAdmin) CreateUser(ctx context.Context, name, pw string) error {
	c.cancel()
	c.ctxDone = ctx.Err() != nil
	if err := c.fakeAdmin.CreateUser(ctx, name, pw); err != nil {
		return err
	}
	return c.err
}

func (c *cancelAdmin) DisableUser(ctx context.Context, name string) error {
	c.cancel()
	c.ctxDone = ctx.Err() != nil
	return c.fakeAdmin.DisableUser(ctx, name)
}

func TestCreate_CallerGoneAfterSetUser(t *testing.T) {
	for _, tc := range []struct {
		name    string
		err     error
		warning string
	}{
		{"set and saved", nil, ""},
		{"save cut", fmt.Errorf("%w: save the Valkey ACL file: %w", ErrUserSet, context.Canceled), warnCreateUnsaved},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fx := newFixture(t, settings)
			ctx, cancel := context.WithCancel(t.Context())
			ca := &cancelAdmin{fakeAdmin: fx.admin, cancel: cancel, err: tc.err}
			fx.svc.admin = ca
			c, err := fx.svc.Create(ctx, "shop")
			require.NoError(t, err)
			assert.False(t, ca.ctxDone, "the write runs without the caller's cancel")
			assert.Len(t, c.Password, 32)
			assert.Equal(t, c.Password, fx.admin.users["shop"].pw)
			assert.Equal(t, tc.warning, c.Warning)
			assert.Contains(t, fx.dates.dates, "shop", "the date follows")
		})
	}
}

func TestCall_UserSetBeatsCallerGone(t *testing.T) {
	fx := newFixture(t, settings)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	err := fx.svc.call(ctx, "step", ErrUnavailable, func(context.Context) error {
		return fmt.Errorf("%w: %w", ErrUserSet, context.Canceled)
	})
	assert.ErrorIs(t, err, ErrUserSet)
}

func TestDelete_CallerGoneMidway(t *testing.T) {
	fx := newFixture(t, settings)
	fx.admin.users["shop"] = &fakeUser{pw: "pw", on: true, standard: true}
	fx.dates.dates["shop"] = fx.dates.now
	ctx, cancel := context.WithCancel(t.Context())
	ca := &cancelAdmin{fakeAdmin: fx.admin, cancel: cancel}
	fx.svc.admin = ca
	require.NoError(t, fx.svc.Delete(ctx, "shop"))
	assert.False(t, ca.ctxDone)
	assert.NotContains(t, fx.admin.users, "shop")
	assert.NotContains(t, fx.dates.dates, "shop")
}

func TestDelete(t *testing.T) {
	fx := newFixture(t, settings)
	fx.admin.users["shop"] = &fakeUser{pw: "pw", on: true, standard: true, keys: 3}
	fx.dates.dates["shop"] = fx.dates.now
	require.NoError(t, fx.svc.Delete(t.Context(), "shop"))
	assert.NotContains(t, fx.admin.users, "shop")
	assert.NotContains(t, fx.dates.dates, "shop")
	assert.Equal(t, []string{"Users", "DisableUser", "DeleteKeys", "RemoveUser"}, fx.admin.calls)
}

func TestDelete_Custom(t *testing.T) {
	fx := newFixture(t, settings)
	fx.admin.users["Hand"] = &fakeUser{pw: "pw", on: true, standard: false}
	require.NoError(t, fx.svc.Delete(t.Context(), "Hand"))
	assert.NotContains(t, fx.admin.users, "Hand")
}

func TestDelete_InterruptedThenResumed(t *testing.T) {
	fx := newFixture(t, settings)
	fx.admin.users["shop"] = &fakeUser{pw: "pw", on: true, standard: true, keys: 3}
	fx.dates.dates["shop"] = fx.dates.now
	fx.admin.errs["DeleteKeys"] = fmt.Errorf("list the keys of the cache user shop: %w", context.DeadlineExceeded)

	err := fx.svc.Delete(t.Context(), "shop")
	assert.ErrorIs(t, err, ErrTimeout)
	require.Contains(t, fx.admin.users, "shop")
	assert.False(t, fx.admin.users["shop"].on)
	assert.False(t, fx.admin.called("RemoveUser"))

	list, err := fx.svc.List(t.Context())
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Equal(t, StateDeleting, list[0].State)
	assert.Equal(t, State("deleting"), list[0].State)

	require.NoError(t, fx.svc.Delete(t.Context(), "shop"))
	assert.NotContains(t, fx.admin.users, "shop")
	assert.NotContains(t, fx.dates.dates, "shop")
}

func TestDelete_KeysTimeoutIsNoOutage(t *testing.T) {
	fx := newFixture(t, settings)
	fx.admin.users["shop"] = &fakeUser{on: true, standard: true}
	fx.admin.errs["DeleteKeys"] = fmt.Errorf("list the keys of the cache user shop: %w", context.DeadlineExceeded)
	err := fx.svc.Delete(t.Context(), "shop")
	assert.ErrorIs(t, err, ErrTimeout)
	assert.NotErrorIs(t, err, ErrUnavailable)
	assert.NotContains(t, fx.logs.String(), "unreachable")
	// the next call says nothing of a return either
	require.NoError(t, fx.svc.Delete(t.Context(), "shop"))
	assert.NotContains(t, fx.logs.String(), "reachable again")
}

func TestDelete_NotFound(t *testing.T) {
	fx := newFixture(t, settings)
	assert.ErrorIs(t, fx.svc.Delete(t.Context(), "shop"), ErrNotFound)
	assert.False(t, fx.admin.called("DisableUser"))
}

func TestDelete_ForgetFailsIsALogLine(t *testing.T) {
	fx := newFixture(t, settings)
	fx.admin.users["shop"] = &fakeUser{on: true, standard: true}
	fx.dates.err = errors.New("postgres down")
	require.NoError(t, fx.svc.Delete(t.Context(), "shop"))
	assert.Equal(t, 1, logLines(fx.logs), fx.logs.String())
}

func TestDelete_ValkeyDownIsUnavailable(t *testing.T) {
	fx := newFixture(t, settings)
	fx.admin.users["shop"] = &fakeUser{on: true, standard: true}
	fx.admin.errs["RemoveUser"] = errors.New("read unix: i/o timeout")
	assert.ErrorIs(t, fx.svc.Delete(t.Context(), "shop"), ErrUnavailable)
	assert.False(t, fx.admin.users["shop"].on)
}

func TestList_SortedWithDatesAndCounts(t *testing.T) {
	fx := newFixture(t, settings)
	fx.admin.users["web"] = &fakeUser{on: true, standard: true}
	fx.admin.users["api"] = &fakeUser{on: true, standard: true}
	fx.admin.users["Hand"] = &fakeUser{on: true, standard: false}
	fx.admin.counts["api"] = 4
	created := time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC)
	fx.dates.dates["api"] = created
	fx.dates.dates["gone"] = created

	list, err := fx.svc.List(t.Context())
	require.NoError(t, err)
	require.Len(t, list, 3)
	assert.Equal(t, Access{Name: "Hand", State: StateCustom}, list[0])
	assert.Equal(t, Access{Name: "api", Clients: 4, Created: created, State: StateOK}, list[1])
	assert.Equal(t, Access{Name: "web", State: StateOK}, list[2])
	require.Len(t, fx.dates.pruned, 1)
	assert.ElementsMatch(t, []string{"Hand", "api", "web"}, fx.dates.pruned[0])
}

func TestList_DatesDown(t *testing.T) {
	fx := newFixture(t, settings)
	fx.admin.users["api"] = &fakeUser{on: true, standard: true}
	fx.dates.err = errors.New("postgres down")
	for range 3 {
		list, err := fx.svc.List(t.Context())
		require.NoError(t, err)
		require.Len(t, list, 1)
		assert.True(t, list[0].Created.IsZero())
	}
	assert.Equal(t, 1, logLines(fx.logs), fx.logs.String())
	fx.dates.err = nil
	_, err := fx.svc.List(t.Context())
	require.NoError(t, err)
	assert.Equal(t, 2, logLines(fx.logs), fx.logs.String())
}

func TestList_ValkeyDown(t *testing.T) {
	fx := newFixture(t, settings)
	fx.admin.errs["Users"] = errors.New("dial unix: connection refused")
	_, err := fx.svc.List(t.Context())
	assert.ErrorIs(t, err, ErrUnavailable)
}

func TestList_NoPruneWhileAChangeRuns(t *testing.T) {
	fx := newFixture(t, settings)
	fx.admin.users["api"] = &fakeUser{on: true, standard: true}
	release := holdLock(t, fx.lock)
	defer release()
	_, err := fx.svc.List(t.Context())
	require.NoError(t, err)
	assert.Empty(t, fx.dates.pruned)
}

// hangingDates blocks CacheAccessDates until released (or its context
// ends), and says when it is in.
type hangingDates struct {
	*fakeDates
	in      chan struct{}
	release chan struct{}
}

func (h *hangingDates) CacheAccessDates(ctx context.Context) (map[string]time.Time, error) {
	close(h.in)
	select {
	case <-h.release:
	case <-ctx.Done():
	}
	return h.fakeDates.CacheAccessDates(ctx)
}

func TestList_SlowDatesDoNotHoldACreate(t *testing.T) {
	fx := newFixture(t, settings)
	fx.admin.users["api"] = &fakeUser{on: true, standard: true}
	hd := &hangingDates{fakeDates: fx.dates, in: make(chan struct{}), release: make(chan struct{})}
	fx.svc.dates = hd
	fx.svc.lockWait = 500 * time.Millisecond

	done := make(chan error, 1)
	go func() {
		_, err := fx.svc.List(t.Context())
		done <- err
	}()
	<-hd.in
	start := time.Now()
	_, err := fx.svc.Create(t.Context(), "shop")
	require.NoError(t, err, "the List holds no lock while it reads")
	assert.Less(t, time.Since(start), 400*time.Millisecond)

	close(hd.release)
	require.NoError(t, <-done)
	// the prune read the users again, under the lock: shop keeps its date
	require.Len(t, fx.dates.pruned, 1)
	assert.ElementsMatch(t, []string{"api", "shop"}, fx.dates.pruned[0])
	assert.Contains(t, fx.dates.dates, "shop")
}

func TestErrors_ScrubPassword(t *testing.T) {
	fx := newFixture(t, settings)
	// The fake fails with the password it received.
	leaky := &leakyAdmin{fakeAdmin: fx.admin}
	fx.svc.admin = leaky
	_, err := fx.svc.Create(t.Context(), "shop")
	require.Error(t, err)
	require.NotEmpty(t, leaky.pw)
	assert.NotContains(t, err.Error(), leaky.pw)
	assert.Contains(t, err.Error(), "***")
	assert.ErrorIs(t, err, ErrReplied)

	fx.admin.users["web"] = &fakeUser{pw: "old", on: true, standard: true}
	_, err = fx.svc.ResetPassword(t.Context(), "web")
	require.Error(t, err)
	assert.NotContains(t, err.Error(), leaky.pw)
	assert.Contains(t, err.Error(), "***")
}

// leakyAdmin fails CreateUser and ResetPassword with an error that carries
// the password.
type leakyAdmin struct {
	*fakeAdmin
	pw string
}

func (l *leakyAdmin) CreateUser(ctx context.Context, name, pw string) error {
	l.pw = pw
	return fmt.Errorf("%w: ERR bad rule >%s", ErrReplied, pw)
}

func (l *leakyAdmin) ResetPassword(ctx context.Context, name, pw string) error {
	l.pw = pw
	return fmt.Errorf("set the cache user %s: dial: password %s rejected", name, pw)
}
