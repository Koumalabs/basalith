package explorer

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/engine"
)

func run(t *testing.T, ctx context.Context, x *Explorer, project, sql string) RunResult {
	t.Helper()
	r, err := x.Run(ctx, project, sql)
	require.NoError(t, err)
	return r
}

func TestRun_MultipleStatements(t *testing.T) {
	_, x, ctx := setup(t)
	r := run(t, ctx, x, "app", `CREATE TABLE t (id int, name text);
INSERT INTO t VALUES (1, 'a'), (2, NULL), (3, '');
SELECT id, name FROM t ORDER BY id`)
	require.Nil(t, r.Error)
	require.Len(t, r.Results, 3)
	require.Equal(t, "CREATE TABLE", r.Results[0].Command)
	require.Equal(t, "INSERT", r.Results[1].Command)
	require.EqualValues(t, 3, r.Results[1].RowsAffected)
	require.Empty(t, r.Results[1].Columns)
	sel := r.Results[2]
	require.Equal(t, "SELECT", sel.Command)
	require.Equal(t, []ResultColumn{{Name: "id", Type: "integer"}, {Name: "name", Type: "text"}}, sel.Columns)
	require.Equal(t, [][]*string{{str("1"), str("a")}, {str("2"), nil}, {str("3"), str("")}}, sel.Rows)
	require.False(t, sel.Truncated)
}

func TestRun_ErrorPositionLineColumn(t *testing.T) {
	_, x, ctx := setup(t)
	r := run(t, ctx, x, "app", "SELECT 1;\nSELECT 2;\nSELECT 'é', zz")
	require.NotNil(t, r.Error)
	require.Equal(t, "42703", r.Error.Code) // column zz unknown, after a multibyte é
	require.Equal(t, 3, r.Error.Line)
	require.Equal(t, 13, r.Error.Column)
	require.NotEmpty(t, r.Error.Message)

	r = run(t, ctx, x, "app", "SELECT 1;\nSELECT 2;\nSELECT x")
	require.Equal(t, 3, r.Error.Line)
	require.Equal(t, 8, r.Error.Column)
}

func TestRun_PartialResultsThenError(t *testing.T) {
	_, x, ctx := setup(t)
	r := run(t, ctx, x, "app", `SELECT 1 AS a; SELECT 1/0; SELECT 3`)
	require.Len(t, r.Results, 1)
	require.Equal(t, [][]*string{{str("1")}}, r.Results[0].Rows)
	require.NotNil(t, r.Error)
	require.Equal(t, "22012", r.Error.Code)
}

func TestRun_TruncatesRows(t *testing.T) {
	_, x, ctx := setup(t)
	r := run(t, ctx, x, "app", `SELECT i FROM generate_series(1, 5000) i; SELECT 1`)
	require.Nil(t, r.Error)
	require.Len(t, r.Results, 2)
	require.Len(t, r.Results[0].Rows, 1000)
	require.True(t, r.Results[0].Truncated)
	require.False(t, r.Results[1].Truncated)

	// 5 MB: 10 rows of 1 MB, six at most fit.
	r = run(t, ctx, x, "app", `SELECT repeat('x', 1000000) FROM generate_series(1, 10)`)
	require.True(t, r.Results[0].Truncated)
	require.Len(t, r.Results[0].Rows, 5)
}

func TestRun_TooLong(t *testing.T) {
	_, x, ctx := setup(t)
	_, err := x.Run(ctx, "app", "SELECT '"+strings.Repeat("x", 200*1024)+"'")
	require.ErrorIs(t, err, ErrBadQuery)
	_, err = x.Run(ctx, "app", "   ")
	require.ErrorIs(t, err, ErrBadQuery)
	_, err = x.Run(ctx, "app", "SELECT 1\x00")
	require.ErrorIs(t, err, ErrBadQuery)
}

func TestRun_CancelStopsQuery(t *testing.T) {
	_, x, ctx, s := setupStack(t)
	rctx, cancel := context.WithCancel(ctx)
	time.AfterFunc(200*time.Millisecond, cancel)
	start := time.Now()
	r, err := x.Run(rctx, "app", "SELECT pg_sleep(600)")
	require.NoError(t, err)
	require.Less(t, time.Since(start), 2*time.Second)
	require.NotNil(t, r.Error)
	require.Equal(t, "Query stopped.", r.Error.Message)

	pg, err := pgx.Connect(ctx, s.AdminDSN)
	require.NoError(t, err)
	defer pg.Close(ctx)
	var n int
	require.Eventually(t, func() bool {
		require.NoError(t, pg.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity WHERE query LIKE '%pg_sleep(600)%' AND pid <> pg_backend_pid()`).Scan(&n))
		return n == 0
	}, 5*time.Second, 100*time.Millisecond)
}

func TestRun_Timeout(t *testing.T) {
	_, x, ctx := setup(t)
	x.editorTimeout = time.Second
	start := time.Now()
	r := run(t, ctx, x, "app", "SELECT pg_sleep(600)")
	require.Less(t, time.Since(start), 5*time.Second)
	require.NotNil(t, r.Error)
	require.Equal(t, "57014", r.Error.Code)
	require.Equal(t, "The query ran over 1 s and was stopped. Add a LIMIT or an index.", r.Error.Message)
}

func TestRun_DefaultTimeoutIs30s(t *testing.T) {
	_, x, ctx := setup(t)
	r := run(t, ctx, x, "app", "SELECT current_setting('statement_timeout')")
	require.Equal(t, "30s", *r.Results[0].Rows[0][0])
}

func TestRun_AsProjectRole(t *testing.T) {
	_, x, ctx := setup(t)
	r := run(t, ctx, x, "app", `CREATE TABLE t (id int); SELECT tableowner FROM pg_tables WHERE tablename = 't'; SELECT current_user`)
	require.Nil(t, r.Error)
	require.Equal(t, "app", *r.Results[1].Rows[0][0])
	require.Equal(t, "app", *r.Results[2].Rows[0][0])

	r = run(t, ctx, x, "app", `SELECT * FROM pg_authid`)
	require.NotNil(t, r.Error)
	require.Equal(t, "42501", r.Error.Code)
}

// The text runs under the project's search_path, not under the catalog's.
func TestRun_UsesProjectSearchPath(t *testing.T) {
	e, x, ctx := setup(t)
	exec(t, ctx, e, `CREATE SCHEMA mine`, `ALTER DATABASE app SET search_path = mine, public`)
	r := run(t, ctx, x, "app", `CREATE TABLE t (id int); SELECT schemaname FROM pg_tables WHERE tablename = 't'; SHOW search_path`)
	require.Nil(t, r.Error)
	require.Equal(t, "mine", *r.Results[1].Rows[0][0])
}

func TestRun_ColumnTypes(t *testing.T) {
	_, x, ctx := setup(t)
	r := run(t, ctx, x, "app", `CREATE TYPE mood AS ENUM ('ok'); SELECT 'ok'::mood AS m, 1.5::numeric(5,2) AS n, now() AS ts`)
	require.Nil(t, r.Error)
	cols := r.Results[1].Columns
	require.Equal(t, "mood", cols[0].Type)
	require.Equal(t, "numeric", cols[1].Type)
	require.Equal(t, "timestamp with time zone", cols[2].Type)
}

// Two projects: the administrator's text does not leave its project.
func TestRun_CannotReachAnotherProject(t *testing.T) {
	e, x, ctx, s := setupStack(t)
	_, err := e.Create(ctx, "a", engine.CreateOptions{})
	require.NoError(t, err)
	_, err = e.Create(ctx, "b", engine.CreateOptions{})
	require.NoError(t, err)

	pg, err := pgx.Connect(ctx, s.AdminDSN)
	require.NoError(t, err)
	defer pg.Close(ctx)
	state := func() (pw *string, dbs int) {
		require.NoError(t, pg.QueryRow(ctx, `SELECT (SELECT rolpassword FROM pg_authid WHERE rolname = 'b'), (SELECT count(*) FROM pg_database WHERE datname = 'b')`).Scan(&pw, &dbs))
		return
	}
	pw0, dbs0 := state()
	require.Equal(t, 1, dbs0)

	for _, sql := range []string{
		`RESET ROLE; SET ROLE b; ALTER ROLE b PASSWORD 'x'`,
		`RESET ROLE; SET ROLE b; DROP DATABASE b`,
		`RESET ROLE; ALTER ROLE b PASSWORD 'x'`,
		`RESET ROLE; DROP DATABASE b`,
		`SET ROLE b; ALTER ROLE b PASSWORD 'x'`,
	} {
		r := run(t, ctx, x, "a", sql)
		require.NotNil(t, r.Error, sql)
		require.NotEmpty(t, r.Error.Code, sql)
		pw, dbs := state()
		require.Equal(t, pw0, pw, sql)
		require.Equal(t, dbs0, dbs, sql)
	}

	// RESET ROLE brings back the connection role, never a stronger role.
	r := run(t, ctx, x, "a", `RESET ROLE; SELECT current_user`)
	require.Nil(t, r.Error)
	require.Equal(t, "basalith_x_a", *r.Results[1].Rows[0][0])

	// Nothing passes from one Run to the next.
	r = run(t, ctx, x, "a", `SELECT current_user, current_setting('statement_timeout')`)
	require.Equal(t, "a", *r.Results[0].Rows[0][0])
	require.Equal(t, "30s", *r.Results[0].Rows[0][1])
}

func TestRun_NothingLeaksBetweenRuns(t *testing.T) {
	_, x, ctx := setup(t)
	r := run(t, ctx, x, "app", `RESET ROLE; SET search_path = pg_temp; SET statement_timeout = 0; SET my.leak = 'x'`)
	require.Nil(t, r.Error)
	r = run(t, ctx, x, "app", `SELECT current_user, current_setting('search_path'), current_setting('statement_timeout'), coalesce(current_setting('my.leak', true), '') = ''`)
	require.Nil(t, r.Error)
	row := r.Results[0].Rows[0]
	require.Equal(t, "app", *row[0])
	require.NotEqual(t, "pg_temp", *row[1])
	require.Equal(t, "30s", *row[2])
	require.Equal(t, "t", *row[3])
}

// The timeout bounds the whole call, not each statement.
func TestRun_DeadlineBoundsWholeBatch(t *testing.T) {
	_, x, ctx := setup(t)
	x.editorTimeout = time.Second
	start := time.Now()
	r := run(t, ctx, x, "app", strings.Repeat("SELECT pg_sleep(0.8);", 5))
	require.Less(t, time.Since(start), 3*time.Second)
	require.NotNil(t, r.Error)
	require.Contains(t, r.Error.Message, "ran over 1 s")

	// The text lifts statement_timeout: the editor's timeout holds anyway.
	start = time.Now()
	r = run(t, ctx, x, "app", "SET statement_timeout = 0; SELECT pg_sleep(6)")
	require.Less(t, time.Since(start), 3*time.Second)
	require.NotNil(t, r.Error)
	require.Contains(t, r.Error.Message, "ran over 1 s")
}

// A statement_timeout set by the text does not pretend to be the 30 s one.
func TestRun_OwnStatementTimeoutMessage(t *testing.T) {
	_, x, ctx := setup(t)
	r := run(t, ctx, x, "app", "SET statement_timeout = 200; SELECT pg_sleep(5)")
	require.NotNil(t, r.Error)
	require.Equal(t, "57014", r.Error.Code)
	require.NotContains(t, r.Error.Message, "30 s")
	require.NotEqual(t, "Query stopped.", r.Error.Message)
}

// A DO that swallows the cancellation is stopped by force.
func TestRun_SwallowedCancelIsTerminated(t *testing.T) {
	_, x, ctx, s := setupStack(t)
	x.editorTimeout = time.Second
	x.cancelGrace = time.Second
	start := time.Now()
	r := run(t, ctx, x, "app", `DO $$ /* swallow_marker */ BEGIN LOOP BEGIN PERFORM pg_sleep(0.1);
EXCEPTION WHEN query_canceled THEN NULL; END; END LOOP; END $$`)
	require.Less(t, time.Since(start), 4*time.Second) // delay + grace + 2 s
	require.NotNil(t, r.Error)
	require.Contains(t, r.Error.Message, "ran over 1 s")

	pg, err := pgx.Connect(ctx, s.AdminDSN)
	require.NoError(t, err)
	defer pg.Close(ctx)
	var n int
	require.Eventually(t, func() bool {
		require.NoError(t, pg.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity WHERE query LIKE '%swallow_marker%' AND pid <> pg_backend_pid()`).Scan(&n))
		return n == 0
	}, 3*time.Second, 100*time.Millisecond)
}

func TestRun_CancelledOnEntry(t *testing.T) {
	_, x, ctx := setup(t)
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	r, err := x.Run(cctx, "app", "SELECT 1")
	require.NoError(t, err)
	require.NotNil(t, r.Error)
	require.Equal(t, "Query stopped.", r.Error.Message)
	require.Empty(t, r.Results)
}

func TestRun_TotalCaps(t *testing.T) {
	_, x, ctx := setup(t)
	// 100 results at most.
	r := run(t, ctx, x, "app", strings.Repeat("SELECT 1;", 150))
	require.Nil(t, r.Error)
	require.Len(t, r.Results, 100)
	require.True(t, r.Truncated)

	// 10 MB in all: three results of 4 MB, the third is cut.
	r = run(t, ctx, x, "app", strings.Repeat("SELECT repeat('x', 1000000) FROM generate_series(1, 4);", 4))
	require.Nil(t, r.Error)
	total := 0
	for _, res := range r.Results {
		total += len(res.Rows) * (1000000 + cellOverhead)
	}
	require.LessOrEqual(t, total, 10<<20)
	require.True(t, r.Truncated)
	require.True(t, r.Results[len(r.Results)-1].Truncated)

	r = run(t, ctx, x, "app", "SELECT 1")
	require.False(t, r.Truncated)
}

func TestRun_PositionCRLFAndAstral(t *testing.T) {
	_, x, ctx := setup(t)
	r := run(t, ctx, x, "app", "SELECT 1;\r\nSELECT 2;\r\nSELECT zz")
	require.NotNil(t, r.Error)
	require.Equal(t, 3, r.Error.Line)
	require.Equal(t, 8, r.Error.Column)

	// An emoticon counts as one character (code point), not 4 bytes or 2 UTF-16.
	r = run(t, ctx, x, "app", "SELECT '😀', zz")
	require.NotNil(t, r.Error)
	require.Equal(t, 1, r.Error.Line)
	require.Equal(t, 13, r.Error.Column)
}

// The text changes the explorer role's password: the next call works.
func TestRun_SelfInflictedPasswordChange(t *testing.T) {
	_, x, ctx := setup(t)
	r := run(t, ctx, x, "app", `RESET ROLE; ALTER ROLE basalith_x_app PASSWORD 'x'`)
	require.Nil(t, r.Error)
	r = run(t, ctx, x, "app", `SELECT current_user`)
	require.Nil(t, r.Error)
	require.Equal(t, "app", *r.Results[0].Rows[0][0])
}

// A CREATE TABLE passed through the SQL editor is visible at the next List: the
// table count cached by the engine is invalidated.
func TestProjects_CacheInvalidatedByDDL(t *testing.T) {
	e, x, ctx := setup(t)
	list, err := e.List(ctx)
	require.NoError(t, err)
	require.Len(t, list, 1)
	require.Zero(t, list[0].Tables)

	r, err := x.Run(ctx, "app", "CREATE TABLE brand_new (id int)")
	require.NoError(t, err)
	require.Nil(t, r.Error)

	list, err = e.List(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, list[0].Tables)
}
