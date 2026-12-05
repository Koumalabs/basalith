package cli

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/install"
	"github.com/basalith/basalith/internal/upgrade"
)

// fakeDomain plays the installer for "basalith domain set".
type fakeDomain struct {
	lines   []string
	err     error
	domains []string
	opts    []install.DomainOptions
	locked  *bool
	seen    []bool
	opened  int
	onAdd   func()
}

func (f *fakeDomain) AddDomain(_ context.Context, d string, o install.DomainOptions) ([]string, error) {
	f.domains = append(f.domains, d)
	f.opts = append(f.opts, o)
	if f.locked != nil {
		f.seen = append(f.seen, *f.locked)
	}
	if f.onAdd != nil {
		f.onAdd()
	}
	for _, l := range f.lines {
		if o.Progress != nil {
			o.Progress(l)
		}
	}
	return f.lines, f.err
}

func domainDeps(f *fakeDomain) Deps {
	return Deps{Domain: func() (DomainService, func(), error) {
		f.opened++
		return f, func() {}, nil
	}}
}

func runDomain(t *testing.T, deps Deps, args ...string) moduleRun {
	t.Helper()
	var out, errOut bytes.Buffer
	deps.Out, deps.Err, deps.In = &out, &errOut, strings.NewReader("")
	if deps.IsRoot == nil {
		deps.IsRoot = func() bool { return true }
	}
	root := NewRootCommand(deps)
	root.SetArgs(append([]string{"domain"}, args...))
	code := Run(context.Background(), root)
	return moduleRun{out: out.String(), err: errOut.String(), code: code}
}

func TestDomainSet_RequiresRoot(t *testing.T) {
	f := &fakeDomain{}
	deps := domainDeps(f)
	deps.IsRoot = func() bool { return false }
	r := runDomain(t, deps, "set", "vps-prod.exemple.fr")
	assert.Equal(t, 1, r.code)
	assert.Contains(t, r.err, "Run it with sudo: sudo basalith domain set")
	assert.Zero(t, f.opened)
}

func TestDomainSet_PrintsStepsUnderLock(t *testing.T) {
	f := &fakeDomain{lines: []string{"DNS: vps-prod.exemple.fr → 203.0.113.10", "Certificate: installed for vps-prod.exemple.fr"}}
	locked := false
	f.locked = &locked
	deps := domainDeps(f)
	deps.Lock = func(_ context.Context, wait time.Duration) (func(), error) {
		assert.Zero(t, wait)
		locked = true
		return func() { locked = false }, nil
	}
	r := runDomain(t, deps, "set", "vps-prod.exemple.fr")
	require.Equal(t, 0, r.code, r.err)
	assert.Equal(t, []string{"vps-prod.exemple.fr"}, f.domains)
	assert.Equal(t, []bool{true}, f.seen, "the common lock is held")
	assert.False(t, locked)
	assert.Contains(t, r.out, "  DNS: vps-prod.exemple.fr → 203.0.113.10\n  Certificate: installed for vps-prod.exemple.fr\n")
	assert.Equal(t, 1, strings.Count(r.out, "  DNS: "), "each line printed once")
	lines := strings.Split(strings.TrimRight(r.out, "\n"), "\n")
	require.GreaterOrEqual(t, len(lines), 3)
	assert.Equal(t, []string{
		"Applications using sslmode=require or sslmode=no-verify keep working (encrypted, not verified).",
		"Applications that verify the server with basalith-server.pem stop connecting: give them the new URL.",
		"Update DATABASE_URL and DIRECT_URL in each application to verify the server (console, Connect page).",
	}, lines[len(lines)-3:])
}

func TestDomainSet_Failure(t *testing.T) {
	f := &fakeDomain{lines: []string{"DNS: ok"}, err: &install.StepError{Cause: "The certificate was not obtained: x. The server keeps its IP address: nothing changed.", Fix: "Wait about an hour, then try again."}}
	r := runDomain(t, domainDeps(f), "set", "vps-prod.exemple.fr")
	assert.Equal(t, 1, r.code)
	assert.Contains(t, r.out, "  DNS: ok\n")
	assert.Contains(t, r.err, "The certificate was not obtained: x. The server keeps its IP address: nothing changed.\nWait about an hour, then try again.")
	assert.NotContains(t, r.out, "keep working")
}

func TestDomainSet_Busy(t *testing.T) {
	f := &fakeDomain{}
	deps := domainDeps(f)
	deps.Lock = func(context.Context, time.Duration) (func(), error) { return nil, upgrade.ErrBusy }
	r := runDomain(t, deps, "set", "vps-prod.exemple.fr")
	assert.Equal(t, 1, r.code)
	assert.Contains(t, r.err, upgrade.ErrBusy.Error())
	assert.Empty(t, f.domains)
}

func TestDomainSet_HiddenACMEFlags(t *testing.T) {
	ca := filepath.Join(t.TempDir(), "pebble.pem")
	require.NoError(t, os.WriteFile(ca, []byte("PEM"), 0o600))
	f := &fakeDomain{}
	r := runDomain(t, domainDeps(f), "set", "vps-prod.exemple.fr", "--acme-directory", "https://pebble.test/dir", "--acme-ca-cert", ca)
	require.Equal(t, 0, r.code, r.err)
	require.Len(t, f.opts, 1)
	assert.Equal(t, "https://pebble.test/dir", f.opts[0].ACMEDirectory)
	assert.Equal(t, []byte("PEM"), f.opts[0].ACMECACert)

	cmd, _, err := NewRootCommand(Deps{}).Find([]string{"domain", "set"})
	require.NoError(t, err)
	for _, n := range []string{"acme-directory", "acme-ca-cert"} {
		fl := cmd.Flags().Lookup(n)
		require.NotNil(t, fl, n)
		assert.True(t, fl.Hidden, n)
	}
}

func TestDomainSet_Interrupted(t *testing.T) {
	for name, c := range map[string]struct {
		err error
		msg string
	}{
		"before any write":  {errors.Join(install.ErrNothingChanged, context.Canceled), "Interrupted: nothing was changed."},
		"after the install": {context.Canceled, "Interrupted: run \"sudo basalith domain set vps-prod.exemple.fr\" again to finish."},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			f := &fakeDomain{err: c.err}
			deps := domainDeps(f)
			var out, errOut bytes.Buffer
			deps.Out, deps.Err, deps.In, deps.IsRoot = &out, &errOut, strings.NewReader(""), func() bool { return true }
			deps.Domain = func() (DomainService, func(), error) {
				cancel()
				return f, func() {}, nil
			}
			root := NewRootCommand(deps)
			root.SetArgs([]string{"domain", "set", "vps-prod.exemple.fr"})
			assert.Equal(t, 130, Run(ctx, root))
			assert.Contains(t, errOut.String(), c.msg)
		})
	}
}
