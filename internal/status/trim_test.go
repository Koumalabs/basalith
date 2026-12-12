package status

import (
	"context"
	"time"

	"github.com/basalith/basalith/internal/system/systemtest"
	"github.com/basalith/basalith/internal/units"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/system"
)

func TestTrim_TruncatesOnlyOversize(t *testing.T) {
	root := t.TempDir()
	dir := "/var/lib/basalith/postgres/18/docker/log"
	require.NoError(t, os.MkdirAll(filepath.Join(root, dir), 0o755))
	put := func(name string, n int) {
		require.NoError(t, os.WriteFile(filepath.Join(root, dir, name), make([]byte, n), 0o600))
	}
	put("postgresql-Mon-14.json", 200)
	put("postgresql-Mon-14.log", 150)
	put("postgresql-Mon-15.json", 100) // exactly at the limit: kept
	put("postgresql-Mon-16.json", 10)
	put("notes.txt", 500) // neither .json nor .log: ignored
	require.NoError(t, os.Mkdir(filepath.Join(root, dir, "sub.json"), 0o755))

	// Postgres keeps the file open in append mode: it must be able to continue.
	w, err := os.OpenFile(filepath.Join(root, dir, "postgresql-Mon-14.json"), os.O_WRONLY|os.O_APPEND, 0)
	require.NoError(t, err)
	defer w.Close()
	before, err := os.Stat(filepath.Join(root, dir, "postgresql-Mon-14.json"))
	require.NoError(t, err)

	got, err := Trim(context.Background(), fk(t), system.Files{Root: root}, dir, 100, trimNow)
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"postgresql-Mon-14.json", "postgresql-Mon-14.log"}, got)

	size := func(name string) int64 {
		st, err := os.Stat(filepath.Join(root, dir, name))
		require.NoError(t, err)
		return st.Size()
	}
	assert.Zero(t, size("postgresql-Mon-14.json"))
	assert.Zero(t, size("postgresql-Mon-14.log"))
	assert.EqualValues(t, 100, size("postgresql-Mon-15.json"))
	assert.EqualValues(t, 10, size("postgresql-Mon-16.json"))
	assert.EqualValues(t, 500, size("notes.txt"))

	after, err := os.Stat(filepath.Join(root, dir, "postgresql-Mon-14.json"))
	require.NoError(t, err)
	assert.True(t, os.SameFile(before, after), "same inode: the file is neither deleted nor replaced")
	_, err = w.WriteString("suite\n")
	require.NoError(t, err)
	assert.EqualValues(t, 6, size("postgresql-Mon-14.json"), "writing in append mode resumes at the start")
}

func TestTrim_IgnoresSymlinks(t *testing.T) {
	root := t.TempDir()
	dir := "/log"
	require.NoError(t, os.MkdirAll(filepath.Join(root, dir), 0o755))
	target := filepath.Join(root, "secret")
	require.NoError(t, os.WriteFile(target, make([]byte, 500), 0o600))
	require.NoError(t, os.Symlink(target, filepath.Join(root, dir, "evil.json")))

	got, err := Trim(context.Background(), fk(t), system.Files{Root: root}, dir, 100, trimNow)
	require.NoError(t, err)
	assert.Empty(t, got)
	st, err := os.Stat(target)
	require.NoError(t, err)
	assert.EqualValues(t, 500, st.Size(), "the link target is not touched")
}

func TestTrim_MissingDir(t *testing.T) {
	got, err := Trim(context.Background(), fk(t), system.Files{Root: t.TempDir()}, "/absent", 100, trimNow)
	require.NoError(t, err)
	assert.Empty(t, got)
}

func TestTrim_HardlinkRefused(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, "log"), 0o755))
	other := filepath.Join(root, "other")
	require.NoError(t, os.WriteFile(other, make([]byte, 500), 0o600))
	require.NoError(t, os.Link(other, filepath.Join(root, "log", "a.json")))
	got, err := Trim(context.Background(), fk(t), system.Files{Root: root}, "/log", 100, trimNow)
	require.NoError(t, err)
	assert.Empty(t, got)
	st, _ := os.Stat(other)
	assert.EqualValues(t, 500, st.Size())
}

var trimNow = time.Date(2026, 11, 12, 12, 0, 0, 0, time.UTC)

const rotateLine = "docker exec basalith-postgres psql -U postgres -d postgres -v ON_ERROR_STOP=1 -c SELECT pg_rotate_logfile()"

func fk(t *testing.T) *systemtest.Fake {
	rotateWait = time.Millisecond
	return systemtest.New(t).On("docker", system.Result{}, nil)
}

func setupRot(t *testing.T) (root string, f system.Files) {
	root = t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, "log"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(root, "/var/lib/basalith"), 0o755))
	put := func(name string, age time.Duration) {
		p := filepath.Join(root, "log", name)
		require.NoError(t, os.WriteFile(p, make([]byte, 200), 0o600))
		mt := time.Now().Add(-age)
		require.NoError(t, os.Chtimes(p, mt, mt))
	}
	put("old.json", 3*time.Hour)
	put("cur.json", time.Minute)
	return root, system.Files{Root: root}
}

func TestTrim_RotatesCurrentFileBeforeTruncating(t *testing.T) {
	_, f := setupRot(t)
	r := fk(t)
	got, err := Trim(context.Background(), r, f, "/log", 100, trimNow)
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"old.json", "cur.json"}, got)
	n := 0
	for _, l := range r.Lines() {
		if l == rotateLine {
			n++
		}
	}
	assert.Equal(t, 1, n, "one rotation, for the only current file: %v", r.Lines())
}

func TestTrim_OldFileNoRotate(t *testing.T) {
	root, f := setupRot(t)
	require.NoError(t, os.WriteFile(filepath.Join(root, "log", "cur.json"), []byte("x"), 0o600)) // small: nothing to empty
	r := fk(t)
	got, err := Trim(context.Background(), r, f, "/log", 100, trimNow)
	require.NoError(t, err)
	assert.Equal(t, []string{"old.json"}, got)
	assert.Empty(t, r.Lines(), "no rotation for a file that Postgres no longer has open")
}

func TestTrim_RotateFailsLeavesFile(t *testing.T) {
	root, f := setupRot(t)
	r := systemtest.New(t).On("docker", system.Result{}, &system.ExitError{Code: 1, Stderr: "down"})
	got, err := Trim(context.Background(), r, f, "/log", 100, trimNow)
	require.Error(t, err)
	assert.Equal(t, []string{"old.json"}, got)
	st, _ := os.Stat(filepath.Join(root, "log", "cur.json"))
	assert.EqualValues(t, 200, st.Size(), "no truncation without rotation: risk of a sparse file")
}

func TestTrim_RecordsTruncations(t *testing.T) {
	root, f := setupRot(t)
	_, err := Trim(context.Background(), fk(t), f, "/log", 100, trimNow)
	require.NoError(t, err)
	p := filepath.Join(root, units.LogTrimRecordPath)
	st, err := os.Stat(p)
	require.NoError(t, err)
	assert.EqualValues(t, 0o644, st.Mode().Perm())
	data, _ := os.ReadFile(p)
	e := ParseTrimRecord(data)
	require.Len(t, e, 2)
	assert.EqualValues(t, 200, e[0].Bytes)
	assert.True(t, e[0].At.Equal(trimNow))

	// Bounded: entries older than 7 days dropped, 500 at most.
	old := make([]TrimEntry, 600)
	for i := range old {
		old[i] = TrimEntry{File: "x", At: trimNow.Add(-time.Hour), Bytes: 1}
	}
	old = append(old, TrimEntry{File: "old", At: trimNow.Add(-8 * 24 * time.Hour), Bytes: 1})
	require.NoError(t, recordTrims(f, old, trimNow))
	data, _ = os.ReadFile(p)
	e = ParseTrimRecord(data)
	assert.Len(t, e, 500)
	for _, x := range e {
		assert.NotEqual(t, "old", x.File)
	}
}

// The files to trim belong to basalith-postgres, whose uid is 999 only when
// it was free at install time (units.PostgresAccountUID).
func TestTrimOwner_IsThePostgresAccount(t *testing.T) {
	old := lookupPostgresUID
	t.Cleanup(func() { lookupPostgresUID = old })
	var asked string
	lookupPostgresUID = func(name string) (int, error) { asked = name; return 998, nil }
	assert.Equal(t, 998, trimOwner())
	assert.Equal(t, units.PostgresAccount, asked)

	// No such account (server installed before it was reserved): the uid
	// of the image, as before.
	lookupPostgresUID = func(string) (int, error) { return 0, os.ErrNotExist }
	assert.Equal(t, units.PostgresUID, trimOwner())
}
