package engine

// Task 3 of the "Accounts of a database" plan: regenerate the password of an
// account, delete an account, delete a database with its accounts.

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"
)

func (r *recordingPooler) KillUserClients(ctx context.Context, user string) error {
	r.note("killuser:" + user)
	if r.failKillUser != nil {
		return r.failKillUser
	}
	return r.Pooler.KillUserClients(ctx, user)
}

// wholeBaseKills: KillDatabase calls noted (cutting the whole database).
func (r *recordingPooler) wholeBaseKills() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for _, c := range r.calls {
		if strings.HasPrefix(c, "kill:") {
			out = append(out, c)
		}
	}
	return out
}

func (r *recordingPooler) has(call string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Contains(r.calls, call)
}

// managedAccounts: roles <database>.* that carry the database marker.
func managedAccounts(t *testing.T, ctx context.Context, e *testEngine, base string) []string {
	t.Helper()
	rows, err := e.admin.Query(ctx, `SELECT rolname, COALESCE(shobj_description(oid, 'pg_authid'), '') FROM pg_roles
WHERE left(rolname, length($1::text) + 1) = $1::text || '.' ORDER BY 1`, base)
	require.NoError(t, err)
	type rc struct{ role, comment string }
	all, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (rc, error) {
		var x rc
		return x, r.Scan(&x.role, &x.comment)
	})
	require.NoError(t, err)
	var out []string
	for _, x := range all {
		if b, _, ok := parseAccountComment(x.comment); ok && b == base {
			out = append(out, x.role)
		}
	}
	return out
}

// loginRoles: roles <database>.* able to log in.
func loginRoles(t *testing.T, ctx context.Context, e *testEngine, base string) []string {
	t.Helper()
	rows, err := e.admin.Query(ctx, `SELECT rolname FROM pg_roles
WHERE left(rolname, length($1::text) + 1) = $1::text || '.' AND rolcanlogin ORDER BY 1`, base)
	require.NoError(t, err)
	out, err := pgx.CollectRows(rows, pgx.RowTo[string])
	require.NoError(t, err)
	return out
}

// --- waitBaseTransactions -----------------------------------------------------

// fakeQueryer fails on every query, like a connection whose context
// has expired.
type fakeQueryer struct{ err error }

func (f fakeQueryer) Query(context.Context, string, ...any) (pgx.Rows, error) { return nil, f.err }
func (f fakeQueryer) QueryRow(context.Context, string, ...any) pgx.Row        { return errRow{f.err} }

type errRow struct{ err error }

func (r errRow) Scan(...any) error { return r.err }

// The operation timeout expires during the first read of
// pg_stat_activity: ErrAccountBusy, not a bare context error.
func TestWaitBaseTransactions_DeadlineDuringListingIsBusy(t *testing.T) {
	expired, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	err := waitBaseTransactions(expired, fakeQueryer{err: context.DeadlineExceeded})
	require.ErrorIs(t, err, ErrAccountBusy)

	// Without expiry, the error is returned as is (not "busy").
	err = waitBaseTransactions(context.Background(), fakeQueryer{err: errors.New("connection lost")})
	require.Error(t, err)
	require.NotErrorIs(t, err, ErrAccountBusy)
}

// --- KillUserClients ----------------------------------------------------------

// The fake poolers of the tests implement KillUserClients.
func TestFakePoolers_KillUserClients(t *testing.T) {
	var _ Pooler = (*fakePooler)(nil)
	f := &fakePooler{}
	require.NoError(t, f.KillUserClients(context.Background(), "monapp.reader"))
	require.Equal(t, []string{"killuser:monapp.reader"}, f.calls)
}

// On the real PgBouncer: only the user's clients are cut, on
// the database as on the alias; with no client, it is not an error.
func TestPooler_KillUserClients_Integration(t *testing.T) {
	p := startProbe(t)
	ctx := p.ctx
	owner := p.mustDial(t, probeBase, p.ownerPw, probeBase)
	ownerSession := p.mustDial(t, probeBase, p.ownerPw, probeBase+MigrateSuffix)
	a := p.mustDial(t, probeAccount, probeAccountP, probeBase)
	b := p.mustDial(t, probeAccount, probeAccountP, probeBase+MigrateSuffix)
	execAll(t, ctx, a, `BEGIN`, `SELECT 1`) // holds a server connection
	for _, c := range []*pgx.Conn{owner, ownerSession, a, b} {
		require.NoError(t, alive(ctx, c))
	}
	con := p.console(t)
	require.Len(t, clientsOf(t, ctx, con, probeAccount), 2)

	require.NoError(t, p.pooler.KillUserClients(ctx, probeAccount))
	require.Error(t, alive(ctx, a))
	require.Error(t, alive(ctx, b))
	require.NoError(t, alive(ctx, owner))
	require.NoError(t, alive(ctx, ownerSession))
	require.Empty(t, clientsOf(t, ctx, con, probeAccount))
	require.Len(t, clientsOf(t, ctx, con, probeBase), 2)

	require.NoError(t, p.pooler.KillUserClients(ctx, probeAccount), "no client: not an error")
	require.NoError(t, p.pooler.KillUserClients(ctx, "unknown.person"))
	require.Error(t, p.pooler.KillUserClients(ctx, ""))
}

// --- Regenerate the password ---------------------------------------------------

// The application (owner, through the pooler) stays connected; the
// account's connections (pooler, session alias, direct) are cut;
// the old password no longer connects, the new one does.
func TestAccountResetPassword_ThroughPooler_Integration(t *testing.T) {
	p := startProbe(t)
	ctx := p.ctx
	rp := &recordingPooler{Pooler: p.pooler}
	p.pooler = rp
	app := p.mustDial(t, probeBase, p.ownerPw, probeBase)
	appSession := p.mustDial(t, probeBase, p.ownerPw, probeBase+MigrateSuffix)
	execAll(t, ctx, app, `CREATE TABLE public.kept (id int)`, `INSERT INTO public.kept VALUES (1)`)
	old, err := p.CreateAccount(ctx, probeBase, AccountSpec{Name: "reader", Preset: PresetRead, ConnLimit: 4})
	require.NoError(t, err)
	viaPool := mustDialURL(t, ctx, old.AppURL)
	// Client in transaction mode with no transaction: it holds no
	// server connection, only KillUserClients cuts it.
	idle := mustDialURL(t, ctx, old.AppURL)
	viaSession := mustDialURL(t, ctx, old.SessionURL)
	direct := connect(t, ctx, directDSN(t, p.stack, old.Role, old.Password, probeBase))
	execAll(t, ctx, viaPool, `BEGIN`, `SELECT * FROM public.kept`)

	creds, err := p.ResetAccountPassword(ctx, probeBase, "reader")
	require.NoError(t, err)
	require.Equal(t, old.Role, creds.Role)
	require.NotEmpty(t, creds.Password)
	require.NotEqual(t, old.Password, creds.Password)
	require.Contains(t, creds.AppURL, probeBase+"?")

	for name, c := range map[string]*pgx.Conn{"pooler": viaPool, "idle pooler": idle, "alias": viaSession, "direct": direct} {
		require.Error(t, alive(ctx, c), "connection %s of the account not cut", name)
	}
	execAll(t, ctx, app, `INSERT INTO public.kept VALUES (2)`)
	require.NoError(t, alive(ctx, appSession))
	require.True(t, rp.has("killuser:"+old.Role))
	require.Empty(t, rp.wholeBaseKills(), "the whole database must not be cut")

	_, err = dialURL(ctx, old.AppURL)
	require.Error(t, err, "the old password must be refused")
	c := mustDialURL(t, ctx, creds.AppURL)
	execAll(t, ctx, c, `SELECT * FROM public.kept`)
	mustDialURL(t, ctx, creds.SessionURL)
	requireIntact(t, ctx, p.Engine, probeBase, "reader", PresetRead, 4)
}

// Refusal: invalid name, unknown account or without the database marker,
// Unsafe account (regeneration) or superuser (deletion).
func TestAccountResetDelete_Refusals_Integration(t *testing.T) {
	te, ctx := openEngine(t, nil)
	_, err := te.Create(ctx, "monapp", CreateOptions{})
	require.NoError(t, err)
	_, err = te.Create(ctx, "other", CreateOptions{})
	require.NoError(t, err)

	_, err = te.ResetAccountPassword(ctx, "monapp", "Bad")
	require.ErrorIs(t, err, ErrInvalidAccountName)
	require.ErrorIs(t, te.DeleteAccount(ctx, "monapp", "Bad"), ErrInvalidAccountName)
	_, err = te.ResetAccountPassword(ctx, "unknown", "reader")
	require.ErrorIs(t, err, ErrProjectNotFound)

	_, err = te.ResetAccountPassword(ctx, "monapp", "absent")
	require.ErrorIs(t, err, ErrAccountNotFound)
	require.ErrorIs(t, te.DeleteAccount(ctx, "monapp", "absent"), ErrAccountNotFound)

	// Role with the prefix but no marker, or marked for another database: not ours.
	exec(t, ctx, te.admin,
		`CREATE ROLE "monapp.foreign" LOGIN PASSWORD 'foreign-password'`,
		`CREATE ROLE "monapp.elsewhere" LOGIN PASSWORD 'elsewhere-password'`,
		`COMMENT ON ROLE "monapp.elsewhere" IS 'basalith-account:v2:autre:read'`)
	for _, n := range []string{"foreign", "elsewhere"} {
		_, err = te.ResetAccountPassword(ctx, "monapp", n)
		require.ErrorIs(t, err, ErrAccountNotFound, n)
		require.ErrorIs(t, te.DeleteAccount(ctx, "monapp", n), ErrAccountNotFound, n)
		require.True(t, canLogin(t, ctx, te, "monapp."+n), n)
	}

	// Unsafe (CREATEDB): regeneration refused, deletion allowed.
	for _, n := range []string{"risky", "master"} {
		_, err := te.CreateAccount(ctx, "monapp", AccountSpec{Name: n, Preset: PresetRead, ConnLimit: 2})
		require.NoError(t, err)
	}
	exec(t, ctx, te.admin, `ALTER ROLE "monapp.risky" CREATEDB`, `ALTER ROLE "monapp.master" SUPERUSER`)
	before := storedPassword(t, ctx, te.admin, "monapp.risky")
	_, err = te.ResetAccountPassword(ctx, "monapp", "risky")
	require.ErrorIs(t, err, ErrAccountUnsafe)
	require.Equal(t, before, storedPassword(t, ctx, te.admin, "monapp.risky"), "password unchanged")
	require.NoError(t, te.DeleteAccount(ctx, "monapp", "risky"))
	require.False(t, roleExists(t, ctx, te.admin, "monapp.risky"))

	// Superuser: neither one nor the other, nothing changes.
	_, err = te.ResetAccountPassword(ctx, "monapp", "master")
	require.ErrorIs(t, err, ErrAccountUnsafe)
	require.ErrorIs(t, te.DeleteAccount(ctx, "monapp", "master"), ErrAccountUnsafe)
	require.True(t, canLogin(t, ctx, te, "monapp.master"))
	// ... and the database that carries it cannot be deleted as long as it is one.
	require.ErrorIs(t, te.Delete(ctx, "monapp"), ErrAccountUnsafe)
	require.True(t, te.dbExists(t, ctx, "monapp"))
	exec(t, ctx, te.admin, `ALTER ROLE "monapp.master" NOSUPERUSER`)
	require.NoError(t, te.DeleteAccount(ctx, "monapp", "master"))
}

// Once the password is changed, the credentials are returned even if the
// cut fails; the error does not contain the password.
func TestAccountResetPassword_CredentialsOnCutFailure_Integration(t *testing.T) {
	te, ctx := openEngine(t, nil)
	_, err := te.Create(ctx, "monapp", CreateOptions{})
	require.NoError(t, err)
	_, err = te.CreateAccount(ctx, "monapp", AccountSpec{Name: "reader", Preset: PresetRead, ConnLimit: 2})
	require.NoError(t, err)
	te.pooler = &recordingPooler{Pooler: te.pooler, failKillUser: errors.New("console unreachable")}

	creds, err := te.ResetAccountPassword(ctx, "monapp", "reader")
	require.Error(t, err)
	require.Contains(t, err.Error(), "password changed")
	require.NotEmpty(t, creds.Password)
	require.NotContains(t, err.Error(), creds.Password)
	connect(t, ctx, directDSN(t, te.stack, creds.Role, creds.Password, "monapp"))
}

// --- Delete an account --------------------------------------------------------

// The account is cut (pooler, alias, direct), its rights, default privileges and
// objects disappear, including in another database; the role
// no longer exists; the application stays connected.
func TestAccountDelete_ThroughPooler_Integration(t *testing.T) {
	p := startProbe(t)
	ctx := p.ctx
	rp := &recordingPooler{Pooler: p.pooler}
	p.pooler = rp
	_, err := p.Create(ctx, "other", CreateOptions{})
	require.NoError(t, err)
	app := p.mustDial(t, probeBase, p.ownerPw, probeBase)
	appSession := p.mustDial(t, probeBase, p.ownerPw, probeBase+MigrateSuffix)
	execAll(t, ctx, app, `CREATE TABLE public.kept (id int)`, `SELECT lo_from_bytea(0, 'x')`)
	creds, err := p.CreateAccount(ctx, probeBase, AccountSpec{Name: "writer", Preset: PresetWrite, ConnLimit: 4})
	require.NoError(t, err)
	role := pgx.Identifier{creds.Role}.Sanitize()
	// Outside the console: an owned object (Unsafe, deletion allowed) and
	// rights in another database.
	superExec(t, ctx, p.Engine, probeBase, `CREATE TABLE public.account_table (id int)`, `ALTER TABLE public.account_table OWNER TO `+role)
	superExec(t, ctx, p.Engine, "other", `GRANT CONNECT ON DATABASE other TO `+role, `CREATE TABLE public.t (id int)`, `GRANT SELECT ON public.t TO `+role,
		`CREATE TABLE public.account_object (id int)`, `ALTER TABLE public.account_object OWNER TO `+role)
	require.True(t, accountsByName(t, ctx, p.Engine, probeBase)["writer"].Unsafe)
	superOther := func(q string) string {
		c, err := p.connectDB(ctx, "other")
		require.NoError(t, err)
		defer func() { _ = c.Close(ctx) }()
		var v string
		require.NoError(t, c.QueryRow(ctx, q).Scan(&v))
		return v
	}
	const ownerOfObj = `SELECT pg_get_userbyid(relowner)::text FROM pg_class WHERE relname = 'account_object'`

	// Object owned in another database: refused, nothing changes (never any
	// transfer of objects to another owner).
	err = p.DeleteAccount(ctx, probeBase, "writer")
	require.ErrorIs(t, err, ErrAccountManualFix)
	require.Contains(t, err.Error(), "in database other")
	require.True(t, canLogin(t, ctx, p.testEngine, creds.Role))
	require.Equal(t, creds.Role, superOther(ownerOfObj))
	require.False(t, accountsByName(t, ctx, p.Engine, probeBase)["writer"].Deleting)
	require.ErrorIs(t, p.Delete(ctx, probeBase), ErrAccountManualFix, "the database neither")
	require.True(t, p.dbExists(t, ctx, probeBase))
	require.True(t, canLogin(t, ctx, p.testEngine, creds.Role))

	// Owned database (shared object): refused the same way.
	exec(t, ctx, p.admin, `CREATE DATABASE account_db OWNER `+role)
	err = p.DeleteAccount(ctx, probeBase, "writer")
	require.ErrorIs(t, err, ErrAccountManualFix)
	require.Contains(t, err.Error(), "shared object(s)")
	require.True(t, canLogin(t, ctx, p.testEngine, creds.Role))
	exec(t, ctx, p.admin, `DROP DATABASE account_db`)

	// Once the object is returned, only the right remains in other: deleted.
	superExec(t, ctx, p.Engine, "other", `ALTER TABLE public.account_object OWNER TO other`)

	viaPool := mustDialURL(t, ctx, creds.AppURL)
	idle := mustDialURL(t, ctx, creds.AppURL)
	viaSession := mustDialURL(t, ctx, creds.SessionURL)
	direct := connect(t, ctx, directDSN(t, p.stack, creds.Role, creds.Password, probeBase))
	execAll(t, ctx, viaPool, `BEGIN`, `SELECT * FROM public.kept`)

	require.NoError(t, p.DeleteAccount(ctx, probeBase, "writer"))
	// No session of the account anymore: DROP OWNED waited for their end.
	var sessions int
	require.NoError(t, p.admin.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity WHERE usename = $1`, creds.Role).Scan(&sessions))
	require.Zero(t, sessions)

	for name, c := range map[string]*pgx.Conn{"pooler": viaPool, "idle pooler": idle, "alias": viaSession, "direct": direct} {
		require.Error(t, alive(ctx, c), "connection %s of the account not cut", name)
	}
	execAll(t, ctx, app, `INSERT INTO public.kept VALUES (1)`)
	require.NoError(t, alive(ctx, appSession))
	require.True(t, rp.has("killuser:"+creds.Role))
	require.Empty(t, rp.wholeBaseKills())

	require.False(t, roleExists(t, ctx, p.admin, creds.Role))
	_, err = dialURL(ctx, creds.AppURL)
	require.Error(t, err)
	var owned int
	superQuery := func(db, q string) int {
		c, err := p.connectDB(ctx, db)
		require.NoError(t, err)
		defer func() { _ = c.Close(ctx) }()
		var n int
		require.NoError(t, c.QueryRow(ctx, q).Scan(&n))
		return n
	}
	owned = superQuery(probeBase, `SELECT count(*) FROM pg_class WHERE relname = 'account_table'`)
	require.Zero(t, owned, "account object deleted by DROP OWNED")
	require.Zero(t, superQuery(probeBase, `SELECT count(*) FROM pg_default_acl WHERE defaclacl::text LIKE '%monapp.writer%'`))
	require.NotContains(t, accountsByName(t, ctx, p.Engine, probeBase), "writer")
	// The right in other left with the role (no orphan grantee).
	require.Equal(t, "0", superOther(`SELECT count(*)::text FROM pg_class c, aclexplode(c.relacl) a
WHERE c.relname = 't' AND a.grantee NOT IN (SELECT oid FROM pg_roles)`))
	require.Equal(t, "other", superOther(ownerOfObj))

	// An account of the same name is recreated, inheriting nothing.
	_, err = p.CreateAccount(ctx, probeBase, AccountSpec{Name: "writer", Preset: PresetRead, ConnLimit: 2})
	require.NoError(t, err)
	requireIntact(t, ctx, p.Engine, probeBase, "writer", PresetRead, 2)
}

// --- Delete a database --------------------------------------------------------

// Delete deletes the marked accounts of the database; a role with the prefix but no
// marker is not touched.
func TestDelete_RemovesAccounts_Integration(t *testing.T) {
	te, ctx := openEngine(t, nil)
	_, err := te.Create(ctx, "monapp", CreateOptions{})
	require.NoError(t, err)
	var conns []*pgx.Conn
	for _, n := range []string{"reader", "writer"} {
		creds, err := te.CreateAccount(ctx, "monapp", AccountSpec{Name: n, Preset: PresetRead, ConnLimit: 2})
		require.NoError(t, err)
		conns = append(conns, connect(t, ctx, directDSN(t, te.stack, creds.Role, creds.Password, "monapp")))
	}
	exec(t, ctx, te.admin, `CREATE ROLE "monapp.foreign" LOGIN PASSWORD 'foreign-password'`)
	var order []string
	te.beforeStep = func(s string) { order = append(order, s) }

	require.NoError(t, te.Delete(ctx, "monapp"))
	te.beforeStep = nil
	require.Empty(t, managedAccounts(t, ctx, te, "monapp"))
	require.Equal(t, []string{"monapp.foreign"}, loginRoles(t, ctx, te, "monapp"))
	for _, c := range conns {
		require.Error(t, alive(ctx, c))
	}
	require.Less(t, slices.Index(order, stepDropAccounts), slices.Index(order, stepDropRole), "accounts before the owner: %v", order)
}

// Delete interrupted after the accounts (owner's role locked), or
// in the middle of the accounts (an account locked): a new deletion
// finishes, leaving no account able to log in.
func TestDelete_AccountsResume_Integration(t *testing.T) {
	shortLockTimeout(t)
	te, ctx := openEngine(t, nil)
	for _, base := range []string{"monapp", "monapp2"} {
		_, err := te.Create(ctx, base, CreateOptions{})
		require.NoError(t, err)
		for _, n := range []string{"reader", "writer"} {
			_, err := te.CreateAccount(ctx, base, AccountSpec{Name: n, Preset: PresetWrite, ConnLimit: 2})
			require.NoError(t, err)
		}
	}

	// 1. After the accounts: the owner's role is locked.
	holder := connect(t, ctx, te.stack.AdminDSN)
	te.beforeStep = func(s string) {
		if s == stepDropRole {
			exec(t, ctx, holder, `BEGIN`, `GRANT CONNECT ON DATABASE postgres TO monapp`)
		}
	}
	err := te.Delete(ctx, "monapp")
	te.beforeStep = nil
	require.Error(t, err)
	require.Contains(t, err.Error(), "run the operation again")
	require.Empty(t, managedAccounts(t, ctx, te, "monapp"), "accounts deleted before the owner")
	exec(t, ctx, holder, `ROLLBACK`)
	require.NoError(t, te.Delete(ctx, "monapp"))
	require.False(t, roleExists(t, ctx, te.admin, "monapp"))
	require.Empty(t, loginRoles(t, ctx, te, "monapp"))

	// 2. In the middle of the accounts: monapp2.reader is locked.
	exec(t, ctx, holder, `BEGIN`, `GRANT CONNECT ON DATABASE postgres TO "monapp2.reader"`)
	err = te.Delete(ctx, "monapp2")
	require.Error(t, err)
	require.Contains(t, err.Error(), "run the operation again")
	require.Contains(t, err.Error(), "monapp2.reader")
	require.False(t, te.dbExists(t, ctx, "monapp2"))
	exec(t, ctx, holder, `ROLLBACK`)
	require.NoError(t, te.Delete(ctx, "monapp2"))
	require.Empty(t, managedAccounts(t, ctx, te, "monapp2"))
	require.Empty(t, loginRoles(t, ctx, te, "monapp2"))
	require.False(t, roleExists(t, ctx, te.admin, "monapp2"))
}

// A role with the prefix but no marker that holds a lock on the database prevents its
// deletion: the error names it, without its password.
func TestDelete_ForeignPrefixedRoleNamed_Integration(t *testing.T) {
	shortLockTimeout(t)
	te, ctx := openEngine(t, nil)
	_, err := te.Create(ctx, "monapp", CreateOptions{})
	require.NoError(t, err)
	const pw = "foreign-password"
	exec(t, ctx, te.admin, `CREATE ROLE "monapp.foreign" LOGIN PASSWORD '`+pw+`'`,
		`CREATE DATABASE tierce`, `GRANT CONNECT ON DATABASE tierce TO "monapp.foreign"`)
	holder := connect(t, ctx, directDSN(t, te.stack, "monapp.foreign", pw, "tierce"))
	exec(t, ctx, holder, `BEGIN`, `ALTER ROLE "monapp.foreign" IN DATABASE monapp SET work_mem = '2MB'`)

	err = te.Delete(ctx, "monapp")
	require.Error(t, err)
	require.Contains(t, err.Error(), "monapp.foreign")
	require.NotContains(t, err.Error(), pw)
	exec(t, ctx, holder, `ROLLBACK`)
	require.NoError(t, te.Delete(ctx, "monapp"))
}

// --- Fix round 1 --------------------------------------------------------------

// I1: an account that cannot be deleted with its database (right in another
// database) loses its marker: a database recreated with the same name does not take it over.
func TestDelete_RetiredAccountNotResurrected_Integration(t *testing.T) {
	te, ctx := openEngine(t, nil)
	for _, b := range []string{"monapp", "other"} {
		_, err := te.Create(ctx, b, CreateOptions{})
		require.NoError(t, err)
	}
	_, err := te.CreateAccount(ctx, "monapp", AccountSpec{Name: "reader", Preset: PresetRead, ConnLimit: 2})
	require.NoError(t, err)
	superExec(t, ctx, te.Engine, "other", `CREATE TABLE public.t (id int)`, `GRANT SELECT ON public.t TO "monapp.reader"`)

	require.NoError(t, te.Delete(ctx, "monapp"))
	require.True(t, roleExists(t, ctx, te.admin, "monapp.reader"), "kept: a right in other depends on it")
	require.False(t, canLogin(t, ctx, te, "monapp.reader"))
	require.Empty(t, managedAccounts(t, ctx, te, "monapp"), "no more account marker")

	_, err = te.Create(ctx, "monapp", CreateOptions{})
	require.NoError(t, err)
	accts, err := te.ListAccounts(ctx, "monapp")
	require.NoError(t, err)
	require.Empty(t, accts)
	err = te.UpdateAccount(ctx, "monapp", AccountSpec{Name: "reader", Preset: PresetRead, ConnLimit: 2})
	require.ErrorIs(t, err, ErrAccountNotFound)
	require.False(t, canLogin(t, ctx, te, "monapp.reader"))
	_, err = te.CreateAccount(ctx, "monapp", AccountSpec{Name: "reader", Preset: PresetRead, ConnLimit: 2})
	require.ErrorIs(t, err, ErrAccountExists)
}

// I2: a half-deleted account (disabled, not yet deleted) is neither
// regenerated nor modified; DeleteAccount finishes it.
func TestAccount_HalfDeleted_Integration(t *testing.T) {
	shortLockTimeout(t)
	te, ctx := openEngine(t, nil)
	_, err := te.Create(ctx, "monapp", CreateOptions{})
	require.NoError(t, err)
	_, err = te.CreateAccount(ctx, "monapp", AccountSpec{Name: "reader", Preset: PresetRead, ConnLimit: 2})
	require.NoError(t, err)

	// Deletion stopped after NOLOGIN: DROP ROLE waits for a lock.
	holder := connect(t, ctx, te.stack.AdminDSN)
	exec(t, ctx, holder, `BEGIN`, `GRANT CONNECT ON DATABASE postgres TO "monapp.reader"`)
	err = te.DeleteAccount(ctx, "monapp", "reader")
	require.Error(t, err)
	require.Contains(t, err.Error(), "run the deletion again")
	exec(t, ctx, holder, `ROLLBACK`)
	require.True(t, roleExists(t, ctx, te.admin, "monapp.reader"))
	require.False(t, canLogin(t, ctx, te, "monapp.reader"))
	require.True(t, accountsByName(t, ctx, te.Engine, "monapp")["reader"].Deleting, "deletion in progress is visible")

	_, err = te.ResetAccountPassword(ctx, "monapp", "reader")
	require.ErrorIs(t, err, ErrAccountDeleting)
	require.False(t, canLogin(t, ctx, te, "monapp.reader"))
	err = te.UpdateAccount(ctx, "monapp", AccountSpec{Name: "reader", Preset: PresetWrite, ConnLimit: 2})
	require.ErrorIs(t, err, ErrAccountDeleting)
	require.Contains(t, err.Error(), "deletion in progress")
	require.False(t, canLogin(t, ctx, te, "monapp.reader"), "UpdateAccount does not give LOGIN back")

	require.NoError(t, te.DeleteAccount(ctx, "monapp", "reader"))
	require.False(t, roleExists(t, ctx, te.admin, "monapp.reader"))
}

// M3: SHOW CLIENTS without an id or user column: error, not "no client".
func TestClientIDsFrom(t *testing.T) {
	ids, err := clientIDsFrom([]string{"type", "user", "id"},
		[][]any{{"C", "monapp.reader", "7"}, {"C", "monapp", "8"}, {"C", "monapp.reader", int64(9)}}, "monapp.reader")
	require.NoError(t, err)
	require.Equal(t, []int{7, 9}, ids)
	_, err = clientIDsFrom([]string{"user"}, nil, "monapp.reader")
	require.Error(t, err)
	_, err = clientIDsFrom([]string{"id"}, nil, "monapp.reader")
	require.Error(t, err)
	_, err = clientIDsFrom([]string{"user", "id"}, [][]any{{"monapp.reader", "x"}}, "monapp.reader")
	require.Error(t, err)
}

// M5: on the resume path, a superuser account does not prevent
// removing the others; the error names it, and the deletion finishes once
// the account is set back to NOSUPERUSER.
func TestDelete_SuperuserAccountOnResume_Integration(t *testing.T) {
	te, ctx := openEngine(t, nil)
	_, err := te.Create(ctx, "monapp", CreateOptions{})
	require.NoError(t, err)
	for _, n := range []string{"reader", "master"} {
		_, err := te.CreateAccount(ctx, "monapp", AccountSpec{Name: n, Preset: PresetRead, ConnLimit: 2})
		require.NoError(t, err)
	}
	te.beforeStep = func(s string) {
		if s == stepDropAccounts {
			exec(t, ctx, te.admin, `ALTER ROLE "monapp.master" SUPERUSER`)
		}
	}
	err = te.Delete(ctx, "monapp")
	te.beforeStep = nil
	require.ErrorIs(t, err, ErrAccountUnsafe)
	require.Contains(t, err.Error(), "monapp.master")
	require.False(t, te.dbExists(t, ctx, "monapp"))
	require.False(t, roleExists(t, ctx, te.admin, "monapp.reader"), "the other accounts are removed")
	require.Equal(t, []string{"monapp.master"}, managedAccounts(t, ctx, te, "monapp"))

	exec(t, ctx, te.admin, `ALTER ROLE "monapp.master" NOSUPERUSER`)
	require.NoError(t, te.Delete(ctx, "monapp"))
	require.Empty(t, managedAccounts(t, ctx, te, "monapp"))
	require.Empty(t, loginRoles(t, ctx, te, "monapp"))
	require.False(t, roleExists(t, ctx, te.admin, "monapp"))
}

// --- Fix round 3 --------------------------------------------------------------

// An object appears outside the database between the Delete check and the
// removal of the accounts: the blocked account is still disabled (NOLOGIN,
// deletion in progress) and cut, nothing is destroyed in other; the other
// account is deleted; the resume finishes once the object is returned.
func TestDelete_BlockedAccountDisabledAfterBaseGone_Integration(t *testing.T) {
	te, ctx := openEngine(t, nil)
	for _, b := range []string{"monapp", "other"} {
		_, err := te.Create(ctx, b, CreateOptions{})
		require.NoError(t, err)
	}
	var blockedConn *pgx.Conn
	for _, n := range []string{"blocked", "free"} {
		creds, err := te.CreateAccount(ctx, "monapp", AccountSpec{Name: n, Preset: PresetRead, ConnLimit: 2})
		require.NoError(t, err)
		if n == "blocked" {
			superExec(t, ctx, te.Engine, "other", `GRANT CONNECT ON DATABASE other TO "monapp.blocked"`)
			blockedConn = connect(t, ctx, directDSN(t, te.stack, creds.Role, creds.Password, "other"))
		}
	}
	te.beforeStep = func(s string) {
		if s == stepDropAccounts {
			superExec(t, ctx, te.Engine, "other", `CREATE TABLE public.of_blocked (id int)`, `ALTER TABLE public.of_blocked OWNER TO "monapp.blocked"`)
		}
	}
	err := te.Delete(ctx, "monapp")
	te.beforeStep = nil
	require.ErrorIs(t, err, ErrAccountManualFix)
	require.Contains(t, err.Error(), "in database other")
	require.False(t, te.dbExists(t, ctx, "monapp"))
	require.False(t, roleExists(t, ctx, te.admin, "monapp.free"))
	require.False(t, canLogin(t, ctx, te, "monapp.blocked"))
	require.Equal(t, deletingAccountComment("monapp"), roleComment(t, ctx, te, "monapp.blocked"))
	require.Error(t, alive(ctx, blockedConn), "session of the blocked account cut")
	ownerOf := func() string {
		c, err := te.connectDB(ctx, "other")
		require.NoError(t, err)
		defer func() { _ = c.Close(ctx) }()
		var o string
		require.NoError(t, c.QueryRow(ctx, `SELECT pg_get_userbyid(relowner)::text FROM pg_class WHERE relname = 'of_blocked'`).Scan(&o))
		return o
	}
	require.Equal(t, "monapp.blocked", ownerOf(), "nothing is destroyed or transferred in other")

	// Resume (deletePending): still blocked, still disabled.
	err = te.Delete(ctx, "monapp")
	require.ErrorIs(t, err, ErrAccountManualFix)
	require.False(t, canLogin(t, ctx, te, "monapp.blocked"))
	require.Equal(t, "monapp.blocked", ownerOf())

	superExec(t, ctx, te.Engine, "other", `ALTER TABLE public.of_blocked OWNER TO other`)
	require.NoError(t, te.Delete(ctx, "monapp"))
	require.Empty(t, loginRoles(t, ctx, te, "monapp"))
	require.Empty(t, managedAccounts(t, ctx, te, "monapp"))
	require.False(t, roleExists(t, ctx, te.admin, "monapp"))
}

func roleComment(t *testing.T, ctx context.Context, e *testEngine, role string) string {
	t.Helper()
	var c string
	require.NoError(t, e.admin.QueryRow(ctx, `SELECT COALESCE(shobj_description(oid, 'pg_authid'), '') FROM pg_roles WHERE rolname = $1`, role).Scan(&c))
	return c
}
