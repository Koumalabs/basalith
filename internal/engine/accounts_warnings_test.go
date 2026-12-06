package engine

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"
)

// --- Texts and order -----------------------------------------------------------

func TestPublicGrantText(t *testing.T) {
	for _, c := range []struct {
		name     string
		seq      bool
		target   string
		privs    []string
		cols     map[string][]string
		wantText string
		wantPriv []string
	}{
		{name: "insert", target: "public.t", privs: []string{"INSERT"},
			wantText: "On public.t, any account can add rows", wantPriv: []string{"INSERT"}},
		{name: "order", target: "public.t", privs: []string{"TRUNCATE", "DELETE", "UPDATE", "INSERT"},
			wantText: "On public.t, any account can add rows, change rows, delete rows, and empty the table",
			wantPriv: []string{"INSERT", "UPDATE", "DELETE", "TRUNCATE"}},
		{name: "read", target: "public.t", privs: []string{"SELECT"},
			wantText: "On public.t, any account can read rows", wantPriv: []string{"SELECT"}},
		{name: "columns", target: "public.t", cols: map[string][]string{"UPDATE": {"b", "a"}, "INSERT": {"a"}},
			wantText: "On public.t, any account can add rows (column a) and change rows (columns a, b)",
			wantPriv: []string{"INSERT (a)", "UPDATE (a)", "UPDATE (b)"}},
		{name: "sequence", seq: true, target: "public.s", privs: []string{"USAGE", "UPDATE"},
			wantText: "On public.s, any account can change the value and draw values", wantPriv: []string{"UPDATE", "USAGE"}},
		{name: "schema", target: "public", privs: []string{"CREATE"},
			wantText: "On public, any account can create objects", wantPriv: []string{"CREATE"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			words := privWords
			if c.seq {
				words = seqPrivWords
			}
			text, privs := publicGrantText(c.target, words, c.privs, c.cols)
			require.Equal(t, c.wantText, text)
			require.Equal(t, c.wantPriv, privs)
		})
	}
}

func TestSecurityDefinerText(t *testing.T) {
	require.Equal(t, "Function public.f(integer) can write with the owner's rights, whichever account calls it",
		securityDefinerText("public.f(integer)"))
	require.Equal(t, "pg_dump will fail: table public.t has row-level security enabled", rlsText("public.t"))
}

func TestSortWarnings(t *testing.T) {
	ws := []warning{
		{AccountWarning: AccountWarning{Kind: WarningRLS, Object: "public.a"}},
		{AccountWarning: AccountWarning{Kind: WarningPublicGrant, Object: "public.b"}},
		{AccountWarning: AccountWarning{Kind: WarningSecurityDefiner, Object: "public.z()"}},
		{AccountWarning: AccountWarning{Kind: WarningPublicGrant, Object: "public.a"}},
	}
	sortWarnings(ws)
	var got []string
	for _, w := range ws {
		got = append(got, string(w.Kind)+" "+w.Object)
	}
	require.Equal(t, []string{"security_definer public.z()", "public_grant public.a", "public_grant public.b", "rls public.a"}, got)
}

// --- Integration ----------------------------------------------------------------

// findWarning: the (kind, object) warning, ok false if it is absent.
func findWarning(ws []AccountWarning, kind WarningKind, object string) (AccountWarning, bool) {
	for _, w := range ws {
		if w.Kind == kind && w.Object == object {
			return w, true
		}
	}
	return AccountWarning{}, false
}

func mustWarnings(t *testing.T, ctx context.Context, e *Engine, base string) []AccountWarning {
	t.Helper()
	ws, err := e.AccountWarnings(ctx, base)
	require.NoError(t, err)
	return ws
}

// catalogACLs: the rights of PUBLIC and of any role on each relation,
// schema and default privilege of the database: enough to check that
// RestrictPublic changes nothing but the targeted object.
func catalogACLs(t *testing.T, ctx context.Context, e *Engine, base string) map[string]string {
	t.Helper()
	c, err := e.connectDB(ctx, base)
	require.NoError(t, err)
	defer func() { _ = c.Close(ctx) }()
	rows, err := c.Query(ctx, `
SELECT 'rel ' || c.oid::pg_catalog.regclass::text, COALESCE(c.relacl::text, '')
  FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname NOT LIKE 'pg\_%' AND n.nspname <> 'information_schema'
UNION ALL
SELECT 'col ' || at.attrelid::pg_catalog.regclass::text || '.' || at.attname, at.attacl::text
  FROM pg_catalog.pg_attribute at JOIN pg_catalog.pg_class c ON c.oid = at.attrelid JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
  WHERE at.attacl IS NOT NULL AND n.nspname NOT LIKE 'pg\_%'
UNION ALL
SELECT 'nsp ' || n.nspname, COALESCE(n.nspacl::text, '') FROM pg_catalog.pg_namespace n
UNION ALL
SELECT 'def ' || d.defaclrole::pg_catalog.regrole::text || ' ' || d.defaclobjtype::text || ' ' || d.defaclnamespace::text, d.defaclacl::text FROM pg_catalog.pg_default_acl d
UNION ALL
SELECT 'db ' || d.datname, COALESCE(d.datacl::text, '') FROM pg_catalog.pg_database d
UNION ALL
SELECT 'lo ' || m.oid::text, COALESCE(m.lomacl::text, '') FROM pg_catalog.pg_largeobject_metadata m
UNION ALL
SELECT 'fn ' || p.oid::pg_catalog.regprocedure::text, COALESCE(p.proacl::text, '') FROM pg_catalog.pg_proc p
  JOIN pg_catalog.pg_namespace n ON n.oid = p.pronamespace WHERE n.nspname NOT LIKE 'pg\_%' AND n.nspname <> 'information_schema'`)
	require.NoError(t, err)
	type kv struct{ k, v string }
	all, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (kv, error) {
		var x kv
		err := r.Scan(&x.k, &x.v)
		return x, err
	})
	require.NoError(t, err)
	m := map[string]string{}
	for _, x := range all {
		m[x.k] = x.v
	}
	return m
}

// requireOnlyChanged: before and after differ only on the keys keys.
func requireOnlyChanged(t *testing.T, before, after map[string]string, keys ...string) {
	t.Helper()
	skip := map[string]bool{}
	for _, k := range keys {
		skip[k] = true
	}
	for k, v := range before {
		if skip[k] {
			continue
		}
		require.Equal(t, v, after[k], "%s changed", k)
	}
	for k := range after {
		if _, ok := before[k]; !ok && !skip[k] {
			t.Fatalf("%s appeared: %s", k, after[k])
		}
	}
}

// SECURITY DEFINER function created after a Read account: reported, the
// account writes through it; Basalith does not restrict it on its own;
// RestrictPublic removes EXECUTE from PUBLIC, the owner still calls it.
func TestAccountWarnings_SecurityDefiner_Integration(t *testing.T) {
	te, ctx := openEngine(t, nil)
	_, err := te.Create(ctx, "monapp", CreateOptions{})
	require.NoError(t, err)
	ownerExec(t, ctx, te.Engine, "monapp", `CREATE TABLE public.t (id serial PRIMARY KEY, v text)`)
	creds, err := te.CreateAccount(ctx, "monapp", AccountSpec{Name: "reader", Preset: PresetRead, ConnLimit: 2})
	require.NoError(t, err)
	require.Empty(t, mustWarnings(t, ctx, te.Engine, "monapp"))

	ownerExec(t, ctx, te.Engine, "monapp",
		`CREATE FUNCTION public.write_fn(x text) RETURNS void LANGUAGE sql SECURITY DEFINER SET search_path = pg_catalog
		 AS 'INSERT INTO public.t (v) VALUES (x)'`,
		// An ordinary function is never reported.
		`CREATE FUNCTION public.ordinary() RETURNS int LANGUAGE sql AS 'SELECT 1'`)

	ws := mustWarnings(t, ctx, te.Engine, "monapp")
	require.Equal(t, []AccountWarning{{
		Kind: WarningSecurityDefiner, Object: "public.write_fn(text)", Privileges: []string{"EXECUTE"},
		Text:         "Function public.write_fn(text) can write with the owner's rights, whichever account calls it",
		Restrictable: true,
	}}, ws)

	acct := connect(t, ctx, directDSN(t, te.stack, creds.Role, creds.Password, "monapp"))
	_, err = acct.Exec(ctx, `SELECT public.write_fn('by the reader')`)
	require.NoError(t, err, "the Read account writes through the function: that is the detour path")
	_, err = acct.Exec(ctx, `INSERT INTO public.t (v) VALUES ('direct')`)
	requireDenied(t, err, "direct write")

	// Reading again fixes nothing.
	require.Len(t, mustWarnings(t, ctx, te.Engine, "monapp"), 1)
	_, err = acct.Exec(ctx, `SELECT public.write_fn('again')`)
	require.NoError(t, err)

	require.NoError(t, te.RestrictPublic(ctx, "monapp", WarningSecurityDefiner, "public.write_fn(text)"))
	require.Empty(t, mustWarnings(t, ctx, te.Engine, "monapp"))
	_, err = acct.Exec(ctx, `SELECT public.write_fn('refused')`)
	requireDenied(t, err, "call after Restrict")
	_, err = acct.Exec(ctx, `SELECT public.ordinary()`)
	require.NoError(t, err, "ordinary function untouched")

	owner := ownerConn(t, ctx, te.Engine, "monapp")
	_, err = owner.Exec(ctx, `SELECT public.write_fn('by the application')`)
	require.NoError(t, err, "the owner keeps EXECUTE")

	err = te.RestrictPublic(ctx, "monapp", WarningSecurityDefiner, "public.write_fn(text)")
	require.ErrorIs(t, err, ErrWarningNotFound, "already restricted: no longer reported")
	requireIntact(t, ctx, te.Engine, "monapp", "reader", PresetRead, 2)
}

// Rights given to PUBLIC: reported, never removed without RestrictPublic, which
// removes exactly those of the targeted object, and nothing else.
func TestAccountWarnings_PublicGrant_Integration(t *testing.T) {
	te, ctx := openEngine(t, nil)
	_, err := te.Create(ctx, "monapp", CreateOptions{})
	require.NoError(t, err)
	ownerExec(t, ctx, te.Engine, "monapp",
		`CREATE TABLE public.t (id serial PRIMARY KEY, v text)`,
		`CREATE TABLE public.u (id int, w text)`,
		`CREATE SCHEMA app`, `CREATE TABLE app.z (id int)`)
	creds, err := te.CreateAccount(ctx, "monapp", AccountSpec{Name: "reader", Preset: PresetRead, ConnLimit: 2})
	require.NoError(t, err)

	// An application migration gives rights to PUBLIC.
	ownerExec(t, ctx, te.Engine, "monapp",
		`GRANT INSERT ON public.t TO PUBLIC`,
		`GRANT USAGE ON SEQUENCE public.t_id_seq TO PUBLIC`,
		`GRANT SELECT ON public.u TO PUBLIC`,
		`GRANT UPDATE (w) ON public.u TO PUBLIC`,
		`ALTER DEFAULT PRIVILEGES GRANT INSERT, DELETE ON TABLES TO PUBLIC`,
		`ALTER DEFAULT PRIVILEGES IN SCHEMA app GRANT UPDATE ON TABLES TO PUBLIC`)
	// A right to PUBLIC given by a third party (not the owner).
	superExec(t, ctx, te.Engine, "monapp", `CREATE ROLE outsider`)
	ownerExec(t, ctx, te.Engine, "monapp", `GRANT USAGE ON SCHEMA app TO outsider`, `GRANT DELETE ON app.z TO outsider WITH GRANT OPTION`)
	superExec(t, ctx, te.Engine, "monapp", `SET ROLE outsider`, `GRANT DELETE ON app.z TO PUBLIC`)

	ws := mustWarnings(t, ctx, te.Engine, "monapp")
	want := []AccountWarning{
		{Kind: WarningPublicGrant, Object: "app.z", Privileges: []string{"DELETE"},
			Text: "On app.z, any account can delete rows", Restrictable: true},
		{Kind: WarningPublicGrant, Object: "future tables of monapp", Privileges: []string{"INSERT", "DELETE"},
			Text: "On the tables that monapp will create, any account can add rows and delete rows", Restrictable: true},
		{Kind: WarningPublicGrant, Object: "future tables of monapp in app", Privileges: []string{"UPDATE"},
			Text: "On the tables that monapp will create in app, any account can change rows", Restrictable: true},
		{Kind: WarningPublicGrant, Object: "public.t", Privileges: []string{"INSERT"},
			Text: "On public.t, any account can add rows", Restrictable: true},
		{Kind: WarningPublicGrant, Object: "public.t_id_seq", Privileges: []string{"USAGE"},
			Text: "On public.t_id_seq, any account can draw values", Restrictable: true},
		{Kind: WarningPublicGrant, Object: "public.u", Privileges: []string{"SELECT", "UPDATE (w)"},
			Text: "On public.u, any account can read rows and change rows (column w)", Restrictable: true},
	}
	require.Equal(t, want, ws)

	// The Read account writes through these rights.
	acct := connect(t, ctx, directDSN(t, te.stack, creds.Role, creds.Password, "monapp"))
	_, err = acct.Exec(ctx, `INSERT INTO public.t (v) VALUES ('by the reader')`)
	require.NoError(t, err, "INSERT through PUBLIC: the detour path")

	// No account operation fixes them: the rights of PUBLIC
	// do not make the account "modified" either.
	require.NoError(t, te.UpdateAccount(ctx, "monapp", AccountSpec{Name: "reader", Preset: PresetWrite, ConnLimit: 3}))
	require.NoError(t, te.UpdateAccount(ctx, "monapp", AccountSpec{Name: "reader", Preset: PresetRead, ConnLimit: 2}))
	creds, err = te.ResetAccountPassword(ctx, "monapp", "reader")
	require.NoError(t, err)
	_, err = te.CreateAccount(ctx, "monapp", AccountSpec{Name: "other", Preset: PresetCustom, ConnLimit: 2,
		Tables: []TableGrant{{TableRef: TableRef{"public", "t"}, Select: true}}})
	require.NoError(t, err)
	requireIntact(t, ctx, te.Engine, "monapp", "reader", PresetRead, 2)
	require.Equal(t, want, mustWarnings(t, ctx, te.Engine, "monapp"), "no warning fixed without RestrictPublic")

	before := catalogACLs(t, ctx, te.Engine, "monapp")
	require.NoError(t, te.RestrictPublic(ctx, "monapp", WarningPublicGrant, "public.t"))
	after := catalogACLs(t, ctx, te.Engine, "monapp")
	requireOnlyChanged(t, before, after, "rel public.t")
	require.Equal(t, append(append([]AccountWarning{}, want[:3]...), want[4:]...), mustWarnings(t, ctx, te.Engine, "monapp"))
	require.False(t, hasPriv(t, ctx, te, "public", "public.t", "INSERT"))
	require.True(t, hasPriv(t, ctx, te, "monapp", "public.t", "INSERT"), "the owner keeps its rights")
	require.True(t, hasPriv(t, ctx, te, "monapp.reader", "public.t", "SELECT"), "the account keeps its own")
	acct = connect(t, ctx, directDSN(t, te.stack, creds.Role, creds.Password, "monapp"))
	_, err = acct.Exec(ctx, `INSERT INTO public.t (v) VALUES ('refused')`)
	requireDenied(t, err, "INSERT after Restrict")

	// Column right and table right together.
	before = catalogACLs(t, ctx, te.Engine, "monapp")
	require.NoError(t, te.RestrictPublic(ctx, "monapp", WarningPublicGrant, "public.u"))
	after = catalogACLs(t, ctx, te.Engine, "monapp")
	requireOnlyChanged(t, before, after, "rel public.u", "col public.u.w")
	require.False(t, hasPriv(t, ctx, te, "public", "public.u", "SELECT"))
	var colUpd bool
	c, err := te.connectDB(ctx, "monapp")
	require.NoError(t, err)
	t.Cleanup(func() { _ = c.Close(context.Background()) })
	require.NoError(t, c.QueryRow(ctx, `SELECT pg_catalog.has_column_privilege('public', 'public.u', 'w', 'UPDATE')`).Scan(&colUpd))
	require.False(t, colUpd)

	// Right given by a third party: removed under that third party.
	require.NoError(t, te.RestrictPublic(ctx, "monapp", WarningPublicGrant, "app.z"))
	require.False(t, hasPriv(t, ctx, te, "public", "app.z", "DELETE"))
	require.True(t, hasPriv(t, ctx, te, "outsider", "app.z", "DELETE"), "the third party keeps its own right")

	// Default privileges: a table created afterwards no longer gives anything to PUBLIC.
	require.NoError(t, te.RestrictPublic(ctx, "monapp", WarningPublicGrant, "future tables of monapp"))
	require.NoError(t, te.RestrictPublic(ctx, "monapp", WarningPublicGrant, "future tables of monapp in app"))
	require.NoError(t, te.RestrictPublic(ctx, "monapp", WarningPublicGrant, "public.t_id_seq"))
	ownerExec(t, ctx, te.Engine, "monapp", `CREATE TABLE public.late (id int)`, `CREATE TABLE app.late (id int)`)
	require.Empty(t, mustWarnings(t, ctx, te.Engine, "monapp"))
	require.True(t, hasPriv(t, ctx, te, "monapp.reader", "public.late", "SELECT"), "the account's defaults stay")
	requireIntact(t, ctx, te.Engine, "monapp", "reader", PresetRead, 2)
}

// CREATE on the public schema: Postgres 15+ no longer gives it to PUBLIC;
// reported only if it was given again.
func TestAccountWarnings_SchemaCreate_Integration(t *testing.T) {
	te, ctx := openEngine(t, nil)
	_, err := te.Create(ctx, "monapp", CreateOptions{})
	require.NoError(t, err)
	creds, err := te.CreateAccount(ctx, "monapp", AccountSpec{Name: "reader", Preset: PresetRead, ConnLimit: 2})
	require.NoError(t, err)
	require.Empty(t, mustWarnings(t, ctx, te.Engine, "monapp"), "new database: nothing to report")

	superExec(t, ctx, te.Engine, "monapp", `GRANT CREATE ON SCHEMA public TO PUBLIC`)
	require.Equal(t, []AccountWarning{{Kind: WarningPublicGrant, Object: "public", Privileges: []string{"CREATE"},
		Text: "On public, any account can create objects", Restrictable: true}},
		mustWarnings(t, ctx, te.Engine, "monapp"))
	acct := connect(t, ctx, directDSN(t, te.stack, creds.Role, creds.Password, "monapp"))
	_, err = acct.Exec(ctx, `CREATE TABLE public.du_reader (id int)`)
	require.NoError(t, err, "the Read account creates an object: the detour path")
	_, err = acct.Exec(ctx, `DROP TABLE public.du_reader`)
	require.NoError(t, err)

	before := catalogACLs(t, ctx, te.Engine, "monapp")
	require.NoError(t, te.RestrictPublic(ctx, "monapp", WarningPublicGrant, "public"))
	requireOnlyChanged(t, before, catalogACLs(t, ctx, te.Engine, "monapp"), "nsp public")
	require.Empty(t, mustWarnings(t, ctx, te.Engine, "monapp"))
	_, err = acct.Exec(ctx, `CREATE TABLE public.refusal (id int)`)
	requireDenied(t, err, "CREATE after Restrict")
	_, err = acct.Exec(ctx, `SELECT 1 FROM pg_catalog.pg_class LIMIT 1`)
	require.NoError(t, err)
	ownerExec(t, ctx, te.Engine, "monapp", `CREATE TABLE public.app (id int)`)
}

// RLS: reported only if a Read account exists; never restricted.
func TestAccountWarnings_RLS_Integration(t *testing.T) {
	te, ctx := openEngine(t, nil)
	_, err := te.Create(ctx, "monapp", CreateOptions{})
	require.NoError(t, err)
	ownerExec(t, ctx, te.Engine, "monapp",
		`CREATE TABLE public.t (id int)`, `ALTER TABLE public.t ENABLE ROW LEVEL SECURITY`,
		`CREATE TABLE public.free (id int)`)
	require.Empty(t, mustWarnings(t, ctx, te.Engine, "monapp"), "no account")
	_, err = te.CreateAccount(ctx, "monapp", AccountSpec{Name: "writer", Preset: PresetWrite, ConnLimit: 2})
	require.NoError(t, err)
	require.Empty(t, mustWarnings(t, ctx, te.Engine, "monapp"), "no Read account")

	_, err = te.CreateAccount(ctx, "monapp", AccountSpec{Name: "reader", Preset: PresetRead, ConnLimit: 2})
	require.NoError(t, err)
	rls := AccountWarning{Kind: WarningRLS, Object: "public.t",
		Text: "pg_dump will fail: table public.t has row-level security enabled", Restrictable: false}
	require.Equal(t, []AccountWarning{rls}, mustWarnings(t, ctx, te.Engine, "monapp"))

	// Read account changed by hand: displayed as Custom, still
	// marked Read, its pg_dump will fail the same way.
	superExec(t, ctx, te.Engine, "monapp", `GRANT INSERT ON public.free TO "monapp.reader"`)
	a := accountsByName(t, ctx, te.Engine, "monapp")["reader"]
	require.True(t, a.Modified)
	require.Equal(t, PresetCustom, a.Preset)
	require.Equal(t, PresetRead, a.Marked)
	require.Equal(t, PresetWrite, accountsByName(t, ctx, te.Engine, "monapp")["writer"].Marked)
	require.Equal(t, []AccountWarning{rls}, mustWarnings(t, ctx, te.Engine, "monapp"))

	err = te.RestrictPublic(ctx, "monapp", WarningRLS, "public.t")
	require.ErrorIs(t, err, ErrInvalidAccountSpec)
	var on bool
	c, err := te.connectDB(ctx, "monapp")
	require.NoError(t, err)
	t.Cleanup(func() { _ = c.Close(context.Background()) })
	require.NoError(t, c.QueryRow(ctx, `SELECT relrowsecurity FROM pg_catalog.pg_class WHERE oid = 'public.t'::pg_catalog.regclass`).Scan(&on))
	require.True(t, on, "RLS is never touched")

	require.NoError(t, te.DeleteAccount(ctx, "monapp", "reader"))
	require.Empty(t, mustWarnings(t, ctx, te.Engine, "monapp"), "no more Read account")
}

// RestrictPublic refuses what is not reported, without changing anything.
func TestRestrictPublic_Errors_Integration(t *testing.T) {
	te, ctx := openEngine(t, nil)
	_, err := te.Create(ctx, "monapp", CreateOptions{})
	require.NoError(t, err)
	ownerExec(t, ctx, te.Engine, "monapp",
		`CREATE TABLE public.t (id int)`,
		`CREATE FUNCTION public.f() RETURNS int LANGUAGE sql SECURITY DEFINER AS 'SELECT 1'`)
	superExec(t, ctx, te.Engine, "monapp",
		// SECURITY DEFINER of a superuser: outside the rule (spec § 7.4), never reported.
		`CREATE FUNCTION public.su() RETURNS int LANGUAGE sql SECURITY DEFINER AS 'SELECT 1'`)
	before := catalogACLs(t, ctx, te.Engine, "monapp")

	for name, c := range map[string]struct {
		kind   WarningKind
		object string
		want   error
	}{
		"table without a public right": {WarningPublicGrant, "public.t", ErrWarningNotFound},
		"unknown table":                {WarningPublicGrant, "public.missing", ErrWarningNotFound},
		"wrong kind":                   {WarningPublicGrant, "public.f()", ErrWarningNotFound},
		"superuser":                    {WarningSecurityDefiner, "public.su()", ErrWarningNotFound},
		"unknown kind":                 {WarningKind("other"), "public.t", ErrInvalidAccountSpec},
		"rls":                          {WarningRLS, "public.t", ErrInvalidAccountSpec},
	} {
		err := te.RestrictPublic(ctx, "monapp", c.kind, c.object)
		require.ErrorIs(t, err, c.want, name)
	}
	require.ErrorIs(t, te.RestrictPublic(ctx, "unknown", WarningPublicGrant, "public.t"), ErrProjectNotFound)
	require.ErrorIs(t, te.RestrictPublic(ctx, "Mal", WarningPublicGrant, "public.t"), ErrInvalidName)
	_, err = te.AccountWarnings(ctx, "unknown")
	require.ErrorIs(t, err, ErrProjectNotFound)
	requireOnlyChanged(t, before, catalogACLs(t, ctx, te.Engine, "monapp"))

	// Without an account, the SECURITY DEFINER function is reported (the account
	// creation rule has not run yet).
	ws := mustWarnings(t, ctx, te.Engine, "monapp")
	_, ok := findWarning(ws, WarningSecurityDefiner, "public.f()")
	require.True(t, ok, "%+v", ws)
}

// A lock held by the application gives ErrAccountBusy, nothing changes;
// AccountWarnings, read-only, does not wait.
func TestRestrictPublic_Busy_Integration(t *testing.T) {
	old := tenantLockTimeout
	tenantLockTimeout = time.Second
	t.Cleanup(func() { tenantLockTimeout = old })
	te, ctx := openEngine(t, nil)
	_, err := te.Create(ctx, "monapp", CreateOptions{})
	require.NoError(t, err)
	ownerExec(t, ctx, te.Engine, "monapp", `CREATE TABLE public.t (id int)`, `GRANT INSERT ON public.t TO PUBLIC`)
	owner := ownerConn(t, ctx, te.Engine, "monapp")
	execAll(t, ctx, owner, `BEGIN`, `LOCK TABLE public.t IN ACCESS EXCLUSIVE MODE`)

	start := time.Now()
	ws := mustWarnings(t, ctx, te.Engine, "monapp")
	require.Len(t, ws, 1)
	require.Less(t, time.Since(start), 5*time.Second)

	err = te.RestrictPublic(ctx, "monapp", WarningPublicGrant, "public.t")
	require.ErrorIs(t, err, ErrAccountBusy)
	execAll(t, ctx, owner, `ROLLBACK`)
	require.True(t, hasPriv(t, ctx, te, "public", "public.t", "INSERT"), "nothing changed")
	require.NoError(t, te.RestrictPublic(ctx, "monapp", WarningPublicGrant, "public.t"))
	require.False(t, hasPriv(t, ctx, te, "public", "public.t", "INSERT"))
}

// Rights of PUBLIC set by an extension (member, configuration table
// included): never reported, "Restrict" would break the extension.
func TestAccountWarnings_ExtensionMembers_Integration(t *testing.T) {
	te, ctx := openEngine(t, nil)
	_, err := te.Create(ctx, "monapp", CreateOptions{})
	require.NoError(t, err)
	superExec(t, ctx, te.Engine, "monapp",
		// Already present in the databases of the test stack: a real case.
		`CREATE EXTENSION IF NOT EXISTS pg_stat_statements`,
		// Simulated configuration table (like PostGIS's spatial_ref_sys).
		`CREATE TABLE public.cfg (id int)`, `GRANT SELECT ON public.cfg TO PUBLIC`,
		`GRANT UPDATE (id) ON public.cfg TO PUBLIC`,
		`ALTER EXTENSION pg_stat_statements ADD TABLE public.cfg`,
		`UPDATE pg_catalog.pg_extension SET extconfig = pg_catalog.array_append(COALESCE(extconfig, '{}'), 'public.cfg'::pg_catalog.regclass::oid),
		        extcondition = pg_catalog.array_append(COALESCE(extcondition, '{}'), '') WHERE extname = 'pg_stat_statements'`)
	_, err = te.CreateAccount(ctx, "monapp", AccountSpec{Name: "reader", Preset: PresetRead, ConnLimit: 2})
	require.NoError(t, err)
	var view string
	c, err := te.connectDB(ctx, "monapp")
	require.NoError(t, err)
	t.Cleanup(func() { _ = c.Close(context.Background()) })
	require.NoError(t, c.QueryRow(ctx, `SELECT pg_catalog.format('%I.pg_stat_statements', n.nspname)
FROM pg_catalog.pg_extension x JOIN pg_catalog.pg_namespace n ON n.oid = x.extnamespace WHERE x.extname = 'pg_stat_statements'`).Scan(&view))
	require.True(t, hasPriv(t, ctx, te, "public", view, "SELECT"), "the case is really exercised: %s", view)
	require.True(t, hasPriv(t, ctx, te, "public", "public.cfg", "SELECT"))
	require.Empty(t, mustWarnings(t, ctx, te.Engine, "monapp"))
	require.ErrorIs(t, te.RestrictPublic(ctx, "monapp", WarningPublicGrant, "public.cfg"), ErrWarningNotFound)
	require.ErrorIs(t, te.RestrictPublic(ctx, "monapp", WarningPublicGrant, view), ErrWarningNotFound)
	require.True(t, hasPriv(t, ctx, te, "public", view, "SELECT"))
}

// Rights of PUBLIC on the database itself: reported, removed exactly.
func TestAccountWarnings_Database_Integration(t *testing.T) {
	te, ctx := openEngine(t, nil)
	_, err := te.Create(ctx, "monapp", CreateOptions{})
	require.NoError(t, err)
	creds, err := te.CreateAccount(ctx, "monapp", AccountSpec{Name: "reader", Preset: PresetRead, ConnLimit: 2})
	require.NoError(t, err)
	require.Empty(t, mustWarnings(t, ctx, te.Engine, "monapp"), "Create removes everything from PUBLIC on the database")

	superExec(t, ctx, te.Engine, "monapp", `GRANT CONNECT, CREATE, TEMPORARY ON DATABASE monapp TO PUBLIC`)
	require.Equal(t, []AccountWarning{{Kind: WarningPublicGrant, Object: "database monapp",
		Privileges:   []string{"CREATE", "TEMPORARY", "CONNECT"},
		Text:         "On the database monapp, any account can create schemas, create temporary tables, and connect",
		Restrictable: true}}, mustWarnings(t, ctx, te.Engine, "monapp"))
	acct := connect(t, ctx, directDSN(t, te.stack, creds.Role, creds.Password, "monapp"))
	_, err = acct.Exec(ctx, `CREATE TEMP TABLE tmp (id int)`)
	require.NoError(t, err, "temporary table through PUBLIC: the detour path")

	before := catalogACLs(t, ctx, te.Engine, "monapp")
	require.NoError(t, te.RestrictPublic(ctx, "monapp", WarningPublicGrant, "database monapp"))
	requireOnlyChanged(t, before, catalogACLs(t, ctx, te.Engine, "monapp"), "db monapp")
	require.Empty(t, mustWarnings(t, ctx, te.Engine, "monapp"))
	var publicPriv bool
	require.NoError(t, te.admin.QueryRow(ctx, `SELECT pg_catalog.has_database_privilege('public', 'monapp', 'CONNECT')
	  OR pg_catalog.has_database_privilege('public', 'monapp', 'CREATE') OR pg_catalog.has_database_privilege('public', 'monapp', 'TEMPORARY')`).Scan(&publicPriv))
	require.False(t, publicPriv)
	acct2 := connect(t, ctx, directDSN(t, te.stack, creds.Role, creds.Password, "monapp"))
	_, err = acct2.Exec(ctx, `CREATE TEMP TABLE tmp2 (id int)`)
	requireDenied(t, err, "temporary table after Restrict")
	// The temporary table is an object of the account (Unsafe) as long as it exists.
	execAll(t, ctx, acct, `DISCARD TEMP`)
	requireIntact(t, ctx, te.Engine, "monapp", "reader", PresetRead, 2)
}

// Rights of PUBLIC on an existing large object: reported, restricted.
func TestAccountWarnings_LargeObject_Integration(t *testing.T) {
	te, ctx := openEngine(t, nil)
	_, err := te.Create(ctx, "monapp", CreateOptions{})
	require.NoError(t, err)
	ownerExec(t, ctx, te.Engine, "monapp", `CREATE TABLE public.t (id int)`,
		`SELECT pg_catalog.lo_from_bytea(424242, 'secret'::bytea)`, `GRANT SELECT ON LARGE OBJECT 424242 TO PUBLIC`)
	creds, err := te.CreateAccount(ctx, "monapp", AccountSpec{Name: "analyst", Preset: PresetCustom, ConnLimit: 2,
		Tables: []TableGrant{{TableRef: TableRef{"public", "t"}, Select: true}}})
	require.NoError(t, err)
	readerAcct, err := te.CreateAccount(ctx, "monapp", AccountSpec{Name: "reader", Preset: PresetRead, ConnLimit: 2})
	require.NoError(t, err)
	require.Equal(t, []AccountWarning{{Kind: WarningPublicGrant, Object: largeObjectsWarning, Privileges: []string{"SELECT"},
		Text: "1 large object accessible to everyone: any account can read the content", Restrictable: true}},
		mustWarnings(t, ctx, te.Engine, "monapp"))
	acct := connect(t, ctx, directDSN(t, te.stack, creds.Role, creds.Password, "monapp"))
	_, err = acct.Exec(ctx, `SELECT pg_catalog.lo_get(424242)`)
	require.NoError(t, err, "Custom reads the large object through PUBLIC")

	before := catalogACLs(t, ctx, te.Engine, "monapp")
	require.NoError(t, te.RestrictPublic(ctx, "monapp", WarningPublicGrant, largeObjectsWarning))
	requireOnlyChanged(t, before, catalogACLs(t, ctx, te.Engine, "monapp"), "lo 424242")
	require.Empty(t, mustWarnings(t, ctx, te.Engine, "monapp"))
	_, err = acct.Exec(ctx, `SELECT pg_catalog.lo_get(424242)`)
	requireDenied(t, err, "large object after Restrict")
	reader := connect(t, ctx, directDSN(t, te.stack, readerAcct.Role, readerAcct.Password, "monapp"))
	_, err = reader.Exec(ctx, `SELECT pg_catalog.lo_get(424242)`)
	require.NoError(t, err, "Read keeps its named right")
}

// Object is an exact name, never SQL: a quoted name is restricted by its
// Object, a hostile string is only an object that is not found.
func TestRestrictPublic_ObjectNames_Integration(t *testing.T) {
	te, ctx := openEngine(t, nil)
	_, err := te.Create(ctx, "monapp", CreateOptions{})
	require.NoError(t, err)
	ownerExec(t, ctx, te.Engine, "monapp",
		`CREATE TABLE public.t (id int)`, `GRANT INSERT ON public.t TO PUBLIC`,
		`CREATE TABLE public."Ma Table" (id int)`, `GRANT INSERT ON public."Ma Table" TO PUBLIC`)
	ws := mustWarnings(t, ctx, te.Engine, "monapp")
	w, ok := findWarning(ws, WarningPublicGrant, `public."Ma Table"`)
	require.True(t, ok, "%+v", ws)
	require.Equal(t, `On public."Ma Table", any account can add rows`, w.Text)

	before := catalogACLs(t, ctx, te.Engine, "monapp")
	for _, hostile := range []string{`public.t; DROP TABLE public.t`, `public.t FROM PUBLIC; DROP TABLE public.t; --`,
		`public.Ma Table`, `public.ma table`, `PUBLIC.T`, ``} {
		require.ErrorIs(t, te.RestrictPublic(ctx, "monapp", WarningPublicGrant, hostile), ErrWarningNotFound, hostile)
	}
	requireOnlyChanged(t, before, catalogACLs(t, ctx, te.Engine, "monapp"))

	require.NoError(t, te.RestrictPublic(ctx, "monapp", WarningPublicGrant, `public."Ma Table"`))
	requireOnlyChanged(t, before, catalogACLs(t, ctx, te.Engine, "monapp"), `rel public."Ma Table"`)
	require.False(t, hasPriv(t, ctx, te, "public", `public."Ma Table"`, "INSERT"))
	require.True(t, hasPriv(t, ctx, te, "public", "public.t", "INSERT"), "the other table is not touched")
}

// I3 (a): thousands of large objects given to PUBLIC make a single
// warning, and "Restrict" removes them all server-side, each
// under the one who gave it, without touching the named rights.
func TestAccountWarnings_LargeObjectsCollapsed_Integration(t *testing.T) {
	te, ctx := openEngine(t, nil)
	_, err := te.Create(ctx, "monapp", CreateOptions{})
	require.NoError(t, err)
	const n = 3000
	ownerExec(t, ctx, te.Engine, "monapp",
		fmt.Sprintf(`SELECT pg_catalog.lo_create(0) FROM pg_catalog.generate_series(1, %d)`, n),
		`SELECT pg_catalog.lo_create(920001)`,
		`DO $$DECLARE o oid; BEGIN
		   FOR o IN SELECT m.oid FROM pg_catalog.pg_largeobject_metadata m LOOP
		     EXECUTE pg_catalog.format('GRANT SELECT ON LARGE OBJECT %s TO PUBLIC', o);
		   END LOOP; END$$`)
	superExec(t, ctx, te.Engine, "monapp", `CREATE ROLE outsider`,
		`GRANT UPDATE ON LARGE OBJECT 920001 TO outsider WITH GRANT OPTION`,
		`SET ROLE outsider`, `GRANT UPDATE ON LARGE OBJECT 920001 TO PUBLIC`, `RESET ROLE`)
	_, err = te.CreateAccount(ctx, "monapp", AccountSpec{Name: "reader", Preset: PresetRead, ConnLimit: 2})
	require.NoError(t, err)

	ws := mustWarnings(t, ctx, te.Engine, "monapp")
	require.Equal(t, []AccountWarning{{Kind: WarningPublicGrant, Object: largeObjectsWarning, Privileges: []string{"SELECT", "UPDATE"},
		Text:         fmt.Sprintf("%d large objects accessible to everyone: any account can read the content or change the content", n+1),
		Restrictable: true}}, ws)

	before := catalogACLs(t, ctx, te.Engine, "monapp")
	var los []string
	for k := range before {
		if strings.HasPrefix(k, "lo ") {
			los = append(los, k)
		}
	}
	require.Len(t, los, n+1)
	require.NoError(t, te.RestrictPublic(ctx, "monapp", WarningPublicGrant, largeObjectsWarning))
	requireOnlyChanged(t, before, catalogACLs(t, ctx, te.Engine, "monapp"), los...)
	require.Empty(t, mustWarnings(t, ctx, te.Engine, "monapp"))

	c, err := te.connectDB(ctx, "monapp")
	require.NoError(t, err)
	defer func() { _ = c.Close(ctx) }()
	var public, outsider int
	require.NoError(t, c.QueryRow(ctx, `SELECT pg_catalog.count(*)::int FROM pg_catalog.pg_largeobject_metadata m,
LATERAL pg_catalog.aclexplode(m.lomacl) a WHERE a.grantee = 0`).Scan(&public))
	require.Zero(t, public)
	require.NoError(t, c.QueryRow(ctx, `SELECT pg_catalog.count(*)::int FROM pg_catalog.pg_largeobject_metadata m,
LATERAL pg_catalog.aclexplode(m.lomacl) a WHERE a.grantee = 'outsider'::pg_catalog.regrole AND a.is_grantable`).Scan(&outsider))
	require.Equal(t, 1, outsider, "the third party keeps its right")
	require.Equal(t, n+1, loGrants(t, ctx, te, "monapp.reader"), "Read keeps its named rights")
	requireIntact(t, ctx, te.Engine, "monapp", "reader", PresetRead, 2)
}

// I3 (b): beyond maxWarningsPerKind objects of a kind, the list stops
// and a last warning, not restrictable, counts the others. An unlisted
// object can still be restricted by its name.
func TestAccountWarnings_Capped_Integration(t *testing.T) {
	te, ctx := openEngine(t, nil)
	_, err := te.Create(ctx, "monapp", CreateOptions{})
	require.NoError(t, err)
	base := 0
	for _, w := range mustWarnings(t, ctx, te.Engine, "monapp") {
		if w.Kind == WarningPublicGrant {
			base++
		}
	}
	const n = maxWarningsPerKind + 50
	ownerExec(t, ctx, te.Engine, "monapp", fmt.Sprintf(`DO $$BEGIN
	  FOR i IN 1..%d LOOP
	    EXECUTE pg_catalog.format('CREATE TABLE public.t%%s (id int)', pg_catalog.lpad(i::text, 3, '0'));
	    EXECUTE pg_catalog.format('GRANT SELECT ON public.t%%s TO PUBLIC', pg_catalog.lpad(i::text, 3, '0'));
	  END LOOP; END$$`, n))
	count := func() []AccountWarning {
		var out []AccountWarning
		for _, w := range mustWarnings(t, ctx, te.Engine, "monapp") {
			if w.Kind == WarningPublicGrant {
				out = append(out, w)
			}
		}
		return out
	}
	ws := count()
	require.Len(t, ws, maxWarningsPerKind+1)
	for _, w := range ws[:maxWarningsPerKind] {
		require.True(t, w.Restrictable, w.Object)
	}
	last := ws[maxWarningsPerKind]
	others := base + n - maxWarningsPerKind
	require.Equal(t, fmt.Sprintf("and %d more", others), last.Object)
	require.False(t, last.Restrictable)
	require.Contains(t, last.Text, fmt.Sprintf("and %d more", others))

	require.NoError(t, te.RestrictPublic(ctx, "monapp", WarningPublicGrant, fmt.Sprintf("public.t%03d", n)), "not listed, restricted by its name")
	require.ErrorIs(t, te.RestrictPublic(ctx, "monapp", WarningPublicGrant, last.Object), ErrWarningNotFound)
	require.Equal(t, fmt.Sprintf("and %d more", others-1), count()[maxWarningsPerKind].Object)
}

func TestCapWarnings(t *testing.T) {
	var ws []warning
	add := func(k WarningKind, n int) {
		for i := range n {
			ws = append(ws, warning{AccountWarning: AccountWarning{Kind: k, Object: fmt.Sprintf("o%04d", i), Restrictable: k != WarningRLS}})
		}
	}
	add(WarningSecurityDefiner, maxWarningsPerKind+3)
	add(WarningPublicGrant, maxWarningsPerKind)
	add(WarningRLS, maxWarningsPerKind+1)
	got := capWarnings(ws)
	require.Len(t, got, 3*maxWarningsPerKind+2)
	byKind := map[WarningKind][]AccountWarning{}
	for _, w := range got {
		byKind[w.Kind] = append(byKind[w.Kind], w)
	}
	require.Len(t, byKind[WarningSecurityDefiner], maxWarningsPerKind+1)
	require.Equal(t, AccountWarning{Kind: WarningSecurityDefiner, Object: "and 3 more",
		Text: "and 3 more SECURITY DEFINER functions that everyone can execute, not listed: restrict these to see the next ones"},
		byKind[WarningSecurityDefiner][maxWarningsPerKind])
	require.Len(t, byKind[WarningPublicGrant], maxWarningsPerKind, "right at the limit: no summary")
	require.Equal(t, AccountWarning{Kind: WarningRLS, Object: "and 1 more",
		Text: "and 1 more table with row-level security, not listed"}, byKind[WarningRLS][maxWarningsPerKind])
	require.Equal(t, "o0000", got[0].Object, "order kept")
}
