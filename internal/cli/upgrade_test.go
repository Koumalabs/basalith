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
	"github.com/basalith/basalith/internal/hostcheck"
	"github.com/basalith/basalith/internal/install"
	"github.com/basalith/basalith/internal/release"
	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/upgrade"
)

// fakeBackupSvc records the databases asked for.
type fakeBackupSvc struct {
	got   []string
	rep   backup.Report
	trace io.Writer // received at opening: command traces
}

func (f *fakeBackupSvc) Run(_ context.Context, dbs []string, _ bool) backup.Report {
	f.got = dbs
	if f.trace != nil {
		io.WriteString(f.trace, "$ docker exec basalith-postgres pg_dump\n")
	}
	return f.rep
}
func (f *fakeBackupSvc) List(string) ([]backup.Backup, error) { return nil, nil }

type upgradeRun struct {
	code     int
	out, err string
	built    bool
	fetched  string
}

func runUpgrade(t *testing.T, root bool, bk *fakeBackupSvc, args ...string) upgradeRun {
	t.Helper()
	return runUpgradeHealth(t, root, bk, &fakeHealth{results: greenResults()}, args...)
}

func runUpgradeHealth(t *testing.T, root bool, bk *fakeBackupSvc, h *fakeHealth, args ...string) upgradeRun {
	t.Helper()
	var out, errb bytes.Buffer
	return runUpgradeIO(t, root, bk, h, &out, &errb, nil, args...)
}

// runUpgradeIO: screen, errors and log given by the caller.
func runUpgradeIO(t *testing.T, root bool, bk *fakeBackupSvc, h *fakeHealth, outW, errW, logW io.Writer, args ...string) upgradeRun {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "/usr/local/bin"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "/var/lib/basalith"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, upgrade.BinaryPath), []byte("old"), 0o755))

	var r upgradeRun
	cmd := NewRootCommand(Deps{
		Out: outW, Err: errW, In: strings.NewReader(""),
		IsRoot:  func() bool { return root },
		Backups: func(trace io.Writer) (BackupService, error) { bk.trace = trace; return bk, nil },
		Health:  func() (HealthService, error) { return h, nil },
		Projects: func(context.Context) (ProjectService, func(), error) {
			return &fakeService{infos: []engine.ProjectInfo{{Name: "alpha"}}}, nil, nil
		},
		Upgrade: func() (upgrade.Deps, func(), error) {
			r.built = true
			return upgrade.Deps{
				Log:           logW,
				Files:         system.Files{Root: dir},
				Lock:          upgrade.FileLock(system.Files{Root: dir}),
				SupportsApply: func(context.Context, string) bool { return true },
				Now:           time.Now,
				Installed:     func() error { return nil },
				Fetch: func(_ context.Context, v string) (release.Release, error) {
					r.fetched = v
					return release.Release{Version: "v0.4.0", Binary: []byte("new")}, nil
				},
				Version: func(context.Context, string) (string, error) { return "v0.3.0", nil },
				Apply: func(context.Context, string, []string, io.Writer) (upgrade.Report, error) {
					return upgrade.Report{}, nil
				},
			}, func() {}, nil
		},
	})
	cmd.SetArgs(append([]string{"upgrade"}, args...))
	r.code = Run(context.Background(), cmd)
	if b, ok := outW.(*bytes.Buffer); ok {
		r.out = b.String()
	}
	if b, ok := errW.(*bytes.Buffer); ok {
		r.err = b.String()
	}
	return r
}

// The traces of the backup commands also go to upgrade.log.
func TestUpgradeCommand_BackupTraceInLog(t *testing.T) {
	var out, errb, log bytes.Buffer
	bk := &fakeBackupSvc{rep: backup.Report{Dumped: []backup.Backup{{DB: "basalith", Path: "/b/basalith.dump"}}}}
	r := runUpgradeIO(t, true, bk, &fakeHealth{results: greenResults()}, &out, &errb, &log)
	require.Equal(t, 0, r.code, r.err)
	assert.Contains(t, log.String(), "$ docker exec basalith-postgres pg_dump")
	assert.Contains(t, log.String(), "Backup of basalith: /b/basalith.dump")
	assert.Contains(t, errb.String(), "$ docker exec basalith-postgres pg_dump", "always on the screen")
}

// blockingTerm never gives control back (sudo's pty that no longer reads).
type blockingTerm struct{}

func (blockingTerm) Write([]byte) (int, error) { select {} }

// A blocked terminal prevents neither the end of the command nor its error
// message in the log.
func TestUpgradeCommand_BlockedTerminalDoesNotHang(t *testing.T) {
	for _, h := range []*fakeHealth{
		{results: greenResults()},
		{results: append(greenResults(), hostcheck.Result{ID: "disk", Title: "Disk", Detail: "4% free", Status: hostcheck.Failed, Blocking: true})},
	} {
		var log bytes.Buffer
		done := make(chan upgradeRun, 1)
		go func() {
			done <- runUpgradeIO(t, true, &fakeBackupSvc{}, h, blockingTerm{}, blockingTerm{}, &log)
		}()
		select {
		case r := <-done:
			assert.Contains(t, []int{0, 1}, r.code)
		case <-time.After(20 * time.Second):
			t.Fatal("upgrade blocked by the terminal")
		}
	}
}

func TestUpgrade_RequiresRoot(t *testing.T) {
	r := runUpgrade(t, false, &fakeBackupSvc{})
	assert.Equal(t, 1, r.code)
	assert.Equal(t, "Run it with sudo: sudo basalith upgrade\n", r.err)
	assert.False(t, r.built)
}

func TestUpgradeCommand_BacksUpAllBases(t *testing.T) {
	bk := &fakeBackupSvc{rep: backup.Report{Dumped: []backup.Backup{{DB: "basalith", Path: "/b/basalith.dump"}}}}
	r := runUpgrade(t, true, bk, "--version", "v0.4.0")
	require.Equal(t, 0, r.code, r.err)
	assert.Equal(t, []string{"basalith", "alpha"}, bk.got)
	assert.Equal(t, "v0.4.0", r.fetched)
	assert.Contains(t, r.out, "Backup of basalith: /b/basalith.dump")
	assert.Contains(t, r.out, "Basalith v0.3.0 → v0.4.0: up to date")
}

func TestUpgradeCommand_BackupFailureStops(t *testing.T) {
	bk := &fakeBackupSvc{rep: backup.Report{DumpErr: errors.New("x")}}
	bk.rep.Fatal = errors.New("disk full")
	r := runUpgrade(t, true, bk)
	assert.Equal(t, 1, r.code)
	assert.Contains(t, r.err, "disk full")
	assert.Contains(t, r.err, "df -h")
	assert.NotContains(t, r.out, ": up to date")
}

// The doctor checks, projects included, come before any
// change: on failure, neither backup nor replacement.
func TestUpgradeCommand_UnhealthyRefuses(t *testing.T) {
	res := append(greenResults(), hostcheck.Result{ID: "disk", Title: "Disk", Detail: "4% free", Status: hostcheck.Failed, Blocking: true})
	h := &fakeHealth{results: res}
	bk := &fakeBackupSvc{}
	r := runUpgradeHealth(t, true, bk, h)
	assert.Equal(t, 1, r.code)
	assert.Contains(t, r.err, "Nothing was changed: first fix Disk: 4% free")
	assert.Nil(t, bk.got, "no backup")
	assert.Equal(t, []string{"alpha"}, h.gotNames)

	bk = &fakeBackupSvc{rep: backup.Report{Dumped: []backup.Backup{{DB: "basalith", Path: "/b/basalith.dump"}}}}
	r = runUpgradeHealth(t, true, bk, &fakeHealth{results: res}, "--allow-unhealthy")
	require.Equal(t, 0, r.code, r.err)
	assert.Contains(t, r.out, "--allow-unhealthy")
	assert.Contains(t, r.out, ": up to date")
}

func TestUpgradeCommand_HelpDocumentsAllowUnhealthy(t *testing.T) {
	var out bytes.Buffer
	cmd := NewRootCommand(Deps{Out: &out, Err: io.Discard})
	cmd.SetArgs([]string{"upgrade", "--help"})
	require.NoError(t, cmd.Execute())
	assert.Contains(t, out.String(), "--allow-unhealthy")
	assert.Contains(t, out.String(), "in the new version")
}

func runUpgradeApply(t *testing.T, root bool, health *fakeHealth, reconcileErr error) (upgradeRun, int) {
	return runUpgradeApplyProjects(t, root, health, reconcileErr, nil)
}

func runUpgradeApplyProjects(t *testing.T, root bool, health *fakeHealth, reconcileErr, projectsErr error) (upgradeRun, int) {
	t.Helper()
	var out, errb bytes.Buffer
	var r upgradeRun
	tries := 0
	cmd := NewRootCommand(Deps{
		Out: &out, Err: &errb, In: strings.NewReader(""),
		IsRoot: func() bool { return root },
		Health: func() (HealthService, error) { tries++; return health, nil },
		Projects: func(context.Context) (ProjectService, func(), error) {
			if projectsErr != nil {
				return nil, nil, projectsErr
			}
			return &fakeService{infos: []engine.ProjectInfo{{Name: "alpha"}}}, nil, nil
		},
		UpgradeApply: func(events chan<- install.Event) (upgrade.ApplyDeps, func(), error) {
			r.built = true
			now := time.Date(2026, 11, 12, 0, 0, 0, 0, time.UTC)
			return upgrade.ApplyDeps{
				Reconcile: func(ctx context.Context) (install.Summary, error) {
					events <- install.Event{Kind: install.StepStarted, Step: 1, Title: "Docker"}
					events <- install.Event{Kind: install.StepDone, Step: 1, Title: "Docker", Detail: "unchanged"}
					return install.Summary{}, reconcileErr
				},
				Now:   func() time.Time { return now },
				Sleep: func(_ context.Context, d time.Duration) error { now = now.Add(d); return nil },
			}, func() {}, nil
		},
	})
	cmd.SetArgs([]string{"upgrade", "apply"})
	r.code = Run(context.Background(), cmd)
	r.out, r.err = out.String(), errb.String()
	return r, tries
}

func TestUpgradeApplyCommand(t *testing.T) {
	t.Run("root only", func(t *testing.T) {
		r, _ := runUpgradeApply(t, false, &fakeHealth{}, nil)
		assert.Equal(t, 1, r.code)
		assert.Equal(t, "Run it with sudo: sudo basalith upgrade apply\n", r.err)
		assert.False(t, r.built)
	})
	t.Run("steps displayed, health checked with the projects", func(t *testing.T) {
		h := &fakeHealth{results: greenResults()}
		r, tries := runUpgradeApply(t, true, h, nil)
		require.Equal(t, 0, r.code, r.err)
		assert.Contains(t, r.out, "Docker")
		// A single clean read is no longer enough: clean and identical reads
		// over 10 s (0, 3, 6, 9, 12 s).
		assert.Equal(t, 5, tries, "clean reads over the stability window when all is well")
		assert.Equal(t, []string{"alpha"}, h.gotNames)
	})
	t.Run("health failed: code 1", func(t *testing.T) {
		res := []hostcheck.Result{{ID: "containers", Title: "Containers", Detail: "stopped", Status: hostcheck.Failed, Blocking: true}}
		r, tries := runUpgradeApply(t, true, &fakeHealth{results: res}, nil)
		assert.Equal(t, 1, r.code)
		assert.Contains(t, r.err, "stopped")
		assert.Equal(t, 31, tries)
	})
	t.Run("unreadable projects: blocking failure", func(t *testing.T) {
		r, tries := runUpgradeApplyProjects(t, true, &fakeHealth{results: greenResults()}, nil, errors.New("Postgres is not answering"))
		assert.Equal(t, 1, r.code)
		assert.Contains(t, r.err, "Projects")
		assert.Contains(t, r.err, "Postgres is not answering")
		assert.Equal(t, 31, tries)
	})
	t.Run("Reconcile failed: code 1", func(t *testing.T) {
		r, tries := runUpgradeApply(t, true, &fakeHealth{results: greenResults()}, errors.New("step 5"))
		assert.Equal(t, 1, r.code)
		assert.Contains(t, r.err, "step 5")
		assert.Equal(t, 0, tries)
	})
	t.Run("hidden in the help", func(t *testing.T) {
		var out bytes.Buffer
		cmd := NewRootCommand(Deps{Out: &out, Err: io.Discard})
		cmd.SetArgs([]string{"upgrade", "--help"})
		require.NoError(t, cmd.Execute())
		assert.NotContains(t, out.String(), "apply")
		assert.Contains(t, out.String(), "--allow-downgrade")
	})
}

// The lock held can come from upgrade, uninstall or "module": the line
// names them all.
func TestUpgradeCheck_RunningSaysModule(t *testing.T) {
	deps := Deps{
		UpgradeState:   func() (upgrade.State, error) { return upgrade.State{Phase: upgrade.Applied}, nil },
		UpgradeRunning: func() bool { return true },
	}
	r, ok := upgradeCheck(deps)
	require.True(t, ok)
	assert.False(t, r.Blocking)
	assert.Equal(t, "another Basalith command (install, update, uninstall, module, certificate or alerts) is running", r.Detail)
}
