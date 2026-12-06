package engine

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"
)

// seedTable creates t(v) in database db (as superuser) with the given rows.
func (te *testEngine) seedTable(t *testing.T, ctx context.Context, db string, rows ...int) {
	t.Helper()
	c, err := te.connectDB(ctx, db)
	require.NoError(t, err)
	defer c.Close(ctx)
	_, err = c.Exec(ctx, `CREATE TABLE IF NOT EXISTS public.t (v int)`)
	require.NoError(t, err)
	// Like pg_restore --no-owner --role: the table belongs to the project's role.
	role := strings.TrimSuffix(db, tmpSuffix)
	_, err = c.Exec(ctx, `ALTER TABLE public.t OWNER TO `+pgx.Identifier{role}.Sanitize())
	require.NoError(t, err)
	for _, v := range rows {
		_, err = c.Exec(ctx, `INSERT INTO public.t VALUES ($1)`, v)
		require.NoError(t, err)
	}
}

// replace is Replace without the account summary (these tests have none).
func (te *testEngine) replace(ctx context.Context, name string, restore func(ctx context.Context, tmpDB string) error) error {
	_, err := te.Replace(ctx, name, restore)
	return err
}

func (te *testEngine) rows(t *testing.T, ctx context.Context, db string) []int {
	t.Helper()
	c, err := te.connectDB(ctx, db)
	require.NoError(t, err)
	defer c.Close(ctx)
	r, err := c.Query(ctx, `SELECT v FROM public.t ORDER BY v`)
	require.NoError(t, err)
	got, err := pgx.CollectRows(r, pgx.RowTo[int])
	require.NoError(t, err)
	return got
}

func (te *testEngine) dbExists(t *testing.T, ctx context.Context, db string) bool {
	t.Helper()
	_, n := roleAndDBCount(t, ctx, te.admin, db)
	return n == 1
}

func TestReplace_SwapsDataAndKeepsPassword(t *testing.T) {
	e, ctx := openEngine(t, nil)
	cr, err := e.Create(ctx, "rep1", CreateOptions{})
	require.NoError(t, err)
	e.seedTable(t, ctx, "rep1", 1, 2)

	var seenTmp string
	err = e.replace(ctx, "rep1", func(ctx context.Context, tmp string) error {
		seenTmp = tmp
		e.seedTable(t, ctx, tmp, 7)
		return nil
	})
	require.NoError(t, err)
	require.Equal(t, "rep1_rtmp", seenTmp)

	require.Equal(t, []int{7}, e.rows(t, ctx, "rep1"))
	require.False(t, e.dbExists(t, ctx, "rep1_rtmp"))
	require.False(t, e.dbExists(t, ctx, "rep1_rold"))

	// Same password, through the pooler.
	db := connect(t, ctx, cr.DatabaseURL)
	var n int
	require.NoError(t, db.QueryRow(ctx, `SELECT count(*) FROM t`).Scan(&n))
	require.Equal(t, 1, n)

	// Marker, owner, PUBLIC closed, extension: as after Create.
	var comment, owner string
	var publicConnect, hasExt bool
	require.NoError(t, e.admin.QueryRow(ctx, `
SELECT shobj_description(d.oid, 'pg_database'), pg_get_userbyid(d.datdba),
       has_database_privilege('public', d.oid, 'CONNECT')
FROM pg_database d WHERE datname = 'rep1'`).Scan(&comment, &owner, &publicConnect))
	require.Equal(t, "basalith:project", comment)
	require.Equal(t, "rep1", owner)
	require.False(t, publicConnect)
	require.NoError(t, db.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM pg_extension WHERE extname = 'pg_stat_statements')`).Scan(&hasExt))
	require.True(t, hasExt)

	// The temporary databases are never projects.
	infos, err := e.List(ctx)
	require.NoError(t, err)
	require.Len(t, infos, 1)
	require.Equal(t, "rep1", infos[0].Name)
}

// Without an explorer role (bootstrap could not create it), the
// restore still happens; the GRANT failure is logged.
func TestReplace_WithoutExplorerRoleStillRestores(t *testing.T) {
	e, ctx := openEngine(t, nil)
	var logs strings.Builder
	e.log = slog.New(slog.NewTextHandler(&logs, nil))
	_, err := e.Create(ctx, "rep9", CreateOptions{})
	require.NoError(t, err)
	e.seedTable(t, ctx, "rep9", 1)
	for _, q := range []string{`DROP OWNED BY basalith_x_rep9`, `DROP ROLE basalith_x_rep9`} {
		_, err := e.admin.Exec(ctx, q)
		require.NoError(t, err, q)
	}

	err = e.replace(ctx, "rep9", func(ctx context.Context, tmp string) error {
		e.seedTable(t, ctx, tmp, 5)
		return nil
	})
	require.NoError(t, err)
	require.Equal(t, []int{5}, e.rows(t, ctx, "rep9"))
	require.Contains(t, logs.String(), "basalith_x_rep9")
	require.Contains(t, logs.String(), "project=rep9")
	require.NotContains(t, logs.String(), e.stack.ExplorerPassword)
}

func TestReplace_RestoreFailureKeepsProject(t *testing.T) {
	e, ctx := openEngine(t, nil)
	cr, err := e.Create(ctx, "rep2", CreateOptions{})
	require.NoError(t, err)
	e.seedTable(t, ctx, "rep2", 1, 2)

	boom := errors.New("pg_restore failed")
	err = e.replace(ctx, "rep2", func(ctx context.Context, tmp string) error {
		e.seedTable(t, ctx, tmp, 99)
		return boom
	})
	require.ErrorIs(t, err, boom)
	require.Equal(t, []int{1, 2}, e.rows(t, ctx, "rep2"))
	require.False(t, e.dbExists(t, ctx, "rep2_rtmp"))
	require.False(t, e.dbExists(t, ctx, "rep2_rold"))
	connect(t, ctx, cr.DatabaseURL) // the password still works
}

func TestReplace_RefusesNonProject(t *testing.T) {
	e, ctx := openEngine(t, nil)
	_, err := e.admin.Exec(ctx, `CREATE DATABASE stranger`)
	require.NoError(t, err)
	called := false
	fn := func(context.Context, string) error { called = true; return nil }

	require.ErrorIs(t, e.replace(ctx, "stranger", fn), ErrNotAProject)
	require.ErrorIs(t, e.replace(ctx, "postgres", fn), ErrNotAProject)
	require.ErrorIs(t, e.replace(ctx, "absent", fn), ErrProjectNotFound)
	require.ErrorIs(t, e.replace(ctx, "Not Valid", fn), ErrInvalidName)
	require.False(t, called)
}

func TestReplace_RefusesLeftoverDatabases(t *testing.T) {
	for _, suffix := range []string{"_rtmp", "_rold"} {
		t.Run(suffix, func(t *testing.T) {
			e, ctx := openEngine(t, nil)
			_, err := e.Create(ctx, "rep3", CreateOptions{})
			require.NoError(t, err)
			e.seedTable(t, ctx, "rep3", 1)
			_, err = e.admin.Exec(ctx, `CREATE DATABASE rep3`+suffix)
			require.NoError(t, err)

			called := false
			err = e.replace(ctx, "rep3", func(context.Context, string) error { called = true; return nil })
			require.ErrorIs(t, err, ErrRestoreLeftover)
			require.Contains(t, err.Error(), "DROP DATABASE rep3"+suffix)
			require.False(t, called)
			require.Equal(t, []int{1}, e.rows(t, ctx, "rep3"))
			require.True(t, e.dbExists(t, ctx, "rep3"+suffix), "the leftover database is not dropped")

			// Neither List nor the other functions take it for a project.
			infos, err := e.List(ctx)
			require.NoError(t, err)
			require.Len(t, infos, 1)
			require.ErrorIs(t, e.Delete(ctx, "rep3"+suffix), ErrNotAProject)
			_, err = e.ResetPassword(ctx, "rep3"+suffix)
			require.ErrorIs(t, err, ErrNotAProject)
			require.ErrorIs(t, e.replace(ctx, "rep3"+suffix, func(context.Context, string) error { return nil }), ErrNotAProject)
		})
	}
}

// A project named <name>_rtmp is not a leftover: we never advise
// dropping it.
func TestReplace_RefusesWhenTmpNameIsAProject(t *testing.T) {
	e, ctx := openEngine(t, nil)
	_, err := e.Create(ctx, "rep4", CreateOptions{})
	require.NoError(t, err)
	_, err = e.Create(ctx, "rep4_rtmp", CreateOptions{})
	require.NoError(t, err)

	err = e.replace(ctx, "rep4", func(context.Context, string) error { return nil })
	require.Error(t, err)
	require.NotContains(t, err.Error(), "DROP DATABASE")
	require.Contains(t, err.Error(), "project")
	require.True(t, e.dbExists(t, ctx, "rep4_rtmp"))
}

func TestReplace_SwapFailureRollsBack(t *testing.T) {
	for _, failAt := range []string{stepSwapOld, stepSwapNew, stepSwapMark, stepSwapCommit} {
		t.Run(failAt, func(t *testing.T) {
			e, ctx := openEngine(t, nil)
			cr, err := e.Create(ctx, "rep5", CreateOptions{})
			require.NoError(t, err)
			e.seedTable(t, ctx, "rep5", 1, 2)
			e.swapHook = func(step string) error {
				if step == failAt {
					return errors.New("simulated failure")
				}
				return nil
			}

			err = e.replace(ctx, "rep5", func(ctx context.Context, tmp string) error {
				e.seedTable(t, ctx, tmp, 99)
				return nil
			})
			require.ErrorContains(t, err, "simulated failure")
			require.ErrorIs(t, err, ErrUntouched)
			require.Equal(t, []int{1, 2}, e.rows(t, ctx, "rep5"))
			require.False(t, e.dbExists(t, ctx, "rep5_rtmp"))
			require.False(t, e.dbExists(t, ctx, "rep5_rold"))
			connect(t, ctx, cr.DatabaseURL)

			// Still a project, still replaceable.
			infos, err := e.List(ctx)
			require.NoError(t, err)
			require.Len(t, infos, 1)
			e.swapHook = nil
			require.NoError(t, e.replace(ctx, "rep5", func(context.Context, string) error { return nil }))
		})
	}
}

func TestReplace_CutsOpenConnectionsAndKillsPooler(t *testing.T) {
	e, ctx := openEngine(t, nil)
	rp := &recordingPooler{Pooler: e.pooler}
	e.pooler = rp
	cr, err := e.Create(ctx, "rep6", CreateOptions{})
	require.NoError(t, err)
	e.seedTable(t, ctx, "rep6", 1)
	open := connect(t, ctx, cr.DatabaseURL) // pooled session opened before the replacement
	var one int
	require.NoError(t, open.QueryRow(ctx, `SELECT 1`).Scan(&one))
	rp.calls = nil

	require.NoError(t, e.replace(ctx, "rep6", func(ctx context.Context, tmp string) error {
		e.seedTable(t, ctx, tmp, 5)
		return nil
	}))
	require.Equal(t, []string{"kill:rep6", "kill:rep6_migrate", "resume:rep6", "resume:rep6_migrate"}, rp.calls)
	// The old session is cut.
	require.Error(t, open.QueryRow(ctx, `SELECT 1`).Scan(&one), "the open session must be cut")
	requireNotPaused(t, ctx, e.stack, "rep6", "rep6_migrate")
	// A new connection works right away and sees the new data.
	db := connect(t, ctx, cr.DatabaseURL)
	var v int
	require.NoError(t, db.QueryRow(ctx, `SELECT v FROM t`).Scan(&v))
	require.Equal(t, 5, v)
}

// No window: during the swap (before the COMMIT), the other sessions
// still see the original project, marked, and no _rold copy.
func TestReplace_SwapIsAtomicForOtherSessions(t *testing.T) {
	e, ctx := openEngine(t, nil)
	_, err := e.Create(ctx, "rep7", CreateOptions{})
	require.NoError(t, err)
	e.seedTable(t, ctx, "rep7", 1)
	checked := false
	e.swapHook = func(step string) error {
		if step != stepSwapCommit {
			return nil
		}
		checked = true
		var marked bool
		var old int
		require.NoError(t, e.admin.QueryRow(ctx, `SELECT
  EXISTS (SELECT 1 FROM pg_database WHERE datname = 'rep7' AND shobj_description(oid, 'pg_database') = 'basalith:project'),
  (SELECT count(*) FROM pg_database WHERE datname = 'rep7_rold')`).Scan(&marked, &old))
		require.True(t, marked, "rep7 stays a marked project until the COMMIT")
		require.Zero(t, old)
		return nil
	}
	require.NoError(t, e.replace(ctx, "rep7", func(context.Context, string) error { return nil }))
	require.True(t, checked)
}

// breakProject puts the project in the state of a hard stop during the swap.
func (te *testEngine) exec(t *testing.T, ctx context.Context, sql string) {
	t.Helper()
	_, err := te.admin.Exec(ctx, sql)
	require.NoError(t, err, sql)
}

func (te *testEngine) disconnect(t *testing.T, ctx context.Context, db string) {
	t.Helper()
	te.exec(t, ctx, `SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = '`+db+`'`)
	time.Sleep(300 * time.Millisecond)
}

func TestReplace_DetectsInterruptedSwap(t *testing.T) {
	type stop struct {
		name  string
		setup func(t *testing.T, e *testEngine, ctx context.Context)
		want  []string // pieces of the message
	}
	rename := func(e *testEngine, ctx context.Context, t *testing.T, from, to string) {
		e.disconnect(t, ctx, from)
		e.exec(t, ctx, `ALTER DATABASE `+from+` RENAME TO `+to)
	}
	stops := []stop{
		{"after the first rename (marker still on the old copy)", func(t *testing.T, e *testEngine, ctx context.Context) {
			rename(e, ctx, t, "rep8", "rep8_rold")
		}, []string{"rep8 is missing", `ALTER DATABASE rep8_rold RENAME TO rep8`, `COMMENT ON DATABASE rep8 IS 'basalith:project'`}},
		{"after the marker is removed", func(t *testing.T, e *testEngine, ctx context.Context) {
			rename(e, ctx, t, "rep8", "rep8_rold")
			e.exec(t, ctx, `COMMENT ON DATABASE rep8_rold IS NULL`)
		}, []string{"rep8 is missing", `ALTER DATABASE rep8_rold RENAME TO rep8`}},
		{"restored database alone", func(t *testing.T, e *testEngine, ctx context.Context) {
			rename(e, ctx, t, "rep8", "rep8_rold")
			e.exec(t, ctx, `COMMENT ON DATABASE rep8_rold IS NULL`)
			e.exec(t, ctx, `CREATE DATABASE rep8_rtmp`)
			e.exec(t, ctx, `DROP DATABASE rep8_rold`)
		}, []string{"rep8 is missing", `ALTER DATABASE rep8_rtmp RENAME TO rep8`}},
		{"after the second rename (restored database without a marker)", func(t *testing.T, e *testEngine, ctx context.Context) {
			rename(e, ctx, t, "rep8", "rep8_rold")
			e.exec(t, ctx, `COMMENT ON DATABASE rep8_rold IS NULL`)
			e.exec(t, ctx, `CREATE DATABASE rep8`)
		}, []string{"rep8 exists but is not marked", `COMMENT ON DATABASE rep8 IS 'basalith:project'`,
			`ALTER DATABASE rep8 RENAME TO rep8_rtmp`, `ALTER DATABASE rep8_rold RENAME TO rep8`}},
	}
	for _, s := range stops {
		t.Run(s.name, func(t *testing.T) {
			e, ctx := openEngine(t, nil)
			rp := &recordingPooler{Pooler: e.pooler}
			e.pooler = rp
			cr, err := e.Create(ctx, "rep8", CreateOptions{})
			require.NoError(t, err)
			require.NoError(t, ping(ctx, cr.DatabaseURL)) // PgBouncer knows rep8
			e.seedTable(t, ctx, "rep8", 1)
			require.NoError(t, e.pooler.KillDatabase(ctx, "rep8")) // KILL without RESUME: the hard stop
			s.setup(t, e, ctx)

			called := false
			err = e.replace(ctx, "rep8", func(context.Context, string) error { called = true; return nil })
			require.ErrorIs(t, err, ErrSwapInterrupted)
			require.NotErrorIs(t, err, ErrNotAProject)
			for _, w := range s.want {
				require.Contains(t, err.Error(), w)
			}
			require.Contains(t, err.Error(), "RESUME rep8")
			require.False(t, called)
			require.Contains(t, rp.calls, "resume:rep8", "PgBouncer is resumed on a best-effort basis")
			requireNotPaused(t, ctx, e.stack, "rep8")
		})
	}
}

// The displayed commands do put the project back in shape.
func TestReplace_InterruptedSwapRecoveryCommandsWork(t *testing.T) {
	e, ctx := openEngine(t, nil)
	_, err := e.Create(ctx, "rep9", CreateOptions{})
	require.NoError(t, err)
	e.seedTable(t, ctx, "rep9", 1, 2)
	e.disconnect(t, ctx, "rep9")
	e.exec(t, ctx, `ALTER DATABASE rep9 RENAME TO rep9_rold`)
	e.exec(t, ctx, `COMMENT ON DATABASE rep9_rold IS NULL`)

	require.ErrorIs(t, e.replace(ctx, "rep9", func(context.Context, string) error { return nil }), ErrSwapInterrupted)
	e.exec(t, ctx, `ALTER DATABASE rep9_rold RENAME TO rep9`)
	e.exec(t, ctx, `COMMENT ON DATABASE rep9 IS 'basalith:project'`)
	require.Equal(t, []int{1, 2}, e.rows(t, ctx, "rep9"))
	require.NoError(t, e.replace(ctx, "rep9", func(ctx context.Context, tmp string) error {
		e.seedTable(t, ctx, tmp, 3)
		return nil
	}))
	require.Equal(t, []int{3}, e.rows(t, ctx, "rep9"))
}

// A rename blocked by a session that opens between its termination and
// the ALTER (55006) is retried.
func TestReplace_RetriesWhenDatabaseInUse(t *testing.T) {
	e, ctx := openEngine(t, nil)
	_, err := e.Create(ctx, "rep10", CreateOptions{})
	require.NoError(t, err)
	e.seedTable(t, ctx, "rep10", 1)
	attempts := 0
	e.beforeRename = func(i int) {
		attempts = i + 1
		if i == 0 {
			c, err := e.connectDB(ctx, "rep10") // session that appeared after the termination
			require.NoError(t, err)
			t.Cleanup(func() { _ = c.Close(context.Background()) })
		}
	}
	require.NoError(t, e.replace(ctx, "rep10", func(ctx context.Context, tmp string) error {
		e.seedTable(t, ctx, tmp, 9)
		return nil
	}))
	require.Equal(t, 2, attempts)
	require.Equal(t, []int{9}, e.rows(t, ctx, "rep10"))
}

func TestReplace_RenameExhaustsRetries(t *testing.T) {
	renameRetries, renameWait = 3, time.Millisecond
	t.Cleanup(func() { renameRetries, renameWait = 10, 200*time.Millisecond })
	e, ctx := openEngine(t, nil)
	cr, err := e.Create(ctx, "rep11", CreateOptions{})
	require.NoError(t, err)
	e.seedTable(t, ctx, "rep11", 1)
	attempts := 0
	e.beforeRename = func(i int) {
		attempts++
		c, err := e.connectDB(ctx, "rep11")
		require.NoError(t, err)
		t.Cleanup(func() { _ = c.Close(context.Background()) })
	}
	err = e.replace(ctx, "rep11", func(context.Context, string) error { return nil })
	require.ErrorIs(t, err, ErrUntouched)
	require.ErrorContains(t, err, "3 attempts")
	require.Equal(t, 3, attempts)
	e.beforeRename = nil
	require.Equal(t, []int{1}, e.rows(t, ctx, "rep11"))
	require.False(t, e.dbExists(t, ctx, "rep11_rtmp"))
	require.False(t, e.dbExists(t, ctx, "rep11_rold"))
	connect(t, ctx, cr.DatabaseURL)
}

// Lock connection cut during the swap: the server rolls back the
// transaction, <name> keeps the old database and the temporary copy is removed.
func TestReplace_ConnectionLostBeforeCommitRollsBack(t *testing.T) {
	e, ctx := openEngine(t, nil)
	_, err := e.Create(ctx, "rep12", CreateOptions{})
	require.NoError(t, err)
	e.seedTable(t, ctx, "rep12", 1, 2)
	e.swapHook = func(step string) error {
		if step == stepSwapCommit {
			e.exec(t, ctx, `SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE state = 'idle in transaction'`)
		}
		return nil
	}
	err = e.replace(ctx, "rep12", func(ctx context.Context, tmp string) error {
		e.seedTable(t, ctx, tmp, 99)
		return nil
	})
	// The COMMIT failed client-side: we do not know whether the server received it, so
	// the message claims nothing (neither ErrUntouched nor ErrSwapIncomplete) and nothing
	// is dropped.
	require.Error(t, err)
	require.NotErrorIs(t, err, ErrUntouched)
	require.NotErrorIs(t, err, ErrSwapIncomplete)
	require.NotContains(t, err.Error(), "was not modified")
	require.Contains(t, err.Error(), `\l`)
	// The CLI then shows \l and doctor, not its generic message (M3).
	require.ErrorIs(t, err, ErrStateUnknown)
	e.swapHook = nil
	require.Equal(t, []int{1, 2}, e.rows(t, ctx, "rep12"))
	require.True(t, e.dbExists(t, ctx, "rep12_rtmp"), "the restore is kept")
	require.False(t, e.dbExists(t, ctx, "rep12_rold"))
}

// COMMIT went through but a failure is reported afterwards: the database is replaced, and
// the old copy is dropped.
func TestReplace_CommitLandedReplyLost(t *testing.T) {
	e, ctx := openEngine(t, nil)
	_, err := e.Create(ctx, "rep16", CreateOptions{})
	require.NoError(t, err)
	e.seedTable(t, ctx, "rep16", 1)
	e.swapHook = func(step string) error {
		if step == stepSwapAfterCommit {
			return errors.New("reply lost")
		}
		return nil
	}
	require.NoError(t, e.replace(ctx, "rep16", func(ctx context.Context, tmp string) error {
		e.seedTable(t, ctx, tmp, 4)
		return nil
	}))
	require.Equal(t, []int{4}, e.rows(t, ctx, "rep16"))
	require.False(t, e.dbExists(t, ctx, "rep16_rold"), "dropped because the swap went through")
	require.False(t, e.dbExists(t, ctx, "rep16_rtmp"))
}

func TestSwapState_CommittedAndRolledBack(t *testing.T) {
	marked := dbState{exists: true, marked: true, hasRole: true}
	here := dbState{exists: true}
	for _, c := range []struct {
		name                string
		s                   swapState
		committed, rolledBk bool
	}{
		{"before the swap", swapState{base: marked, tmp: here}, false, true},
		{"after the COMMIT", swapState{base: marked, old: here}, true, false},
		{"database without a marker", swapState{base: dbState{exists: true}, old: here}, false, false},
		{"database missing", swapState{old: here}, false, false},
		{"both copies", swapState{base: marked, tmp: here, old: here}, false, false},
		{"no copy", swapState{base: marked}, false, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			require.Equal(t, c.committed, c.s.committed())
			require.Equal(t, c.rolledBk, c.s.rolledBack())
		})
	}
}

// Without a role <name>, this is not an interrupted Basalith project: no repair
// command, no marker proposed.
func TestReplace_LeftoverWithoutRoleIsNotTreatedAsInterrupted(t *testing.T) {
	e, ctx := openEngine(t, nil)
	e.exec(t, ctx, `CREATE DATABASE stranger_rold`)
	err := e.replace(ctx, "stranger", func(context.Context, string) error { return nil })
	require.ErrorIs(t, err, ErrRestoreLeftover)
	require.NotErrorIs(t, err, ErrSwapInterrupted)
	require.NotContains(t, err.Error(), "COMMENT ON DATABASE")
	require.NotContains(t, err.Error(), "ALTER DATABASE")
	require.True(t, e.dbExists(t, ctx, "stranger_rold"))
}

func TestInterruptedText_IncompleteWithoutReadHasNoRepairCommands(t *testing.T) {
	err := incompleteError("app", swapState{}, errors.New("connection refused"), errors.New("boom"))
	require.ErrorIs(t, err, ErrSwapIncomplete)
	require.ErrorIs(t, err, ErrStateUnknown)
	require.NotContains(t, err.Error(), "above")
	require.NotContains(t, err.Error(), "ALTER DATABASE")
	require.Contains(t, err.Error(), `\l`)
}

// Unexpected state after a failure: nothing is dropped, PgBouncer is resumed,
// and the message gives the commands.
func TestReplace_UnexpectedStateGivesSwapIncomplete(t *testing.T) {
	e, ctx := openEngine(t, nil)
	rp := &recordingPooler{Pooler: e.pooler}
	e.pooler = rp
	cr, err := e.Create(ctx, "rep13", CreateOptions{})
	require.NoError(t, err)
	require.NoError(t, ping(ctx, cr.DatabaseURL))
	e.seedTable(t, ctx, "rep13", 1)
	e.swapHook = func(step string) error {
		if step == stepSwapCommit {
			e.exec(t, ctx, `SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE state = 'idle in transaction'`)
			time.Sleep(300 * time.Millisecond)
			// Someone renames the database by hand in the meantime.
			e.exec(t, ctx, `ALTER DATABASE rep13 RENAME TO rep13_rold`)
		}
		return nil
	}
	err = e.replace(ctx, "rep13", func(ctx context.Context, tmp string) error {
		e.seedTable(t, ctx, tmp, 7)
		return nil
	})
	require.ErrorIs(t, err, ErrSwapIncomplete)
	require.Contains(t, err.Error(), "ALTER DATABASE rep13_rold RENAME TO rep13")
	require.Contains(t, err.Error(), "RESUME rep13")
	require.Contains(t, rp.calls, "resume:rep13")
	require.True(t, e.dbExists(t, ctx, "rep13_rold"), "nothing is dropped")
	require.True(t, e.dbExists(t, ctx, "rep13_rtmp"), "nothing is dropped")
	requireNotPaused(t, ctx, e.stack, "rep13")
}

func TestReplace_PoolerStillPausedAfterSwap(t *testing.T) {
	e, ctx := openEngine(t, nil)
	rp := &recordingPooler{Pooler: e.pooler, failResume: errors.New("console unreachable")}
	e.pooler = rp
	_, err := e.Create(ctx, "rep14", CreateOptions{})
	require.NoError(t, err)
	e.seedTable(t, ctx, "rep14", 1)
	err = e.replace(ctx, "rep14", func(ctx context.Context, tmp string) error {
		e.seedTable(t, ctx, tmp, 8)
		return nil
	})
	require.ErrorIs(t, err, ErrPoolerPaused)
	require.NotErrorIs(t, err, ErrUntouched)
	require.Equal(t, []int{8}, e.rows(t, ctx, "rep14"), "the database is replaced")
	require.False(t, e.dbExists(t, ctx, "rep14_rold"), "the old copy is dropped all the same")
}

func TestReplace_OldCopyNotDropped(t *testing.T) {
	e, ctx := openEngine(t, nil)
	_, err := e.Create(ctx, "rep15", CreateOptions{})
	require.NoError(t, err)
	e.seedTable(t, ctx, "rep15", 1)
	e.swapHook = func(step string) error {
		if step == stepSwapDrop {
			return errors.New("disk failure")
		}
		return nil
	}
	err = e.replace(ctx, "rep15", func(ctx context.Context, tmp string) error {
		e.seedTable(t, ctx, tmp, 8)
		return nil
	})
	require.ErrorIs(t, err, ErrOldCopyLeft)
	require.Contains(t, err.Error(), "rep15_rold")
	require.Contains(t, err.Error(), "DROP DATABASE rep15_rold")
	require.Equal(t, []int{8}, e.rows(t, ctx, "rep15"))
	require.True(t, e.dbExists(t, ctx, "rep15_rold"))
}

func TestConnectionURLs_UsesPlaceholder(t *testing.T) {
	e := &Engine{settings: Settings{PublicHost: "db.example.org", PoolerPort: 6432, SSLMode: "require"}}
	c := e.ConnectionURLs("app")
	require.Equal(t, "postgresql://app:PASSWORD@db.example.org:6432/app?sslmode=require", c.DatabaseURL)
	require.Equal(t, "postgresql://app:PASSWORD@db.example.org:6432/app_migrate?sslmode=require", c.DirectURL)
}

// Project foo and project basalith_x_foo of the previous version: restoring foo
// grants nothing on its database to role basalith_x_foo (another project), and does not
// cut its sessions.
func TestReplace_LegacyProjectNamedLikeExplorerIsUntouched(t *testing.T) {
	e, ctx := openEngine(t, nil)
	_, err := e.admin.Exec(ctx, `CREATE ROLE keep_me`)
	require.NoError(t, err)
	_, err = e.Create(ctx, "foo", CreateOptions{})
	require.NoError(t, err)
	// The previous version had no explorer: basalith_x_foo was a project there.
	for _, q := range []string{`DROP OWNED BY basalith_x_foo`, `DROP ROLE basalith_x_foo`} {
		_, err := e.admin.Exec(ctx, q)
		require.NoError(t, err, q)
	}
	legacyProject(t, ctx, e.admin, "basalith_x_foo", "pw-foo")
	other := connect(t, ctx, directDSN(t, e.stack, "basalith_x_foo", "pw-foo", "basalith_x_foo"))

	require.NoError(t, e.replace(ctx, "foo", func(ctx context.Context, tmp string) error {
		e.seedTable(t, ctx, tmp, 3)
		return nil
	}))
	require.Equal(t, []int{3}, e.rows(t, ctx, "foo"))
	require.NotContains(t, connectableDBs(t, ctx, e.admin, "basalith_x_foo"), "foo")
	var one int
	require.NoError(t, other.QueryRow(ctx, `SELECT 1`).Scan(&one), "session of the other project cut")
}
