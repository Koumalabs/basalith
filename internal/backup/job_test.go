package backup_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/backup"
	"github.com/basalith/basalith/internal/config"
	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/system/systemtest"
)

const lockRel = "/var/lib/basalith/backup.lock"

func newJob(t *testing.T, f system.Runner) (backup.Job, string) {
	t.Helper()
	root := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, "var/lib/basalith"), 0o755))
	return backup.Job{
		Runner: f, Dir: t.TempDir(), Retention: 14 * 24 * time.Hour,
		Files: system.Files{Root: root}, LockPath: lockRel,
	}, filepath.Join(root, lockRel)
}

type okUploader struct{ sent []string }

func (u *okUploader) Upload(_ context.Context, b backup.Backup, _ io.Reader, _ int64) error {
	u.sent = append(u.sent, b.DB)
	return nil
}

func TestJob_BusyWhenLockHeld(t *testing.T) {
	f := systemtest.New(t)
	j, lockPath := newJob(t, f)
	held, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	require.NoError(t, err)
	require.NoError(t, syscall.Flock(int(held.Fd()), syscall.LOCK_EX|syscall.LOCK_NB))

	rep := j.Run(context.Background(), []string{"a"}, t0)
	assert.ErrorIs(t, rep.Fatal, backup.ErrBusy)
	assert.False(t, rep.OK())
	assert.Empty(t, f.Calls(), "no dump while another run holds the lock")
	assert.Equal(t, "A backup is already running.", backup.ErrBusy.Error())

	// Lock released: the next one goes through, and releases in turn.
	require.NoError(t, held.Close())
	f.On(dumpPrefix+"a", system.Result{Stdout: []byte("PGDMP-a")}, nil)
	rep = j.Run(context.Background(), []string{"a"}, t0)
	require.NoError(t, rep.Fatal)
	assert.True(t, rep.OK())
	rep = j.Run(context.Background(), []string{"a"}, t0.Add(time.Second))
	assert.NoError(t, rep.Fatal, "the lock is released at the end of Run")
	st, _ := os.Stat(lockPath)
	assert.Equal(t, os.FileMode(0o600), st.Mode().Perm())
}

func TestJob_LogsEveryFailure(t *testing.T) {
	f := systemtest.New(t).
		On(dumpPrefix+"a", system.Result{}, &system.ExitError{Code: 1, Stderr: "boom"}).
		On(dumpPrefix+"b", system.Result{Stdout: []byte("PGDMP-b")}, nil)
	j, _ := newJob(t, f)
	var log bytes.Buffer
	j.Log = &log
	j.NewUploader = func() (backup.Uploader, error) { return nil, errors.New("S3 misconfigured") }
	rep := j.Run(context.Background(), []string{"a", "b"}, t0)
	assert.False(t, rep.OK())
	assert.Contains(t, log.String(), "backup of a failed: ")
	assert.Contains(t, log.String(), "boom")
	assert.Contains(t, log.String(), "upload of b to S3 failed: S3 misconfigured")
	assert.FileExists(t, filepath.Join(j.Dir, "b", "b-20261102T150405Z.dump"), "the local file stays")
}

func TestJob_UploaderBuiltLazilyOnlyWhenNeeded(t *testing.T) {
	f := systemtest.New(t).On(dumpPrefix+"a", system.Result{Stdout: []byte("PGDMP-a")}, nil)
	j, _ := newJob(t, f)
	built := 0
	up := &okUploader{}
	j.NewUploader = func() (backup.Uploader, error) { built++; return up, nil }
	assert.Equal(t, 0, built, "nothing is built before Run")
	rep := j.Run(context.Background(), []string{"a"}, t0)
	assert.True(t, rep.OK())
	assert.Equal(t, 1, built)
	assert.Equal(t, []string{"a"}, up.sent)
}

// swapUploader replaces the dump with something else just before the upload, as
// the console would (group basalith, folder 2770) after the rename.
type swapUploader struct {
	inner backup.Uploader
	swap  func(path string) error
}

func (s swapUploader) Upload(ctx context.Context, b backup.Backup, r io.Reader, size int64) error {
	if err := os.Remove(b.Path); err != nil {
		return err
	}
	if err := s.swap(b.Path); err != nil {
		return err
	}
	return s.inner.Upload(ctx, b, r, size)
}

func s3Capture(t *testing.T) (backup.Uploader, func() string) {
	t.Helper()
	var mu sync.Mutex
	var body string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut && strings.Count(r.URL.Path, "/") > 1 {
			b, _ := io.ReadAll(r.Body)
			mu.Lock()
			body = string(b)
			mu.Unlock()
			w.Header().Set("ETag", `"abc"`)
		}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)
	u, err := backup.NewS3(config.Config{S3: config.S3Config{
		Endpoint: srv.URL, Bucket: "bkt", AccessKey: "AKIATESTACCESS", SecretKey: "sekret", Region: "us-east-1",
	}})
	require.NoError(t, err)
	return u, func() string { mu.Lock(); defer mu.Unlock(); return body }
}

func TestJob_UploadsDescriptorNotPath_Symlink(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "shadow")
	require.NoError(t, os.WriteFile(outside, []byte("root:$6$SECRET-HASH"), 0o600))
	f := systemtest.New(t).On(dumpPrefix+"a", system.Result{Stdout: []byte("PGDMP-real-dump")}, nil)
	j, _ := newJob(t, f)
	inner, got := s3Capture(t)
	j.Uploader = swapUploader{inner: inner, swap: func(p string) error { return os.Symlink(outside, p) }}

	rep := j.Run(context.Background(), []string{"a"}, t0)
	require.NoError(t, rep.UploadErr)
	assert.Contains(t, got(), "PGDMP-real-dump")
	assert.NotContains(t, got(), "SECRET-HASH")
}

func TestJob_UploadsDescriptorNotPath_Fifo(t *testing.T) {
	f := systemtest.New(t).On(dumpPrefix+"a", system.Result{Stdout: []byte("PGDMP-real-dump")}, nil)
	j, _ := newJob(t, f)
	inner, got := s3Capture(t)
	j.Uploader = swapUploader{inner: inner, swap: func(p string) error { return syscall.Mkfifo(p, 0o600) }}

	done := make(chan backup.Report, 1)
	go func() { done <- j.Run(context.Background(), []string{"a"}, t0) }()
	select {
	case rep := <-done:
		require.NoError(t, rep.UploadErr)
		assert.Contains(t, got(), "PGDMP-real-dump")
	case <-time.After(10 * time.Second):
		t.Fatal("the upload is blocked on a FIFO")
	}
}

func TestBackup_FromListCannotBeUploaded(t *testing.T) {
	dir := t.TempDir()
	seed(t, dir, "a", t0)
	l, err := backup.List(dir, "a")
	require.NoError(t, err)
	_, _, err = l[0].Reader()
	assert.Error(t, err)
}

func TestJob_LockMustBeRegularFileOwnedByRoot(t *testing.T) {
	p := filepath.Join(t.TempDir(), "l")
	require.NoError(t, os.WriteFile(p, nil, 0o600))
	st, err := os.Stat(p)
	require.NoError(t, err)
	assert.NoError(t, backup.CheckLockFile(st, false))
	if os.Geteuid() != 0 {
		assert.Error(t, backup.CheckLockFile(st, true), "file of a user other than root")
	}
	dst, _ := os.Stat(t.TempDir())
	assert.Error(t, backup.CheckLockFile(dst, false), "a folder is not a lock")

	// FIFO put in place of the lock: refused, without blocking.
	f := systemtest.New(t)
	j, lockPath := newJob(t, f)
	require.NoError(t, syscall.Mkfifo(lockPath, 0o600))
	done := make(chan backup.Report, 1)
	go func() { done <- j.Run(context.Background(), []string{"a"}, t0) }()
	select {
	case rep := <-done:
		require.Error(t, rep.Fatal)
		assert.Contains(t, rep.Fatal.Error(), "refused")
	case <-time.After(10 * time.Second):
		t.Fatal("Run blocked on a FIFO")
	}
	assert.Empty(t, f.Calls())
}

func TestDefaultLockPathIsInRootOnlyDir(t *testing.T) {
	assert.Equal(t, "/var/lib/basalith/backup.lock", backup.DefaultLockPath)
}

// TryLock takes the backup lock without waiting: held, ErrBusy
// (the automatic restart must not cut a backup short).
func TestTryLock(t *testing.T) {
	root := t.TempDir()
	f := system.Files{Root: root}
	require.NoError(t, os.MkdirAll(filepath.Join(root, "/var/lib/basalith"), 0o755))
	release, err := backup.TryLock(f, "")
	require.NoError(t, err)
	_, err = backup.TryLock(f, backup.DefaultLockPath)
	assert.ErrorIs(t, err, backup.ErrBusy)
	release()
	release, err = backup.TryLock(f, "")
	require.NoError(t, err)
	release()
}

func TestJob_BackupOfSameNameUnmarks(t *testing.T) {
	j, _ := newJob(t, systemtest.New(t).On(dumpPrefix+"a", system.Result{Stdout: []byte("PGDMP-a")}, nil))
	old := seed(t, j.Dir, "a", t0.Add(-30*24*time.Hour))
	require.NoError(t, backup.MarkDeleted(j.Dir, "a"))
	rep := j.Run(context.Background(), []string{"a"}, t0)
	require.NoError(t, rep.PruneErr)
	assert.NoFileExists(t, filepath.Join(j.Dir, "a", backup.DeletedMarker), "project a exists again")
	// Pruning runs before the dump: the old backup is still the most recent
	// of a live database then, and stays until the next run.
	assert.FileExists(t, old, "kept: most recent when pruning ran, database is live")
}

func TestJob_FirstBackupClearsCreatedMarker(t *testing.T) {
	j, _ := newJob(t, systemtest.New(t).On(dumpPrefix+"a", system.Result{Stdout: []byte("PGDMP-a")}, nil))
	require.NoError(t, backup.MarkCreated(j.Dir, "a", t0.Add(-time.Hour)))
	rep := j.Run(context.Background(), []string{"a"}, t0)
	require.NoError(t, rep.DumpErr)
	assert.NoFileExists(t, filepath.Join(j.Dir, "a", backup.CreatedMarker), "the first backup is done")
}

func TestRun_PrunesBeforeDumping(t *testing.T) {
	j, _ := newJob(t, systemtest.New(t).On(dumpPrefix+"a", system.Result{}, errors.New("boom")))
	day := 24 * time.Hour
	old := seed(t, j.Dir, "a", t0.Add(-30*day))
	recent := seed(t, j.Dir, "a", t0.Add(-day))
	rep := j.Run(context.Background(), []string{"a"}, t0)
	require.Error(t, rep.DumpErr)
	assert.NoFileExists(t, old)
	assert.FileExists(t, recent)
	assert.Equal(t, []string{old}, rep.Pruned)
}

// orderRunner checks, when pg_dump is called, whether the expired file is gone.
type orderRunner struct {
	expired    string
	goneAtDump bool
	sawDump    bool
}

func (o *orderRunner) Run(_ context.Context, c system.Cmd) (system.Result, error) {
	for _, a := range c.Args {
		if a == "pg_dump" {
			o.sawDump = true
			_, err := os.Stat(o.expired)
			o.goneAtDump = errors.Is(err, os.ErrNotExist)
		}
	}
	if c.Stdout != nil {
		_, _ = c.Stdout.Write([]byte("PGDMP-a"))
	}
	return system.Result{}, nil
}

func TestRun_PruneOrder(t *testing.T) {
	o := &orderRunner{}
	j, _ := newJob(t, o)
	day := 24 * time.Hour
	o.expired = seed(t, j.Dir, "a", t0.Add(-30*day))
	seed(t, j.Dir, "a", t0.Add(-day))
	rep := j.Run(context.Background(), []string{"a"}, t0)
	require.NoError(t, rep.DumpErr)
	require.True(t, o.sawDump)
	assert.True(t, o.goneAtDump, "the expired backup must be pruned before pg_dump runs")
}
