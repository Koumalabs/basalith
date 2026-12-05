package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/install"
	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/upgrade"
)

type domainRequestEnv struct {
	t       *testing.T
	files   system.Files
	now     time.Time
	fake    *fakeDomain
	owner   uint32
	locked  bool
	lockErr error
	waits   []time.Duration
	seq     int
	// during: the result read while AddDomain runs.
	during []install.DomainResult
}

func newDomainRequestEnv(t *testing.T) *domainRequestEnv {
	t.Helper()
	e := &domainRequestEnv{t: t, files: system.Files{Root: t.TempDir()}, now: time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC),
		owner: uint32(os.Getuid()), fake: &fakeDomain{lines: []string{"DNS: ok"}}}
	e.fake.locked = &e.locked
	e.fake.onAdd = func() {
		if r, ok, err := install.ReadDomainResult(e.files); err == nil && ok {
			e.during = append(e.during, r)
		}
	}
	for _, d := range []struct {
		p    string
		mode os.FileMode
	}{{filepath.Dir(install.DomainTempDir), 0o755}, {install.DomainTempDir, 0o730 | os.ModeSticky}, {install.DomainSpoolDir, 0o730 | os.ModeSticky}} {
		require.NoError(t, os.MkdirAll(e.path(d.p), 0o755))
		require.NoError(t, os.Chown(e.path(d.p), -1, os.Getegid()))
		require.NoError(t, os.Chmod(e.path(d.p), d.mode))
	}
	require.NoError(t, os.MkdirAll(e.path(filepath.Dir(install.DomainResultPath)), 0o755))
	return e
}

func (e *domainRequestEnv) path(p string) string { return filepath.Join(e.files.Root, p) }

func (e *domainRequestEnv) deps() Deps {
	d := domainDeps(e.fake)
	d.Now = func() time.Time { return e.now }
	d.DomainRequests = func() (DomainRequests, error) { return DomainRequests{Files: e.files, Owner: e.owner}, nil }
	d.Lock = func(_ context.Context, wait time.Duration) (func(), error) {
		e.waits = append(e.waits, wait)
		if e.lockErr != nil {
			return nil, e.lockErr
		}
		e.locked = true
		return func() { e.locked = false }, nil
	}
	return d
}

func (e *domainRequestEnv) drop(domain string, age time.Duration) string {
	e.t.Helper()
	e.seq++
	id := fmt.Sprintf("%08x%024x", e.seq, 0)
	raw, err := json.Marshal(install.DomainRequest{ID: id, At: e.now.Add(-age), Domain: domain})
	require.NoError(e.t, err)
	e.dropRaw(id+".json", raw)
	return id
}

func (e *domainRequestEnv) dropRaw(name string, raw []byte) {
	e.t.Helper()
	require.NoError(e.t, os.WriteFile(filepath.Join(e.path(install.DomainSpoolDir), name), raw, 0o600))
}

func (e *domainRequestEnv) run() moduleRun {
	e.t.Helper()
	return runDomain(e.t, e.deps(), "request")
}

func (e *domainRequestEnv) spool() []string {
	e.t.Helper()
	names, err := e.files.ReadDir(install.DomainSpoolDir)
	require.NoError(e.t, err)
	return names
}

func (e *domainRequestEnv) result() (install.DomainResult, bool) {
	e.t.Helper()
	r, ok, err := install.ReadDomainResult(e.files)
	require.NoError(e.t, err)
	return r, ok
}

// A request calls AddDomain under the common lock, with a "running" result
// written first, then the final result.
func TestDomainRequest_Adds(t *testing.T) {
	e := newDomainRequestEnv(t)
	id := e.drop("VPS-Prod.exemple.fr", time.Second)
	r := e.run()
	require.Equal(t, 0, r.code, r.err)
	assert.Equal(t, []string{"vps-prod.exemple.fr"}, e.fake.domains, "normalized")
	assert.Equal(t, []bool{true}, e.fake.seen, "under the lock")
	assert.Equal(t, []time.Duration{10 * time.Second}, e.waits)
	assert.Empty(t, e.spool(), "request removed")
	require.Len(t, e.during, 1)
	assert.Equal(t, install.DomainRunning, e.during[0].State)
	assert.Equal(t, id, e.during[0].ID)
	res, ok := e.result()
	require.True(t, ok)
	assert.Equal(t, id, res.ID)
	assert.Equal(t, install.DomainDone, res.State)
	assert.Equal(t, "vps-prod.exemple.fr", res.Domain)
	assert.Empty(t, res.Cause)
	assert.Equal(t, e.now, res.At)
	assert.Contains(t, r.err, "DNS: ok", "the progress goes to the unit's log")
	assert.Empty(t, e.fake.opts[0].ACMEDirectory, "the console never picks the ACME authority")
}

// A failure keeps the cause and the fix of AddDomain.
func TestDomainRequest_FailureCauseAndFix(t *testing.T) {
	e := newDomainRequestEnv(t)
	e.fake.err = &install.StepError{Cause: "The DNS record of vps-prod.exemple.fr is not ready: no A record.",
		Fix: "Point the A record of vps-prod.exemple.fr to 203.0.113.10, then check again."}
	id := e.drop("vps-prod.exemple.fr", 0)
	require.Equal(t, 0, e.run().code)
	res, ok := e.result()
	require.True(t, ok)
	assert.Equal(t, id, res.ID)
	assert.Equal(t, install.DomainFailed, res.State)
	assert.Equal(t, "The DNS record of vps-prod.exemple.fr is not ready: no A record.", res.Cause)
	assert.Equal(t, "Point the A record of vps-prod.exemple.fr to 203.0.113.10, then check again.", res.Fix)
}

// Everything succeeded but the console restart: the domain IS set, so the
// result is "done", with a note saying how to finish.
func TestDomainRequest_ConsoleNotRestartedIsDone(t *testing.T) {
	e := newDomainRequestEnv(t)
	e.fake.err = &install.StepError{Cause: install.MsgConsoleNotRestarted, Fix: "Run sudo systemctl restart basalith-console.service."}
	id := e.drop("vps-prod.exemple.fr", 0)
	require.Equal(t, 0, e.run().code)
	res, ok := e.result()
	require.True(t, ok)
	assert.Equal(t, id, res.ID)
	assert.Equal(t, install.DomainDone, res.State)
	assert.Empty(t, res.Cause)
	assert.Equal(t, "The domain is set. Restart the console to finish: sudo systemctl restart basalith-console", res.Note)
}

// The same, with a PgBouncer RELOAD still pending: the note says it too.
func TestDomainRequest_ConsoleNotRestartedReloadPending(t *testing.T) {
	e := newDomainRequestEnv(t)
	e.fake.err = errors.Join(&install.StepError{Cause: install.MsgConsoleNotRestarted, Fix: "Run sudo systemctl restart basalith-console.service."}, install.ErrReloadPending)
	e.drop("vps-prod.exemple.fr", 0)
	require.Equal(t, 0, e.run().code)
	res, _ := e.result()
	assert.Equal(t, install.DomainDone, res.State)
	assert.Equal(t, "The domain is set. Restart the console to finish: sudo systemctl restart basalith-console"+
		" PgBouncer still serves the previous certificate: run sudo basalith cert renew.", res.Note)
}

// An error that is not Basalith's own text never reaches the result file:
// it goes to the unit's log only.
func TestDomainRequest_RawErrorNotInResult(t *testing.T) {
	e := newDomainRequestEnv(t)
	e.fake.err = errors.New("open /etc/basalith/basalith.conf: password=s3cr3t")
	e.drop("vps-prod.exemple.fr", 0)
	r := e.run()
	require.Equal(t, 0, r.code)
	res, _ := e.result()
	assert.Equal(t, install.DomainFailed, res.State)
	assert.NotContains(t, res.Cause+res.Fix, "s3cr3t")
	assert.Equal(t, "Basalith could not add the domain.", res.Cause)
	assert.Equal(t, "Look at sudo journalctl -u basalith-domain-request, then try again.", res.Fix)
}

func TestDomainRequest_Expired(t *testing.T) {
	e := newDomainRequestEnv(t)
	e.drop("vps-prod.exemple.fr", 2*time.Minute+time.Second)
	r := e.run()
	require.Equal(t, 0, r.code, r.err)
	assert.Empty(t, e.fake.domains)
	assert.Empty(t, e.waits, "lock not even requested")
	assert.Empty(t, e.spool())
	_, ok := e.result()
	assert.False(t, ok, "no result written")
	assert.Contains(t, r.err, "too old")
}

func TestDomainRequest_Malformed(t *testing.T) {
	e := newDomainRequestEnv(t)
	id := strings.Repeat("c", 32)
	e.dropRaw("a.json", []byte(`{"id":"`+id+`","at":"`+e.now.Format(time.RFC3339)+`","domain":"203.0.113.10"}`))
	e.dropRaw("b.json", []byte(`not json`))
	r := e.run()
	require.Equal(t, 0, r.code, r.err)
	assert.Empty(t, e.fake.domains)
	assert.Empty(t, e.spool())
	res, ok := e.result()
	require.True(t, ok)
	assert.Equal(t, id, res.ID)
	assert.Equal(t, install.DomainRefused, res.State)
	assert.Contains(t, res.Cause, "not a valid domain name")
}

func TestDomainRequest_LockBusy(t *testing.T) {
	e := newDomainRequestEnv(t)
	e.lockErr = fmt.Errorf("lock %s: %w", upgrade.LockPath, upgrade.ErrBusy)
	id := e.drop("vps-prod.exemple.fr", 0)
	r := e.run()
	require.Equal(t, 0, r.code, r.err)
	assert.Empty(t, e.fake.domains, "nothing done")
	assert.Zero(t, e.fake.opened, "the installer is not even prepared")
	res, ok := e.result()
	require.True(t, ok)
	assert.Equal(t, id, res.ID)
	assert.Equal(t, install.DomainRefused, res.State)
	assert.Equal(t, "busy: another Basalith operation (install, update or setting) is running, try again in a few minutes", res.Cause)
	assert.Contains(t, r.err, upgrade.LockPath, "the detail goes to the log")
}

func TestDomainRequest_LockOtherError(t *testing.T) {
	e := newDomainRequestEnv(t)
	e.lockErr = errors.New("lock refused")
	e.drop("vps-prod.exemple.fr", 0)
	require.Equal(t, 0, e.run().code)
	res, _ := e.result()
	assert.Equal(t, "Basalith's common lock could not be taken, nothing was done: see \"sudo journalctl -u basalith-domain-request\"", res.Cause)
}

func TestDomainRequest_UnsafeFilesRemovedUnread(t *testing.T) {
	e := newDomainRequestEnv(t)
	e.owner++
	e.drop("vps-prod.exemple.fr", 0)
	r := e.run()
	require.Equal(t, 0, r.code, r.err)
	assert.Empty(t, e.fake.domains)
	assert.Empty(t, e.spool())
	assert.Contains(t, r.err, "does not belong to basalith")
}

func TestDomainRequest_SpoolRefused(t *testing.T) {
	e := newDomainRequestEnv(t)
	require.NoError(t, os.Chmod(e.path(install.DomainSpoolDir), 0o777))
	id := e.drop("vps-prod.exemple.fr", 0)
	r := e.run()
	require.Equal(t, 0, r.code, r.err)
	assert.Empty(t, e.fake.domains)
	assert.Equal(t, []string{id + ".json"}, e.spool(), "nothing is read or removed")
	assert.Contains(t, r.err, "Requests directory refused")
}

// The final result could not be written: code 1.
func TestDomainRequest_ResultWriteFails(t *testing.T) {
	e := newDomainRequestEnv(t)
	dir := e.path(filepath.Dir(install.DomainResultPath))
	require.NoError(t, os.RemoveAll(dir))
	require.NoError(t, os.WriteFile(dir, nil, 0o600))
	e.drop("vps-prod.exemple.fr", 0)
	r := e.run()
	assert.Equal(t, 1, r.code)
	assert.Empty(t, e.fake.domains, "nothing changes when the console could never see the result")
	assert.Contains(t, r.err, install.DomainResultPath)
}

func TestDomainRequest_RequiresRoot(t *testing.T) {
	e := newDomainRequestEnv(t)
	e.drop("vps-prod.exemple.fr", 0)
	deps := e.deps()
	deps.IsRoot = func() bool { return false }
	r := runDomain(t, deps, "request")
	assert.Equal(t, 1, r.code)
	assert.Len(t, e.spool(), 1)
}

func TestDomainRequest_Hidden(t *testing.T) {
	root := NewRootCommand(Deps{})
	cmd, _, err := root.Find([]string{"domain", "request"})
	require.NoError(t, err)
	assert.True(t, cmd.Hidden)
	r := runDomain(t, Deps{}, "--help")
	assert.NotContains(t, r.out, "request")
	assert.Contains(t, r.out, "set")
}
