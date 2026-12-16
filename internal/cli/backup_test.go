package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/backup"
	"github.com/basalith/basalith/internal/engine"
	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/system/systemtest"
)

type realBackups struct {
	job backup.Job
	now time.Time
}

func (s realBackups) Run(ctx context.Context, dbs []string) backup.Report {
	return s.job.Run(ctx, dbs, s.now)
}
func (s realBackups) List(db string) ([]backup.Backup, error) {
	if db == "" {
		return backup.ListAll(s.job.Dir)
	}
	return backup.List(s.job.Dir, db)
}

type fakeUploader struct {
	failFor map[string]error
	sent    []string
}

func (f *fakeUploader) Upload(_ context.Context, b backup.Backup, _ io.Reader, _ int64) error {
	if err := f.failFor[b.DB]; err != nil {
		return err
	}
	f.sent = append(f.sent, b.DB)
	return nil
}

var now0 = time.Date(2026, 11, 2, 15, 4, 5, 0, time.UTC)

const pgd = "docker exec -e PGOPTIONS=-c role=none basalith-postgres pg_dump -Fc --lock-wait-timeout=5min -U postgres -d "

type backupEnv struct {
	dir      string
	fake     *systemtest.Fake
	up       *fakeUploader
	svc      realBackups
	lockRoot string
}

func newBackupEnv(t *testing.T) *backupEnv {
	e := &backupEnv{dir: t.TempDir(), fake: systemtest.New(t), up: &fakeUploader{failFor: map[string]error{}}}
	e.lockRoot = t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(e.lockRoot, "var/lib/basalith"), 0o755))
	e.svc = realBackups{now: now0, job: backup.Job{
		Runner: e.fake, Dir: e.dir, Retention: 14 * 24 * time.Hour, Uploader: e.up,
		Files: system.Files{Root: e.lockRoot}, LockPath: "/var/lib/basalith/backup.lock",
	}}
	return e
}

func (e *backupEnv) exec(t *testing.T, projects ProjectService, isRoot bool, args ...string) (out, errs string, code int) {
	t.Helper()
	var o, er bytes.Buffer
	deps := Deps{Out: &o, Err: &er, IsRoot: func() bool { return isRoot },
		Backups: func(io.Writer) (BackupService, error) { return e.svc, nil }}
	if projects != nil {
		deps.Projects = func(context.Context) (ProjectService, func(), error) { return projects, func() {}, nil }
	}
	root := NewRootCommand(deps)
	root.SetArgs(args)
	code = Run(context.Background(), root)
	return o.String(), er.String(), code
}

func TestBackupCommand_ExitCode(t *testing.T) {
	e := newBackupEnv(t)
	e.fake.On(pgd+"basalith", system.Result{Stdout: []byte("PGDMP-ok")}, nil)
	e.fake.On(pgd+"shop", system.Result{Stdout: []byte("PGDMP-half")}, &system.ExitError{Cmd: "docker exec", Code: 1, Stderr: "database not found"})
	e.fake.On(pgd+"blog", system.Result{Stdout: []byte("PGDMP-ok")}, nil)
	svc := &fakeService{infos: []engine.ProjectInfo{{Name: "blog"}, {Name: "shop"}}}

	out, errs, code := e.exec(t, svc, true, "backup", "run")
	assert.Equal(t, 1, code)
	assert.Contains(t, errs, "Backup of shop failed: ")
	assert.Contains(t, errs, "database not found")
	assert.True(t, strings.HasSuffix(errs, "See \"journalctl -u basalith-backup\" for details, then run \"sudo basalith backup run\" again.\n"), errs)
	assert.NotContains(t, errs, "Backup of blog failed")
	assert.Equal(t, 2, strings.Count(out, "\n"), "one line per success: %q", out)
	assert.Contains(t, out, "basalith")
	assert.Contains(t, out, "blog")
	assert.Equal(t, []string{"basalith", "blog"}, e.up.sent, "only the successes are sent")
	assert.NoFileExists(t, filepath.Join(e.dir, "shop", "shop-20261102T150405Z.dump"))
}

func TestBackupCommand_AllOKIsZero(t *testing.T) {
	e := newBackupEnv(t)
	e.fake.On(pgd, system.Result{Stdout: []byte("PGDMP-ok")}, nil)
	out, errs, code := e.exec(t, &fakeService{infos: []engine.ProjectInfo{{Name: "blog"}}}, true, "backup", "run")
	assert.Equal(t, 0, code, errs)
	assert.Empty(t, errs)
	assert.Equal(t, 2, strings.Count(out, "\n"))
	assert.Contains(t, out, "S3")
}

func TestBackupCommand_UploadFailure(t *testing.T) {
	e := newBackupEnv(t)
	e.fake.On(pgd, system.Result{Stdout: []byte("PGDMP-ok")}, nil)
	e.up.failFor["blog"] = errors.New("network down")
	_, errs, code := e.exec(t, &fakeService{infos: []engine.ProjectInfo{{Name: "blog"}}}, true, "backup", "run")
	assert.Equal(t, 1, code)
	assert.Contains(t, errs, "Sending blog to S3 failed: network down")
	assert.FileExists(t, filepath.Join(e.dir, "blog", "blog-20261102T150405Z.dump"), "the local file stays")
}

func TestBackupCommand_EngineDownStillBacksUpBasalith(t *testing.T) {
	e := newBackupEnv(t)
	e.fake.On(pgd+"basalith", system.Result{Stdout: []byte("PGDMP-ok")}, nil)
	_, errs, code := e.exec(t, &fakeService{err: errors.New("connection refused")}, true, "backup", "run")
	assert.Equal(t, 1, code)
	assert.Contains(t, errs, "connection refused")
	assert.FileExists(t, filepath.Join(e.dir, "basalith", "basalith-20261102T150405Z.dump"))
}

func TestBackupCommand_NeedsRoot(t *testing.T) {
	e := newBackupEnv(t)
	_, errs, code := e.exec(t, &fakeService{}, false, "backup", "run")
	assert.Equal(t, 1, code)
	assert.Contains(t, errs, "root")
	assert.Empty(t, e.fake.Calls())
}

// Pruning runs before the dump: of two expired backups the older goes, the
// newest stays (it was the most recent when pruning ran).
func TestBackupCommand_PrunesBeforeDump(t *testing.T) {
	e := newBackupEnv(t)
	e.fake.On(pgd, system.Result{Stdout: []byte("PGDMP-ok")}, nil)
	seed := func(name string) string {
		p := filepath.Join(e.dir, "blog", name)
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o770))
		require.NoError(t, os.WriteFile(p, []byte("x"), 0o640))
		return p
	}
	older := seed("blog-20260801T000000Z.dump")
	newest := seed("blog-20260901T000000Z.dump")
	_, errs, code := e.exec(t, &fakeService{infos: []engine.ProjectInfo{{Name: "blog"}}}, true, "backup", "run")
	assert.Equal(t, 0, code, errs)
	assert.NoFileExists(t, older)
	assert.FileExists(t, newest)
}

func TestBackupListCommand(t *testing.T) {
	e := newBackupEnv(t)
	for _, p := range []struct{ db, ts string }{{"a", "20261102T150400Z"}, {"a", "20261101T030000Z"}, {"b", "20261102T030000Z"}} {
		f := filepath.Join(e.dir, p.db, p.db+"-"+p.ts+".dump")
		require.NoError(t, os.MkdirAll(filepath.Dir(f), 0o770))
		require.NoError(t, os.WriteFile(f, bytes.Repeat([]byte("x"), 2048), 0o640))
	}
	before := time.Local
	time.Local = time.FixedZone("CET", 3600)
	t.Cleanup(func() { time.Local = before })

	out, errs, code := e.exec(t, nil, false, "backup", "list")
	require.Equal(t, 0, code, errs)
	lines := strings.Split(strings.TrimSpace(out), "\n")
	require.Len(t, lines, 4)
	assert.Equal(t, []string{"DATABASE", "DATE", "SIZE"}, strings.Fields(lines[0])[:3])
	assert.Equal(t, []string{"a", "2026-11-02", "16:04", "2.0", "KB"}, strings.Fields(lines[1]))
	assert.Equal(t, "2026-11-01", strings.Fields(lines[2])[1])
	assert.Equal(t, "b", strings.Fields(lines[3])[0])

	out, _, code = e.exec(t, nil, false, "backup", "list", "b")
	assert.Equal(t, 0, code)
	assert.Equal(t, 2, strings.Count(out, "\n"))
	assert.NotContains(t, out, "2026-11-01")

	_, errs, code = e.exec(t, nil, false, "backup", "list", "a", "b")
	assert.Equal(t, 1, code)
	assert.NotEmpty(t, errs)
	_, errs, code = e.exec(t, nil, false, "backup", "list", "../x")
	assert.Equal(t, 1, code)
	assert.Contains(t, errs, "invalid")
}

func TestBackupCommand_BusyWhenAnotherRunHoldsLock(t *testing.T) {
	e := newBackupEnv(t)
	held, err := os.OpenFile(filepath.Join(e.lockRoot, "var/lib/basalith/backup.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	require.NoError(t, err)
	defer held.Close()
	require.NoError(t, syscall.Flock(int(held.Fd()), syscall.LOCK_EX|syscall.LOCK_NB))

	_, errs, code := e.exec(t, &fakeService{}, true, "backup", "run")
	assert.Equal(t, 1, code)
	assert.Equal(t, "A backup is already running.\nWait for it to finish (systemctl status basalith-backup), then run it again.\n", errs)
	assert.Empty(t, e.fake.Calls())
}

func TestBackupListCommand_NeverBuildsS3(t *testing.T) {
	e := newBackupEnv(t)
	e.svc.job.Uploader = nil
	e.svc.job.NewUploader = func() (backup.Uploader, error) { t.Error("S3 built by list"); return nil, errors.New("x") }
	_, _, code := e.exec(t, nil, false, "backup", "list")
	assert.Equal(t, 0, code)
}

// Each failure appears only once: the command is the only one to print it
// (main's Job has no Log wired to stderr).
func TestBackupCommand_EachFailurePrintedOnce(t *testing.T) {
	e := newBackupEnv(t)
	e.fake.On(pgd+"basalith", system.Result{Stdout: []byte("PGDMP-ok")}, nil)
	e.fake.On(pgd+"shop", system.Result{}, &system.ExitError{Code: 1, Stderr: "cause-unique"})
	_, errs, code := e.exec(t, &fakeService{infos: []engine.ProjectInfo{{Name: "shop"}}}, true, "backup", "run")
	assert.Equal(t, 1, code)
	assert.Equal(t, 1, strings.Count(errs, "cause-unique"), errs)
}

func TestBackupCommand_FatalPrintedOnce(t *testing.T) {
	e := newBackupEnv(t)
	require.NoError(t, syscall.Mkfifo(filepath.Join(e.lockRoot, "var/lib/basalith/backup.lock"), 0o600))
	_, errs, code := e.exec(t, &fakeService{}, true, "backup", "run")
	assert.Equal(t, 1, code)
	assert.Equal(t, 1, strings.Count(errs, "refused"), errs)
	assert.Empty(t, e.fake.Calls())
}
