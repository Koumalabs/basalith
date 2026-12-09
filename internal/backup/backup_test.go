package backup_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/backup"
	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/system/systemtest"
)

var t0 = time.Date(2026, 11, 2, 15, 4, 5, 0, time.UTC)

func put(t *testing.T, path string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte("x"), 0o640))
}

func dumpName(db string, at time.Time) string {
	return fmt.Sprintf("%s-%s.dump", db, at.UTC().Format(backup.TimeLayout))
}

func seed(t *testing.T, dir, db string, at time.Time) string {
	t.Helper()
	p := filepath.Join(dir, db, dumpName(db, at))
	put(t, p)
	return p
}

func TestPrune_KeepsLatest(t *testing.T) {
	day := 24 * time.Hour
	retention := 14 * day

	t.Run("only backup, 30 days old, kept", func(t *testing.T) {
		dir := t.TempDir()
		p := seed(t, dir, "a", t0.Add(-30*day))
		removed, err := backup.Prune(dir, retention, t0)
		require.NoError(t, err)
		assert.Empty(t, removed)
		assert.FileExists(t, p)
	})

	t.Run("1, 13, 15 and 30 days", func(t *testing.T) {
		dir := t.TempDir()
		var ps []string
		for _, d := range []time.Duration{1, 13, 15, 30} {
			ps = append(ps, seed(t, dir, "a", t0.Add(-d*day)))
		}
		removed, err := backup.Prune(dir, retention, t0)
		require.NoError(t, err)
		assert.ElementsMatch(t, ps[2:], removed)
		assert.FileExists(t, ps[0])
		assert.FileExists(t, ps[1])
		assert.NoFileExists(t, ps[2])
		assert.NoFileExists(t, ps[3])
	})

	t.Run("exactly the retention: kept", func(t *testing.T) {
		dir := t.TempDir()
		seed(t, dir, "a", t0.Add(-time.Hour))
		p := seed(t, dir, "a", t0.Add(-retention))
		removed, err := backup.Prune(dir, retention, t0)
		require.NoError(t, err)
		assert.Empty(t, removed)
		assert.FileExists(t, p)
	})

	t.Run("per database, empty folder left, partial and foreign files untouched", func(t *testing.T) {
		dir := t.TempDir()
		old := seed(t, dir, "a", t0.Add(-40*day))
		newest := seed(t, dir, "a", t0.Add(-20*day))
		other := seed(t, dir, "b", t0.Add(-40*day))
		foreign := filepath.Join(dir, "a", "notes.txt")
		put(t, foreign)
		partial := filepath.Join(dir, "a", "a-20200101T000000Z.dump.partial")
		put(t, partial)
		_, err := backup.Prune(dir, retention, t0)
		require.NoError(t, err)
		assert.NoFileExists(t, old)
		assert.FileExists(t, newest) // older than the retention, but the last of a
		assert.FileExists(t, other)  // last of b
		assert.FileExists(t, foreign)
		assert.FileExists(t, partial)
	})

	t.Run("does not follow symbolic links", func(t *testing.T) {
		dir := t.TempDir()
		outside := t.TempDir()
		victim := filepath.Join(outside, "victim.dump")
		require.NoError(t, os.WriteFile(victim, []byte("x"), 0o600))
		seed(t, dir, "a", t0.Add(-time.Hour))
		link := filepath.Join(dir, "a", dumpName("a", t0.Add(-40*24*time.Hour)))
		require.NoError(t, os.Symlink(victim, link))
		// database folder that is a link to another folder
		require.NoError(t, os.Symlink(outside, filepath.Join(dir, "c")))
		_, err := backup.Prune(dir, 24*time.Hour, t0)
		require.NoError(t, err)
		assert.FileExists(t, victim)
		_, err = os.Lstat(link)
		assert.NoError(t, err, "a symbolic link is not a backup: it stays")
	})
}

func TestRemoveAll(t *testing.T) {
	dir := t.TempDir()
	seed(t, dir, "a", t0)
	seed(t, dir, "ab", t0)
	require.NoError(t, backup.RemoveAll(dir, "a"))
	assert.NoDirExists(t, filepath.Join(dir, "a"))
	assert.DirExists(t, filepath.Join(dir, "ab"))
	require.NoError(t, backup.RemoveAll(dir, "a"), "already missing: not an error")

	for _, bad := range []string{"", "..", "../x", "A", "a/b", "a b", strings.Repeat("a", 65)} {
		assert.Error(t, backup.RemoveAll(dir, bad), bad)
	}
	assert.DirExists(t, filepath.Join(dir, "ab"))

	outside := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(outside, "f"), []byte("x"), 0o600))
	require.NoError(t, os.Symlink(outside, filepath.Join(dir, "lien")))
	assert.Error(t, backup.RemoveAll(dir, "lien"))
	assert.FileExists(t, filepath.Join(outside, "f"))
}

func TestList_IgnoresPartialAndForeignFiles(t *testing.T) {
	dir := t.TempDir()
	older := seed(t, dir, "a", t0.Add(-time.Hour))
	newer := seed(t, dir, "a", t0)
	for _, n := range []string{
		"a-20261102T150405Z.dump.partial",
		"a-20261102T150405.dump",      // no Z
		"a-2026-11-02T15:04:05Z.dump", // other format
		"a-20261302T150405Z.dump",     // invalid date
		"a-20261102T150405Zx.dump",
		"b-20261102T150405Z.dump", // other database
		"a-20261102T150405Z.dump.sha",
		"notes.txt",
	} {
		put(t, filepath.Join(dir, "a", n))
	}
	require.NoError(t, os.Mkdir(filepath.Join(dir, "a", "a-20261101T000000Z.dump"), 0o755))
	require.NoError(t, os.Symlink(older, filepath.Join(dir, "a", "a-20261031T000000Z.dump")))

	got, err := backup.List(dir, "a")
	require.NoError(t, err)
	require.Len(t, got, 2)
	assert.Equal(t, newer, got[0].Path)
	assert.Equal(t, older, got[1].Path)
	assert.Equal(t, t0, got[0].Time)
	assert.Equal(t, "a", got[0].DB)
	assert.Equal(t, int64(1), got[0].Size)

	last, ok, err := backup.Latest(dir, "a")
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, newer, last.Path)

	_, ok, err = backup.Latest(dir, "zzz")
	require.NoError(t, err)
	assert.False(t, ok)
	_, err = backup.List(dir, "../a")
	assert.Error(t, err)
}

func TestListAll(t *testing.T) {
	dir := t.TempDir()
	seed(t, dir, "b", t0)
	seed(t, dir, "a", t0.Add(-time.Hour))
	seed(t, dir, "a", t0)
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "Bad Name"), 0o755))
	got, err := backup.ListAll(dir)
	require.NoError(t, err)
	var names []string
	for _, b := range got {
		names = append(names, b.DB+"@"+b.Time.Format("15"))
	}
	assert.Equal(t, []string{"a@15", "a@14", "b@15"}, names)

	got, err = backup.ListAll(filepath.Join(dir, "absent"))
	require.NoError(t, err)
	assert.Empty(t, got)
}

const dumpPrefix = "docker exec -e PGOPTIONS=-c role=none basalith-postgres pg_dump -Fc --lock-wait-timeout=5min -U postgres -d "

func TestRun_WritesDumpWithRightCommand(t *testing.T) {
	dir := t.TempDir()
	f := systemtest.New(t).On(dumpPrefix+"a", system.Result{Stdout: []byte("PGDMP-content")}, nil)
	got, err := backup.Dumper{}.Run(context.Background(), f, dir, []string{"a"}, t0)
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, []string{dumpPrefix + "a"}, f.Lines(), "neither -h nor a password")
	assert.Equal(t, filepath.Join(dir, "a", "a-20261102T150405Z.dump"), got[0].Path)
	assert.Equal(t, int64(len("PGDMP-content")), got[0].Size)
	assert.Equal(t, t0, got[0].Time)
	b, err := os.ReadFile(got[0].Path)
	require.NoError(t, err)
	assert.Equal(t, "PGDMP-content", string(b))
	st, _ := os.Stat(got[0].Path)
	assert.Equal(t, os.FileMode(0o640), st.Mode().Perm())
	st, _ = os.Stat(filepath.Join(dir, "a"))
	assert.Equal(t, os.ModeSetgid|0o770, st.Mode()&(os.ModeSetgid|os.ModePerm))
	assert.Empty(t, partials(t, dir))
}

func TestRun_UsesContainerAndLocalTimeIsUTC(t *testing.T) {
	dir := t.TempDir()
	f := systemtest.New(t).On("docker exec -e PGOPTIONS=-c role=none mon-pg pg_dump -Fc --lock-wait-timeout=5min -U postgres -d a", system.Result{Stdout: []byte("PGDMP-x")}, nil)
	paris := time.FixedZone("CET", 3600)
	got, err := backup.Dumper{Container: "mon-pg"}.Run(context.Background(), f, dir, []string{"a"}, t0.In(paris))
	require.NoError(t, err)
	assert.Equal(t, "a-20261102T150405Z.dump", filepath.Base(got[0].Path))
	assert.Equal(t, time.UTC, got[0].Time.Location())
}

func partials(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, _ error) error {
		if strings.HasSuffix(p, ".partial") {
			out = append(out, p)
		}
		return nil
	})
	return out
}

func TestRun_PartialRemovedOnError(t *testing.T) {
	dir := t.TempDir()
	f := systemtest.New(t).
		On(dumpPrefix+"a", system.Result{Stdout: []byte("PGDMP-incomplete"), Stderr: []byte("boom")},
			&system.ExitError{Cmd: "docker exec", Code: 1, Stderr: "boom"}).
		On(dumpPrefix+"b", system.Result{Stdout: []byte("PGDMP-b")}, nil)
	got, err := backup.Dumper{}.Run(context.Background(), f, dir, []string{"a", "b"}, t0)
	require.Error(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, "b", got[0].DB)

	assert.Empty(t, partials(t, dir))
	assert.NoFileExists(t, filepath.Join(dir, "a", "a-20261102T150405Z.dump"))
	l, _ := backup.List(dir, "a")
	assert.Empty(t, l)
	assert.FileExists(t, filepath.Join(dir, "b", "b-20261102T150405Z.dump"))

	fails := backup.Failures(err)
	require.Len(t, fails, 1)
	assert.Equal(t, "a", fails[0].DB)
	assert.Contains(t, err.Error(), "a")
	assert.Contains(t, fails[0].Err.Error(), "boom")
}

func TestRun_KeepsPreviousBackupOnFailure(t *testing.T) {
	dir := t.TempDir()
	prev := seed(t, dir, "a", t0.Add(-24*time.Hour))
	f := systemtest.New(t).On(dumpPrefix+"a", system.Result{Stdout: []byte("half")}, &system.ExitError{Code: 1})
	_, err := backup.Dumper{}.Run(context.Background(), f, dir, []string{"a"}, t0)
	require.Error(t, err)
	last, ok, err := backup.Latest(dir, "a")
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, prev, last.Path)
	_, err = backup.Prune(dir, time.Hour, t0)
	require.NoError(t, err)
	assert.FileExists(t, prev, "the only backup is never deleted")
}

func TestRun_RejectsBadNamesBeforeAnyCommand(t *testing.T) {
	dir := t.TempDir()
	f := systemtest.New(t)
	for _, bad := range []string{"", "A", "a-b", "a b", "../x", "a;b", strings.Repeat("a", 65), "é"} {
		got, err := backup.Dumper{}.Run(context.Background(), f, dir, []string{bad}, t0)
		require.Error(t, err, bad)
		assert.Empty(t, got)
	}
	assert.Empty(t, f.Calls())
	entries, _ := os.ReadDir(dir)
	assert.Empty(t, entries)
}

func TestRun_SameSecondDoesNotOverwrite(t *testing.T) {
	dir := t.TempDir()
	f := systemtest.New(t).On(dumpPrefix+"a", system.Result{Stdout: []byte("new")}, nil)
	existing := seed(t, dir, "a", t0)
	_, err := backup.Dumper{}.Run(context.Background(), f, dir, []string{"a"}, t0)
	require.Error(t, err)
	b, _ := os.ReadFile(existing)
	assert.Equal(t, "x", string(b))
	assert.Empty(t, partials(t, dir))

	// a .partial from another run in progress (recent) is not overwritten
	dir2 := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir2, "a"), 0o770))
	p := filepath.Join(dir2, "a", "a-20261102T150405Z.dump.partial")
	require.NoError(t, os.WriteFile(p, []byte("other"), 0o640))
	require.NoError(t, os.Chtimes(p, t0, t0))
	_, err = backup.Dumper{}.Run(context.Background(), f, dir2, []string{"a"}, t0)
	require.Error(t, err)
	b, _ = os.ReadFile(p)
	assert.Equal(t, "other", string(b))
}

func TestRun_RemovesStalePartials(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "a"), 0o770))
	stale := filepath.Join(dir, "a", "a-20261101T030000Z.dump.partial")
	fresh := filepath.Join(dir, "a", "a-20261102T150000Z.dump.partial")
	other := filepath.Join(dir, "a", "a-20261101T030000Z.dump")
	for _, p := range []string{stale, fresh, other} {
		require.NoError(t, os.WriteFile(p, []byte("x"), 0o640))
	}
	require.NoError(t, os.Chtimes(stale, t0.Add(-2*time.Hour), t0.Add(-2*time.Hour)))
	require.NoError(t, os.Chtimes(fresh, t0.Add(-10*time.Minute), t0.Add(-10*time.Minute)))
	require.NoError(t, os.Chtimes(other, t0.Add(-5*time.Hour), t0.Add(-5*time.Hour)))
	f := systemtest.New(t).On(dumpPrefix+"a", system.Result{Stdout: []byte("PGDMP-ok")}, nil)
	_, err := backup.Dumper{}.Run(context.Background(), f, dir, []string{"a"}, t0)
	require.NoError(t, err)
	assert.NoFileExists(t, stale)
	assert.FileExists(t, fresh)
	assert.FileExists(t, other)
}

// enospcRunner simulates a disk that fills up: the dump writes a bit, then
// the write fails, and pg_dump dies of SIGPIPE (ExitError, not the write
// error).
type enospcRunner struct{}

func (enospcRunner) Run(_ context.Context, c system.Cmd) (system.Result, error) {
	_, _ = c.Stdout.Write([]byte("start"))
	return system.Result{}, &system.ExitError{Cmd: "docker exec", Code: 141}
}

func TestRun_DiskFull(t *testing.T) {
	dir := t.TempDir()
	prev := seed(t, dir, "a", t0.Add(-24*time.Hour))
	d := backup.Dumper{}.WithWrap(func(io.Writer) io.Writer { return failingWriter{} })
	got, err := d.Run(context.Background(), enospcRunner{}, dir, []string{"a"}, t0)
	require.Error(t, err)
	assert.Empty(t, got)
	assert.Contains(t, err.Error(), "disk full")
	assert.Empty(t, partials(t, dir))
	assert.FileExists(t, prev)
	assert.NoFileExists(t, filepath.Join(dir, "a", "a-20261102T150405Z.dump"))
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) {
	return 0, &os.PathError{Op: "write", Path: "x", Err: syscall.ENOSPC}
}

func TestFailureMessages(t *testing.T) {
	err := errors.Join(&backup.Failure{DB: "a", Err: errors.New("cause")}, &backup.Failure{DB: "b", Err: errors.New("other")})
	f := backup.Failures(err)
	require.Len(t, f, 2)
	assert.Equal(t, "b", f[1].DB)
	assert.Empty(t, backup.Failures(nil))
}

func TestRun_RefusesSymlinkedDBDir(t *testing.T) {
	dir := t.TempDir()
	outside := t.TempDir()
	require.NoError(t, os.Chmod(outside, 0o700))
	before, err := os.Stat(outside)
	require.NoError(t, err)
	require.NoError(t, os.Symlink(outside, filepath.Join(dir, "a")))
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "c"), 0o770))
	require.NoError(t, os.Symlink("c", filepath.Join(dir, "d"))) // relative link to another folder of dir

	f := systemtest.New(t).
		On(dumpPrefix+"b", system.Result{Stdout: []byte("PGDMP-b")}, nil)
	got, err := backup.Dumper{}.Run(context.Background(), f, dir, []string{"a", "d", "b"}, t0)
	require.Error(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, "b", got[0].DB)

	fails := backup.Failures(err)
	require.Len(t, fails, 2)
	assert.Contains(t, fails[0].Err.Error(), filepath.Join(dir, "a")+" is not a folder: backup refused")
	assert.Contains(t, fails[1].Err.Error(), "backup refused")

	after, err := os.Stat(outside)
	require.NoError(t, err)
	assert.Equal(t, before.Mode(), after.Mode(), "the folder the link points to is not modified")
	assert.Equal(t, before.Sys(), after.Sys(), "nor its owner")
	entries, _ := os.ReadDir(outside)
	assert.Empty(t, entries, "nothing is written outside dir")
	entries, _ = os.ReadDir(filepath.Join(dir, "c"))
	assert.Empty(t, entries)
	assert.Equal(t, []string{"a", "b", "c", "d"}, dirNames(t, dir))
	assert.NotContains(t, f.Lines(), dumpPrefix+"a", "no command for a refused database")
}

func dirNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	var out []string
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return out
}

func TestRun_PlantedPartialSymlinkNotFollowed(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(t.TempDir(), "target")
	require.NoError(t, os.WriteFile(target, []byte("intact"), 0o600))
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "a"), 0o770))
	require.NoError(t, os.Symlink(target, filepath.Join(dir, "a", "a-20261102T150405Z.dump.partial")))
	f := systemtest.New(t).On(dumpPrefix+"a", system.Result{Stdout: []byte("PGDMP-a")}, nil)
	_, err := backup.Dumper{}.Run(context.Background(), f, dir, []string{"a"}, t0)
	require.Error(t, err)
	b, _ := os.ReadFile(target)
	assert.Equal(t, "intact", string(b))
	st, _ := os.Stat(target)
	assert.Equal(t, os.FileMode(0o600), st.Mode().Perm())
}

// No chown/chmod by path: a link slipped in between the creation and the call
// would be followed. Everything goes through the file or folder descriptor.
func TestBackup_NoPathBasedChownChmod(t *testing.T) {
	re := regexp.MustCompile(`\bos\.(Chown|Chmod|Lchown|Chtimes|MkdirAll|Mkdir)\(|\bos\.(Remove|Rename|OpenFile|Create)\(`)
	for _, name := range []string{"backup.go", "job.go"} {
		src, err := os.ReadFile(name)
		require.NoError(t, err)
		// The only operations outside os.Root: opening the root folder itself.
		assert.Nil(t, re.Find(src), "%s contains %q", name, re.Find(src))
	}
}

func TestRun_RejectsNonDumpOutput(t *testing.T) {
	for name, out := range map[string]string{"empty": "", "text": "ERROR: boom", "short": "PGDM"} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			prev := seed(t, dir, "a", t0.Add(-time.Hour))
			f := systemtest.New(t).On(dumpPrefix+"a", system.Result{Stdout: []byte(out)}, nil)
			got, err := backup.Dumper{}.Run(context.Background(), f, dir, []string{"a"}, t0)
			require.Error(t, err)
			assert.Empty(t, got)
			assert.Empty(t, partials(t, dir))
			assert.NoFileExists(t, filepath.Join(dir, "a", "a-20261102T150405Z.dump"))
			assert.FileExists(t, prev)
		})
	}
}

// Clock ahead (a backup dated in the future): it stays the latest,
// and the rotation deletes nothing inside the retention nor it.
func TestClockSkew_FutureBackupStaysLatest(t *testing.T) {
	dir := t.TempDir()
	day := 24 * time.Hour
	future := seed(t, dir, "a", t0.Add(3*day))
	recent := seed(t, dir, "a", t0.Add(-day))
	old := seed(t, dir, "a", t0.Add(-30*day))
	last, ok, err := backup.Latest(dir, "a")
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, future, last.Path)
	removed, err := backup.Prune(dir, 14*day, t0)
	require.NoError(t, err)
	assert.Equal(t, []string{old}, removed)
	assert.FileExists(t, future)
	assert.FileExists(t, recent)
}

func TestPrune_DeletedProjects(t *testing.T) {
	day := 24 * time.Hour
	retention := 14 * day

	t.Run("marked: cleared past retention, then the folder", func(t *testing.T) {
		dir := t.TempDir()
		seed(t, dir, "gone", t0.Add(-30*day))
		require.NoError(t, backup.MarkDeleted(dir, "gone"))
		removed, err := backup.Prune(dir, retention, t0)
		require.NoError(t, err)
		assert.Len(t, removed, 1)
		assert.NoDirExists(t, filepath.Join(dir, "gone"))
	})

	t.Run("marked: recent backups stay, with the marker", func(t *testing.T) {
		dir := t.TempDir()
		recent := seed(t, dir, "gone", t0.Add(-3*day))
		require.NoError(t, backup.MarkDeleted(dir, "gone"))
		_, err := backup.Prune(dir, retention, t0)
		require.NoError(t, err)
		assert.FileExists(t, recent)
		assert.FileExists(t, filepath.Join(dir, "gone", backup.DeletedMarker))
	})

	t.Run("not marked (even if Postgres no longer lists it): the most recent stays", func(t *testing.T) {
		dir := t.TempDir()
		p := seed(t, dir, "gone", t0.Add(-30*day))
		_, err := backup.Prune(dir, retention, t0)
		require.NoError(t, err)
		assert.FileExists(t, p)
	})

	t.Run("marker is not listed as a backup; missing folder is fine", func(t *testing.T) {
		dir := t.TempDir()
		seed(t, dir, "a", t0)
		require.NoError(t, backup.MarkDeleted(dir, "a"))
		l, err := backup.List(dir, "a")
		require.NoError(t, err)
		assert.Len(t, l, 1)
		require.NoError(t, backup.MarkDeleted(dir, "missing"))
		assert.NoDirExists(t, filepath.Join(dir, "missing"))
		assert.Error(t, backup.MarkDeleted(dir, "../x"))
	})
}

func TestMarkCreated(t *testing.T) {
	t.Run("new folder: marker dated, readable, not a backup", func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, backup.MarkCreated(dir, "fresh", t0))
		at, ok, err := backup.CreatedAt(dir, "fresh")
		require.NoError(t, err)
		require.True(t, ok)
		assert.True(t, at.Equal(t0), "got %s", at)
		l, err := backup.List(dir, "fresh")
		require.NoError(t, err)
		assert.Empty(t, l)
		st, err := os.Stat(filepath.Join(dir, "fresh"))
		require.NoError(t, err)
		assert.Equal(t, os.ModeSetgid|0o770, st.Mode()&(os.ModeSetgid|os.ModePerm))
	})

	t.Run("project created again: the marker moves to the new date", func(t *testing.T) {
		dir := t.TempDir()
		seed(t, dir, "again", t0.Add(-72*time.Hour))
		require.NoError(t, backup.MarkCreated(dir, "again", t0.Add(-48*time.Hour)))
		require.NoError(t, backup.MarkCreated(dir, "again", t0))
		at, ok, err := backup.CreatedAt(dir, "again")
		require.NoError(t, err)
		require.True(t, ok)
		assert.True(t, at.Equal(t0), "got %s", at)
	})

	t.Run("no backups folder (module off): nothing written, no error", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "none")
		require.NoError(t, backup.MarkCreated(dir, "fresh", t0))
		assert.NoDirExists(t, dir)
		_, ok, err := backup.CreatedAt(dir, "fresh")
		require.NoError(t, err)
		assert.False(t, ok)
	})

	t.Run("refusals: bad name, link in place of the folder", func(t *testing.T) {
		dir := t.TempDir()
		assert.Error(t, backup.MarkCreated(dir, "../x", t0))
		target := t.TempDir()
		require.NoError(t, os.Symlink(target, filepath.Join(dir, "link")))
		assert.Error(t, backup.MarkCreated(dir, "link", t0))
		assert.NoFileExists(t, filepath.Join(target, backup.CreatedMarker))
	})
}

func TestPrune_DeletedBeforeFirstBackup(t *testing.T) {
	// Created then deleted before the first night: only the two markers.
	dir := t.TempDir()
	require.NoError(t, backup.MarkCreated(dir, "brief", t0.Add(-time.Hour)))
	require.NoError(t, backup.MarkDeleted(dir, "brief"))
	_, err := backup.Prune(dir, 14*24*time.Hour, t0)
	require.NoError(t, err)
	assert.NoDirExists(t, filepath.Join(dir, "brief"))
}

func TestPruneKeeping_LiveIgnoresDeletedMarker(t *testing.T) {
	day := 24 * time.Hour
	setup := func(t *testing.T) (dir, newer, older string) {
		dir = t.TempDir()
		newer = seed(t, dir, "app", t0.Add(-20*day))
		older = seed(t, dir, "app", t0.Add(-30*day))
		require.NoError(t, backup.MarkDeleted(dir, "app"))
		return
	}
	t.Run("live", func(t *testing.T) {
		dir, newer, older := setup(t)
		removed, err := backup.PruneKeeping(dir, 14*day, t0, []string{"app"})
		require.NoError(t, err)
		assert.Equal(t, []string{older}, removed)
		assert.FileExists(t, newer)
		assert.FileExists(t, filepath.Join(dir, "app", backup.DeletedMarker))
	})
	t.Run("not live: existing behaviour", func(t *testing.T) {
		dir, _, _ := setup(t)
		removed, err := backup.PruneKeeping(dir, 14*day, t0, nil)
		require.NoError(t, err)
		assert.Len(t, removed, 2)
		assert.NoDirExists(t, filepath.Join(dir, "app"))
	})
}

// seedSized seeds a backup of the given size (sparse file).
func seedSized(t *testing.T, dir, db string, at time.Time, size int64) {
	t.Helper()
	p := seed(t, dir, db, at)
	require.NoError(t, os.Truncate(p, size))
}

func fakeSpace(free, total uint64, paths *[]string) func(string) (uint64, uint64, error) {
	return func(p string) (uint64, uint64, error) {
		if paths != nil {
			*paths = append(*paths, p)
		}
		return free, total, nil
	}
}

func spaceRunner(t *testing.T, dbs ...string) *systemtest.Fake {
	f := systemtest.New(t)
	for _, db := range dbs {
		f = f.On(dumpPrefix+db, system.Result{Stdout: []byte("PGDMP-content")}, nil)
	}
	return f
}

func TestRunOpen_SkipsWhenDumpWouldFillDisk(t *testing.T) {
	dir := t.TempDir()
	seedSized(t, dir, "app", t0.Add(-24*time.Hour), 5_000_000_000)
	seedSized(t, dir, "small", t0.Add(-24*time.Hour), 1_000_000)
	f := spaceRunner(t, "app", "small")
	d := backup.Dumper{Space: fakeSpace(12e9, 100e9, nil)}
	got, err := d.Run(context.Background(), f, dir, []string{"app", "small"}, t0)
	require.Error(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, "small", got[0].DB)
	assert.NotContains(t, f.Lines(), dumpPrefix+"app")
	fails := backup.Failures(err)
	require.Len(t, fails, 1)
	assert.Equal(t, "app", fails[0].DB)
	var ns *backup.NoSpaceError
	require.True(t, errors.As(err, &ns))
	assert.Equal(t, backup.NoSpaceError{Dir: dir, Need: 6_000_000_000, Free: 12e9, Total: 100e9}, *ns)
}

func TestRunOpen_AtThresholdIsAttempted(t *testing.T) {
	dir := t.TempDir()
	seedSized(t, dir, "app", t0.Add(-24*time.Hour), 5_000_000_000)
	d := backup.Dumper{Space: fakeSpace(16e9, 100e9, nil)}
	got, err := d.Run(context.Background(), spaceRunner(t, "app"), dir, []string{"app"}, t0)
	require.NoError(t, err)
	assert.Len(t, got, 1)
}

func TestRunOpen_FirstBackupAttemptedAbove10Percent(t *testing.T) {
	dir := t.TempDir()
	d := backup.Dumper{Space: fakeSpace(11e9, 100e9, nil)}
	got, err := d.Run(context.Background(), spaceRunner(t, "app"), dir, []string{"app"}, t0)
	require.NoError(t, err)
	assert.Len(t, got, 1)

	dir = t.TempDir()
	f := spaceRunner(t, "app")
	d = backup.Dumper{Space: fakeSpace(9e9, 100e9, nil)}
	got, err = d.Run(context.Background(), f, dir, []string{"app"}, t0)
	assert.Empty(t, got)
	assert.Empty(t, f.Lines())
	var ns *backup.NoSpaceError
	require.True(t, errors.As(err, &ns))
	assert.Equal(t, uint64(0), ns.Need)
}

func TestRunOpen_SpaceUnreadableAttempts(t *testing.T) {
	dir := t.TempDir()
	d := backup.Dumper{Space: func(string) (uint64, uint64, error) { return 0, 0, errors.New("statfs failed") }}
	got, err := d.Run(context.Background(), spaceRunner(t, "app"), dir, []string{"app"}, t0)
	require.NoError(t, err)
	assert.Len(t, got, 1)
}

func TestRunOpen_SpaceMeasuresBackupDir(t *testing.T) {
	dir := t.TempDir()
	var paths []string
	d := backup.Dumper{Space: fakeSpace(50e9, 100e9, &paths)}
	_, err := d.Run(context.Background(), spaceRunner(t, "app"), dir, []string{"app"}, t0)
	require.NoError(t, err)
	assert.Equal(t, []string{dir}, paths)
}

func TestNoSpaceError_Message(t *testing.T) {
	e := &backup.NoSpaceError{Dir: "/var/lib/basalith/backups", Need: 6_000_000_000, Free: 12_000_000_000, Total: 100_000_000_000}
	assert.Equal(t, "not enough disk space: this backup needs about 5.6 GB, 11 GB free on /var/lib/basalith/backups, and 10% of the disk must stay free. Free up space or grow the disk, then try again.", e.Error())
}

func TestNoSpaceError_SizesAreBase1024(t *testing.T) {
	e := &backup.NoSpaceError{Dir: "/d", Need: 1_048_576, Free: 943_718_400, Total: 1 << 40}
	assert.Contains(t, e.Error(), "needs about 1.0 MB, 900 MB free on /d")
}
