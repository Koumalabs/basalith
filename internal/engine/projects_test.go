package engine

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/testenv"
)

func testSettings(s *testenv.Stack) Settings {
	return Settings{
		PublicHost:  s.PoolerHost,
		PoolerPort:  s.PoolerPort,
		SSLMode:     "disable",
		ICULocale:   "en-US",
		BackendHost: s.BackendHost,
		BackendPort: s.BackendPort,
	}
}

type testEngine struct {
	*Engine
	stack *testenv.Stack
	admin *pgxpool.Pool
}

// openEngine starts a stack and opens an engine; nil pooler = real PgBouncer.
func openEngine(t *testing.T, pooler Pooler) (*testEngine, context.Context) {
	t.Helper()
	s := testenv.StartStack(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	t.Cleanup(cancel)
	if pooler == nil {
		pooler = NewPgBouncerPooler(s.ProjectsFile, s.PoolerAdminDSN, s.BackendHost, s.BackendPort)
	}
	e, err := Open(ctx, s.AdminDSN, Secrets{AuthPassword: s.AuthPassword, ExplorerPassword: s.ExplorerPassword}, pooler, testSettings(s))
	require.NoError(t, err)
	t.Cleanup(e.Close)
	admin, err := pgxpool.New(ctx, s.AdminDSN)
	require.NoError(t, err)
	t.Cleanup(admin.Close)
	return &testEngine{Engine: e, stack: s, admin: admin}, ctx
}

func connect(t *testing.T, ctx context.Context, dsn string) *pgx.Conn {
	t.Helper()
	cfg, err := pgx.ParseConfig(dsn)
	require.NoError(t, err)
	cfg.ConnectTimeout = 10 * time.Second
	c, err := pgx.ConnectConfig(ctx, cfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = c.Close(context.Background()) })
	return c
}

// directDSN targets Postgres without going through PgBouncer.
func directDSN(t *testing.T, s *testenv.Stack, user, password, db string) string {
	t.Helper()
	u, err := url.Parse(s.AdminDSN)
	require.NoError(t, err)
	port, err := strconv.Atoi(u.Port())
	require.NoError(t, err)
	return fmt.Sprintf("postgres://%s:%s@%s:%d/%s?sslmode=disable",
		user, url.QueryEscape(password), u.Hostname(), port, db)
}

func roleAndDBCount(t *testing.T, ctx context.Context, admin *pgxpool.Pool, name string) (roles, dbs int) {
	t.Helper()
	require.NoError(t, admin.QueryRow(ctx, `SELECT count(*) FROM pg_roles WHERE rolname = $1`, name).Scan(&roles))
	require.NoError(t, admin.QueryRow(ctx, `SELECT count(*) FROM pg_database WHERE datname = $1`, name).Scan(&dbs))
	return roles, dbs
}

func TestCreate_ConnectsThroughPooler(t *testing.T) {
	e, ctx := openEngine(t, nil)
	cr, err := e.Create(ctx, "app1", CreateOptions{})
	require.NoError(t, err)
	require.Equal(t, "app1", cr.Role)
	require.Len(t, cr.Password, 32)

	wantPrefix := fmt.Sprintf("postgresql://app1:%s@%s:%d/", cr.Password, e.stack.PoolerHost, e.stack.PoolerPort)
	require.Equal(t, wantPrefix+"app1?sslmode=disable", cr.DatabaseURL)
	require.Equal(t, wantPrefix+"app1_migrate?sslmode=disable", cr.DirectURL)

	db := connect(t, ctx, cr.DatabaseURL)
	var cur string
	require.NoError(t, db.QueryRow(ctx, `SELECT current_database()`).Scan(&cur))
	require.Equal(t, "app1", cur)
	var hasExt bool
	require.NoError(t, db.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM pg_extension WHERE extname = 'pg_stat_statements')`).Scan(&hasExt))
	require.True(t, hasExt, "pg_stat_statements missing from app1")

	direct := connect(t, ctx, cr.DirectURL)
	_, err = direct.Exec(ctx, `SET application_name = 'x'`)
	require.NoError(t, err)
	var app string
	require.NoError(t, direct.QueryRow(ctx, `SHOW application_name`).Scan(&app))
	require.Equal(t, "x", app)
	require.NoError(t, direct.QueryRow(ctx, `SELECT current_database()`).Scan(&cur))
	require.Equal(t, "app1", cur)

	// The session mode is the one PgBouncer announces for the alias.
	cfg, err := pgx.ParseConfig(e.stack.PoolerAdminDSN)
	require.NoError(t, err)
	cfg.DefaultQueryExecMode = pgx.QueryExecModeSimpleProtocol
	console, err := pgx.ConnectConfig(ctx, cfg)
	require.NoError(t, err)
	defer console.Close(ctx)
	require.Equal(t, "session", showDatabases(t, ctx, console)["app1_migrate"])

	// The database is marked, belongs to the role and is not open to PUBLIC.
	var comment, owner string
	var publicConnect bool
	require.NoError(t, e.admin.QueryRow(ctx, `
SELECT shobj_description(d.oid, 'pg_database'), pg_get_userbyid(d.datdba),
       has_database_privilege('public', d.oid, 'CONNECT')
FROM pg_database d WHERE datname = 'app1'`).Scan(&comment, &owner, &publicConnect))
	require.Equal(t, "basalith:project", comment)
	require.Equal(t, "app1", owner)
	require.False(t, publicConnect)

	// Only the SCRAM verifier is stored.
	var stored string
	require.NoError(t, e.admin.QueryRow(ctx, `SELECT rolpassword FROM pg_authid WHERE rolname = 'app1'`).Scan(&stored))
	require.True(t, strings.HasPrefix(stored, "SCRAM-SHA-256$4096:"), stored)
}

func TestCreate_Isolation(t *testing.T) {
	e, ctx := openEngine(t, nil)
	c1, err := e.Create(ctx, "app1", CreateOptions{})
	require.NoError(t, err)
	_, err = e.Create(ctx, "app2", CreateOptions{})
	require.NoError(t, err)

	for _, db := range []string{"app2", "postgres"} {
		err := ping(ctx, viaPooler(e.stack, "app1", c1.Password, db))
		require.Error(t, err, "app1 via PgBouncer to %s", db)
		err = ping(ctx, directDSN(t, e.stack, "app1", c1.Password, db))
		require.Error(t, err, "app1 direct to %s", db)
		require.Contains(t, err.Error(), "permission denied")
	}
	require.NoError(t, ping(ctx, viaPooler(e.stack, "app1", c1.Password, "app1")))
}

func TestCreate_Exists(t *testing.T) {
	e, ctx := openEngine(t, nil)
	_, err := e.Create(ctx, "app1", CreateOptions{})
	require.NoError(t, err)
	_, err = e.Create(ctx, "app1", CreateOptions{})
	require.ErrorIs(t, err, ErrProjectExists)

	// An existing role or database, even outside Basalith, also blocks.
	_, err = e.admin.Exec(ctx, `CREATE ROLE onlyrole`)
	require.NoError(t, err)
	_, err = e.Create(ctx, "onlyrole", CreateOptions{})
	require.ErrorIs(t, err, ErrProjectExists)
	_, err = e.admin.Exec(ctx, `CREATE DATABASE onlydb`)
	require.NoError(t, err)
	_, err = e.Create(ctx, "onlydb", CreateOptions{})
	require.ErrorIs(t, err, ErrProjectExists)
	roles, _ := roleAndDBCount(t, ctx, e.admin, "onlydb")
	require.Zero(t, roles, "the onlydb role must not have been created")

	_, err = e.Create(ctx, "Bad-Name", CreateOptions{})
	require.ErrorIs(t, err, ErrInvalidName)
}

func TestCreate_Concurrent(t *testing.T) {
	te, ctx := openEngine(t, nil)
	// Pool smaller than the number of callers: those waiting for the lock
	// must not deprive its holder of a connection.
	pooler := NewPgBouncerPooler(te.stack.ProjectsFile, te.stack.PoolerAdminDSN, te.stack.BackendHost, te.stack.BackendPort)
	small, err := Open(ctx, te.stack.AdminDSN+"&pool_max_conns=2", Secrets{AuthPassword: te.stack.AuthPassword, ExplorerPassword: te.stack.ExplorerPassword}, pooler, testSettings(te.stack))
	require.NoError(t, err)
	t.Cleanup(small.Close)
	e := &testEngine{Engine: small, stack: te.stack, admin: te.admin}
	const n = 5
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = e.Create(ctx, "dup", CreateOptions{})
		}()
	}
	wg.Wait()

	ok := 0
	for _, err := range errs {
		if err == nil {
			ok++
			continue
		}
		require.ErrorIs(t, err, ErrProjectExists)
	}
	require.Equal(t, 1, ok)
	roles, dbs := roleAndDBCount(t, ctx, e.admin, "dup")
	require.Equal(t, 1, roles)
	require.Equal(t, 1, dbs)
}

// fakePooler fails AddMigrateAlias and records the calls.
type fakePooler struct {
	mu      sync.Mutex
	calls   []string
	onAdd   func()
	addErr  error // returned by AddMigrateAlias; otherwise "pooler unavailable"
	killed  int
	removed int
}

func (f *fakePooler) AddMigrateAlias(ctx context.Context, project string) error {
	f.mu.Lock()
	f.calls = append(f.calls, "add:"+project)
	f.mu.Unlock()
	if f.onAdd != nil {
		f.onAdd()
	}
	if f.addErr != nil {
		return f.addErr
	}
	return errors.New("pooler unavailable")
}

func (f *fakePooler) RemoveMigrateAlias(ctx context.Context, project string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	f.calls = append(f.calls, "remove:"+project)
	f.removed++
	return nil
}

func (f *fakePooler) KillDatabase(ctx context.Context, db string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.killed++
	return nil
}

func (f *fakePooler) Waiting(context.Context) (int, error) { return 0, nil }

func (f *fakePooler) KillUserClients(ctx context.Context, user string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "killuser:"+user)
	return nil
}

func (f *fakePooler) ResumeDatabase(ctx context.Context, db string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "resume:"+db)
	return nil
}

var tokenRe = regexp.MustCompile(`[A-Za-z0-9]{32}`)

func TestCreate_RollbackWhenPoolerFails(t *testing.T) {
	fp := &fakePooler{}
	e, ctx := openEngine(t, fp)
	const secret = "Zq7Zq7Zq7Zq7Zq7Zq7Zq7Zq7Zq7Zq7Zq"
	e.newPassword = func() (string, error) { return secret, nil }

	_, err := e.Create(ctx, "boom", CreateOptions{})
	require.Error(t, err)
	require.ErrorContains(t, err, "pooler unavailable")
	require.NotContains(t, err.Error(), secret)
	require.False(t, tokenRe.MatchString(err.Error()), err.Error())
	roles, dbs := roleAndDBCount(t, ctx, e.admin, "boom")
	require.Zero(t, roles)
	require.Zero(t, dbs)
	require.Equal(t, []string{"add:boom", "remove:boom"}, fp.calls)
	require.Zero(t, fp.killed, "no PgBouncer KILL during the cancellation")

	// A context canceled during the creation does not prevent the cleanup.
	cctx, cancel := context.WithCancel(ctx)
	fp.onAdd = cancel
	_, err = e.Create(cctx, "boom2", CreateOptions{})
	require.Error(t, err)
	roles, dbs = roleAndDBCount(t, ctx, e.admin, "boom2")
	require.Zero(t, roles)
	require.Zero(t, dbs)
	require.Equal(t, 2, fp.removed)

	// The lock was indeed released: a new attempt reaches the same point.
	fp.onAdd = nil
	_, err = e.Create(ctx, "boom", CreateOptions{})
	require.ErrorContains(t, err, "pooler unavailable")
}

// F-1: during a pooler port change, the admin console
// no longer answers. Create fails (nothing remains) and the error is recognized as
// ErrPoolerUnreachable, which redact had lost.
func TestCreate_PoolerUnreachableIsRecognisable(t *testing.T) {
	fp := &fakePooler{addErr: fmt.Errorf("console PgBouncer: %w", errUnreachableForTest())}
	e, ctx := openEngine(t, fp)
	_, err := e.Create(ctx, "later", CreateOptions{})
	require.ErrorIs(t, err, ErrPoolerUnreachable)
	roles, dbs := roleAndDBCount(t, ctx, e.admin, "later")
	require.Zero(t, roles)
	require.Zero(t, dbs)
}

func TestList(t *testing.T) {
	e, ctx := openEngine(t, nil)
	_, err := e.Create(ctx, "b", CreateOptions{})
	require.NoError(t, err)
	ca, err := e.Create(ctx, "a", CreateOptions{})
	require.NoError(t, err)
	_, err = e.admin.Exec(ctx, `CREATE DATABASE handmade`)
	require.NoError(t, err)

	c := connect(t, ctx, ca.DirectURL)
	_, err = c.Exec(ctx, `CREATE TABLE t1 (id int); CREATE TABLE t2 (id int)`)
	require.NoError(t, err)

	list, err := e.List(ctx)
	require.NoError(t, err)
	require.Len(t, list, 2)
	require.Equal(t, "a", list[0].Name)
	require.Equal(t, "b", list[1].Name)
	for _, p := range list {
		require.Positive(t, p.SizeBytes, p.Name)
	}
	require.Equal(t, 2, list[0].Tables)
	require.Zero(t, list[1].Tables)
	require.GreaterOrEqual(t, list[0].Connections, 1)
}

func aliasLines(t *testing.T, e *testEngine, alias string) int {
	t.Helper()
	data, err := os.ReadFile(e.stack.ProjectsFile)
	require.NoError(t, err)
	n := 0
	for _, l := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(l, alias+" ") {
			n++
		}
	}
	return n
}

// A cancellation by the caller at the moment a step starts does not interrupt it
// on the client side (pgx would close the socket without canceling the request, and the
// server might commit it later): the step finishes, then Create
// stops and undoes everything, under the lock.
//
// The cancellation happens in the hook, so after the ctx check by
// step and before the statement: deterministic. If the statement followed the
// caller's context, it would fail at once (context canceled) and
// the step would never be applied: the error would then not mention
// the next step, which is what the test checks.
func TestCreate_CancelDuringStep(t *testing.T) {
	e, ctx := openEngine(t, nil)
	next := map[string]string{
		stepCreateRole:     stepCreateDatabase,
		stepCreateDatabase: stepRevokePublic,
		stepExtension:      stepAlias,
		stepAlias:          "after adding the alias",
	}
	for i, st := range []string{stepCreateRole, stepCreateDatabase, stepExtension, stepAlias} {
		name := fmt.Sprintf("cancel%d", i)
		t.Run(st, func(t *testing.T) {
			cctx, cancel := context.WithCancel(ctx)
			defer cancel()
			reached := false
			e.beforeStep = func(s string) {
				if s == st {
					reached = true
					cancel()
				}
			}
			defer func() { e.beforeStep = nil }()

			_, err := e.Create(cctx, name, CreateOptions{})
			require.True(t, reached)
			require.ErrorIs(t, err, context.Canceled)
			// The canceled step finished: Create stopped before the next one.
			require.Contains(t, err.Error(), next[st])
			roles, dbs := roleAndDBCount(t, ctx, e.admin, name)
			require.Zero(t, roles, "orphan role")
			require.Zero(t, dbs, "orphan database")
			require.Zero(t, aliasLines(t, e, name+MigrateSuffix), "orphan alias")
		})
	}
	// The lock is released and the engine stays usable.
	_, err := e.Create(ctx, "after", CreateOptions{})
	require.NoError(t, err)
	require.Equal(t, 1, aliasLines(t, e, "after_migrate"))
}

// A role or database created outside Basalith between the check and the CREATE
// gives ErrProjectExists, and the cancellation does not touch it.
func TestCreate_ForeignObjectRaceIsNotDropped(t *testing.T) {
	e, ctx := openEngine(t, nil)

	e.beforeStep = func(s string) {
		if s == stepCreateRole {
			_, err := e.admin.Exec(ctx, `CREATE ROLE racerole`)
			require.NoError(t, err)
		}
	}
	_, err := e.Create(ctx, "racerole", CreateOptions{})
	require.ErrorIs(t, err, ErrProjectExists)
	roles, _ := roleAndDBCount(t, ctx, e.admin, "racerole")
	require.Equal(t, 1, roles, "the foreign role must remain")

	e.beforeStep = func(s string) {
		if s == stepCreateDatabase {
			_, err := e.admin.Exec(ctx, `CREATE DATABASE racedb`)
			require.NoError(t, err)
		}
	}
	_, err = e.Create(ctx, "racedb", CreateOptions{})
	require.ErrorIs(t, err, ErrProjectExists)
	roles, dbs := roleAndDBCount(t, ctx, e.admin, "racedb")
	require.Equal(t, 1, dbs, "the foreign database must remain")
	require.Zero(t, roles, "our role must be removed")
	e.beforeStep = nil
}

func storedPassword(t *testing.T, ctx context.Context, admin *pgxpool.Pool, role string) string {
	t.Helper()
	var stored string
	require.NoError(t, admin.QueryRow(ctx, `SELECT coalesce(rolpassword, '') FROM pg_authid WHERE rolname = $1`, role).Scan(&stored))
	return stored
}

func TestResetPassword(t *testing.T) {
	e, ctx := openEngine(t, nil)
	old, err := e.Create(ctx, "app1", CreateOptions{})
	require.NoError(t, err)
	require.NoError(t, ping(ctx, old.DatabaseURL))

	// Sessions opened with the old password: a pooled connection
	// kept in a transaction (server connection attached) and a
	// migration connection.
	pooled := connect(t, ctx, old.DatabaseURL)
	tx, err := pooled.Begin(ctx)
	require.NoError(t, err)
	_, err = tx.Exec(ctx, `SELECT 1`)
	require.NoError(t, err)
	direct := connect(t, ctx, old.DirectURL)
	var one int
	require.NoError(t, direct.QueryRow(ctx, `SELECT 1`).Scan(&one))

	rp := &recordingPooler{Pooler: e.pooler}
	e.pooler = rp
	cr, err := e.ResetPassword(ctx, "app1")
	require.NoError(t, err)
	require.Equal(t, []string{"kill:app1", "kill:app1_migrate", "resume:app1", "resume:app1_migrate"}, rp.calls)
	_, err = tx.Exec(ctx, `SELECT 1`)
	require.Error(t, err, "the pooled session opened with the old password must be cut")
	require.Error(t, direct.QueryRow(ctx, `SELECT 1`).Scan(&one), "the migration session must be cut")
	requireNotPaused(t, ctx, e.stack, "app1", "app1_migrate")
	require.Equal(t, "app1", cr.Role)
	require.Len(t, cr.Password, 32)
	require.NotEqual(t, old.Password, cr.Password)
	want := BuildCredentials(testSettings(e.stack), "app1", cr.Password)
	require.Equal(t, want, cr)
	require.Contains(t, cr.DatabaseURL, cr.Password)
	require.Contains(t, cr.DirectURL, cr.Password)

	// New client connections: the old password is refused by the
	// pooler, on both URLs; the new one works.
	for _, dsn := range []string{old.DatabaseURL, old.DirectURL} {
		err := ping(ctx, dsn)
		require.Error(t, err, dsn)
	}
	require.NoError(t, ping(ctx, cr.DatabaseURL))
	require.NoError(t, ping(ctx, cr.DirectURL))

	stored := storedPassword(t, ctx, e.admin, "app1")
	require.True(t, strings.HasPrefix(stored, "SCRAM-SHA-256$4096:"), stored)
	require.NotContains(t, stored, cr.Password)

	_, err = e.ResetPassword(ctx, "nope")
	require.ErrorIs(t, err, ErrProjectNotFound)
	_, err = e.ResetPassword(ctx, "Bad-Name")
	require.ErrorIs(t, err, ErrInvalidName)
}

func TestResetPassword_RefusesNonProject(t *testing.T) {
	e, ctx := openEngine(t, nil)
	// A superuser owning a marked database: never touched.
	_, err := e.admin.Exec(ctx, `CREATE ROLE superx SUPERUSER LOGIN PASSWORD 'superx-pass'`)
	require.NoError(t, err)
	_, err = e.admin.Exec(ctx, `CREATE DATABASE superx OWNER superx`)
	require.NoError(t, err)
	_, err = e.admin.Exec(ctx, `COMMENT ON DATABASE superx IS 'basalith:project'`)
	require.NoError(t, err)
	// A role alone, a marked database owned by another role.
	_, err = e.admin.Exec(ctx, `CREATE ROLE loner LOGIN`)
	require.NoError(t, err)
	_, err = e.admin.Exec(ctx, `CREATE DATABASE foreign_owned`)
	require.NoError(t, err)
	_, err = e.admin.Exec(ctx, `CREATE ROLE foreign_owned LOGIN`)
	require.NoError(t, err)
	_, err = e.admin.Exec(ctx, `COMMENT ON DATABASE foreign_owned IS 'basalith:project'`)
	require.NoError(t, err)

	names := []string{"postgres", "pgbouncer_auth", "superx", "loner", "foreign_owned"}
	before := map[string]string{}
	for _, n := range names {
		before[n] = storedPassword(t, ctx, e.admin, n)
	}
	for _, n := range names {
		_, err := e.ResetPassword(ctx, n)
		require.ErrorIs(t, err, ErrNotAProject, n)
	}
	for _, n := range names {
		require.Equal(t, before[n], storedPassword(t, ctx, e.admin, n), n)
	}
	require.NoError(t, ping(ctx, directDSN(t, e.stack, "pgbouncer_auth", e.stack.AuthPassword, "postgres")))
	require.NoError(t, ping(ctx, directDSN(t, e.stack, "superx", "superx-pass", "postgres")))

	// PgBouncer always authenticates the projects (auth_query through pgbouncer_auth).
	cr, err := e.Create(ctx, "app1", CreateOptions{})
	require.NoError(t, err)
	require.NoError(t, ping(ctx, cr.DatabaseURL))
}

func TestDelete_WithOpenConnections(t *testing.T) {
	e, ctx := openEngine(t, nil)
	cr, err := e.Create(ctx, "app1", CreateOptions{})
	require.NoError(t, err)
	pooled := connect(t, ctx, cr.DatabaseURL)
	direct := connect(t, ctx, cr.DirectURL)
	for _, c := range []*pgx.Conn{pooled, direct} {
		var one int
		require.NoError(t, c.QueryRow(ctx, `SELECT 1`).Scan(&one))
	}
	tx, err := pooled.Begin(ctx) // holds a server connection on the transaction side
	require.NoError(t, err)
	_, err = tx.Exec(ctx, `SELECT 1`)
	require.NoError(t, err)

	require.NoError(t, e.Delete(ctx, "app1"))
	// A killed database (KILL) stays paused until RESUME.
	requireNotPaused(t, ctx, e.stack, "app1", "app1_migrate")

	roles, dbs := roleAndDBCount(t, ctx, e.admin, "app1")
	require.Zero(t, roles)
	require.Zero(t, dbs)
	require.Zero(t, aliasLines(t, e, "app1_migrate"))
	var one int
	require.Error(t, direct.QueryRow(ctx, `SELECT 1`).Scan(&one), "the migration connection must be cut")
	_, err = tx.Exec(ctx, `SELECT 1`)
	require.Error(t, err, "the pooled connection must be cut")

	// PgBouncer did not stay in a state that blocks a project of the same name.
	cr2, err := e.Create(ctx, "app1", CreateOptions{})
	require.NoError(t, err)
	require.NoError(t, ping(ctx, cr2.DatabaseURL))
	require.NoError(t, ping(ctx, cr2.DirectURL))
	_, err = e.Create(ctx, "app1", CreateOptions{})
	require.ErrorIs(t, err, ErrProjectExists)
}

func TestDelete_Unknown(t *testing.T) {
	e, ctx := openEngine(t, nil)
	require.ErrorIs(t, e.Delete(ctx, "nope"), ErrProjectNotFound)

	// A stale alias line (previous deletion interrupted) is removed.
	stale := "ghost_migrate = host=postgres port=5432 dbname=ghost pool_mode=session pool_size=3\n"
	f, err := os.OpenFile(e.stack.ProjectsFile, os.O_APPEND|os.O_WRONLY, 0)
	require.NoError(t, err)
	_, err = f.WriteString(stale)
	require.NoError(t, err)
	require.NoError(t, f.Close())
	require.Equal(t, 1, aliasLines(t, e, "ghost_migrate"))
	require.ErrorIs(t, e.Delete(ctx, "ghost"), ErrProjectNotFound)
	require.Zero(t, aliasLines(t, e, "ghost_migrate"))
	require.ErrorIs(t, e.Delete(ctx, "Bad-Name"), ErrInvalidName)
}

func TestDelete_Unmarked(t *testing.T) {
	e, ctx := openEngine(t, nil)
	_, err := e.admin.Exec(ctx, `CREATE DATABASE handmade`)
	require.NoError(t, err)
	require.ErrorIs(t, e.Delete(ctx, "handmade"), ErrNotAProject)
	_, dbs := roleAndDBCount(t, ctx, e.admin, "handmade")
	require.Equal(t, 1, dbs)

	// Superuser owning a marked database, role alone, system ones: intact.
	_, err = e.admin.Exec(ctx, `CREATE ROLE superx SUPERUSER LOGIN`)
	require.NoError(t, err)
	_, err = e.admin.Exec(ctx, `CREATE DATABASE superx OWNER superx`)
	require.NoError(t, err)
	_, err = e.admin.Exec(ctx, `COMMENT ON DATABASE superx IS 'basalith:project'`)
	require.NoError(t, err)
	_, err = e.admin.Exec(ctx, `CREATE ROLE loner`)
	require.NoError(t, err)
	for _, n := range []string{"superx", "loner", "postgres", "pgbouncer_auth"} {
		require.ErrorIs(t, e.Delete(ctx, n), ErrNotAProject, n)
	}
	for _, n := range []string{"superx", "loner", "postgres", "pgbouncer_auth"} {
		roles, _ := roleAndDBCount(t, ctx, e.admin, n)
		require.Equal(t, 1, roles, n)
	}
	_, dbs = roleAndDBCount(t, ctx, e.admin, "superx")
	require.Equal(t, 1, dbs)

	// PgBouncer console role: reserved, never a project.
	require.ErrorIs(t, e.Delete(ctx, "pgbouncer_admin"), ErrNotAProject)
	_, err = e.ResetPassword(ctx, "pgbouncer_admin")
	require.ErrorIs(t, err, ErrNotAProject)
}

// recordingPooler wraps a real pooler, records the calls and can make
// RemoveMigrateAlias fail.
type recordingPooler struct {
	Pooler
	mu           sync.Mutex
	calls        []string
	failRemove   error
	failResume   error
	failKillUser error
}

func (r *recordingPooler) note(s string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, s)
}

func (r *recordingPooler) RemoveMigrateAlias(ctx context.Context, p string) error {
	r.note("remove:" + p)
	if r.failRemove != nil {
		return r.failRemove
	}
	return r.Pooler.RemoveMigrateAlias(ctx, p)
}

func (r *recordingPooler) KillDatabase(ctx context.Context, db string) error {
	r.note("kill:" + db)
	return r.Pooler.KillDatabase(ctx, db)
}

func (r *recordingPooler) ResumeDatabase(ctx context.Context, db string) error {
	r.note("resume:" + db)
	if r.failResume != nil {
		return r.failResume
	}
	return r.Pooler.ResumeDatabase(ctx, db)
}

func pausedState(t *testing.T, ctx context.Context, s *testenv.Stack) map[string]string {
	t.Helper()
	cfg, err := pgx.ParseConfig(s.PoolerAdminDSN)
	require.NoError(t, err)
	cfg.DefaultQueryExecMode = pgx.QueryExecModeSimpleProtocol
	c, err := pgx.ConnectConfig(ctx, cfg)
	require.NoError(t, err)
	defer c.Close(ctx)
	rows, err := c.Query(ctx, "SHOW DATABASES")
	require.NoError(t, err)
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		vals, err := rows.Values()
		require.NoError(t, err)
		var name, paused string
		for i, f := range rows.FieldDescriptions() {
			switch f.Name {
			case "name":
				name = fmt.Sprint(vals[i])
			case "paused":
				paused = fmt.Sprint(vals[i])
			}
		}
		out[name] = paused
	}
	require.NoError(t, rows.Err())
	return out
}

// A step that fails after the KILLs resumes (RESUME) the killed databases and
// returns the original error.
func TestDelete_ResumesOnFailure(t *testing.T) {
	te, ctx := openEngine(t, nil)
	cr, err := te.Create(ctx, "app1", CreateOptions{})
	require.NoError(t, err)
	require.NoError(t, ping(ctx, cr.DatabaseURL)) // PgBouncer then knows app1

	boom := errors.New("removal failed")
	rp := &recordingPooler{Pooler: te.pooler, failRemove: boom}
	e2, err := Open(ctx, te.stack.AdminDSN, Secrets{AuthPassword: te.stack.AuthPassword, ExplorerPassword: te.stack.ExplorerPassword}, rp, testSettings(te.stack))
	require.NoError(t, err)
	t.Cleanup(e2.Close)

	err = e2.Delete(ctx, "app1")
	require.ErrorIs(t, err, boom)
	require.Equal(t, []string{"kill:app1", "kill:app1_migrate", "remove:app1", "resume:app1", "resume:app1_migrate"}, rp.calls)
	require.NotContains(t, err.Error(), "resume") // no RESUME failed
	// Neither app1 nor the alias, which stayed in place, are paused. app1 comes from the wildcard
	// "*": without a connection, PgBouncer files it among the idle auto databases
	// (janitor, every 333 ms) and SHOW DATABASES no longer lists it; only
	// a visible pause counts. The alias, declared, must stay listed.
	requireNotPaused(t, ctx, te.stack, "app1")
	require.Equal(t, "0", pausedState(t, ctx, te.stack)["app1_migrate"])
}

// A database that disappears between the catalog query and the table
// count is ignored, without making List fail.
func TestList_ToleratesVanishingDatabase(t *testing.T) {
	e, ctx := openEngine(t, nil)
	for _, n := range []string{"a", "b", "c"} {
		_, err := e.Create(ctx, n, CreateOptions{})
		require.NoError(t, err)
	}
	e.beforeCountTables = func(db string) {
		if db == "b" {
			_, err := e.admin.Exec(ctx, `DROP DATABASE b WITH (FORCE)`)
			require.NoError(t, err)
		}
	}
	list, err := e.List(ctx)
	require.NoError(t, err)
	var got []string
	for _, p := range list {
		got = append(got, p.Name)
	}
	require.Equal(t, []string{"a", "c"}, got)
}

// requireNotPaused checks that none of the databases is paused in PgBouncer
// (absent or paused = 0).
func requireNotPaused(t *testing.T, ctx context.Context, s *testenv.Stack, dbs ...string) {
	t.Helper()
	st := pausedState(t, ctx, s)
	for _, db := range dbs {
		if paused, listed := st[db]; listed {
			require.Equal(t, "0", paused, "%s must not stay paused in PgBouncer", db)
		}
	}
}

// countingList returns, per project, the number of counting connections
// opened by List since the previous call of this function.
func countingList(t *testing.T, ctx context.Context, e *testEngine, opened map[string]int) []ProjectInfo {
	t.Helper()
	clear(opened)
	list, err := e.List(ctx)
	require.NoError(t, err)
	return list
}

// Two lists 15 s apart open only one connection per project.
func TestProjects_TableCountCached(t *testing.T) {
	e, ctx := openEngine(t, nil)
	for _, n := range []string{"a", "b"} {
		_, err := e.Create(ctx, n, CreateOptions{})
		require.NoError(t, err)
	}
	now := time.Now()
	e.now = func() time.Time { return now }
	opened := map[string]int{}
	e.beforeCountTables = func(db string) { opened[db]++ }

	first := countingList(t, ctx, e, opened)
	require.Equal(t, map[string]int{"a": 1, "b": 1}, opened)

	now = now.Add(15 * time.Second)
	second := countingList(t, ctx, e, opened)
	require.Empty(t, opened, "the second list must not open any connection")
	require.Equal(t, first, second)
}

// The count is read again once the 5 minutes have elapsed.
func TestProjects_CacheExpires(t *testing.T) {
	e, ctx := openEngine(t, nil)
	_, err := e.Create(ctx, "a", CreateOptions{})
	require.NoError(t, err)
	now := time.Now()
	e.now = func() time.Time { return now }
	opened := map[string]int{}
	e.beforeCountTables = func(db string) { opened[db]++ }

	countingList(t, ctx, e, opened)
	now = now.Add(5*time.Minute - time.Second)
	countingList(t, ctx, e, opened)
	require.Empty(t, opened, "at 4 min 59 s, the count is still valid")
	now = now.Add(2 * time.Second) // 5 min 1 s after the first count
	countingList(t, ctx, e, opened)
	require.Equal(t, map[string]int{"a": 1}, opened)
}

// Creating or deleting a project invalidates its entry: a new project of the same
// name does not take over the old one's count.
func TestProjects_CacheInvalidatedByCreateAndDelete(t *testing.T) {
	e, ctx := openEngine(t, nil)
	ca, err := e.Create(ctx, "a", CreateOptions{})
	require.NoError(t, err)
	c := connect(t, ctx, ca.DirectURL)
	_, err = c.Exec(ctx, `CREATE TABLE t1 (id int)`)
	require.NoError(t, err)
	list, err := e.List(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, list[0].Tables)

	require.NoError(t, e.Delete(ctx, "a"))
	_, err = e.Create(ctx, "a", CreateOptions{})
	require.NoError(t, err)
	list, err = e.List(ctx)
	require.NoError(t, err)
	require.Len(t, list, 1)
	require.Zero(t, list[0].Tables)
}

// A count started before an invalidation must not fill the cache with
// a stale value.
func TestProjects_StaleCountNotStoredAfterInvalidation(t *testing.T) {
	e, ctx := openEngine(t, nil)
	ca, err := e.Create(ctx, "a", CreateOptions{})
	require.NoError(t, err)
	c := connect(t, ctx, ca.DirectURL)
	e.beforeCountTables = func(db string) { e.InvalidateTableCount(db) }
	_, err = e.List(ctx)
	require.NoError(t, err)
	e.beforeCountTables = nil
	_, err = c.Exec(ctx, `CREATE TABLE t1 (id int)`)
	require.NoError(t, err)
	list, err := e.List(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, list[0].Tables)
}

func errUnreachableForTest() error {
	return fmt.Errorf("%w: connection refused", ErrPoolerUnreachable)
}

// fakeCache is a CacheAdmin in memory: users and their passwords.
type fakeCache struct {
	mu         sync.Mutex
	users      map[string]string
	calls      []string
	usersCalls int
	fail       error // every call fails
	failSet    error
	failDel    error
	failReset  error
	partial    error // SetUser and ResetPassword set the user, then fail
	onSet      func(name string)
}

func newFakeCache() *fakeCache { return &fakeCache{users: map[string]string{}} }

func (f *fakeCache) record(s string) error {
	f.calls = append(f.calls, s)
	return f.fail
}

func (f *fakeCache) SetUser(_ context.Context, name, pw string) error {
	if err := ValidateCacheName(name); err != nil { // like cache.Admin
		return err
	}
	if f.onSet != nil {
		f.onSet(name)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.record("set " + name); err != nil {
		return err
	}
	if f.failSet != nil {
		return f.failSet
	}
	f.users[name] = pw
	return f.partial
}

func (f *fakeCache) DeleteUser(_ context.Context, name string) error {
	if err := ValidateCacheName(name); err != nil { // like cache.Admin
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.record("delete " + name); err != nil {
		return err
	}
	if f.failDel != nil {
		return f.failDel
	}
	delete(f.users, name)
	return nil
}

func (f *fakeCache) ResetPassword(_ context.Context, name, pw string) error {
	if err := ValidateCacheName(name); err != nil { // like cache.Admin
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.record("reset " + name); err != nil {
		return err
	}
	if f.failReset != nil {
		return f.failReset
	}
	f.users[name] = pw
	return f.partial
}

func (f *fakeCache) Users(context.Context) (map[string]bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.usersCalls++
	if err := f.record("users"); err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for n := range f.users {
		out[n] = true
	}
	return out, nil
}

func (f *fakeCache) set(fn func(f *fakeCache)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn(f)
}

func (f *fakeCache) has(name string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, ok := f.users[name]
	return ok
}

// cacheSettings: an engine with the cache module on, its pending deletes in
// dir.
func cacheSettings(s *testenv.Stack, fc *fakeCache, dir string) Settings {
	st := testSettings(s)
	st.PublicHost = "vps-prod.exemple.fr" // only the URLs use it
	st.Cache, st.CachePort, st.CachePendingDir = fc, 6380, dir
	return st
}

func openCacheEngine(t *testing.T, fc *fakeCache, dir string) (*testEngine, context.Context) {
	t.Helper()
	s := testenv.StartStack(t)
	return reopenCacheEngine(t, s, fc, dir)
}

func reopenCacheEngine(t *testing.T, s *testenv.Stack, fc *fakeCache, dir string) (*testEngine, context.Context) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	t.Cleanup(cancel)
	pooler := NewPgBouncerPooler(s.ProjectsFile, s.PoolerAdminDSN, s.BackendHost, s.BackendPort)
	e, err := Open(ctx, s.AdminDSN, Secrets{AuthPassword: s.AuthPassword, ExplorerPassword: s.ExplorerPassword}, pooler, cacheSettings(s, fc, dir))
	require.NoError(t, err)
	t.Cleanup(e.Close)
	admin, err := pgxpool.New(ctx, s.AdminDSN)
	require.NoError(t, err)
	t.Cleanup(admin.Close)
	return &testEngine{Engine: e, stack: s, admin: admin}, ctx
}

func TestCreate_WithCache(t *testing.T) {
	fc := newFakeCache()
	e, ctx := openCacheEngine(t, fc, t.TempDir())
	fc.onSet = func(name string) {
		roles, dbs := roleAndDBCount(t, ctx, e.admin, name)
		assert.Equal(t, 1, roles, "Postgres first")
		assert.Equal(t, 1, dbs, "Postgres first")
	}
	cr, err := e.Create(ctx, "myapp", CreateOptions{Cache: true})
	require.NoError(t, err)
	require.Empty(t, cr.Warning)
	require.NotNil(t, cr.Cache)
	pw := fc.users["myapp"]
	require.Len(t, pw, 32)
	assert.NotEqual(t, cr.Password, pw, "its own password")
	assert.Equal(t, CacheCredentials{User: "myapp", Password: pw, URL: "rediss://myapp:" + pw + "@vps-prod.exemple.fr:6380", KeyPrefix: "myapp:"}, *cr.Cache)
	assert.Equal(t, []string{"users", "set myapp"}, fc.calls, "no leftover user: nothing deleted")

	// Without the option, no cache.
	cr, err = e.Create(ctx, "other", CreateOptions{})
	require.NoError(t, err)
	assert.Nil(t, cr.Cache)
	assert.False(t, fc.has("other"))
}

func TestCreate_CacheFails_WarningNotError(t *testing.T) {
	fc := newFakeCache()
	fc.failSet = errors.New("dial unix /run/basalith/valkey/valkey.sock: connect: no such file or directory")
	e, ctx := openCacheEngine(t, fc, t.TempDir())
	cr, err := e.Create(ctx, "myapp", CreateOptions{Cache: true})
	require.NoError(t, err)
	assert.Nil(t, cr.Cache)
	assert.Contains(t, cr.Warning, "sudo basalith project cache add myapp")
	assert.NotContains(t, cr.Warning, cr.Password)
	assert.False(t, tokenRe.MatchString(cr.Warning), cr.Warning)
	roles, dbs := roleAndDBCount(t, ctx, e.admin, "myapp")
	assert.Equal(t, 1, roles, "Postgres kept")
	assert.Equal(t, 1, dbs, "Postgres kept")
	assert.NotEmpty(t, cr.DatabaseURL)
}

func TestCreate_CacheModuleOffCreatesNothing(t *testing.T) {
	e, ctx := openEngine(t, nil)
	_, err := e.Create(ctx, "myapp", CreateOptions{Cache: true})
	require.ErrorIs(t, err, ErrCacheOff)
	roles, dbs := roleAndDBCount(t, ctx, e.admin, "myapp")
	assert.Zero(t, roles)
	assert.Zero(t, dbs)

	_, err = e.AddCache(ctx, "myapp")
	require.ErrorIs(t, err, ErrCacheOff)
	require.ErrorIs(t, e.RemoveCache(ctx, "myapp"), ErrCacheOff)
	_, err = e.ResetCachePassword(ctx, "myapp")
	require.ErrorIs(t, err, ErrCacheOff)
}

// A name Valkey keeps (default: a database created before the rule, or
// basalith...) is refused before anything is touched.
func TestAddCache_ReservedName(t *testing.T) {
	fc := newFakeCache()
	e := &Engine{settings: Settings{Cache: fc}}
	for _, n := range []string{"default", "basalithapp"} {
		_, err := e.AddCache(context.Background(), n)
		require.ErrorIs(t, err, ErrCacheNameReserved, n)
		_, err = e.ResetCachePassword(context.Background(), n)
		require.ErrorIs(t, err, ErrCacheNameReserved, n)
		require.ErrorIs(t, e.RemoveCache(context.Background(), n), ErrCacheNameReserved, n)
	}
	// Creating with a cache: refused before Postgres.
	_, err := e.Create(context.Background(), "basalithapp", CreateOptions{Cache: true})
	require.ErrorIs(t, err, ErrCacheNameReserved)
	assert.Empty(t, fc.calls)
}

func TestAddCache(t *testing.T) {
	fc := newFakeCache()
	e, ctx := openCacheEngine(t, fc, t.TempDir())
	_, err := e.Create(ctx, "myapp", CreateOptions{})
	require.NoError(t, err)

	cc, err := e.AddCache(ctx, "myapp")
	require.NoError(t, err)
	assert.Equal(t, "rediss://myapp:"+fc.users["myapp"]+"@vps-prod.exemple.fr:6380", cc.URL)

	_, err = e.AddCache(ctx, "myapp")
	require.ErrorIs(t, err, ErrCacheExists)
	_, err = e.AddCache(ctx, "absent")
	require.ErrorIs(t, err, ErrProjectNotFound)
	assert.False(t, fc.has("absent"))

	fc.set(func(f *fakeCache) { f.fail = errors.New("connection refused") })
	_, err = e.AddCache(ctx, "myapp")
	require.ErrorIs(t, err, ErrCacheUnavailable)
}

func TestDelete_CacheDownRetried(t *testing.T) {
	fc := newFakeCache()
	dir := t.TempDir()
	e, ctx := openCacheEngine(t, fc, dir)
	_, err := e.Create(ctx, "myapp", CreateOptions{Cache: true})
	require.NoError(t, err)
	_, err = e.Create(ctx, "other", CreateOptions{Cache: true})
	require.NoError(t, err)

	// Valkey down: Postgres deletion completes, a marker remains.
	fc.set(func(f *fakeCache) { f.failDel = errors.New("connection refused") })
	err = e.Delete(ctx, "myapp")
	require.ErrorIs(t, err, ErrCacheDeletePending)
	roles, dbs := roleAndDBCount(t, ctx, e.admin, "myapp")
	assert.Zero(t, roles)
	assert.Zero(t, dbs)
	marker := dir + "/myapp"
	_, statErr := os.Stat(marker)
	require.NoError(t, statErr, "marker kept")
	assert.True(t, fc.has("myapp"))

	// Next Open with a working cache: retried, marker cleared.
	fc.set(func(f *fakeCache) { f.failDel = nil })
	reopenCacheEngine(t, e.stack, fc, dir)
	assert.False(t, fc.has("myapp"), "cache user removed")
	_, statErr = os.Stat(marker)
	assert.True(t, os.IsNotExist(statErr), "marker cleared")
	assert.True(t, fc.has("other"), "the other database keeps its cache")

	// Same thing without a restart: the first call that reaches Valkey after
	// the outage retries.
	fc.set(func(f *fakeCache) { f.failDel = errors.New("connection refused") })
	require.ErrorIs(t, e.Delete(ctx, "other"), ErrCacheDeletePending)
	fc.set(func(f *fakeCache) { f.fail = errors.New("connection refused"); f.failDel = nil })
	_, err = e.List(ctx) // still down
	require.NoError(t, err)
	_, statErr = os.Stat(dir + "/other")
	require.NoError(t, statErr)
	fc.set(func(f *fakeCache) { f.fail = nil })
	_, err = e.List(ctx)
	require.NoError(t, err)
	_, statErr = os.Stat(dir + "/other")
	assert.True(t, os.IsNotExist(statErr), "marker cleared once Valkey answers")
	assert.False(t, fc.has("other"))

	// A database without a cache is deleted without warning.
	_, err = e.Create(ctx, "plain", CreateOptions{})
	require.NoError(t, err)
	require.NoError(t, e.Delete(ctx, "plain"))
}

// A database deleted while Valkey was down, created again with a cache before
// the retry: the old user and keys go first, the new cache stays.
func TestAddCache_ClearsPendingDelete(t *testing.T) {
	fc := newFakeCache()
	dir := t.TempDir()
	e, ctx := openCacheEngine(t, fc, dir)
	_, err := e.Create(ctx, "myapp", CreateOptions{Cache: true})
	require.NoError(t, err)
	fc.set(func(f *fakeCache) { f.failDel = errors.New("connection refused") })
	require.ErrorIs(t, e.Delete(ctx, "myapp"), ErrCacheDeletePending)
	fc.set(func(f *fakeCache) { f.failDel = nil; f.calls = nil })

	cr, err := e.Create(ctx, "myapp", CreateOptions{Cache: true})
	require.NoError(t, err)
	require.NotNil(t, cr.Cache, cr.Warning)
	assert.Equal(t, []string{"users", "delete myapp", "set myapp"}, fc.calls[:3])
	_, statErr := os.Stat(dir + "/myapp")
	assert.True(t, os.IsNotExist(statErr))
	_, err = e.List(ctx)
	require.NoError(t, err)
	assert.True(t, fc.has("myapp"), "the new cache stays")
}

func TestRemoveCache(t *testing.T) {
	fc := newFakeCache()
	e, ctx := openCacheEngine(t, fc, t.TempDir())
	_, err := e.Create(ctx, "myapp", CreateOptions{Cache: true})
	require.NoError(t, err)
	require.NoError(t, e.RemoveCache(ctx, "myapp"))
	assert.False(t, fc.has("myapp"))
	require.NoError(t, e.RemoveCache(ctx, "myapp"), "idempotent")
	require.ErrorIs(t, e.RemoveCache(ctx, "absent"), ErrProjectNotFound)
	roles, dbs := roleAndDBCount(t, ctx, e.admin, "myapp")
	assert.Equal(t, 1, roles, "the database stays")
	assert.Equal(t, 1, dbs)

	fc.set(func(f *fakeCache) { f.failDel = errors.New("connection refused") })
	require.ErrorIs(t, e.RemoveCache(ctx, "myapp"), ErrCacheUnavailable)
}

func TestResetCachePassword(t *testing.T) {
	fc := newFakeCache()
	e, ctx := openCacheEngine(t, fc, t.TempDir())
	cr, err := e.Create(ctx, "myapp", CreateOptions{Cache: true})
	require.NoError(t, err)
	old := cr.Cache.Password

	cc, err := e.ResetCachePassword(ctx, "myapp")
	require.NoError(t, err)
	assert.NotEqual(t, old, cc.Password)
	assert.Equal(t, fc.users["myapp"], cc.Password)
	assert.Equal(t, "rediss://myapp:"+cc.Password+"@vps-prod.exemple.fr:6380", cc.URL)
	assert.Contains(t, fc.calls, "reset myapp")

	_, err = e.Create(ctx, "plain", CreateOptions{})
	require.NoError(t, err)
	_, err = e.ResetCachePassword(ctx, "plain")
	require.ErrorIs(t, err, ErrCacheNotFound)
	assert.False(t, fc.has("plain"), "never creates a cache")

	const secret = "Zq7Zq7Zq7Zq7Zq7Zq7Zq7Zq7Zq7Zq7Zq"
	e.newPassword = func() (string, error) { return secret, nil }
	fc.set(func(f *fakeCache) { f.failReset = errors.New("ERR rejected " + secret) })
	_, err = e.ResetCachePassword(ctx, "myapp")
	require.ErrorIs(t, err, ErrCacheUnavailable)
	assert.NotContains(t, err.Error(), secret, "no password in an error")
}

func TestList_CacheFlag_OneUsersCall(t *testing.T) {
	fc := newFakeCache()
	e, ctx := openCacheEngine(t, fc, t.TempDir())
	_, err := e.Create(ctx, "a", CreateOptions{Cache: true})
	require.NoError(t, err)
	_, err = e.Create(ctx, "b", CreateOptions{})
	require.NoError(t, err)
	fc.set(func(f *fakeCache) { f.usersCalls = 0; f.users["ghost"] = "x" })

	list, err := e.List(ctx)
	require.NoError(t, err)
	require.Len(t, list, 2)
	assert.True(t, list[0].Cache)
	assert.False(t, list[1].Cache)
	assert.False(t, list[0].CacheUnknown || list[1].CacheUnknown)
	assert.Equal(t, 1, fc.usersCalls, "one ACL USERS per list")

	// Valkey down: the list stays, the cache is unknown.
	fc.set(func(f *fakeCache) { f.fail = errors.New("connection refused") })
	list, err = e.List(ctx)
	require.NoError(t, err)
	require.Len(t, list, 2)
	for _, p := range list {
		assert.False(t, p.Cache, p.Name)
		assert.True(t, p.CacheUnknown, p.Name)
	}
}

// Module off: no Valkey call, the cache is false and known.
func TestList_CacheModuleOff(t *testing.T) {
	e, ctx := openEngine(t, nil)
	_, err := e.Create(ctx, "a", CreateOptions{})
	require.NoError(t, err)
	list, err := e.List(ctx)
	require.NoError(t, err)
	assert.False(t, list[0].Cache || list[0].CacheUnknown)
}

// A database whose name Valkey keeps (basalith<x>, or default from before the
// rule) never had a cache: its deletion touches neither Valkey nor the
// markers, and gives no warning.
func TestDelete_ReservedCacheNameNoMarker(t *testing.T) {
	fc := newFakeCache()
	dir := t.TempDir()
	e, ctx := openCacheEngine(t, fc, dir)
	_, err := e.Create(ctx, "basalithapp", CreateOptions{})
	require.NoError(t, err)
	require.NoError(t, e.Delete(ctx, "basalithapp"))
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	assert.Empty(t, entries, "no marker")
	assert.NotContains(t, fc.calls, "delete basalithapp")
}

// A leftover Valkey user without a marker (ACL file kept by an uninstall):
// a new database never inherits it. Create removes it (clients and keys)
// before SetUser; AddCache on an existing database refuses it.
func TestCreate_LeftoverCacheUserRemovedFirst(t *testing.T) {
	fc := newFakeCache()
	e, ctx := openCacheEngine(t, fc, t.TempDir())
	fc.set(func(f *fakeCache) { f.users["myapp"] = "old-password" })

	cr, err := e.Create(ctx, "myapp", CreateOptions{Cache: true})
	require.NoError(t, err)
	require.NotNil(t, cr.Cache, cr.Warning)
	assert.Equal(t, []string{"users", "delete myapp", "set myapp"}, fc.calls)
	assert.NotEqual(t, "old-password", fc.users["myapp"])

	_, err = e.Create(ctx, "other", CreateOptions{})
	require.NoError(t, err)
	fc.set(func(f *fakeCache) { f.users["other"] = "old-password"; f.calls = nil })
	_, err = e.AddCache(ctx, "other")
	require.ErrorIs(t, err, ErrCacheExists)
	assert.Equal(t, []string{"users"}, fc.calls, "never reset silently")
}

// Only a failure to reach Valkey is an outage: a reply error, a refused name
// or a caller gone leave the state as it was (no log line, no retry pass).
func TestCacheDo_OnlyTransportIsOutage(t *testing.T) {
	e := &Engine{settings: Settings{Cache: newFakeCache()}, log: slog.New(slog.DiscardHandler)}
	ctx := context.Background()
	for _, err := range []error{
		fmt.Errorf("%w: ERR Error saving ACL file", ErrCacheReplied),
		ValidateCacheName("default"),
	} {
		got := e.cacheDo(ctx, "step", func(context.Context, CacheAdmin) error { return err })
		require.Error(t, got)
		assert.Equal(t, OutageNone, e.cacheOutage().Observe(true), "not taken for an outage: %v", err)
	}
	gone, cancel := context.WithCancel(ctx)
	cancel()
	got := e.cacheDo(gone, "step", func(ctx context.Context, _ CacheAdmin) error { return ctx.Err() })
	require.ErrorIs(t, got, context.Canceled)
	assert.Equal(t, OutageNone, e.cacheOutage().Observe(true), "a caller gone is not an outage")

	_ = e.cacheDo(ctx, "step", func(context.Context, CacheAdmin) error { return errors.New("dial unix: connection refused") })
	assert.Equal(t, OutageUp, e.cacheOutage().Observe(true), "a transport failure is")
}

// deletedWhileDown deletes name (created with a cache) while Valkey does not
// answer, then creates it again without a cache while Valkey still does not
// answer: the marker stays, and so does the old user in Valkey.
func deletedWhileDown(t *testing.T, e *testEngine, ctx context.Context, fc *fakeCache, dir, name string) {
	t.Helper()
	_, err := e.Create(ctx, name, CreateOptions{Cache: true})
	require.NoError(t, err)
	fc.set(func(f *fakeCache) { f.failDel = errors.New("connection refused") })
	require.ErrorIs(t, e.Delete(ctx, name), ErrCacheDeletePending)
	fc.set(func(f *fakeCache) { f.fail = errors.New("connection refused") })
	_, err = e.Create(ctx, name, CreateOptions{})
	require.NoError(t, err)
	fc.set(func(f *fakeCache) { f.fail, f.failDel, f.calls = nil, nil, nil })
	_, statErr := os.Stat(filepath.Join(dir, name))
	require.NoError(t, statErr, "marker kept while Valkey is down")
	require.True(t, fc.has(name), "the old user is still in Valkey")
}

// A database created again without a cache, Valkey up: the old user goes at
// once and the marker with it.
func TestCreate_PendingDeleteCleared(t *testing.T) {
	fc := newFakeCache()
	dir := t.TempDir()
	e, ctx := openCacheEngine(t, fc, dir)
	_, err := e.Create(ctx, "foo", CreateOptions{Cache: true})
	require.NoError(t, err)
	fc.set(func(f *fakeCache) { f.failDel = errors.New("connection refused") })
	require.ErrorIs(t, e.Delete(ctx, "foo"), ErrCacheDeletePending)
	fc.set(func(f *fakeCache) { f.failDel = nil; f.calls = nil })

	cr, err := e.Create(ctx, "foo", CreateOptions{})
	require.NoError(t, err)
	assert.Nil(t, cr.Cache)
	assert.Empty(t, cr.Warning)
	assert.Contains(t, fc.calls, "delete foo")
	assert.False(t, fc.has("foo"))
	_, statErr := os.Stat(filepath.Join(dir, "foo"))
	assert.True(t, os.IsNotExist(statErr), "marker cleared")
}

// While the marker stays, the database has no cache: the list says so and a
// password reset refuses; the retry then removes the old user, never the
// database's own.
func TestPendingDelete_NameHasNoCache(t *testing.T) {
	fc := newFakeCache()
	dir := t.TempDir()
	e, ctx := openCacheEngine(t, fc, dir)
	deletedWhileDown(t, e, ctx, fc, dir, "foo")

	_, err := e.ResetCachePassword(ctx, "foo")
	require.ErrorIs(t, err, ErrCacheNotFound)
	assert.NotContains(t, fc.calls, "reset foo", "the old keys never reach the new database")

	deletedWhileDown(t, e, ctx, fc, dir, "bar")
	fc.set(func(f *fakeCache) { f.failDel = errors.New("connection refused") }) // the retry fails: the marker stays
	list, err := e.List(ctx)
	require.NoError(t, err)
	for _, p := range list {
		if p.Name == "bar" {
			assert.False(t, p.Cache, "a pending delete is no cache")
			assert.False(t, p.CacheUnknown)
		}
	}
}

// AddCache on a name with a marker: the old user goes first, then the new.
func TestAddCache_PendingDeleteWithLeftoverUser(t *testing.T) {
	fc := newFakeCache()
	dir := t.TempDir()
	e, ctx := openCacheEngine(t, fc, dir)
	deletedWhileDown(t, e, ctx, fc, dir, "foo")
	old := fc.users["foo"]

	cc, err := e.AddCache(ctx, "foo")
	require.NoError(t, err)
	assert.Equal(t, []string{"users", "delete foo", "set foo"}, fc.calls[:3])
	assert.NotEqual(t, old, cc.Password)
	_, statErr := os.Stat(filepath.Join(dir, "foo"))
	assert.True(t, os.IsNotExist(statErr))
}

// A delete refused by Valkey (BUSY: a reply, not an outage) is retried from
// the list, at most once a minute, without waiting for a restart.
func TestPendingDelete_RetriedAfterReplyError(t *testing.T) {
	fc := newFakeCache()
	dir := t.TempDir()
	e, ctx := openCacheEngine(t, fc, dir)
	now := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	e.now = func() time.Time { return now }
	_, err := e.Create(ctx, "a", CreateOptions{Cache: true})
	require.NoError(t, err)

	// The delete itself, then its first retry at the end of the operation,
	// are refused.
	fc.set(func(f *fakeCache) {
		f.failDel = fmt.Errorf("%w: BUSY Valkey is busy running a script", ErrCacheReplied)
	})
	require.ErrorIs(t, e.Delete(ctx, "a"), ErrCacheDeletePending)
	fc.set(func(f *fakeCache) { f.failDel = nil })

	now = now.Add(30 * time.Second)
	_, err = e.List(ctx)
	require.NoError(t, err)
	assert.True(t, fc.has("a"), "not twice within a minute")

	now = now.Add(31 * time.Second)
	_, err = e.List(ctx)
	require.NoError(t, err)
	assert.False(t, fc.has("a"), "retried from the list, without a restart")
	_, statErr := os.Stat(filepath.Join(dir, "a"))
	assert.True(t, os.IsNotExist(statErr))
}

// A RemoveCache stopped part-way (timeout while deleting the keys) leaves a
// marker: the retry finishes the key cleanup, and no later cache of the same
// name inherits them.
func TestRemoveCache_PartialKeepsMarker(t *testing.T) {
	fc := newFakeCache()
	dir := t.TempDir()
	e, ctx := openCacheEngine(t, fc, dir)
	_, err := e.Create(ctx, "foo", CreateOptions{Cache: true})
	require.NoError(t, err)

	fc.set(func(f *fakeCache) {
		f.failDel = fmt.Errorf("list the keys of the cache user foo: %w", context.DeadlineExceeded)
	})
	require.ErrorIs(t, e.RemoveCache(ctx, "foo"), ErrCacheUnavailable)
	_, statErr := os.Stat(filepath.Join(dir, "foo"))
	require.NoError(t, statErr, "marker written before the delete, kept on failure")

	fc.set(func(f *fakeCache) { f.failDel = nil })
	require.NoError(t, e.RemoveCache(ctx, "foo"))
	_, statErr = os.Stat(filepath.Join(dir, "foo"))
	assert.True(t, os.IsNotExist(statErr), "cleared once the delete went through")
}

// A partial add or reset (the user set in Valkey, a follow-up step failed):
// the credentials come back with a warning, never an error, since the new
// password is the only one that works.
func TestCache_PartialReturnsCredentials(t *testing.T) {
	fc := newFakeCache()
	e, ctx := openCacheEngine(t, fc, t.TempDir())
	_, err := e.Create(ctx, "myapp", CreateOptions{})
	require.NoError(t, err)
	partial := fmt.Errorf("%w: %w: ERR Error saving ACL file", ErrCacheReplied, ErrCacheUserSet)
	fc.set(func(f *fakeCache) { f.partial = partial })

	cc, err := e.AddCache(ctx, "myapp")
	require.NoError(t, err)
	assert.Equal(t, fc.users["myapp"], cc.Password)
	assert.Contains(t, cc.Warning, "sudo basalith doctor")

	cc, err = e.ResetCachePassword(ctx, "myapp")
	require.NoError(t, err)
	assert.Equal(t, fc.users["myapp"], cc.Password, "the new password, the one that works")
	assert.Contains(t, cc.Warning, "old password")

	cr, err := e.Create(ctx, "other", CreateOptions{Cache: true})
	require.NoError(t, err)
	require.NotNil(t, cr.Cache)
	assert.Equal(t, cr.Cache.Warning, cr.Warning, "the creation shows it too")
}
