package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/backup"
	"github.com/basalith/basalith/internal/engine"
	"github.com/basalith/basalith/internal/release"
	"github.com/basalith/basalith/internal/release/releasetest"
	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/updates"
	"github.com/basalith/basalith/internal/upgrade"
)

var updatesCET = time.FixedZone("CET", 3600)

// updatesNight: 04:00:30 local time, night n.
func updatesNight(n int) time.Time { return time.Date(2026, 11, 16+n, 4, 0, 30, 0, updatesCET) }

const (
	updatesOldBin = "binary v1.4.2"
	updatesNewBin = "binary v1.4.3"
)

// updatesServer: a fake version server that publishes v1.4.3, marked
// "security" since v1.4.3.
func updatesServer(t *testing.T, o releasetest.Opts) *releasetest.Release {
	if o.Version == "" {
		o.Version = "v1.4.3"
	}
	if o.Manifest == "" {
		o.Manifest = `{"version":"` + o.Version + `","securitySince":"` + o.Version + `","postgres":"18.6","pgbouncer":"1.24.1","summary":"Security fix."}`
	}
	if o.Binary == nil {
		o.Binary = []byte(updatesNewBin)
	}
	return releasetest.New(t, o)
}

// updatesMachine: a fake machine under root, Basalith v1.4.2 in place;
// upgrade.Run runs for real, with fake binaries.
type updatesMachine struct {
	// report: what the apply of the candidate reports (nil: pooler recreated, 2.5 s).
	report   *upgrade.Report
	t        *testing.T
	root     string
	files    system.Files
	srv      *releasetest.Release
	now      time.Time
	applies  []string // content of the binaries whose apply was started
	applyErr map[string]error
	reboots  int
	lock     *fakeLock
	// backupBusy: a backup holds its lock; backupLocks counts the
	// grabs, backupReleased the releases.
	backupBusy     bool
	backupLocks    int
	backupReleased int
	backupsOn      bool
	backupsErr     error    // opening of the backup service
	secrets        []string // upgrade.Deps.Secrets
	out            bytes.Buffer
	errOut         bytes.Buffer
}

func newUpdatesMachine(t *testing.T, srv *releasetest.Release) *updatesMachine {
	root := t.TempDir()
	for _, d := range []string{"/usr/local/bin", "/var/lib/basalith", "/var/run", "/proc"} {
		require.NoError(t, os.MkdirAll(filepath.Join(root, d), 0o755))
	}
	require.NoError(t, os.WriteFile(filepath.Join(root, upgrade.BinaryPath), []byte(updatesOldBin), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(root, "/proc/uptime"), []byte("10800.00 1.00\n"), 0o644))
	return &updatesMachine{t: t, root: root, files: system.Files{Root: root}, srv: srv, now: updatesNight(0),
		applyErr: map[string]error{}, lock: &fakeLock{}}
}

func (m *updatesMachine) installed() string {
	b, err := m.files.Read(upgrade.BinaryPath)
	require.NoError(m.t, err)
	return strings.TrimPrefix(string(b), "binary ")
}

func (m *updatesMachine) fetcher() release.Fetcher {
	return release.Fetcher{BaseURL: m.srv.URL, PubPEM: m.srv.Key.Pub}
}

func (m *updatesMachine) deps() Deps {
	bk := &fakeBackupSvc{}
	return Deps{
		BackupLock: func() (func(), error) {
			m.backupLocks++
			if m.backupBusy {
				return nil, backup.ErrBusy
			}
			return func() { m.backupReleased++ }, nil
		},
		Out: &m.out, Err: &m.errOut, In: strings.NewReader(""),
		IsRoot:         func() bool { return true },
		Lock:           m.lock.take,
		UpgradeRunning: func() bool { return false },
		UpgradeState:   func() (upgrade.State, error) { return upgrade.ReadState(m.files) },
		Backups: func(io.Writer) (BackupService, error) {
			if m.backupsErr != nil {
				return nil, m.backupsErr
			}
			return bk, nil
		},
		Health: func() (HealthService, error) { return &fakeHealth{results: greenResults()}, nil },
		Projects: func(context.Context) (ProjectService, func(), error) {
			return &fakeService{infos: []engine.ProjectInfo{{Name: "alpha"}}}, nil, nil
		},
		// The real check, against the fake server.
		UpdatesVerify: func(ctx context.Context) error {
			d := updates.CheckDeps{Files: m.files, Runner: noRunner{}, Latest: m.fetcher().LatestWithComponents,
				Installed: m.installed(), BaseURL: m.srv.URL, Network: true, Now: func() time.Time { return m.now }}
			if prev, err := updates.ReadState(m.files); err == nil {
				d.Previous = prev
			}
			return updates.WriteState(m.files, updates.Check(ctx, d))
		},
		UpdatesApply: func() (updates.ApplyDeps, func(), error) {
			return updates.ApplyDeps{
				Files: m.files, Runner: dpkgOK{}, Now: func() time.Time { return m.now }, Hour: "04:00",
				ModuleOn: true, Network: true, Installed: m.installed(), BackupsOn: m.backupsOn,
				Uptime:     func() (time.Duration, error) { return updates.ReadUptime(m.files) },
				Reboot:     func(context.Context) error { m.reboots++; return nil },
				AutoReboot: func() (bool, error) { return true, nil },
			}, func() {}, nil
		},
		Upgrade: func() (upgrade.Deps, func(), error) {
			return upgrade.Deps{
				Files: m.files, Lock: upgrade.FileLock(m.files), Now: func() time.Time { return m.now }, Secrets: m.secrets,
				Installed:     func() error { return nil },
				SupportsApply: func(context.Context, string) bool { return true },
				Fetch: func(ctx context.Context, v string) (release.Release, error) {
					return m.fetcher().Fetch(ctx, v, "amd64")
				},
				Version: func(_ context.Context, path string) (string, error) {
					b, err := os.ReadFile(path)
					if path == upgrade.BinaryPath {
						b, err = m.files.Read(path)
					}
					if err != nil {
						return "", err
					}
					return strings.TrimPrefix(string(b), "binary "), nil
				},
				Apply: func(_ context.Context, path string, _ []string, _ io.Writer) (upgrade.Report, error) {
					b, err := m.files.Read(path)
					require.NoError(m.t, err)
					m.applies = append(m.applies, string(b))
					if err := m.applyErr[string(b)]; err != nil {
						return upgrade.Report{}, err
					}
					if m.report != nil {
						return *m.report, nil
					}
					return upgrade.Report{PoolerRecreated: true, Downtime: 2500 * time.Millisecond}, nil
				},
			}, func() {}, nil
		},
	}
}

func (m *updatesMachine) run() int {
	m.t.Helper()
	cmd := NewRootCommand(m.deps())
	cmd.SetArgs([]string{"updates", "apply"})
	return Run(context.Background(), cmd)
}

func (m *updatesMachine) attempts() []updates.Attempt {
	as, err := updates.ReadAttempts(m.files)
	require.NoError(m.t, err)
	return as
}

// Unreadable settings: nothing is applied, a "blocked" attempt
// (unreadable settings) is written once per night for the alert, exit 0.
func TestUpdatesApply_SettingsUnreadable(t *testing.T) {
	m := newUpdatesMachine(t, updatesServer(t, releasetest.Opts{}))
	deps := m.deps()
	deps.UpdatesApply = func() (updates.ApplyDeps, func(), error) {
		return updates.ApplyDeps{Files: m.files, Now: func() time.Time { return m.now }}, func() {},
			errors.New("/etc/basalith/basalith.conf: BASALITH_UPDATES_TIME must be a time HH:MM")
	}
	run := func() int {
		cmd := NewRootCommand(deps)
		cmd.SetArgs([]string{"updates", "apply"})
		return Run(context.Background(), cmd)
	}
	require.Equal(t, 0, run(), m.errOut.String())
	assert.Contains(t, m.out.String(), "Nothing is applied: /etc/basalith/basalith.conf: BASALITH_UPDATES_TIME")
	as := m.attempts()
	require.Len(t, as, 1)
	assert.Equal(t, updates.ResultBlocked, as[0].Result)
	assert.Equal(t, "settings unreadable: /etc/basalith/basalith.conf: BASALITH_UPDATES_TIME must be a time HH:MM", as[0].Reason)
	assert.Empty(t, m.applies)

	require.Equal(t, 0, run())
	assert.Len(t, m.attempts(), 1, "no duplicate the same night")
}

func TestUpdatesApply_NotRoot(t *testing.T) {
	var out, errOut bytes.Buffer
	root := NewRootCommand(Deps{Out: &out, Err: &errOut, IsRoot: func() bool { return false }})
	root.SetArgs([]string{"updates", "apply"})
	var ee *ExitError
	require.ErrorAs(t, root.Execute(), &ee)
	assert.Equal(t, "Run it with sudo: sudo basalith updates apply", ee.Msg)
	cmd, _, err := root.Find([]string{"updates", "apply"})
	require.NoError(t, err)
	assert.True(t, cmd.Hidden)
}

func TestUpdatesApply_FakeReleaseServer(t *testing.T) {
	t.Run("signed security version installed", func(t *testing.T) {
		m := newUpdatesMachine(t, updatesServer(t, releasetest.Opts{}))
		require.Equal(t, 0, m.run(), m.errOut.String())
		assert.Equal(t, []string{updatesNewBin}, m.applies)
		assert.Equal(t, "v1.4.3", m.installed())
		as := m.attempts()
		require.Len(t, as, 1)
		assert.Equal(t, updates.Attempt{At: m.now.UTC(), Version: "v1.4.3", Result: updates.ResultInstalled, DowntimeSeconds: 3, Consumed: true}, as[0])
		assert.Contains(t, m.out.String(), "Basalith v1.4.3 installed")
		assert.Empty(t, m.lock.waits, "the common lock is taken by upgrade.Run alone")
		assert.Equal(t, 1, strings.Count(strings.Join(m.srv.Paths(), " "), "/download/v1.4.3/basalith_linux_amd64"),
			"the signed number is requested, never \"latest\"")
	})

	t.Run("served binary modified: refusal, blocked, retried", func(t *testing.T) {
		m := newUpdatesMachine(t, updatesServer(t, releasetest.Opts{ServeBinary: []byte("tampered binary")}))
		require.Equal(t, 0, m.run())
		assert.Empty(t, m.applies)
		assert.Equal(t, "v1.4.2", m.installed())
		as := m.attempts()
		require.Len(t, as, 1)
		assert.Equal(t, updates.ResultBlocked, as[0].Result)
		assert.False(t, as[0].Consumed)
		assert.Contains(t, as[0].Reason, "incorrect checksum")

		// The next night, the server is repaired: new attempt.
		m.srv = updatesServer(t, releasetest.Opts{})
		m.now = updatesNight(1)
		require.Equal(t, 0, m.run())
		assert.Equal(t, []string{updatesNewBin}, m.applies)
	})

	t.Run("release.json modified: check refused, nothing installed", func(t *testing.T) {
		m := newUpdatesMachine(t, updatesServer(t, releasetest.Opts{TamperManifest: true}))
		require.Equal(t, 0, m.run())
		assert.Empty(t, m.applies)
		st, err := updates.ReadState(m.files)
		require.NoError(t, err)
		assert.Equal(t, updates.StatusError, st.Basalith.Status)
		assert.Empty(t, m.attempts())
	})

	t.Run("published version older than the installed one: no call", func(t *testing.T) {
		srv := updatesServer(t, releasetest.Opts{Version: "v1.4.1", Binary: []byte("binary v1.4.1")})
		m := newUpdatesMachine(t, srv)
		require.Equal(t, 0, m.run())
		assert.Empty(t, m.applies)
		assert.Empty(t, m.attempts())
		for _, p := range srv.Paths() {
			assert.NotContains(t, p, "basalith_linux_amd64", "no download")
		}
	})

	t.Run("apply failed then rollback: failed, no new attempt", func(t *testing.T) {
		m := newUpdatesMachine(t, updatesServer(t, releasetest.Opts{}))
		m.applyErr[updatesNewBin] = errors.New("\"basalith upgrade apply\" failed (code 1)")
		require.Equal(t, 0, m.run())
		assert.Equal(t, []string{updatesNewBin, updatesOldBin}, m.applies, "apply of the new one, then of the old one put back")
		assert.Equal(t, "v1.4.2", m.installed())
		as := m.attempts()
		require.Len(t, as, 1)
		assert.Equal(t, updates.ResultFailed, as[0].Result)
		assert.True(t, as[0].Consumed)
		assert.Contains(t, as[0].Reason, "put back in place")

		m.now = updatesNight(1)
		m.applies = nil
		require.Equal(t, 0, m.run())
		assert.Empty(t, m.applies, "the next night, no call")
		assert.Len(t, m.attempts(), 1)
	})

	t.Run("outside the time slot: nothing", func(t *testing.T) {
		srv := updatesServer(t, releasetest.Opts{})
		m := newUpdatesMachine(t, srv)
		m.now = updatesNight(0).Add(10 * time.Hour)
		require.Equal(t, 0, m.run())
		assert.Empty(t, m.applies)
		assert.Empty(t, srv.Paths(), "no request")
		_, err := m.files.Lstat(updates.AttemptsPath)
		assert.Error(t, err)
	})
}

// Interrupted update ("staged" state): nothing tonight, a human
// has to look.
func TestUpdatesApply_InterruptedUpgradeBlocksEverything(t *testing.T) {
	srv := updatesServer(t, releasetest.Opts{})
	m := newUpdatesMachine(t, srv)
	require.NoError(t, m.files.Write(upgrade.StatePath, []byte(`{"from":"v1.4.1","to":"v1.4.2","phase":"staged"}`), 0o600, "", ""))
	require.Equal(t, 0, m.run())
	assert.Empty(t, m.applies)
	assert.Empty(t, srv.Paths())
	assert.Contains(t, m.out.String(), "interrupted")
}

// Restart: the common lock is taken (bounded wait) before, and kept.
func TestUpdatesApply_RebootTakesLock(t *testing.T) {
	m := newUpdatesMachine(t, updatesServer(t, releasetest.Opts{Version: "v1.4.2", Binary: []byte(updatesOldBin)}))
	require.NoError(t, os.WriteFile(filepath.Join(m.root, "/var/run/reboot-required"), []byte("*** System restart required ***\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(m.root, "/var/run/reboot-required.pkgs"), []byte("libc6\n"), 0o644))
	require.Equal(t, 0, m.run(), m.errOut.String())
	assert.Equal(t, 1, m.reboots)
	assert.Equal(t, []time.Duration{UpdatesLockWait}, m.lock.waits)
	assert.Zero(t, m.lock.released, "kept until the shutdown")
	assert.Equal(t, 1, m.backupLocks, "backup lock taken too")
	assert.Zero(t, m.backupReleased, "kept until the shutdown")
	as := m.attempts()
	require.Len(t, as, 1)
	assert.Equal(t, updates.ResultRebooted, as[0].Result)
	assert.Equal(t, []string{"libc6"}, as[0].Packages)

	t.Run("lock held: no restart", func(t *testing.T) {
		m := newUpdatesMachine(t, updatesServer(t, releasetest.Opts{Version: "v1.4.2", Binary: []byte(updatesOldBin)}))
		require.NoError(t, os.WriteFile(filepath.Join(m.root, "/var/run/reboot-required"), []byte("x\n"), 0o644))
		m.lock.busy = true
		require.Equal(t, 0, m.run())
		assert.Zero(t, m.reboots)
		as := m.attempts()
		require.Len(t, as, 1)
		assert.Equal(t, updates.ResultBlocked, as[0].Result)
	})
}

// Only a write error on the attempts makes it exit with a failure.
func TestUpdatesApply_AttemptsWriteFailure(t *testing.T) {
	m := newUpdatesMachine(t, updatesServer(t, releasetest.Opts{}))
	require.NoError(t, os.Mkdir(filepath.Join(m.root, updates.AttemptsPath), 0o755)) // a directory instead of the file
	assert.Equal(t, 1, m.run())
	assert.Empty(t, m.applies, "nothing is tried without being able to write it")
}

// The previous backup (backups module, nothing for 24 h) goes through
// backup run.
func TestUpdatesApply_LastBackupFromList(t *testing.T) {
	svc := &listBackupSvc{list: []backup.Backup{{DB: "basalith", Time: updatesNight(0).Add(-2 * time.Hour)}, {DB: "alpha", Time: updatesNight(0).Add(-30 * time.Hour)}}}
	got, err := lastBackup(Deps{Backups: func(io.Writer) (BackupService, error) { return svc, nil }})
	require.NoError(t, err)
	assert.True(t, got.Equal(updatesNight(0).Add(-2*time.Hour)))
}

type listBackupSvc struct {
	fakeBackupSvc
	list []backup.Backup
}

func (s *listBackupSvc) List(string) ([]backup.Backup, error) { return s.list, nil }

// noRunner: no command on the test machine (systemctl, apt).
type noRunner struct{}

func (noRunner) Run(context.Context, system.Cmd) (system.Result, error) {
	return system.Result{}, errors.New("no command in this test")
}

// dpkgOK: dpkg-query returns a version for each package asked for.
type dpkgOK struct{}

func (dpkgOK) Run(_ context.Context, c system.Cmd) (system.Result, error) {
	if c.Name != "dpkg-query" || len(c.Args) < 3 {
		return system.Result{}, errors.New("unexpected command")
	}
	var b strings.Builder
	for _, p := range c.Args[2:] {
		b.WriteString(p + " 1.0-1\n")
	}
	return system.Result{Stdout: []byte(b.String())}, nil
}

// A backup in progress: no restart (it would cut it), refusal
// written, common lock released.
func TestUpdatesApply_RebootWaitsForBackup(t *testing.T) {
	m := newUpdatesMachine(t, updatesServer(t, releasetest.Opts{Version: "v1.4.2", Binary: []byte(updatesOldBin)}))
	require.NoError(t, os.WriteFile(filepath.Join(m.root, "/var/run/reboot-required"), []byte("x\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(m.root, "/var/run/reboot-required.pkgs"), []byte("libc6\n"), 0o644))
	m.backupBusy = true
	require.Equal(t, 0, m.run())
	assert.Zero(t, m.reboots)
	assert.Equal(t, 1, m.backupLocks)
	assert.Equal(t, 1, m.lock.released, "common lock released")
	as := m.attempts()
	require.Len(t, as, 1)
	assert.Equal(t, updates.ResultBlocked, as[0].Result)
	assert.Contains(t, as[0].Reason, "backup in progress")
}

// The reason of a failed previous backup is masked like the rest
// of upgrade (basalith.conf secrets).
func TestUpdatesApply_BackupReasonRedacted(t *testing.T) {
	m := newUpdatesMachine(t, updatesServer(t, releasetest.Opts{}))
	m.backupsOn = true
	m.secrets = []string{"s3-secret-key"}
	m.backupsErr = errors.New("S3 access denied for s3-secret-key")
	require.Equal(t, 0, m.run())
	assert.Empty(t, m.applies)
	as := m.attempts()
	require.Len(t, as, 1)
	assert.Equal(t, updates.ResultBlocked, as[0].Result)
	assert.Contains(t, as[0].Reason, "S3 access denied")
	assert.NotContains(t, as[0].Reason, "s3-secret-key")
}

// The history says the requests waited only when PgBouncer held them and
// was not recreated itself (its clients are then cut).
func TestUpdatesApply_HeldOnlyWithoutPoolerRestart(t *testing.T) {
	for _, c := range []struct {
		name string
		rep  upgrade.Report
		held bool
	}{
		{"paused, pooler kept", upgrade.Report{PostgresRecreated: true, PostgresPaused: true, Downtime: 2500 * time.Millisecond}, true},
		{"paused, pooler recreated", upgrade.Report{PostgresRecreated: true, PostgresPaused: true, PoolerRecreated: true, Downtime: 2500 * time.Millisecond}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			m := newUpdatesMachine(t, updatesServer(t, releasetest.Opts{}))
			m.report = &c.rep
			require.Equal(t, 0, m.run(), m.errOut.String())
			as := m.attempts()
			require.Len(t, as, 1)
			assert.Equal(t, c.held, as[0].Held)
			assert.Equal(t, 3, as[0].DowntimeSeconds)
		})
	}
}
