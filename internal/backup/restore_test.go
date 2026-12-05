package backup_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/backup"
	"github.com/basalith/basalith/internal/engine"
	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/system/systemtest"
)

func TestRestoreNames(t *testing.T) {
	now := time.Date(2026, 11, 11, 23, 59, 0, 0, time.UTC)
	got, err := backup.RestoreNames("app", now)
	require.NoError(t, err)
	assert.Equal(t, "app_restore_20261111", got)

	// The date is the UTC one.
	paris := time.FixedZone("CET", 3600)
	got, err = backup.RestoreNames("app", time.Date(2026, 11, 12, 0, 30, 0, 0, paris))
	require.NoError(t, err)
	assert.Equal(t, "app_restore_20261111", got)

	// 24 characters + 17 = 41: accepted; 25: refused.
	_, err = backup.RestoreNames(strings.Repeat("a", 24), now)
	require.NoError(t, err)
	_, err = backup.RestoreNames(strings.Repeat("a", 30), now)
	require.ErrorIs(t, err, engine.ErrInvalidName)
	assert.Contains(t, err.Error(), "--into <name>")
}

const dumpFile = "app-20261105T030000Z.dump"

// newBackupDir creates dir/app with the given dumps (name -> content), 0640.
func newBackupDir(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(dir, "app"), 0o770))
	for name, content := range files {
		require.NoError(t, os.WriteFile(filepath.Join(dir, "app", name), []byte(content), 0o640))
	}
	return dir
}

func TestOpenBackup_Selection(t *testing.T) {
	dir := newBackupDir(t, map[string]string{
		"app-20261105T030000Z.dump": "PGDMP-a",
		"app-20261105T230000Z.dump": "PGDMP-b",
		"app-20261107T030000Z.dump": "PGDMP-c",
	})
	cases := []struct{ sel, want string }{
		{"", "app-20261107T030000Z.dump"},
		{"20261105", "app-20261105T230000Z.dump"}, // the most recent of the day
		{"app-20261105T030000Z.dump", "app-20261105T030000Z.dump"},
	}
	for _, c := range cases {
		t.Run("selector "+c.sel, func(t *testing.T) {
			b, err := backup.OpenBackup(dir, "app", c.sel)
			require.NoError(t, err)
			defer b.Close()
			assert.Equal(t, filepath.Join(dir, "app", c.want), b.Path)
			assert.Equal(t, "app", b.DB)
			assert.False(t, b.Time.IsZero())
		})
	}
}

func TestOpenBackup_Refusals(t *testing.T) {
	dir := newBackupDir(t, map[string]string{dumpFile: "PGDMP-a"})
	for sel, want := range map[string]string{
		"20261106":                          "no backup of app on 20261106",
		"20269999":                          "invalid",
		"../app/" + dumpFile:                "without a folder",
		"app/" + dumpFile:                   "without a folder",
		"/etc/passwd":                       "without a folder",
		"..":                                "without a folder",
		"other.dump":                        "neither a",
		"app-20261105T030000Z.dump.partial": "neither a",
		"app-20261101T030000Z.dump":         "does not exist",
		"other-20261105T030000Z.dump":       "neither a",
		"app-20261105T030000Z.dump\x00../x": "without a folder",
	} {
		_, err := backup.OpenBackup(dir, "app", sel)
		require.Error(t, err, sel)
		assert.Contains(t, err.Error(), want, sel)
	}

	_, err := backup.OpenBackup(dir, "../app", "")
	require.Error(t, err)
	_, err = backup.OpenBackup(dir, "unknown", "")
	require.ErrorContains(t, err, "no backup of unknown")
}

func TestOpenBackup_RefusesUnsafeFiles(t *testing.T) {
	t.Run("symbolic link", func(t *testing.T) {
		dir := newBackupDir(t, nil)
		secret := filepath.Join(t.TempDir(), "secret")
		require.NoError(t, os.WriteFile(secret, []byte("PGDMP-evil"), 0o640))
		require.NoError(t, os.Symlink(secret, filepath.Join(dir, "app", dumpFile)))
		// List ignores links: the name is never found by date; by name
		// it is refused at opening.
		_, err := backup.OpenBackup(dir, "app", dumpFile)
		require.Error(t, err)
		_, err = backup.OpenBackup(dir, "app", "")
		require.ErrorContains(t, err, "no backup")
	})
	t.Run("link to another file of the folder", func(t *testing.T) {
		dir := newBackupDir(t, map[string]string{"app-20261101T030000Z.dump": "PGDMP-a"})
		require.NoError(t, os.Symlink("app-20261101T030000Z.dump", filepath.Join(dir, "app", dumpFile)))
		_, err := backup.OpenBackup(dir, "app", dumpFile)
		require.ErrorContains(t, err, "not a regular file")
	})
	t.Run("database folder replaced by a link outside the folder", func(t *testing.T) {
		dir := t.TempDir()
		out := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(out, dumpFile), []byte("PGDMP-evil"), 0o640))
		require.NoError(t, os.Symlink(out, filepath.Join(dir, "app")))
		_, err := backup.OpenBackup(dir, "app", dumpFile)
		require.Error(t, err)
	})
	t.Run("without the PGDMP header", func(t *testing.T) {
		dir := newBackupDir(t, map[string]string{dumpFile: "-- SQL\nDROP DATABASE postgres;"})
		_, err := backup.OpenBackup(dir, "app", dumpFile)
		require.ErrorContains(t, err, "PGDMP")
	})
	t.Run("empty or too short file", func(t *testing.T) {
		dir := newBackupDir(t, map[string]string{dumpFile: "PG"})
		_, err := backup.OpenBackup(dir, "app", dumpFile)
		require.ErrorContains(t, err, "PGDMP")
	})
	t.Run("write access open to the group", func(t *testing.T) {
		dir := newBackupDir(t, map[string]string{dumpFile: "PGDMP-a"})
		require.NoError(t, os.Chmod(filepath.Join(dir, "app", dumpFile), 0o660))
		_, err := backup.OpenBackup(dir, "app", dumpFile)
		require.ErrorContains(t, err, "write access open")
	})
	t.Run("folder in place of the file", func(t *testing.T) {
		dir := newBackupDir(t, nil)
		require.NoError(t, os.Mkdir(filepath.Join(dir, "app", dumpFile), 0o750))
		_, err := backup.OpenBackup(dir, "app", dumpFile)
		require.ErrorContains(t, err, "not a regular file")
	})
}

// The open file is not the one that takes its place afterwards: Restore reads the
// descriptor, not the path.
func TestRestore_ReadsTheOpenedDescriptor(t *testing.T) {
	const body = "PGDMP-original-content"
	dir := newBackupDir(t, map[string]string{dumpFile: body})
	b, err := backup.OpenBackup(dir, "app", dumpFile)
	require.NoError(t, err)
	defer b.Close()
	p := filepath.Join(dir, "app", dumpFile)
	require.NoError(t, os.Remove(p))
	require.NoError(t, os.WriteFile(p, []byte("PGDMP-replaced"), 0o640))

	f := systemtest.New(t).
		On("docker exec -i basalith-postgres pg_restore -l", system.Result{Stdout: []byte(";\n;     dbname: app\n")}, nil).
		On("docker exec -i basalith-postgres sh -c", system.Result{}, nil).
		On("docker exec -i basalith-postgres pg_restore -L", system.Result{}, nil).
		On("docker exec basalith-postgres rm -f", system.Result{}, nil)
	require.NoError(t, backup.Restore(context.Background(), f, b, "app_restore_20261111", "app_restore_20261111"))
	for _, c := range f.Calls() {
		if strings.Contains(c.Line, "pg_restore") {
			assert.Equal(t, body, c.StdinData, c.Line)
		}
	}
}

const toc = `;
; Archive created at 2026-11-11 14:15:11 UTC
;     dbname: app
;
2; 3079 16386 EXTENSION - pg_stat_statements
3456; 0 0 COMMENT - EXTENSION pg_stat_statements
2; 3079 16387 EXTENSION - pgcrypto
3457; 0 0 COMMENT - EXTENSION pgcrypto
222; 1259 16430 TABLE public t app
3447; 0 16430 TABLE DATA public t app
224; 1259 16440 TABLE public pg_stat_statements_copy app
`

func TestRestore_Commands(t *testing.T) {
	dir := newBackupDir(t, map[string]string{dumpFile: "PGDMP-body"})
	b, err := backup.OpenBackup(dir, "app", "")
	require.NoError(t, err)
	defer b.Close()

	f := systemtest.New(t).
		On("docker exec -i c1 pg_restore -l", system.Result{Stdout: []byte(toc)}, nil).
		On("docker exec -i c1 sh -c", system.Result{}, nil).
		On("docker exec -i c1 pg_restore -L", system.Result{}, nil).
		On("docker exec c1 rm -f", system.Result{}, nil)
	require.NoError(t, backup.Restorer{Container: "c1"}.Restore(context.Background(), f, b, "app_restore_20261111", "app_restore_20261111"))

	calls := f.Calls()
	require.Len(t, calls, 4)
	assert.Equal(t, "PGDMP-body", calls[0].StdinData)

	// The filtered list: pg_stat_statements removed, the rest (pgcrypto included) kept.
	list := calls[1].StdinData
	assert.NotContains(t, list, "EXTENSION - pg_stat_statements")
	assert.NotContains(t, list, "COMMENT - EXTENSION pg_stat_statements")
	assert.Contains(t, list, "TABLE public pg_stat_statements_copy app", "a table with a similar name is kept")
	assert.Contains(t, list, "pgcrypto")
	assert.Contains(t, list, "TABLE DATA public t app")
	assert.Contains(t, list, "; Archive created")

	listPath := calls[1].Cmd.Args[len(calls[1].Cmd.Args)-1]
	assert.True(t, strings.HasPrefix(listPath, "/tmp/basalith-restore-"), listPath)

	// Exact options, in order; the dump goes through standard input.
	assert.Equal(t, []string{"exec", "-i", "c1", "pg_restore", "-L", listPath,
		"--no-owner", "--no-privileges", "--exit-on-error",
		"-U", "app_restore_20261111", "-d", "app_restore_20261111"}, calls[2].Cmd.Args)
	assert.NotContains(t, strings.Join(calls[2].Cmd.Args, " "), "--role", "never a role change from a superuser")
	assert.NotContains(t, strings.Join(calls[2].Cmd.Args, " "), "-U postgres")
	assert.Equal(t, "PGDMP-body", calls[2].StdinData, "the descriptor is read again from the start")
	assert.Equal(t, []string{"exec", "c1", "rm", "-f", listPath}, calls[3].Cmd.Args)
}

func TestRestore_FailureReportsCauseAndCleansUp(t *testing.T) {
	dir := newBackupDir(t, map[string]string{dumpFile: "PGDMP-body"})
	b, err := backup.OpenBackup(dir, "app", "")
	require.NoError(t, err)
	defer b.Close()

	boom := errors.New("pg_restore: error: could not execute query")
	f := systemtest.New(t).
		On("docker exec -i basalith-postgres pg_restore -l", system.Result{Stdout: []byte(toc)}, nil).
		On("docker exec -i basalith-postgres sh -c", system.Result{}, nil).
		On("docker exec -i basalith-postgres pg_restore -L", system.Result{}, boom).
		On("docker exec basalith-postgres rm -f", system.Result{}, nil)
	err = backup.Restore(context.Background(), f, b, "app_restore_20261111", "app_restore_20261111")
	require.ErrorIs(t, err, boom)
	assert.Contains(t, err.Error(), "app_restore_20261111")
	assert.Contains(t, f.Lines()[len(f.Lines())-1], "rm -f")
}

func TestRestore_RefusesBadNamesAndMissingDescriptor(t *testing.T) {
	f := systemtest.New(t)
	err := backup.Restore(context.Background(), f, backup.Backup{DB: "app"}, "x", "x")
	require.ErrorContains(t, err, "descriptor")

	dir := newBackupDir(t, map[string]string{dumpFile: "PGDMP-body"})
	b, err := backup.OpenBackup(dir, "app", "")
	require.NoError(t, err)
	defer b.Close()
	require.Error(t, backup.Restore(context.Background(), f, b, "-d evil", "app"))
	require.Error(t, backup.Restore(context.Background(), f, b, "app", "--role=postgres"))
	assert.Empty(t, f.Calls())
}

// A dump of b filed under a/ is refused, before any write.
func TestRestore_RefusesDumpOfAnotherDatabase(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(dir, "a"), 0o770))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "a", "a-20261105T030000Z.dump"), []byte("PGDMP-of-b"), 0o640))
	b, err := backup.OpenBackup(dir, "a", "")
	require.NoError(t, err)
	defer b.Close()

	f := systemtest.New(t).
		On("docker exec -i basalith-postgres pg_restore -l", system.Result{Stdout: []byte(";\n;     dbname: b\n;\n")}, nil)
	err = backup.Restore(context.Background(), f, b, "a_restore_20261111", "a_restore_20261111")
	require.ErrorIs(t, err, backup.ErrWrongDump)
	assert.Equal(t, "This backup is not the one of a (it contains b): nothing was changed.", err.Error())
	assert.Len(t, f.Calls(), 1, "only the reading of the list took place")

	require.ErrorIs(t, backup.Check(context.Background(), f, b), backup.ErrWrongDump)

	// A header without a database name is refused too.
	f2 := systemtest.New(t).On("docker exec -i basalith-postgres pg_restore -l", system.Result{Stdout: []byte(";\n")}, nil)
	require.ErrorIs(t, backup.Check(context.Background(), f2, b), backup.ErrWrongDump)
}

// A database folder replaced by a link to another database's folder is
// refused.
func TestOpenBackup_RefusesSymlinkedDatabaseDir(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(dir, "b"), 0o770))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "b", "a-20261105T030000Z.dump"), []byte("PGDMP-of-b"), 0o640))
	require.NoError(t, os.Symlink("b", filepath.Join(dir, "a")))
	_, err := backup.OpenBackup(dir, "a", "a-20261105T030000Z.dump")
	require.ErrorContains(t, err, "not a regular folder")
}

func TestOwnerAllowed(t *testing.T) {
	assert.True(t, backup.OwnerAllowed(0, 0))
	assert.False(t, backup.OwnerAllowed(1001, 0), "root refuses a dump of another user, e.g. basalith")
	assert.False(t, backup.OwnerAllowed(0, 1001))
	assert.True(t, backup.OwnerAllowed(1001, 1001))
}
