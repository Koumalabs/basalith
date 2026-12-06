package engine

// Task 5 of the "Accounts of a database" plan: after the Replace swap
// (restore --replace), the rights of the accounts are reapplied on the
// restored database.

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"
)

// asOwner runs qs in database db as the role of project owner, like
// pg_restore --no-owner --no-privileges: objects of the owner, no GRANT.
func asOwner(t *testing.T, ctx context.Context, e *Engine, db, owner string, qs ...string) {
	t.Helper()
	c, err := e.connectDB(ctx, db)
	require.NoError(t, err)
	defer func() { _ = c.Close(ctx) }()
	_, err = c.Exec(ctx, `SET ROLE `+pgx.Identifier{owner}.Sanitize())
	require.NoError(t, err)
	for _, q := range qs {
		_, err := c.Exec(ctx, q)
		require.NoError(t, err, q)
	}
}

func reappliedNames(r AccountsReapplied) []string {
	var out []string
	for _, a := range r.Reapplied {
		out = append(out, a.Name)
	}
	return out
}

func TestReplace_ReappliesAccounts_Integration(t *testing.T) {
	te, ctx := openEngine(t, nil)
	_, err := te.Create(ctx, "monapp", CreateOptions{})
	require.NoError(t, err)
	ownerExec(t, ctx, te.Engine, "monapp",
		`CREATE TABLE public.t1 (id serial PRIMARY KEY, v text)`,
		`CREATE TABLE public.t2 (id int)`)

	reader, err := te.CreateAccount(ctx, "monapp", AccountSpec{Name: "reader", Preset: PresetRead, ConnLimit: 3})
	require.NoError(t, err)
	_, err = te.CreateAccount(ctx, "monapp", AccountSpec{Name: "writer", Preset: PresetWrite, ConnLimit: 2})
	require.NoError(t, err)
	_, err = te.CreateAccount(ctx, "monapp", AccountSpec{Name: "chosen", Preset: PresetCustom, ConnLimit: 2, Tables: []TableGrant{
		{TableRef: TableRef{"public", "t1"}, Select: true, Insert: true},
		{TableRef: TableRef{"public", "t2"}, Select: true},
	}})
	require.NoError(t, err)
	_, err = te.CreateAccount(ctx, "monapp", AccountSpec{Name: "empty", Preset: PresetCustom, ConnLimit: 2, Tables: []TableGrant{
		{TableRef: TableRef{"public", "t2"}, Select: true, Delete: true},
	}})
	require.NoError(t, err)
	_, err = te.CreateAccount(ctx, "monapp", AccountSpec{Name: "bizarre", Preset: PresetRead, ConnLimit: 2})
	require.NoError(t, err)
	_, err = te.admin.Exec(ctx, `ALTER ROLE "monapp.bizarre" CREATEDB`)
	require.NoError(t, err)

	// The backup has t1 and t3, not t2; pg_restore --no-privileges: no GRANT.
	rep, err := te.Replace(ctx, "monapp", func(ctx context.Context, tmp string) error {
		asOwner(t, ctx, te.Engine, tmp, "monapp",
			`CREATE TABLE public.t1 (id serial PRIMARY KEY, v text)`,
			`INSERT INTO public.t1 (v) VALUES ('restored')`,
			`CREATE TABLE public.t3 (id int)`,
			`CREATE FUNCTION public.write_fn() RETURNS void LANGUAGE sql SECURITY DEFINER AS 'INSERT INTO public.t3 VALUES (1)'`)
		return nil
	})
	require.NoError(t, err)
	require.Equal(t, []TableRef{{"public", "t2"}}, rep.Missing)
	require.Equal(t, []SkippedAccount{{Name: "bizarre", Reason: SkipModified}}, rep.Skipped)
	require.Equal(t, []string{"empty"}, rep.Emptied)
	require.Equal(t, []string{"chosen", "empty", "reader", "writer"}, reappliedNames(rep))
	require.Equal(t, "chosen (Custom: public.t1 read/insert)", rep.Reapplied[0].Describe())
	require.Equal(t, "reader (Read)", rep.Reapplied[2].Describe())

	requireIntact(t, ctx, te.Engine, "monapp", "reader", PresetRead, 3)
	requireIntact(t, ctx, te.Engine, "monapp", "writer", PresetWrite, 2)
	chosen := requireIntact(t, ctx, te.Engine, "monapp", "chosen", PresetCustom, 2)
	require.Equal(t, []TableGrant{{TableRef: TableRef{"public", "t1"}, Select: true, Insert: true}}, chosen.Tables)
	empty := requireIntact(t, ctx, te.Engine, "monapp", "empty", PresetCustom, 2)
	require.Empty(t, empty.Tables)

	require.True(t, hasPriv(t, ctx, te, "monapp.reader", "public.t3", "SELECT"), "Read: the new tables")
	require.False(t, hasPriv(t, ctx, te, "monapp.reader", "public.t3", "INSERT"))
	require.True(t, hasPriv(t, ctx, te, "monapp.writer", "public.t3", "INSERT"))
	require.True(t, hasPriv(t, ctx, te, "monapp.chosen", "public.t1", "INSERT"))
	require.False(t, hasPriv(t, ctx, te, "monapp.chosen", "public.t3", "SELECT"))

	// The unmodified account: no right, no CONNECT on the restored database.
	b := accountsByName(t, ctx, te.Engine, "monapp")["bizarre"]
	require.True(t, b.Unsafe)
	require.False(t, hasPriv(t, ctx, te, "monapp.bizarre", "public.t3", "SELECT"))

	// Through the pooler, with the same password: the restored row can be read, the
	// dump's SECURITY DEFINER function is closed to PUBLIC.
	acct := mustDialURL(t, ctx, reader.AppURL)
	var v string
	require.NoError(t, acct.QueryRow(ctx, `SELECT v FROM public.t1`).Scan(&v))
	require.Equal(t, "restored", v)
	_, err = acct.Exec(ctx, `SELECT public.write_fn()`)
	requireDenied(t, err, "SECURITY DEFINER of the dump")
	// The default privileges are set again in the new database.
	ownerExec(t, ctx, te.Engine, "monapp", `CREATE TABLE public.late (id int)`)
	require.True(t, hasPriv(t, ctx, te, "monapp.reader", "public.late", "SELECT"))
}

// A reapplication that fails does not undo the swap: the database stays
// restored, the other accounts are reapplied, the error names the account.
func TestReplace_ReapplyFailureKeepsSwap_Integration(t *testing.T) {
	te, ctx := openEngine(t, nil)
	_, err := te.Create(ctx, "monapp", CreateOptions{})
	require.NoError(t, err)
	ownerExec(t, ctx, te.Engine, "monapp", `CREATE TABLE public.t1 (id int)`)
	_, err = te.CreateAccount(ctx, "monapp", AccountSpec{Name: "reader", Preset: PresetRead, ConnLimit: 2})
	require.NoError(t, err)
	_, err = te.CreateAccount(ctx, "monapp", AccountSpec{Name: "lost", Preset: PresetCustom, ConnLimit: 2, Tables: []TableGrant{
		{TableRef: TableRef{"public", "t1"}, Select: true},
	}})
	require.NoError(t, err)

	rep, err := te.Replace(ctx, "monapp", func(ctx context.Context, tmp string) error {
		asOwner(t, ctx, te.Engine, tmp, "monapp", `CREATE TABLE public.t1 (id int)`, `INSERT INTO public.t1 VALUES (7)`)
		// After reading the accounts: the console will refuse to change it.
		_, err := te.admin.Exec(ctx, `ALTER ROLE "monapp.lost" CREATEDB`)
		return err
	})
	require.ErrorIs(t, err, ErrAccountsNotReapplied)
	require.NotErrorIs(t, err, ErrUntouched)
	require.ErrorContains(t, err, "monapp.lost")
	require.ErrorContains(t, err, "public.t1")
	require.Equal(t, []string{"reader"}, reappliedNames(rep))

	require.False(t, te.dbExists(t, ctx, "monapp_rold"), "the old database is dropped")
	var n int
	require.NoError(t, ownerConn(t, ctx, te.Engine, "monapp").QueryRow(ctx, `SELECT v FROM (SELECT id AS v FROM public.t1) s`).Scan(&n))
	require.Equal(t, 7, n, "the restored database is in place")
	requireIntact(t, ctx, te.Engine, "monapp", "reader", PresetRead, 2)
}

// Without an account, Replace reports nothing.
func TestReplace_NoAccounts_Integration(t *testing.T) {
	te, ctx := openEngine(t, nil)
	_, err := te.Create(ctx, "monapp", CreateOptions{})
	require.NoError(t, err)
	rep, err := te.Replace(ctx, "monapp", func(context.Context, string) error { return nil })
	require.NoError(t, err)
	require.Equal(t, AccountsReapplied{}, rep)
}

// A Read account from which a right was removed by hand comes back as
// Custom, with its actual rights: never more than it had, and without
// default privileges.
func TestReplace_ModifiedAccountKeepsRealRights_Integration(t *testing.T) {
	te, ctx := openEngine(t, nil)
	_, err := te.Create(ctx, "monapp", CreateOptions{})
	require.NoError(t, err)
	ownerExec(t, ctx, te.Engine, "monapp", `CREATE TABLE public.t1 (id int)`, `CREATE TABLE public.secrets (id int)`)
	_, err = te.CreateAccount(ctx, "monapp", AccountSpec{Name: "curious", Preset: PresetRead, ConnLimit: 2})
	require.NoError(t, err)
	superExec(t, ctx, te.Engine, "monapp", `REVOKE SELECT ON public.secrets FROM "monapp.curious"`)
	require.True(t, accountsByName(t, ctx, te.Engine, "monapp")["curious"].Modified)

	rep, err := te.Replace(ctx, "monapp", func(ctx context.Context, tmp string) error {
		asOwner(t, ctx, te.Engine, tmp, "monapp", `CREATE TABLE public.t1 (id int)`, `CREATE TABLE public.secrets (id int)`)
		return nil
	})
	require.NoError(t, err)
	require.Equal(t, []ReappliedAccount{{Name: "curious", Preset: PresetCustom,
		Tables: []TableGrant{{TableRef: TableRef{"public", "t1"}, Select: true}}}}, rep.Reapplied)

	a := requireIntact(t, ctx, te.Engine, "monapp", "curious", PresetCustom, 2)
	require.Equal(t, []TableGrant{{TableRef: TableRef{"public", "t1"}, Select: true}}, a.Tables)
	require.True(t, hasPriv(t, ctx, te, "monapp.curious", "public.t1", "SELECT"))
	require.False(t, hasPriv(t, ctx, te, "monapp.curious", "public.secrets", "SELECT"), "right removed by hand: not given back")
	ownerExec(t, ctx, te.Engine, "monapp", `CREATE TABLE public.late (id int)`)
	require.False(t, hasPriv(t, ctx, te, "monapp.curious", "public.late", "SELECT"), "no default privilege")
	var n int
	c, err := te.connectDB(ctx, "monapp")
	require.NoError(t, err)
	defer func() { _ = c.Close(ctx) }()
	require.NoError(t, c.QueryRow(ctx, `SELECT count(*) FROM pg_catalog.pg_default_acl d, LATERAL pg_catalog.aclexplode(d.defaclacl) x
WHERE x.grantee = (SELECT oid FROM pg_catalog.pg_roles WHERE rolname = 'monapp.curious')`).Scan(&n))
	require.Zero(t, n)
}

// Accounts unreadable before the swap: the database is replaced, the old
// copy is kept (the previous rights are only there), and the accounts
// are named from the shared catalog.
func TestReplace_AccountsUnreadableKeepsOldCopy_Integration(t *testing.T) {
	te, ctx := openEngine(t, nil)
	_, err := te.Create(ctx, "monapp", CreateOptions{})
	require.NoError(t, err)
	reader, err := te.CreateAccount(ctx, "monapp", AccountSpec{Name: "reader", Preset: PresetRead, ConnLimit: 2})
	require.NoError(t, err)
	_, err = te.CreateAccount(ctx, "monapp", AccountSpec{Name: "writer", Preset: PresetWrite, ConnLimit: 2})
	require.NoError(t, err)
	var oldSession *pgx.Conn
	te.swapHook = func(s string) error {
		switch s {
		case stepCaptureAccounts:
			return errors.New("read failed")
		case stepSwapAfterCommit:
			oldSession = dialOldCopy(t, ctx, te, "monapp.reader", reader.Password)
		}
		return nil
	}
	defer func() { te.swapHook = nil }()

	rep, err := te.Replace(ctx, "monapp", func(ctx context.Context, tmp string) error {
		te.seedTable(t, ctx, tmp, 5)
		return nil
	})
	requireOldCopyLocked(t, ctx, te, oldSession, "monapp.reader", reader.Password)
	require.ErrorContains(t, err, "monapp_rold is locked")
	require.ErrorContains(t, err, "ALTER DATABASE monapp_rold WITH ALLOW_CONNECTIONS true")
	require.ErrorIs(t, err, ErrAccountsNotReapplied)
	require.ErrorIs(t, err, ErrOldCopyKept)
	require.NotErrorIs(t, err, ErrUntouched)
	require.ErrorContains(t, err, "read failed")
	require.ErrorContains(t, err, "monapp.reader (Read), monapp.writer (Write)")
	require.ErrorContains(t, err, "DROP DATABASE monapp_rold")
	require.Empty(t, rep.Reapplied)
	require.Equal(t, []int{5}, te.rows(t, ctx, "monapp"), "the restored database is in place")
	require.True(t, te.dbExists(t, ctx, "monapp_rold"), "the old copy is kept")
	// Reopened by a superuser, it keeps the previous rights (default
	// privileges of Read), but no longer CONNECT for the account.
	_, err = te.admin.Exec(ctx, `ALTER DATABASE monapp_rold WITH ALLOW_CONNECTIONS true`)
	require.NoError(t, err)
	require.False(t, hasPrivIn(t, ctx, te, "monapp_rold", "monapp.reader"), "CONNECT removed on the old copy")
	c, err := te.connectDB(ctx, "monapp_rold")
	require.NoError(t, err)
	var n int
	require.NoError(t, c.QueryRow(ctx, `SELECT count(*) FROM pg_catalog.pg_default_acl d, LATERAL pg_catalog.aclexplode(d.defaclacl) x
WHERE x.grantee = (SELECT oid FROM pg_catalog.pg_roles WHERE rolname = 'monapp.reader')`).Scan(&n))
	require.NotZero(t, n, "its previous rights can be read there")
	_ = c.Close(ctx)
	_, err = te.admin.Exec(ctx, `DROP DATABASE monapp_rold`)
	require.NoError(t, err)
}

// hasPrivIn: the role has CONNECT on database db.
func hasPrivIn(t *testing.T, ctx context.Context, te *testEngine, db, role string) bool {
	t.Helper()
	var ok bool
	require.NoError(t, te.admin.QueryRow(ctx, `SELECT pg_catalog.has_database_privilege($1::text, $2::text, 'CONNECT')`, role, db).Scan(&ok))
	return ok
}

// A database transaction left open is waited for only once:
// the following accounts are returned to redo without a new wait.
func TestReplace_OpenTransactionWaitedOnce_Integration(t *testing.T) {
	old := tenantLockTimeout
	tenantLockTimeout = 3 * time.Second
	t.Cleanup(func() { tenantLockTimeout = old })
	te, ctx := openEngine(t, nil)
	_, err := te.Create(ctx, "monapp", CreateOptions{})
	require.NoError(t, err)
	for _, n := range []string{"a1", "a2", "a3"} {
		_, err = te.CreateAccount(ctx, "monapp", AccountSpec{Name: n, Preset: PresetRead, ConnLimit: 2})
		require.NoError(t, err)
	}
	// Right after the swap, a transaction that has an id stays
	// open on the restored database.
	var open interface{ Close(context.Context) error }
	te.swapHook = func(s string) error {
		if s != stepSwapAfterCommit {
			return nil
		}
		c, err := te.connectDB(ctx, "monapp")
		if err != nil {
			return err
		}
		open = c
		if _, err := c.Exec(ctx, `BEGIN`); err != nil {
			return err
		}
		_, err = c.Exec(ctx, `SELECT pg_catalog.pg_current_xact_id()`)
		return err
	}
	defer func() { te.swapHook = nil }()

	start := time.Now()
	rep, err := te.Replace(ctx, "monapp", func(context.Context, string) error { return nil })
	elapsed := time.Since(start)
	require.NotNil(t, open)
	_ = open.Close(ctx)
	require.ErrorIs(t, err, ErrAccountsNotReapplied)
	require.ErrorContains(t, err, "monapp.a1 (Read)")
	require.ErrorContains(t, err, "monapp.a2 (Read)")
	require.ErrorContains(t, err, "monapp.a3 (Read)")
	require.ErrorContains(t, err, "not tried")
	require.Empty(t, rep.Reapplied)
	require.GreaterOrEqual(t, elapsed, tenantLockTimeout)
	require.Less(t, elapsed, 2*tenantLockTimeout, "a single wait: %s", elapsed)
}

// dialOldCopy opens, directly, a session of account role on monapp_rold
// (the old database, right after the swap).
func dialOldCopy(t *testing.T, ctx context.Context, te *testEngine, role, pw string) *pgx.Conn {
	t.Helper()
	c, err := dialURL(ctx, directDSN(t, te.stack, role, pw, "monapp_rold"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = c.Close(context.Background()) })
	return c
}

// requireOldCopyLocked: the session opened on monapp_rold is cut and the
// account can no longer reconnect to it.
func requireOldCopyLocked(t *testing.T, ctx context.Context, te *testEngine, open *pgx.Conn, role, pw string) {
	t.Helper()
	require.NotNil(t, open, "session opened on the old copy")
	_, err := open.Exec(ctx, `SELECT 1`)
	require.Error(t, err, "the session on the old copy is cut")
	c, err := dialURL(ctx, directDSN(t, te.stack, role, pw, "monapp_rold"))
	if err == nil {
		_ = c.Close(ctx)
		t.Fatal("reconnection to the old copy accepted")
	}
	require.ErrorContains(t, err, "not currently accepting connections")
}

// Old copy left because its deletion failed: locked the same way.
func TestReplace_OldCopyLeftIsLocked_Integration(t *testing.T) {
	te, ctx := openEngine(t, nil)
	_, err := te.Create(ctx, "monapp", CreateOptions{})
	require.NoError(t, err)
	reader, err := te.CreateAccount(ctx, "monapp", AccountSpec{Name: "reader", Preset: PresetRead, ConnLimit: 2})
	require.NoError(t, err)
	var oldSession *pgx.Conn
	te.swapHook = func(s string) error {
		switch s {
		case stepSwapAfterCommit:
			oldSession = dialOldCopy(t, ctx, te, "monapp.reader", reader.Password)
		case stepSwapDrop:
			return errors.New("disk failure")
		}
		return nil
	}
	defer func() { te.swapHook = nil }()
	_, err = te.Replace(ctx, "monapp", func(context.Context, string) error { return nil })
	require.ErrorIs(t, err, ErrOldCopyLeft)
	require.ErrorContains(t, err, "monapp_rold is locked")
	require.ErrorContains(t, err, "ALTER DATABASE monapp_rold WITH ALLOW_CONNECTIONS true")
	require.ErrorContains(t, err, "the owner or a superuser can reopen it")
	require.True(t, te.dbExists(t, ctx, "monapp_rold"))
	require.False(t, hasPrivIn(t, ctx, te, "monapp_rold", "monapp.reader"), "CONNECT removed from the account")
	require.False(t, hasPrivIn(t, ctx, te, "monapp_rold", ExplorerRole("monapp")), "CONNECT removed from the explorer")
	requireOldCopyLocked(t, ctx, te, oldSession, "monapp.reader", reader.Password)
	_, err = te.admin.Exec(ctx, `DROP DATABASE monapp_rold`)
	require.NoError(t, err, "a locked copy can be dropped")
}

// An account changed by hand regains no accompanying right:
// USAGE removed on a schema, or "insert" without the attached sequence.
func TestReplace_ModifiedAccountRegainsNothing_Integration(t *testing.T) {
	te, ctx := openEngine(t, nil)
	_, err := te.Create(ctx, "monapp", CreateOptions{})
	require.NoError(t, err)
	schema := []string{`CREATE SCHEMA stats`, `CREATE TABLE stats.jours (id int)`, `CREATE TABLE public.t1 (id serial PRIMARY KEY, v text)`}
	ownerExec(t, ctx, te.Engine, "monapp", schema...)
	_, err = te.CreateAccount(ctx, "monapp", AccountSpec{Name: "reader", Preset: PresetRead, ConnLimit: 2})
	require.NoError(t, err)
	_, err = te.CreateAccount(ctx, "monapp", AccountSpec{Name: "chosen", Preset: PresetCustom, ConnLimit: 2, Tables: []TableGrant{
		{TableRef: TableRef{"public", "t1"}, Select: true},
	}})
	require.NoError(t, err)
	superExec(t, ctx, te.Engine, "monapp",
		`REVOKE USAGE ON SCHEMA stats FROM "monapp.reader"`,
		`GRANT INSERT ON public.t1 TO "monapp.chosen"`)
	accts := accountsByName(t, ctx, te.Engine, "monapp")
	require.True(t, accts["reader"].Modified)
	require.True(t, accts["chosen"].Modified)

	_, err = te.Replace(ctx, "monapp", func(ctx context.Context, tmp string) error {
		asOwner(t, ctx, te.Engine, tmp, "monapp", schema...)
		return nil
	})
	require.NoError(t, err)

	c, err := te.connectDB(ctx, "monapp")
	require.NoError(t, err)
	defer func() { _ = c.Close(ctx) }()
	priv := func(q string, args ...any) bool {
		t.Helper()
		var ok bool
		require.NoError(t, c.QueryRow(ctx, q, args...).Scan(&ok))
		return ok
	}
	require.False(t, priv(`SELECT pg_catalog.has_schema_privilege('monapp.reader', 'stats', 'USAGE')`), "USAGE removed: not given back")
	require.False(t, priv(`SELECT pg_catalog.has_table_privilege('monapp.reader', 'stats.jours', 'SELECT')`))
	require.True(t, priv(`SELECT pg_catalog.has_table_privilege('monapp.reader', 'public.t1', 'SELECT')`))
	require.True(t, priv(`SELECT pg_catalog.has_table_privilege('monapp.chosen', 'public.t1', 'SELECT')`))
	require.False(t, priv(`SELECT pg_catalog.has_table_privilege('monapp.chosen', 'public.t1', 'INSERT')`), "insert without sequence: not given back")
	require.False(t, priv(`SELECT pg_catalog.has_sequence_privilege('monapp.chosen', 'public.t1_id_seq', 'USAGE')`))
}

// An account whose login was removed by hand (CONNECT, NOLOGIN,
// password expiry) is not reapplied: it does not get its
// login back.
func TestReplace_LoginRemovedNotReapplied_Integration(t *testing.T) {
	te, ctx := openEngine(t, nil)
	_, err := te.Create(ctx, "monapp", CreateOptions{})
	require.NoError(t, err)
	ownerExec(t, ctx, te.Engine, "monapp", `CREATE TABLE public.t1 (id int)`)
	creds := map[string]AccountCredentials{}
	for _, n := range []string{"noconnect", "nologin", "expire", "normal"} {
		creds[n], err = te.CreateAccount(ctx, "monapp", AccountSpec{Name: n, Preset: PresetRead, ConnLimit: 2})
		require.NoError(t, err)
	}
	_, err = te.admin.Exec(ctx, `REVOKE CONNECT ON DATABASE monapp FROM "monapp.noconnect"`)
	require.NoError(t, err)
	_, err = te.admin.Exec(ctx, `ALTER ROLE "monapp.nologin" NOLOGIN`)
	require.NoError(t, err)
	_, err = te.admin.Exec(ctx, `ALTER ROLE "monapp.expire" VALID UNTIL '2000-01-01'`)
	require.NoError(t, err)

	rep, err := te.Replace(ctx, "monapp", func(ctx context.Context, tmp string) error {
		asOwner(t, ctx, te.Engine, tmp, "monapp", `CREATE TABLE public.t1 (id int)`)
		return nil
	})
	require.NoError(t, err)
	require.Equal(t, []string{"normal"}, reappliedNames(rep))
	require.Equal(t, []SkippedAccount{{Name: "expire", Reason: SkipLoginRemoved}, {Name: "noconnect", Reason: SkipLoginRemoved},
		{Name: "nologin", Reason: SkipLoginRemoved}}, rep.Skipped)

	for _, n := range []string{"noconnect", "nologin", "expire"} {
		role := AccountRole("monapp", n)
		require.False(t, hasPrivIn(t, ctx, te, "monapp", role), "%s: no CONNECT given back", n)
		require.False(t, hasPriv(t, ctx, te, role, "public.t1", "SELECT"), n)
		if c, err := dialURL(ctx, directDSN(t, te.stack, role, creds[n].Password, "monapp")); err == nil {
			_ = c.Close(ctx)
			t.Fatalf("%s connects after the replacement", n)
		}
	}
	var canLogin bool
	var until *time.Time
	require.NoError(t, te.admin.QueryRow(ctx, `SELECT rolcanlogin FROM pg_roles WHERE rolname = 'monapp.nologin'`).Scan(&canLogin))
	require.False(t, canLogin, "stays NOLOGIN")
	require.NoError(t, te.admin.QueryRow(ctx, `SELECT rolvaliduntil FROM pg_roles WHERE rolname = 'monapp.expire'`).Scan(&until))
	require.NotNil(t, until)
	require.Equal(t, 2000, until.Year(), "the expiry stays")
	mustDialURL(t, ctx, creds["normal"].AppURL)
}

// "Insert" is given back only if the account had USAGE and SELECT on the
// attached sequence, checked separately.
func TestReplace_SequenceUsageOnlyDropsInsert_Integration(t *testing.T) {
	te, ctx := openEngine(t, nil)
	_, err := te.Create(ctx, "monapp", CreateOptions{})
	require.NoError(t, err)
	schema := `CREATE TABLE public.t1 (id serial PRIMARY KEY, v text)`
	ownerExec(t, ctx, te.Engine, "monapp", schema)
	_, err = te.CreateAccount(ctx, "monapp", AccountSpec{Name: "chosen", Preset: PresetCustom, ConnLimit: 2, Tables: []TableGrant{
		{TableRef: TableRef{"public", "t1"}, Select: true, Insert: true},
	}})
	require.NoError(t, err)
	superExec(t, ctx, te.Engine, "monapp", `REVOKE SELECT ON SEQUENCE public.t1_id_seq FROM "monapp.chosen"`)
	require.True(t, accountsByName(t, ctx, te.Engine, "monapp")["chosen"].Modified)

	_, err = te.Replace(ctx, "monapp", func(ctx context.Context, tmp string) error {
		asOwner(t, ctx, te.Engine, tmp, "monapp", schema)
		return nil
	})
	require.NoError(t, err)
	require.True(t, hasPriv(t, ctx, te, "monapp.chosen", "public.t1", "SELECT"))
	require.False(t, hasPriv(t, ctx, te, "monapp.chosen", "public.t1", "INSERT"), "USAGE only on the sequence: no insert")
}

// CONNECTION LIMIT 0 closes the login like NOLOGIN, and a password expiry
// in the future would be reset to infinity: these accounts are not
// reapplied. -1 (unlimited) is not a removed login: the account
// comes back at the console's ceiling (20), so with less than before.
func TestReplace_ConnLimitZeroAndFutureExpiryNotReapplied_Integration(t *testing.T) {
	te, ctx := openEngine(t, nil)
	_, err := te.Create(ctx, "monapp", CreateOptions{})
	require.NoError(t, err)
	ownerExec(t, ctx, te.Engine, "monapp", `CREATE TABLE public.t1 (id int)`)
	creds := map[string]AccountCredentials{}
	for _, n := range []string{"zero", "future", "unlimited", "normal"} {
		creds[n], err = te.CreateAccount(ctx, "monapp", AccountSpec{Name: n, Preset: PresetRead, ConnLimit: 2})
		require.NoError(t, err)
	}
	_, err = te.admin.Exec(ctx, `ALTER ROLE "monapp.zero" CONNECTION LIMIT 0`)
	require.NoError(t, err)
	_, err = te.admin.Exec(ctx, `ALTER ROLE "monapp.future" VALID UNTIL '2100-06-01'`)
	require.NoError(t, err)
	_, err = te.admin.Exec(ctx, `ALTER ROLE "monapp.unlimited" CONNECTION LIMIT -1`)
	require.NoError(t, err)

	rep, err := te.Replace(ctx, "monapp", func(ctx context.Context, tmp string) error {
		asOwner(t, ctx, te.Engine, tmp, "monapp", `CREATE TABLE public.t1 (id int)`)
		return nil
	})
	require.NoError(t, err)
	require.Equal(t, []string{"normal", "unlimited"}, reappliedNames(rep))
	require.Equal(t, []SkippedAccount{{Name: "future", Reason: SkipLoginRemoved}, {Name: "zero", Reason: SkipLoginRemoved}}, rep.Skipped)

	for _, n := range []string{"zero", "future"} {
		role := AccountRole("monapp", n)
		require.False(t, hasPrivIn(t, ctx, te, "monapp", role), "%s: no CONNECT given back", n)
		require.False(t, hasPriv(t, ctx, te, role, "public.t1", "SELECT"), n)
		if c, err := dialURL(ctx, directDSN(t, te.stack, role, creds[n].Password, "monapp")); err == nil {
			_ = c.Close(ctx)
			t.Fatalf("%s connects after the replacement", n)
		}
	}
	connLimit := func(n string) int {
		t.Helper()
		var l int
		require.NoError(t, te.admin.QueryRow(ctx, `SELECT rolconnlimit FROM pg_roles WHERE rolname = $1`, AccountRole("monapp", n)).Scan(&l))
		return l
	}
	require.Equal(t, 0, connLimit("zero"), "the limit stays at 0")
	var until *time.Time
	require.NoError(t, te.admin.QueryRow(ctx, `SELECT rolvaliduntil FROM pg_roles WHERE rolname = 'monapp.future'`).Scan(&until))
	require.NotNil(t, until)
	require.Equal(t, 2100, until.Year(), "the expiry stays")
	require.Equal(t, maxAccountConnLimit, connLimit("unlimited"), "unlimited: brought back to the ceiling")
	require.True(t, hasPriv(t, ctx, te, "monapp.unlimited", "public.t1", "SELECT"))
	mustDialURL(t, ctx, creds["normal"].AppURL)
}

// A REVOKE CONNECT that fails on the old copy does not prevent cutting
// its sessions; the error is returned.
func TestReplace_OldCopyRevokeFailureStillCutsSessions_Integration(t *testing.T) {
	te, ctx := openEngine(t, nil)
	_, err := te.Create(ctx, "monapp", CreateOptions{})
	require.NoError(t, err)
	reader, err := te.CreateAccount(ctx, "monapp", AccountSpec{Name: "reader", Preset: PresetRead, ConnLimit: 2})
	require.NoError(t, err)
	var oldSession *pgx.Conn
	te.swapHook = func(s string) error {
		switch s {
		case stepSwapAfterCommit:
			oldSession = dialOldCopy(t, ctx, te, "monapp.reader", reader.Password)
		case stepSwapDrop:
			return errors.New("disk failure")
		case stepRevokeOldConnect:
			return errors.New("revocation refused")
		}
		return nil
	}
	defer func() { te.swapHook = nil }()
	_, err = te.Replace(ctx, "monapp", func(context.Context, string) error { return nil })
	require.ErrorIs(t, err, ErrOldCopyLeft)
	require.ErrorContains(t, err, "monapp_rold could not be locked")
	require.ErrorContains(t, err, "revocation refused")
	requireOldCopyLocked(t, ctx, te, oldSession, "monapp.reader", reader.Password)
	_, err = te.admin.Exec(ctx, `DROP DATABASE monapp_rold`)
	require.NoError(t, err)
}
