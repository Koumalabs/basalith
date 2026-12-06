package cli

import (
	"bytes"
	"context"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/backup"
	"github.com/basalith/basalith/internal/engine"
	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/testenv"
)

// restoreStack is the test stack with a real engine, a directory of
// backups and the real `restore` command (docker exec pg_restore).
type restoreStack struct {
	t      *testing.T
	s      *testenv.Stack
	ctx    context.Context
	dir    string
	runner system.Runner
}

func newRestoreStack(t *testing.T) *restoreStack {
	t.Helper()
	s := testenv.StartStack(t)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	t.Cleanup(cancel)
	return &restoreStack{t: t, s: s, ctx: ctx, dir: t.TempDir(), runner: system.NewExecRunner(io.Discard)}
}

func (r *restoreStack) projects(ctx context.Context) (ProjectService, func(), error) {
	p := engine.NewPgBouncerPooler(r.s.ProjectsFile, r.s.PoolerAdminDSN, r.s.BackendHost, r.s.BackendPort)
	e, err := engine.Open(ctx, r.s.AdminDSN, engine.Secrets{AuthPassword: r.s.AuthPassword, ExplorerPassword: r.s.ExplorerPassword}, p, engine.Settings{
		PublicHost: r.s.PoolerHost, PoolerPort: r.s.PoolerPort, SSLMode: "disable",
		ICULocale: "en-US", BackendHost: r.s.BackendHost, BackendPort: r.s.BackendPort,
	})
	if err != nil {
		return nil, nil, err
	}
	return e, e.Close, nil
}

func (r *restoreStack) exec(in string, args ...string) (string, string, int) {
	var out, errb bytes.Buffer
	root := NewRootCommand(Deps{
		Out: &out, Err: &errb, In: strings.NewReader(in),
		Projects: r.projects,
		Restores: func() (RestoreService, error) {
			return testRestoreService{dir: r.dir, runner: r.runner, container: r.s.PostgresContainer}, nil
		},
		Now: func() time.Time { return time.Date(2026, 11, 11, 10, 0, 0, 0, time.UTC) },
	})
	root.SetArgs(append([]string{"restore"}, args...))
	code := Run(r.ctx, root)
	return out.String(), errb.String(), code
}

type testRestoreService struct {
	dir       string
	runner    system.Runner
	container string
}

func (s testRestoreService) Open(base, sel string) (backup.Backup, error) {
	return backup.OpenBackup(s.dir, base, sel)
}
func (s testRestoreService) Check(ctx context.Context, b backup.Backup) error {
	return backup.Restorer{Container: s.container}.Check(ctx, s.runner, b)
}
func (s testRestoreService) Restore(ctx context.Context, b backup.Backup, target, owner string) error {
	return backup.Restorer{Container: s.container}.Restore(ctx, s.runner, b, target, owner)
}

func (r *restoreStack) connect(url string) *pgx.Conn {
	r.t.Helper()
	cfg, err := pgx.ParseConfig(url)
	require.NoError(r.t, err)
	c, err := pgx.ConnectConfig(r.ctx, cfg)
	require.NoError(r.t, err)
	r.t.Cleanup(func() { _ = c.Close(context.Background()) })
	return c
}

// projectWithRow creates the project name with a notes table and a row, and
// returns its credentials.
func (r *restoreStack) projectWithRow(name, text string) engine.Credentials {
	r.t.Helper()
	svc, cleanup, err := r.projects(r.ctx)
	require.NoError(r.t, err)
	defer cleanup()
	creds, err := svc.Create(r.ctx, name, engine.CreateOptions{})
	require.NoError(r.t, err)
	c := r.connect(creds.DatabaseURL)
	_, err = c.Exec(r.ctx, `CREATE TABLE notes (id serial PRIMARY KEY, body text)`)
	require.NoError(r.t, err)
	_, err = c.Exec(r.ctx, `INSERT INTO notes (body) VALUES ($1)`, text)
	require.NoError(r.t, err)
	return creds
}

func (r *restoreStack) backup(name string) {
	r.t.Helper()
	_, err := backup.Dumper{Container: r.s.PostgresContainer}.Run(r.ctx, r.runner, r.dir, []string{name}, time.Now())
	require.NoError(r.t, err)
}

func texts(t *testing.T, ctx context.Context, c *pgx.Conn) []string {
	t.Helper()
	rows, err := c.Query(ctx, `SELECT body FROM notes ORDER BY id`)
	require.NoError(t, err)
	got, err := pgx.CollectRows(rows, pgx.RowTo[string])
	require.NoError(t, err)
	return got
}

func TestRestore_NewProject_Integration(t *testing.T) {
	r := newRestoreStack(t)
	orig := r.projectWithRow("app", "before")
	r.backup("app")
	// A row added after the backup is not in the restore.
	_, err := r.connect(orig.DatabaseURL).Exec(r.ctx, `INSERT INTO notes (body) VALUES ('after')`)
	require.NoError(t, err)

	out, errs, code := r.exec("", "app")
	require.Equal(t, 0, code, errs)
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	require.Len(t, lines, 2)
	dbURL := strings.TrimPrefix(lines[0], "DATABASE_URL=")
	require.True(t, strings.HasPrefix(dbURL, "postgresql://app_restore_20261111:"), dbURL)
	assert.NotContains(t, dbURL, "PASSWORD", "a new project gets a real password")
	assert.Contains(t, errs, "No account is copied: create them again on the Accounts page.\n")

	// The new role connects through the pooler and owns the data.
	c := r.connect(dbURL)
	assert.Equal(t, []string{"before"}, texts(t, r.ctx, c))
	var owner string
	require.NoError(t, c.QueryRow(r.ctx, `SELECT tableowner FROM pg_tables WHERE tablename = 'notes'`).Scan(&owner))
	assert.Equal(t, "app_restore_20261111", owner)
	_, err = c.Exec(r.ctx, `INSERT INTO notes (body) VALUES ('write')`)
	require.NoError(t, err, "the role writes into the restored sequence")

	// app is unchanged, and its role has no access to the new database.
	assert.Equal(t, []string{"before", "after"}, texts(t, r.ctx, r.connect(orig.DatabaseURL)))
	other := strings.Replace(orig.DatabaseURL, "/app?", "/app_restore_20261111?", 1)
	cfg, err := pgx.ParseConfig(other)
	require.NoError(t, err)
	if conn, cerr := pgx.ConnectConfig(r.ctx, cfg); cerr == nil {
		defer conn.Close(r.ctx)
		_, qerr := conn.Exec(r.ctx, `SELECT * FROM notes`)
		require.Error(t, qerr, "the original role does not read the restored database")
	}

	// Run again the same day: the name already exists.
	_, errs, code = r.exec("", "app")
	assert.Equal(t, 1, code)
	assert.Contains(t, errs, "--into <name>")
}

func TestRestore_NewProjectFailureLeavesNothing_Integration(t *testing.T) {
	r := newRestoreStack(t)
	r.projectWithRow("app", "before")
	r.addUntrustedExtension("app")
	r.backup("app")

	_, errs, code := r.exec("", "app")
	assert.Equal(t, 1, code)
	assert.Contains(t, errs, "sudo basalith doctor")

	svc, cleanup, err := r.projects(r.ctx)
	require.NoError(t, err)
	defer cleanup()
	infos, err := svc.List(r.ctx)
	require.NoError(t, err)
	require.Len(t, infos, 1)
	assert.Equal(t, "app", infos[0].Name, "the project created for the restore is removed")
}

func TestRestore_ReplaceKeepsPassword_Integration(t *testing.T) {
	r := newRestoreStack(t)
	orig := r.projectWithRow("app", "before")
	r.backup("app")
	_, err := r.connect(orig.DatabaseURL).Exec(r.ctx, `INSERT INTO notes (body) VALUES ('after')`)
	require.NoError(t, err)

	out, errs, code := r.exec("app\n", "app", "--replace")
	require.Equal(t, 0, code, errs)
	assert.Contains(t, out, "DATABASE_URL=postgresql://app:PASSWORD@")
	assert.NotContains(t, out+errs, orig.Password)

	// Old password, through the pooler; the row added after the backup is gone.
	assert.Equal(t, []string{"before"}, texts(t, r.ctx, r.connect(orig.DatabaseURL)))
	_, err = r.connect(orig.DatabaseURL).Exec(r.ctx, `INSERT INTO notes (body) VALUES ('again')`)
	require.NoError(t, err)
	var owner string
	require.NoError(t, r.connect(orig.DatabaseURL).QueryRow(r.ctx, `SELECT tableowner FROM pg_tables WHERE tablename = 'notes'`).Scan(&owner))
	assert.Equal(t, "app", owner, "the restored objects belong to the project role")
	direct := r.connect(orig.DirectURL)
	assert.Len(t, texts(t, r.ctx, direct), 2)

}

// restore --replace of a backup without the t2 table: the Read account reads
// the restored tables, the Custom account (t1, t2) keeps t1, and the
// output names public.t2.
func TestRestore_ReplaceReappliesAccounts_Integration(t *testing.T) {
	r := newRestoreStack(t)
	orig := r.projectWithRow("app", "before")
	app := r.connect(orig.DatabaseURL)
	_, err := app.Exec(r.ctx, `CREATE TABLE t1 (v text)`)
	require.NoError(t, err)
	_, err = app.Exec(r.ctx, `INSERT INTO t1 VALUES ('one')`)
	require.NoError(t, err)
	r.backup("app")
	_, err = app.Exec(r.ctx, `CREATE TABLE t2 (v text)`)
	require.NoError(t, err)

	svc, cleanup, err := r.projects(r.ctx)
	require.NoError(t, err)
	e := svc.(*engine.Engine)
	reader, err := e.CreateAccount(r.ctx, "app", engine.AccountSpec{Name: "reader", Preset: engine.PresetRead, ConnLimit: 2})
	require.NoError(t, err)
	chosen, err := e.CreateAccount(r.ctx, "app", engine.AccountSpec{Name: "chosen", Preset: engine.PresetCustom, ConnLimit: 2, Tables: []engine.TableGrant{
		{TableRef: engine.TableRef{Schema: "public", Table: "t1"}, Select: true},
		{TableRef: engine.TableRef{Schema: "public", Table: "t2"}, Select: true},
	}})
	require.NoError(t, err)
	cleanup()

	out, errs, code := r.exec("app\n", "app", "--replace")
	require.Equal(t, 0, code, errs)
	assert.Contains(t, out, "DATABASE_URL=postgresql://app:PASSWORD@")
	assert.Contains(t, errs, "Account permissions reapplied: chosen (Custom: public.t1 read), reader (Read).\n")
	assert.Contains(t, errs, "Tables missing from the backup, removed from the custom accounts: public.t2.\n")
	assert.NotContains(t, errs, "No account is copied")

	// Through the pooler, with their earlier passwords.
	lc := r.connect(reader.AppURL)
	assert.Equal(t, []string{"before"}, texts(t, r.ctx, lc), "Read reads the restored tables")
	cc := r.connect(chosen.AppURL)
	var v string
	require.NoError(t, cc.QueryRow(r.ctx, `SELECT v FROM t1`).Scan(&v))
	assert.Equal(t, "one", v)
	_, err = cc.Exec(r.ctx, `SELECT * FROM notes`)
	require.ErrorContains(t, err, "permission denied", "Custom reads only its tables")
}

func TestRestore_ReplaceWrongConfirm_Integration(t *testing.T) {
	r := newRestoreStack(t)
	orig := r.projectWithRow("app", "before")
	r.backup("app")
	_, err := r.connect(orig.DatabaseURL).Exec(r.ctx, `INSERT INTO notes (body) VALUES ('after')`)
	require.NoError(t, err)

	out, errs, code := r.exec("no\n", "app", "--replace")
	assert.Equal(t, 1, code)
	assert.Empty(t, out)
	assert.Contains(t, errs, "Canceled: nothing was changed.")
	assert.Equal(t, []string{"before", "after"}, texts(t, r.ctx, r.connect(orig.DatabaseURL)))
}

func TestRestore_ReplaceFailureKeepsData_Integration(t *testing.T) {
	r := newRestoreStack(t)
	orig := r.projectWithRow("app", "before")
	r.addUntrustedExtension("app")
	r.backup("app")

	_, errs, code := r.exec("app\n", "app", "--replace")
	assert.Equal(t, 1, code)
	assert.Contains(t, errs, "app still contains its original data")
	assert.Equal(t, []string{"before"}, texts(t, r.ctx, r.connect(orig.DatabaseURL)))
}

// addUntrustedExtension installs file_fdw (reserved for superusers) in the
// database db before the backup: the dump is valid and readable, but its
// restore fails for the project role, which is not one.
func (r *restoreStack) addUntrustedExtension(db string) {
	r.t.Helper()
	c := r.connect(strings.Replace(r.s.AdminDSN, "/postgres?", "/"+db+"?", 1))
	_, err := c.Exec(r.ctx, `CREATE EXTENSION file_fdw`)
	require.NoError(r.t, err)
}
