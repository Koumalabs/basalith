package engine

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
)

// --- I1: login removed by hand --------------------------------------------------

func TestAcctAttrsLoginRemoved(t *testing.T) {
	require.False(t, okRole().loginRemoved())
	unlimited := okRole()
	unlimited.ConnLimit = -1
	require.False(t, unlimited.loginRemoved(), "-1: unlimited, not closed")
	for name, change := range map[string]func(*acctAttrs){
		"NOLOGIN":    func(a *acctAttrs) { a.CanLogin = false },
		"CONNECT":    func(a *acctAttrs) { a.Connect = false },
		"expiration": func(a *acctAttrs) { a.ValidUntil = true },
		"limit 0":    func(a *acctAttrs) { a.ConnLimit = 0 },
	} {
		a := okRole()
		change(&a)
		require.True(t, a.loginRemoved(), name)
	}
}

// roleState: everything that Change or Regenerate would alter on the role
// (attributes, password, marker, CONNECT, table rights).
func roleState(t *testing.T, ctx context.Context, te *testEngine, role string) string {
	t.Helper()
	var s string
	require.NoError(t, te.admin.QueryRow(ctx, `
SELECT x.rolcanlogin::text || ' ' || x.rolconnlimit::text || ' ' || COALESCE(x.rolvaliduntil::text, '') || ' ' ||
       COALESCE(x.rolpassword, '') || ' ' || COALESCE(pg_catalog.shobj_description(x.oid, 'pg_authid'), '') || ' ' ||
       EXISTS (SELECT 1 FROM pg_catalog.pg_database d, LATERAL pg_catalog.aclexplode(d.datacl) a
               WHERE d.datname = 'monapp' AND a.grantee = x.oid AND a.privilege_type = 'CONNECT')::text
FROM pg_catalog.pg_authid x WHERE x.rolname = $1`, role).Scan(&s))
	return fmt.Sprintf("%s ins=%v", s, hasPriv(t, ctx, te, role, "public.t1", "INSERT"))
}

// A login removed by hand (NOLOGIN, CONNECT removed, password expiry,
// even future, CONNECTION LIMIT 0): ListAccounts reports it;
// Change and Regenerate are refused without changing anything, since they would
// reopen it (same rule as the restore); deletion stays
// allowed.
func TestAccount_LoginRemovedRefused_Integration(t *testing.T) {
	te, ctx := openEngine(t, nil)
	_, err := te.Create(ctx, "monapp", CreateOptions{})
	require.NoError(t, err)
	ownerExec(t, ctx, te.Engine, "monapp", `CREATE TABLE public.t1 (id int)`)
	closes := map[string]string{
		"nologin":   `ALTER ROLE "monapp.nologin" NOLOGIN`,
		"noconnect": `REVOKE CONNECT ON DATABASE monapp FROM "monapp.noconnect"`,
		"expire":    `ALTER ROLE "monapp.expire" VALID UNTIL '2099-01-01'`,
		"limit":     `ALTER ROLE "monapp.limit" CONNECTION LIMIT 0`,
	}
	for _, n := range []string{"nologin", "noconnect", "expire", "limit", "normal"} {
		_, err := te.CreateAccount(ctx, "monapp", AccountSpec{Name: n, Preset: PresetRead, ConnLimit: 2})
		require.NoError(t, err)
	}
	for _, q := range closes {
		_, err := te.admin.Exec(ctx, q)
		require.NoError(t, err, q)
	}
	accts := accountsByName(t, ctx, te.Engine, "monapp")
	require.False(t, accts["normal"].LoginRemoved)
	for n := range closes {
		role := AccountRole("monapp", n)
		require.True(t, accts[n].LoginRemoved, n)
		require.False(t, accts[n].Unsafe, n)
		before := roleState(t, ctx, te, role)

		err := te.UpdateAccount(ctx, "monapp", AccountSpec{Name: n, Preset: PresetWrite, ConnLimit: 3})
		require.ErrorIs(t, err, ErrAccountLoginRemoved, n)
		require.NotErrorIs(t, err, ErrAccountBusy, n)
		creds, err := te.ResetAccountPassword(ctx, "monapp", n)
		require.ErrorIs(t, err, ErrAccountLoginRemoved, n)
		require.Empty(t, creds.Password, n)

		require.Equal(t, before, roleState(t, ctx, te, role), "%s: nothing changed", n)
	}
	// The normal account can still be changed.
	require.NoError(t, te.UpdateAccount(ctx, "monapp", AccountSpec{Name: "normal", Preset: PresetWrite, ConnLimit: 3}))

	for n := range closes {
		require.NoError(t, te.DeleteAccount(ctx, "monapp", n), n)
	}
	accts = accountsByName(t, ctx, te.Engine, "monapp")
	require.Len(t, accts, 1)
	require.Contains(t, accts, "normal")
}

// --- I2: effective rights of a modified account -------------------------------

// An account modified by hand is listed with its effective rights: a table
// whose schema is no longer usable, "insert" without the sequence. The
// panel takes this list back; saving it as Custom gives nothing
// more (neither USAGE on the schema, nor the sequence).
func TestAccountList_ModifiedShowsEffectiveRights_Integration(t *testing.T) {
	te, ctx := openEngine(t, nil)
	_, err := te.Create(ctx, "monapp", CreateOptions{})
	require.NoError(t, err)
	ownerExec(t, ctx, te.Engine, "monapp",
		`CREATE SCHEMA private`, `CREATE TABLE private.secret (id int)`,
		`CREATE TABLE public.t (id serial PRIMARY KEY, v text)`)
	for _, a := range []AccountSpec{{Name: "reader", Preset: PresetRead, ConnLimit: 2}, {Name: "writer", Preset: PresetWrite, ConnLimit: 2}} {
		_, err := te.CreateAccount(ctx, "monapp", a)
		require.NoError(t, err)
	}
	superExec(t, ctx, te.Engine, "monapp",
		`REVOKE USAGE ON SCHEMA private FROM "monapp.reader"`,
		`REVOKE USAGE ON SEQUENCE public.t_id_seq FROM "monapp.writer"`)

	accts := accountsByName(t, ctx, te.Engine, "monapp")
	l, w := accts["reader"], accts["writer"]
	require.True(t, l.Modified)
	require.True(t, w.Modified)
	require.Equal(t, []TableGrant{{TableRef: TableRef{"public", "t"}, Select: true}}, l.Tables,
		"private.secret is not readable: not listed")
	require.ElementsMatch(t, []TableGrant{
		{TableRef: TableRef{"private", "secret"}, Select: true, Insert: true, Update: true, Delete: true},
		{TableRef: TableRef{"public", "t"}, Select: true, Update: true, Delete: true},
	}, w.Tables, "insert without USAGE on the sequence: removed")

	for _, a := range []Account{l, w} {
		require.NoError(t, te.UpdateAccount(ctx, "monapp", AccountSpec{Name: a.Name, Preset: PresetCustom, ConnLimit: 2, Tables: a.Tables}))
	}
	c, err := te.connectDB(ctx, "monapp")
	require.NoError(t, err)
	defer func() { _ = c.Close(ctx) }()
	priv := func(q string) bool {
		t.Helper()
		var ok bool
		require.NoError(t, c.QueryRow(ctx, q).Scan(&ok))
		return ok
	}
	require.False(t, priv(`SELECT pg_catalog.has_schema_privilege('monapp.reader', 'private', 'USAGE')`), "USAGE not given back")
	require.False(t, priv(`SELECT pg_catalog.has_table_privilege('monapp.reader', 'private.secret', 'SELECT')`))
	require.True(t, priv(`SELECT pg_catalog.has_table_privilege('monapp.reader', 'public.t', 'SELECT')`))
	require.False(t, priv(`SELECT pg_catalog.has_sequence_privilege('monapp.writer', 'public.t_id_seq', 'USAGE')`), "sequence not given back")
	require.False(t, priv(`SELECT pg_catalog.has_table_privilege('monapp.writer', 'public.t', 'INSERT')`))
	require.True(t, priv(`SELECT pg_catalog.has_table_privilege('monapp.writer', 'public.t', 'UPDATE')`))
}

// --- I3 (c): large objects server-side ------------------------------------------

// loGrants: number of large objects on which role has a named right.
func loGrants(t *testing.T, ctx context.Context, te *testEngine, role string) int {
	t.Helper()
	c, err := te.connectDB(ctx, "monapp")
	require.NoError(t, err)
	defer func() { _ = c.Close(ctx) }()
	var n int
	require.NoError(t, c.QueryRow(ctx, `SELECT pg_catalog.count(DISTINCT m.oid)::int
FROM pg_catalog.pg_largeobject_metadata m, LATERAL pg_catalog.aclexplode(m.lomacl) a
WHERE a.grantee = $1::text::pg_catalog.regrole`, `"`+role+`"`).Scan(&n))
	return n
}

// Read on thousands of large objects: SELECT on each of the owner's,
// never on another role's; going back to Custom
// removes them all, including a right given by a third party.
func TestAccountRead_ManyLargeObjects_Integration(t *testing.T) {
	te, ctx := openEngine(t, nil)
	_, err := te.Create(ctx, "monapp", CreateOptions{})
	require.NoError(t, err)
	const n = 3000
	ownerExec(t, ctx, te.Engine, "monapp", `CREATE TABLE public.t (id int)`,
		fmt.Sprintf(`SELECT pg_catalog.lo_create(0) FROM pg_catalog.generate_series(1, %d)`, n),
		`SELECT pg_catalog.lo_create(910001)`)
	superExec(t, ctx, te.Engine, "monapp", `CREATE ROLE other_owner`, `CREATE ROLE outsider`,
		`SELECT pg_catalog.lo_create(910002)`, `ALTER LARGE OBJECT 910002 OWNER TO other_owner`)

	_, err = te.CreateAccount(ctx, "monapp", AccountSpec{Name: "reader", Preset: PresetRead, ConnLimit: 2})
	require.NoError(t, err)
	requireIntact(t, ctx, te.Engine, "monapp", "reader", PresetRead, 2)
	require.Equal(t, n+1, loGrants(t, ctx, te, "monapp.reader"), "all the owner's, not other_owner's")

	superExec(t, ctx, te.Engine, "monapp",
		`GRANT SELECT ON LARGE OBJECT 910001 TO outsider WITH GRANT OPTION`,
		`SET ROLE outsider`, `GRANT SELECT ON LARGE OBJECT 910001 TO "monapp.reader"`, `RESET ROLE`)
	require.NoError(t, te.UpdateAccount(ctx, "monapp", AccountSpec{Name: "reader", Preset: PresetCustom, ConnLimit: 2,
		Tables: []TableGrant{{TableRef: TableRef{"public", "t"}, Select: true}}}))
	requireIntact(t, ctx, te.Engine, "monapp", "reader", PresetCustom, 2)
	require.Zero(t, loGrants(t, ctx, te, "monapp.reader"), "rights of the owner and of the third party removed")

	require.NoError(t, te.UpdateAccount(ctx, "monapp", AccountSpec{Name: "reader", Preset: PresetWrite, ConnLimit: 2}))
	requireIntact(t, ctx, te.Engine, "monapp", "reader", PresetWrite, 2)
	require.Equal(t, n+1, loGrants(t, ctx, te, "monapp.reader"))
}

// --- m1, m4: marker errors and SQLSTATE -----------------------------------------

func TestScrubAccountErr_KeepsPoolerAndSQLState(t *testing.T) {
	err := scrubAccountErr(fmt.Errorf("cut: %w", ErrPoolerUnreachable))
	require.ErrorIs(t, err, ErrPoolerUnreachable)

	src := &pgconn.PgError{Code: "42P01", Message: `relation "secret" does not exist`, Detail: "secret detail", Where: "here"}
	for _, err := range []error{scrubAccountErr(fmt.Errorf("step: %w", src)), scrubAccountErr(scrubAccountErr(src))} {
		var got *pgconn.PgError
		require.True(t, errors.As(err, &got), "SQLSTATE kept")
		require.Equal(t, "42P01", got.Code)
		require.Empty(t, got.Message)
		require.Empty(t, got.Detail)
		require.Empty(t, got.Where)
	}
	// Only the code: the cleaned message does not change.
	err = scrubAccountErr(fmt.Errorf("step: %w", src), "secret")
	require.False(t, strings.Contains(err.Error(), "secret"), err.Error())
	require.ErrorIs(t, scrubAccountErr(scrubAccountErr(&pgconn.PgError{Code: "55P03"})), ErrAccountBusy)
}

// m3: the engine's error texts speak plainly (imperative, no "please", no third person), like the others.
func TestAccountErrorsSecondPerson(t *testing.T) {
	for _, e := range []error{ErrAccountBusy, ErrAccountDeleting, ErrAccountLoginRemoved, ErrAccountUnsafe, ErrWarningNotFound} {
		for _, w := range []string{"please", "the user", "kindly", "one must", "one should"} {
			require.NotContains(t, e.Error(), w, e.Error())
		}
	}
}
