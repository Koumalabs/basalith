package backup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"syscall"
	"time"

	"github.com/basalith/basalith/internal/system"
)

// DefaultLockPath is the lock (in a folder only root writes: /run/lock
// is open to everyone, a local user could put a blocking lock there) that keeps two backups from overlapping.
const DefaultLockPath = "/var/lib/basalith/backup.lock"

// ErrBusy: another backup holds the lock.
var ErrBusy = errors.New("A backup is already running.")

// Job is a run of `basalith backup run`: dumps, rotation, then upload
// to S3 of the dumps from this run.
type Job struct {
	Dumper    Dumper
	Runner    system.Runner
	Dir       string
	Retention time.Duration
	// Uploader sends to S3; nil if S3 is not configured. NewUploader, if it
	// is set and Uploader is nil, builds it at upload time: the
	// S3 configuration then only gets in the way of `backup run`.
	Uploader    Uploader
	NewUploader func() (Uploader, error)
	// Files and LockPath designate the lock file (default DefaultLockPath).
	Files    system.Files
	LockPath string
	// Log receives one line per failure (nil: nothing). The command already prints
	// each failure on stderr: do not connect stderr here, it would be doubled.
	Log io.Writer
}

// Report is the result of a Job. DumpErr and UploadErr join *Failure.
// Fatal is non-nil when nothing was attempted (ErrBusy, unreadable lock).
type Report struct {
	Dumped    []Backup
	DumpErr   error
	Pruned    []string
	PruneErr  error
	Uploaded  []Backup
	UploadErr error
	Fatal     error
}

// OK says whether everything succeeded.
func (r Report) OK() bool {
	return r.Fatal == nil && r.DumpErr == nil && r.PruneErr == nil && r.UploadErr == nil
}

func (j Job) lock() (release func(), err error) { return TryLock(j.Files, j.LockPath) }

// TryLock takes the backup lock (empty path: DefaultLockPath) without
// waiting; held: ErrBusy. The returned function releases it. The automatic
// restart takes it so it never cuts a backup short.
func TryLock(files system.Files, path string) (release func(), err error) {
	if path == "" {
		path = DefaultLockPath
	}
	f, err := files.OpenLock(path, 0o600)
	if err != nil {
		return nil, err
	}
	st, err := f.Stat()
	if err == nil {
		err = checkLockFile(st, files.Root == "")
	}
	if err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("lock %s refused: %w", path, err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, ErrBusy
		}
		return nil, fmt.Errorf("lock %s: %w", path, err)
	}
	return func() { _ = f.Close() }, nil // closing releases the lock
}

// checkLockFile requires a regular file, owned by root if enforceOwner (not under
// Files.Root in tests, as for chown).
func checkLockFile(st os.FileInfo, enforceOwner bool) error {
	if !st.Mode().IsRegular() {
		return errors.New("it is not a regular file")
	}
	if !enforceOwner {
		return nil
	}
	sys, ok := st.Sys().(*syscall.Stat_t)
	if !ok || sys.Uid != 0 {
		return errors.New("it is not owned by root")
	}
	return nil
}

func (j Job) logf(format string, a ...any) {
	if j.Log != nil {
		fmt.Fprintf(j.Log, "backup: "+format+"\n", a...)
	}
}

// Run backs up dbs, applies the rotation, then uploads each successful dump.
// A failure in one step does not stop the next ones, and an upload failure never
// deletes the local file. Each failure is also written to Log.
func (j Job) Run(ctx context.Context, dbs []string, now time.Time) Report {
	release, err := j.lock()
	if err != nil {
		j.logf("%s", err)
		return Report{Fatal: err}
	}
	defer release()

	var r Report
	// Prune first: expired backups free the space the new dumps need.
	r.Pruned, r.PruneErr = PruneKeeping(j.Dir, j.Retention, now, dbs)
	if r.PruneErr != nil {
		j.logf("rotation failed: %s", r.PruneErr)
	}
	r.Dumped, r.DumpErr = j.Dumper.runOpen(ctx, j.Runner, j.Dir, dbs, now)
	defer func() {
		for _, b := range r.Dumped {
			_ = b.Close()
		}
	}()
	for _, f := range Failures(r.DumpErr) {
		j.logf("backup of %s failed: %s", f.DB, f.Err)
	}
	if r.DumpErr != nil && len(Failures(r.DumpErr)) == 0 {
		j.logf("backups failed: %s", r.DumpErr)
	}
	// A project of the same name created again: its folder is live again. A
	// new project has its first backup: its creation marker has done its job.
	if len(r.Dumped) > 0 {
		if root, err := os.OpenRoot(j.Dir); err != nil {
			j.logf("deletion markers not checked: %s", err)
		} else {
			for _, b := range r.Dumped {
				for _, m := range []string{DeletedMarker, CreatedMarker} {
					if err := root.Remove(b.DB + "/" + m); err != nil && !errors.Is(err, fs.ErrNotExist) {
						j.logf("marker of %s not removed: %s", b.DB, err)
					}
				}
			}
			root.Close()
		}
	}
	up := j.Uploader
	var upErr error
	if up == nil && j.NewUploader != nil {
		up, upErr = j.NewUploader()
	}
	var errs []error
	if up != nil || upErr != nil {
		for _, b := range r.Dumped {
			err := upErr
			if err == nil {
				var rd io.Reader
				var size int64
				if rd, size, err = b.reader(); err == nil {
					err = up.Upload(ctx, b, rd, size)
				}
			}
			if err != nil {
				j.logf("upload of %s to S3 failed: %s", b.DB, err)
				errs = append(errs, &Failure{DB: b.DB, Err: err})
				continue
			}
			r.Uploaded = append(r.Uploaded, b)
		}
	}
	r.UploadErr = errors.Join(errs...)
	return r
}
