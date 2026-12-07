package cli

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/basalith/basalith/internal/cacheaccess"
	"github.com/basalith/basalith/internal/poolersetup"
)

type fakeCache struct {
	calls []string
	list  []cacheaccess.Access
	creds cacheaccess.Credentials
	err   error
}

func (f *fakeCache) List(context.Context) ([]cacheaccess.Access, error) {
	f.calls = append(f.calls, "list")
	return f.list, f.err
}

func (f *fakeCache) Create(_ context.Context, n string) (cacheaccess.Credentials, error) {
	f.calls = append(f.calls, "create "+n)
	if f.err != nil {
		return cacheaccess.Credentials{}, f.err
	}
	return f.creds, nil
}

func (f *fakeCache) ResetPassword(_ context.Context, n string) (cacheaccess.Credentials, error) {
	f.calls = append(f.calls, "password "+n)
	if f.err != nil {
		return cacheaccess.Credentials{}, f.err
	}
	return f.creds, nil
}

func (f *fakeCache) Delete(_ context.Context, n string) error {
	f.calls = append(f.calls, "delete "+n)
	return f.err
}

type cacheRun struct {
	out, err string
	code     int
	cleaned  int
	opened   int
}

// runCache runs a command with f as the cache service; openErr is what
// Deps.CacheAccess returns (cacheaccess.ErrOff: the module is off).
func runCache(t *testing.T, f *fakeCache, openErr error, in string, args ...string) cacheRun {
	t.Helper()
	var r cacheRun
	var out, errb bytes.Buffer
	root := NewRootCommand(Deps{
		Out: &out, Err: &errb, In: strings.NewReader(in),
		IsRoot: func() bool { return true },
		CacheAccess: func(context.Context) (CacheAccessService, func(), error) {
			r.opened++
			if openErr != nil {
				return nil, nil, openErr
			}
			return f, func() { r.cleaned++ }, nil
		},
	})
	root.SetArgs(args)
	r.code = Run(context.Background(), root)
	r.out, r.err = out.String(), errb.String()
	return r
}

// stdinTerminal makes the standard input a terminal (true) or not for the
// test.
func stdinTerminal(t *testing.T, yes bool) {
	old := stdinIsTerminal
	stdinIsTerminal = func(io.Reader) bool { return yes }
	t.Cleanup(func() { stdinIsTerminal = old })
}

const cacheNoticeLine = "Password shown only once: copy these lines into Vercel (Settings → Environment Variables), for the environment of this access. Every key must start with REDIS_KEY_PREFIX.\n"

var domainCreds = cacheaccess.Credentials{Name: "pilot", Password: "C4chePw", URL: "rediss://pilot:C4chePw@db.example.com:6380", KeyPrefix: "pilot:"}

func TestCacheList_Table(t *testing.T) {
	created := time.Date(2026, 12, 6, 10, 0, 0, 0, time.Local)
	f := &fakeCache{list: []cacheaccess.Access{
		{Name: "shop", Clients: 3, Created: created, State: cacheaccess.StateOK},
		{Name: "legacy", Clients: 0, State: cacheaccess.StateCustom},
		{Name: "old", Clients: 0, Created: created, State: cacheaccess.StateDeleting},
	}}
	r := runCache(t, f, nil, "", "cache", "list")
	assert.Equal(t, 0, r.code, r.err)
	want := "NAME    CLIENTS  CREATED     STATE\n" +
		"shop    3        2026-12-06\n" +
		"legacy  0        —           custom rules\n" +
		"old     0        2026-12-06  deletion not finished\n"
	assert.Equal(t, want, r.out)
	assert.Empty(t, r.err)
	assert.Equal(t, 1, r.cleaned)
}

func TestCacheList_Empty(t *testing.T) {
	r := runCache(t, &fakeCache{}, nil, "", "cache", "list")
	assert.Equal(t, 0, r.code)
	assert.Equal(t, "No cache access. Create the first one: sudo basalith cache create <name>\n", r.out)
}

func TestCacheCreate_Output(t *testing.T) {
	f := &fakeCache{creds: domainCreds}
	r := runCache(t, f, nil, "", "cache", "create", "pilot")
	assert.Equal(t, 0, r.code, r.err)
	assert.Equal(t, "REDIS_URL=rediss://pilot:C4chePw@db.example.com:6380\nREDIS_KEY_PREFIX=pilot:\n", r.out)
	assert.Equal(t, cacheNoticeLine, r.err)
	assert.Equal(t, []string{"create pilot"}, f.calls)
}

func TestCachePassword_Output(t *testing.T) {
	f := &fakeCache{creds: domainCreds}
	r := runCache(t, f, nil, "", "cache", "password", "pilot")
	assert.Equal(t, 0, r.code, r.err)
	assert.Equal(t, "REDIS_URL=rediss://pilot:C4chePw@db.example.com:6380\nREDIS_KEY_PREFIX=pilot:\n", r.out)
	assert.Equal(t, cacheNoticeLine, r.err)
	assert.Equal(t, []string{"password pilot"}, f.calls)
}

func TestCacheCreate_Warning(t *testing.T) {
	c := domainCreds
	c.Warning = "The access works with this password, but Valkey could not save its user file."
	r := runCache(t, &fakeCache{creds: c}, nil, "", "cache", "create", "pilot")
	assert.Equal(t, 0, r.code)
	assert.Equal(t, cacheNoticeLine+"Warning: "+c.Warning+"\n", r.err)
}

// Self-signed mode: the application needs REDIS_CA, and the CLI says
// where to take it (the console gives it too), CA read or not.
func TestCacheCreate_SelfSignedNamesREDIS_CA(t *testing.T) {
	ca := cacheaccess.Credentials{Name: "pilot", Password: "C4chePw", URL: "rediss://pilot:C4chePw@203.0.113.10:6380", KeyPrefix: "pilot:", CA: "-----BEGIN CERTIFICATE-----\n", SelfSigned: true}
	for _, sub := range []string{"create", "password"} {
		r := runCache(t, &fakeCache{creds: ca}, nil, "", "cache", sub, "pilot")
		assert.Equal(t, 0, r.code, r.err)
		assert.Equal(t, cacheNoticeLine+cacheCANotice+"\n", r.err, sub)
	}
	ca6 := ca
	ca6.URL = "rediss://pilot:C4chePw@[2001:db8::1]:6380"
	r := runCache(t, &fakeCache{creds: ca6}, nil, "", "cache", "create", "pilot")
	assert.Equal(t, cacheNoticeLine+cacheCANotice+"\n", r.err)

	// The warning comes after the notice.
	ca.Warning = "Valkey could not save."
	r = runCache(t, &fakeCache{creds: ca}, nil, "", "cache", "create", "pilot")
	assert.Equal(t, cacheNoticeLine+cacheCANotice+"\nWarning: Valkey could not save.\n", r.err)

	// Not self-signed: a domain, or a provided certificate on an IP address.
	for _, u := range []string{"rediss://pilot:C4chePw@db.example.com:6380", "rediss://pilot:C4chePw@203.0.113.10:6380", "rediss://pilot:C4chePw@[2001:db8::1]:6380"} {
		c := domainCreds
		c.URL = u
		r = runCache(t, &fakeCache{creds: c}, nil, "", "cache", "create", "pilot")
		assert.Equal(t, cacheNoticeLine, r.err, u)
	}
}

// Self-signed mode with a certificate the service could not read: the
// notice stays, and one line says to copy the certificate by hand.
func TestCacheCreate_SelfSignedWithoutCA(t *testing.T) {
	c := cacheaccess.Credentials{Name: "pilot", Password: "C4chePw", URL: "rediss://pilot:C4chePw@203.0.113.10:6380", KeyPrefix: "pilot:", SelfSigned: true}
	for _, sub := range []string{"create", "password"} {
		r := runCache(t, &fakeCache{creds: c}, nil, "", "cache", sub, "pilot")
		assert.Equal(t, 0, r.code, r.err)
		assert.Equal(t, cacheNoticeLine+cacheCANotice+"\n"+cacheCAUnread+"\n", r.err, sub)
	}
	assert.Contains(t, cacheCAUnread, "sudo cat "+poolersetup.CertFile)
}

func TestCache_ModuleOff(t *testing.T) {
	for _, args := range [][]string{
		{"cache", "list"}, {"cache", "create", "pilot"}, {"cache", "password", "pilot"},
		{"cache", "delete", "pilot", "--confirm", "pilot"},
	} {
		r := runCache(t, nil, fmt.Errorf("open: %w", cacheaccess.ErrOff), "", args...)
		assert.Equal(t, 1, r.code, args)
		assert.Empty(t, r.out, args)
		assert.Equal(t, "The cache module is off. Turn it on first: sudo basalith module enable cache\n", r.err, args)
	}
}

func TestCache_NeedsRoot(t *testing.T) {
	var errb bytes.Buffer
	f := &fakeCache{}
	root := NewRootCommand(Deps{
		Out: io.Discard, Err: &errb, In: strings.NewReader(""),
		IsRoot: func() bool { return false },
		CacheAccess: func(context.Context) (CacheAccessService, func(), error) {
			return f, nil, nil
		},
	})
	root.SetArgs([]string{"cache", "list"})
	assert.Equal(t, 1, Run(context.Background(), root))
	assert.Equal(t, "Run it with sudo: sudo basalith cache list\n", errb.String())
	assert.Empty(t, f.calls)
}

func TestCache_Errors(t *testing.T) {
	cases := []struct {
		args []string
		err  error
		msg  string
	}{
		{[]string{"cache", "create", "pilot"}, cacheaccess.ErrExists,
			"An access named pilot already exists. To change its password: sudo basalith cache password pilot"},
		{[]string{"cache", "create", "pilot"}, cacheaccess.ErrDeleting,
			"The access pilot's deletion is not finished: run sudo basalith cache delete pilot again"},
		{[]string{"cache", "password", "pilot"}, cacheaccess.ErrDeleting,
			"The access pilot's deletion is not finished: run sudo basalith cache delete pilot again"},
		{[]string{"cache", "password", "pilot"}, cacheaccess.ErrCustom,
			"pilot has custom rules set by hand in Valkey: Basalith can only delete it (sudo basalith cache delete pilot)."},
		{[]string{"cache", "password", "pilot"}, cacheaccess.ErrNotFound,
			"No access named pilot. See the accesses: sudo basalith cache list"},
		{[]string{"cache", "delete", "pilot", "--confirm", "pilot"}, cacheaccess.ErrNotFound,
			"No access named pilot. See the accesses: sudo basalith cache list"},
		{[]string{"cache", "list"}, cacheaccess.ErrUnavailable,
			"The cache did not answer, or another cache change is under way: try again in a few seconds. If it lasts, run sudo basalith doctor."},
		{[]string{"cache", "create", "pilot"}, fmt.Errorf("%w: %w", cacheaccess.ErrUnavailable, cacheaccess.ErrLockMissing),
			"The cache lock file /var/lib/basalith/cache.lock is missing: run sudo basalith upgrade."},
		{[]string{"cache", "delete", "pilot", "--confirm", "pilot"}, cacheaccess.ErrTimeout,
			"Valkey took too long to delete the keys of pilot: the access is disabled; run sudo basalith cache delete pilot again to finish."},
		{[]string{"cache", "create", "Pilot"}, cacheaccess.ErrInvalidName,
			"Pilot is not a valid access name: 1 to 48 characters (lowercase letters, digits, - and _), starting with a letter."},
		{[]string{"cache", "create", "basalith-x"}, cacheaccess.ErrNameReserved,
			"basalith-x is reserved: the name default and the names starting with basalith belong to Valkey and Basalith."},
		{[]string{"cache", "create", "pilot"}, cacheaccess.ErrReplied,
			"Valkey refused the change: run sudo basalith doctor."},
		{[]string{"cache", "create", "pilot"}, fmt.Errorf("boom"), "Error: wrapped: boom"},
	}
	for _, c := range cases {
		f := &fakeCache{err: fmt.Errorf("wrapped: %w", c.err)}
		r := runCache(t, f, nil, "", c.args...)
		assert.Equal(t, 1, r.code, c.args)
		assert.Empty(t, r.out, c.args)
		assert.Equal(t, c.msg+"\n", r.err, c.args)
	}
}

func TestCacheDelete_Confirm(t *testing.T) {
	f := &fakeCache{}
	r := runCache(t, f, nil, "", "cache", "delete", "pilot", "--confirm", "pilot")
	assert.Equal(t, 0, r.code, r.err)
	assert.Equal(t, "Access pilot deleted.\n", r.out)
	assert.Equal(t, []string{"delete pilot"}, f.calls)

	f = &fakeCache{}
	r = runCache(t, f, nil, "", "cache", "delete", "pilot", "--confirm", "other")
	assert.Equal(t, 1, r.code)
	assert.Equal(t, "Canceled: nothing was deleted.\n", r.err)
	assert.Empty(t, f.calls)
}

func TestCacheDelete_Terminal(t *testing.T) {
	stdinTerminal(t, true)
	f := &fakeCache{}
	r := runCache(t, f, nil, "pilot\n", "cache", "delete", "pilot")
	assert.Equal(t, 0, r.code, r.err)
	assert.Equal(t, "Type pilot to delete the access and its pilot:* keys: ", r.err)
	assert.Equal(t, "Access pilot deleted.\n", r.out)
	assert.Equal(t, []string{"delete pilot"}, f.calls)

	f = &fakeCache{}
	r = runCache(t, f, nil, "pilo\n", "cache", "delete", "pilot")
	assert.Equal(t, 1, r.code)
	assert.Equal(t, "Type pilot to delete the access and its pilot:* keys: Canceled: nothing was deleted.\n", r.err)
	assert.Empty(t, f.calls)
}

// Without a terminal and without --confirm nothing is asked nor deleted.
func TestCacheDelete_NoTerminalNoConfirm(t *testing.T) {
	stdinTerminal(t, false)
	f := &fakeCache{}
	r := runCache(t, f, nil, "pilot\n", "cache", "delete", "pilot")
	assert.Equal(t, 1, r.code)
	assert.Empty(t, r.out)
	assert.Equal(t, "Not a terminal: add --confirm pilot to delete the access and its pilot:* keys. Nothing was deleted.\n", r.err)
	assert.Empty(t, f.calls)
	assert.Equal(t, 0, r.opened, "refused before opening the service")
}
