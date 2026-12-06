package engine

// Preliminary checks of the accounts of a database (plan "Accounts of a
// database", task 0). These tests pin down what the following tasks depend on,
// on the production stack: PgBouncer 1.24 with the poolersetup
// configuration (TLS required, hba.conf), Postgres 18.6.

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"net/url"
	"os"
	osexec "os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/moby/moby/api/types/container"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"

	"github.com/basalith/basalith/internal/testenv"
)

// Database, account (role with a dot, always quoted) and its password.
const (
	probeBase     = "monapp"
	probeAccount  = "monapp.backup"
	probeAccountP = "probe-account-password"
	// Console password in testenv (not exported).
	probeAdminPw = "pooler-admin-test-password"
)

// probeStack: TLS stack (production pooler configuration), an engine
// plugged into it, and the monapp database created by the engine (monapp_migrate
// alias included).
type probeStack struct {
	*testEngine
	ctx        context.Context
	confDir    string // host directory mounted on /etc/pgbouncer (read-only in the container)
	consoleDSN string // admin console, seen from 127.0.0.1 of the container
	// netCtr: postgres:18.7 container that shares the PgBouncer network
	// (console relay; pg_dump runs there, the pooler is at 127.0.0.1).
	netCtr  string
	ownerPw string
}

// startProbe starts the TLS stack, creates monapp through the engine and the
// account's role by hand (LOGIN, SCRAM, CONNECT on monapp only).
func startProbe(t *testing.T) *probeStack {
	t.Helper()
	if testing.Short() {
		t.Skip("integration test: skipped with -short")
	}
	tlsDir := t.TempDir()
	writeProbeCert(t, tlsDir)
	s := testenv.StartStackWith(t, testenv.Options{TLSDir: tlsDir})
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	t.Cleanup(cancel)

	consoleDSN, netCtr := probeConsoleRelay(t, ctx, s)
	pooler := NewPgBouncerPooler(s.ProjectsFile, consoleDSN, s.BackendHost, s.BackendPort)
	settings := testSettings(s)
	settings.SSLMode = "require"
	e, err := Open(ctx, s.AdminDSN, Secrets{AuthPassword: s.AuthPassword, ExplorerPassword: s.ExplorerPassword}, pooler, settings)
	require.NoError(t, err)
	t.Cleanup(e.Close)
	te := &testEngine{Engine: e, stack: s}
	admin, err := pgxpool.New(ctx, s.AdminDSN)
	require.NoError(t, err)
	t.Cleanup(admin.Close)
	te.admin = admin

	cr, err := e.Create(ctx, probeBase, CreateOptions{})
	require.NoError(t, err)

	role := pgx.Identifier{probeAccount}.Sanitize()
	for _, q := range []string{
		`CREATE ROLE ` + role + ` LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS NOINHERIT CONNECTION LIMIT 5 PASSWORD '` + probeAccountP + `'`,
		`GRANT CONNECT ON DATABASE ` + probeBase + ` TO ` + role,
	} {
		_, err := te.admin.Exec(ctx, q)
		require.NoError(t, err, q)
	}
	var stored string
	require.NoError(t, te.admin.QueryRow(ctx, `SELECT rolpassword FROM pg_authid WHERE rolname = $1`, probeAccount).Scan(&stored))
	require.True(t, strings.HasPrefix(stored, "SCRAM-SHA-256$"), "SCRAM verifier expected")

	out, err := osexec.CommandContext(ctx, "docker", "inspect", "-f",
		`{{range .Mounts}}{{if eq .Destination "/etc/pgbouncer"}}{{.Source}}{{end}}{{end}}`, s.PoolerContainerID).Output()
	require.NoError(t, err)
	confDir := strings.TrimSpace(string(out))
	require.FileExists(t, filepath.Join(confDir, "pgbouncer.ini"))

	return &probeStack{testEngine: te, ctx: ctx, confDir: confDir, consoleDSN: consoleDSN, netCtr: netCtr, ownerPw: cr.Password}
}

// poolerURL targets the pooler over TLS (sslmode=require, like the URL returned to
// accounts).
func (p *probeStack) poolerURL(user, pw, db string) string {
	u := url.URL{
		Scheme:   "postgresql",
		User:     url.UserPassword(user, pw),
		Host:     net.JoinHostPort(p.stack.PoolerHost, fmt.Sprint(p.stack.PoolerPort)),
		Path:     "/" + db,
		RawQuery: "sslmode=require",
	}
	return u.String()
}

// dial opens a connection through the pooler, without connect's immediate failure.
func (p *probeStack) dial(user, pw, db string) (*pgx.Conn, error) {
	cfg, err := pgx.ParseConfig(p.poolerURL(user, pw, db))
	if err != nil {
		return nil, err
	}
	cfg.ConnectTimeout = 10 * time.Second
	return pgx.ConnectConfig(p.ctx, cfg)
}

// mustDial is dial that fails the test, connection closed at the end of the test.
func (p *probeStack) mustDial(t *testing.T, user, pw, db string) *pgx.Conn {
	t.Helper()
	c, err := p.dial(user, pw, db)
	require.NoError(t, err, "%s on %s", user, db)
	t.Cleanup(func() { _ = c.Close(context.Background()) })
	return c
}

// console opens the admin console (simple protocol).
func (p *probeStack) console(t *testing.T) *pgx.Conn {
	t.Helper()
	cfg, err := pgx.ParseConfig(p.consoleDSN)
	require.NoError(t, err)
	cfg.DefaultQueryExecMode = pgx.QueryExecModeSimpleProtocol
	cfg.ConnectTimeout = 10 * time.Second
	c, err := pgx.ConnectConfig(p.ctx, cfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = c.Close(context.Background()) })
	return c
}

// consoleRows returns the rows of a SHOW command, column by column as
// text, and the list of columns.
func consoleRows(t *testing.T, ctx context.Context, c *pgx.Conn, cmd string) ([]string, []map[string]string) {
	t.Helper()
	rows, err := c.Query(ctx, cmd)
	require.NoError(t, err, cmd)
	defer rows.Close()
	var cols []string
	for _, f := range rows.FieldDescriptions() {
		cols = append(cols, f.Name)
	}
	var out []map[string]string
	for rows.Next() {
		vals, err := rows.Values()
		require.NoError(t, err)
		m := map[string]string{}
		for i, v := range vals {
			if v != nil {
				m[cols[i]] = fmt.Sprint(v)
			}
		}
		out = append(out, m)
	}
	require.NoError(t, rows.Err())
	return cols, out
}

func alive(ctx context.Context, c *pgx.Conn) error {
	var one int
	return c.QueryRow(ctx, `SELECT 1`).Scan(&one)
}

// clientsOf returns the SHOW CLIENTS clients of this user.
func clientsOf(t *testing.T, ctx context.Context, con *pgx.Conn, user string) []map[string]string {
	t.Helper()
	_, all := consoleRows(t, ctx, con, "SHOW CLIENTS")
	var out []map[string]string
	for _, c := range all {
		if c["user"] == user {
			out = append(out, c)
		}
	}
	return out
}

// (a) The role of an account, with a dot, passes hba.conf and pgbouncer.get_auth:
// connection through the pooler over TLS to the database and to its session alias.
func TestProbe_AccountRoleThroughPoolerTLS(t *testing.T) {
	p := startProbe(t)

	for _, db := range []string{probeBase, probeBase + MigrateSuffix} {
		c := p.mustDial(t, probeAccount, probeAccountP, db)
		var user, cur string
		require.NoError(t, c.QueryRow(p.ctx, `SELECT current_user, current_database()`).Scan(&user, &cur))
		require.Equal(t, probeAccount, user, db)
		require.Equal(t, probeBase, cur, db)
	}
	// The client-pooler link is over TLS: PgBouncer says so for each client.
	con := p.console(t)
	cl := clientsOf(t, p.ctx, con, probeAccount)
	require.Len(t, cl, 2)
	for _, c := range cl {
		require.True(t, strings.HasPrefix(c["tls"], "TLSv1."), "client %s without TLS: %q", c["database"], c["tls"])
	}

	// Without TLS, hba.conf refuses the account like any other role.
	cfg, err := pgx.ParseConfig(strings.Replace(p.poolerURL(probeAccount, probeAccountP, probeBase), "sslmode=require", "sslmode=disable", 1))
	require.NoError(t, err)
	cfg.ConnectTimeout = 10 * time.Second
	_, err = pgx.ConnectConfig(p.ctx, cfg)
	require.Error(t, err, "sslmode=disable must be refused")

	// Wrong password: refused.
	_, err = p.dial(probeAccount, "wrong", probeBase)
	require.Error(t, err)

	// New password: get_auth is read again at each connection (the old one
	// is refused, the new one accepted); a client already connected is not
	// reauthenticated and stays usable, hence the need for KILL_CLIENT.
	before := p.mustDial(t, probeAccount, probeAccountP, probeBase)
	_, err = p.admin.Exec(p.ctx, `ALTER ROLE `+pgx.Identifier{probeAccount}.Sanitize()+` PASSWORD 'new-probe-password'`)
	require.NoError(t, err)
	_, err = p.dial(probeAccount, probeAccountP, probeBase)
	require.Error(t, err, "the old password must be refused")
	p.mustDial(t, probeAccount, "new-probe-password", probeBase)
	require.NoError(t, alive(p.ctx, before), "the client opened before the change stays connected")
}

// (b) SHOW CLIENTS gives id and user; KILL_CLIENT <id> cuts that client only.
func TestProbe_KillClient(t *testing.T) {
	p := startProbe(t)
	owner := p.mustDial(t, probeBase, p.ownerPw, probeBase)
	ownerSession := p.mustDial(t, probeBase, p.ownerPw, probeBase+MigrateSuffix)
	victim := p.mustDial(t, probeAccount, probeAccountP, probeBase)
	sibling := p.mustDial(t, probeAccount, probeAccountP, probeBase)
	siblingSession := p.mustDial(t, probeAccount, probeAccountP, probeBase+MigrateSuffix)
	for _, c := range []*pgx.Conn{owner, ownerSession, victim, sibling, siblingSession} {
		require.NoError(t, alive(p.ctx, c))
	}
	// The victim has an open transaction: it holds a server connection.
	_, err := victim.Exec(p.ctx, `BEGIN`)
	require.NoError(t, err)
	var victimPID int
	require.NoError(t, victim.QueryRow(p.ctx, `SELECT pg_backend_pid()`).Scan(&victimPID))

	con := p.console(t)
	var version string
	require.NoError(t, con.QueryRow(p.ctx, "SHOW VERSION").Scan(&version))
	require.True(t, strings.HasPrefix(version, "PgBouncer 1.24."), version)

	cols, _ := consoleRows(t, p.ctx, con, "SHOW CLIENTS")
	t.Logf("SHOW CLIENTS columns: %v", cols)
	for _, col := range []string{"id", "user", "database", "state", "tls"} {
		require.Contains(t, cols, col)
	}

	// The victim cannot be identified by its port behind Docker
	// Desktop: on monapp (transaction mode), it is the only client of the
	// account tied to a server connection (link), its transaction being
	// open. On the alias (session mode), a client always keeps its own.
	cl := clientsOf(t, p.ctx, con, probeAccount)
	require.Len(t, cl, 3)
	var victimID string
	for _, c := range cl {
		if c["database"] == probeBase && c["link"] != "" {
			require.Empty(t, victimID, "a single client of the account on monapp must hold a server")
			victimID = c["id"]
		}
	}
	require.NotEmpty(t, victimID)
	_, err = strconv.Atoi(victimID)
	require.NoError(t, err, "integer id expected: %q", victimID)

	// Syntax: KILL_CLIENT <id>, integer without quotes.
	_, err = con.Exec(p.ctx, "KILL_CLIENT "+victimID)
	require.NoError(t, err)

	require.Error(t, alive(p.ctx, victim), "the targeted client must be cut")
	for name, c := range map[string]*pgx.Conn{
		"other client of the account":           sibling,
		"client of the account on the alias":    siblingSession,
		"application (transaction)":             owner,
		"application (session, alias _migrate)": ownerSession,
	} {
		require.NoError(t, alive(p.ctx, c), name)
	}
	left := clientsOf(t, p.ctx, con, probeAccount)
	require.Len(t, left, 2)
	for _, c := range left {
		require.NotEqual(t, victimID, c["id"])
	}
	require.Len(t, clientsOf(t, p.ctx, con, probeBase), 2)

	// The victim's server connection (transaction in progress) is closed
	// by PgBouncer, not returned to the pool.
	require.Eventually(t, func() bool {
		var n int
		return p.admin.QueryRow(p.ctx, `SELECT count(*) FROM pg_stat_activity WHERE pid = $1`, victimPID).Scan(&n) == nil && n == 0
	}, 10*time.Second, 100*time.Millisecond, "victim's Postgres session still open")

	// A client in session mode (_migrate alias, pg_dump's) is cut the
	// same way, without touching the account's other client or the application.
	var sessionID string
	for _, c := range left {
		if c["database"] == probeBase+MigrateSuffix {
			sessionID = c["id"]
		}
	}
	require.NotEmpty(t, sessionID)
	_, err = con.Exec(p.ctx, "KILL_CLIENT "+sessionID)
	require.NoError(t, err)
	require.Error(t, alive(p.ctx, siblingSession))
	require.NoError(t, alive(p.ctx, sibling))
	require.NoError(t, alive(p.ctx, owner))
	require.NoError(t, alive(p.ctx, ownerSession))

	// An unknown id (client gone between SHOW CLIENTS and KILL_CLIENT) is a
	// console error: "client not found", SQLSTATE 08P01.
	_, err = con.Exec(p.ctx, "KILL_CLIENT "+victimID)
	var pgErr *pgconn.PgError
	require.ErrorAs(t, err, &pgErr)
	require.Equal(t, "client not found", pgErr.Message)
	require.Equal(t, "08P01", pgErr.Code)
	// The console stays usable after this error.
	require.NoError(t, con.QueryRow(p.ctx, "SHOW VERSION").Scan(&version))
}

// waitUserCap sends RELOAD again until SHOW USERS gives this ceiling to
// this user (Docker Desktop propagates writes with a delay).
func waitUserCap(t *testing.T, ctx context.Context, con *pgx.Conn, user, want string) {
	t.Helper()
	require.Eventually(t, func() bool {
		if _, err := con.Exec(ctx, "RELOAD"); err != nil {
			return false
		}
		return userCap(t, ctx, con, user) == want
	}, 15*time.Second, 250*time.Millisecond, "ceiling of %s differs from %s", user, want)
}

// userCap returns max_user_client_connections from SHOW USERS ("" if absent).
func userCap(t *testing.T, ctx context.Context, con *pgx.Conn, user string) string {
	t.Helper()
	_, us := consoleRows(t, ctx, con, "SHOW USERS")
	for _, u := range us {
		if u["name"] == user {
			return u["max_user_client_connections"]
		}
	}
	return ""
}

// (c) Per-user client connection ceiling (PgBouncer 1.24).
// Nothing is enabled in production: the configuration is changed only in
// the test's throwaway stack.
func TestProbe_PerUserClientCap(t *testing.T) {
	p := startProbe(t)
	con := p.console(t)
	const exceeded = "client connections exceeded (max_user_client_connections)"

	_, cfg := consoleRows(t, p.ctx, con, "SHOW CONFIG")
	found := false
	for _, r := range cfg {
		if r["key"] == "max_user_client_connections" {
			found = true
			require.Equal(t, "0", r["value"])
			require.Equal(t, "yes", r["changeable"])
		}
	}
	require.True(t, found, "max_user_client_connections missing from SHOW CONFIG")
	cols, _ := consoleRows(t, p.ctx, con, "SHOW USERS")
	require.Contains(t, cols, "max_user_client_connections")
	require.Contains(t, cols, "current_client_connections")

	dialN := func(user, pw, db string, n int) (open []*pgx.Conn, last error) {
		for i := 0; i < n; i++ {
			c, err := p.dial(user, pw, db)
			if err != nil {
				last = err
				continue
			}
			t.Cleanup(func() { _ = c.Close(context.Background()) })
			open = append(open, c)
		}
		return open, last
	}

	// 1. The global setting applies to every user, application included:
	// unusable to cap a single account.
	_, err := con.Exec(p.ctx, "SET max_user_client_connections = 2")
	require.NoError(t, err)
	open, err := dialN(probeBase, p.ownerPw, probeBase, 3)
	require.Len(t, open, 2)
	require.ErrorContains(t, err, exceeded)
	var capErr *pgconn.PgError
	require.ErrorAs(t, err, &capErr)
	require.Equal(t, "08P01", capErr.Code)
	for _, c := range open {
		_ = c.Close(p.ctx)
	}
	_, err = con.Exec(p.ctx, "SET max_user_client_connections = 0")
	require.NoError(t, err)

	// 2. Per user: [users] section of pgbouncer.ini, here through an
	// included file (the console does not write pgbouncer.ini, which belongs to root).
	// The key is the role name as is, dot included, WITHOUT quotes:
	// "monapp.backup" = ... is a syntax error for PgBouncer.
	ini := filepath.Join(p.confDir, "pgbouncer.ini")
	orig, err := os.ReadFile(ini)
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.WriteFile(ini, orig, 0o644) })
	users := filepath.Join(filepath.Dir(p.stack.ProjectsFile), "users.ini")
	writeUsers := func(content string) {
		require.NoError(t, os.WriteFile(users, []byte(content), 0o644))
		require.NoError(t, os.Chmod(users, 0o644))
	}
	writeUsers(probeAccount + " = max_user_client_connections=2\n")
	require.NoError(t, os.WriteFile(ini, append(append([]byte{}, orig...),
		"\n[users]\n%include /etc/pgbouncer/aliases/users.ini\n"...), 0o644))
	waitUserCap(t, p.ctx, con, probeAccount, "2")

	// The ceiling applies to all the user's databases (database + alias),
	// authentication still goes through get_auth, the application is
	// not touched.
	a1 := p.mustDial(t, probeAccount, probeAccountP, probeBase)
	a2 := p.mustDial(t, probeAccount, probeAccountP, probeBase+MigrateSuffix)
	_, err = p.dial(probeAccount, probeAccountP, probeBase)
	require.ErrorContains(t, err, exceeded)
	_, err = p.dial(probeAccount, probeAccountP, probeBase+MigrateSuffix)
	require.ErrorContains(t, err, exceeded)
	open, err = dialN(probeBase, p.ownerPw, probeBase, 4)
	require.NoError(t, err)
	require.Len(t, open, 4)

	// The ceiling is checked before authentication: at the ceiling, even a
	// wrong password gets "exceeded".
	_, err = p.dial(probeAccount, "wrong", probeBase)
	require.ErrorContains(t, err, exceeded)

	// 3. Lowering the ceiling under the number of open clients does not cut them.
	writeUsers(probeAccount + " = max_user_client_connections=1\n")
	waitUserCap(t, p.ctx, con, probeAccount, "1")
	require.NoError(t, alive(p.ctx, a1))
	require.NoError(t, alive(p.ctx, a2))
	_ = a2.Close(p.ctx)

	// 4. Removing the line does NOT remove the ceiling: PgBouncer keeps the
	// last value read. (The file is indeed read again: the other user
	// shows up.)
	writeUsers("other.account = max_user_client_connections=3\n")
	waitUserCap(t, p.ctx, con, "other.account", "3")
	require.Equal(t, "1", userCap(t, p.ctx, con, probeAccount), "ceiling kept after removing the line")

	// 5. An explicit line at 0 removes it.
	writeUsers(probeAccount + " = max_user_client_connections=0\n")
	waitUserCap(t, p.ctx, con, probeAccount, "0")
	_ = a1.Close(p.ctx)
	open, err = dialN(probeAccount, probeAccountP, probeBase, 3)
	require.NoError(t, err)
	require.Len(t, open, 3)

	// 6. RELOAD answers without error even if the configuration does not load
	// (missing included file: "config file loading failed" in the log
	// only); the old configuration stays in place.
	writeUsers(probeAccount + " = max_user_client_connections=1\n")
	waitUserCap(t, p.ctx, con, probeAccount, "1")
	require.NoError(t, os.Remove(users))
	// Wait for the removal to be visible in the container.
	require.Eventually(t, func() bool {
		return osexec.CommandContext(p.ctx, "docker", "exec", p.stack.PoolerContainerID,
			"test", "!", "-e", "/etc/pgbouncer/aliases/users.ini").Run() == nil
	}, 10*time.Second, 100*time.Millisecond, "users.ini still visible in the container")
	_, err = con.Exec(p.ctx, "RELOAD")
	require.NoError(t, err, "RELOAD does not report the loading failure")
	require.Equal(t, "1", userCap(t, p.ctx, con, probeAccount))
	p.mustDial(t, probeBase, p.ownerPw, probeBase)
}

// (d) Default privileges on large objects (new in Postgres 18).
func TestProbe_DefaultPrivilegesLargeObjects(t *testing.T) {
	p := startProbe(t)
	owner := pgx.Identifier{probeBase}.Sanitize()
	role := pgx.Identifier{probeAccount}.Sanitize()
	su := connect(t, p.ctx, directDSN(t, p.stack, "postgres", superPw(t, p.stack), probeBase))
	var version string
	require.NoError(t, su.QueryRow(p.ctx, `SHOW server_version`).Scan(&version))
	require.True(t, strings.HasPrefix(version, "18."), version)

	app := p.mustDial(t, probeBase, p.ownerPw, probeBase)
	acct := p.mustDial(t, probeAccount, probeAccountP, probeBase)
	newLO := func() uint32 {
		var oid uint32
		require.NoError(t, app.QueryRow(p.ctx, `SELECT lo_from_bytea(0, 'probe'::bytea)`).Scan(&oid))
		return oid
	}
	readLO := func(oid uint32) error {
		var b []byte
		return acct.QueryRow(p.ctx, `SELECT lo_get($1)`, oid).Scan(&b)
	}

	before := newLO()
	require.ErrorContains(t, readLO(before), "permission denied", "lo_compat_privileges must be off")

	// Postgres 18 accepts the form, without IN SCHEMA (large objects have no
	// schema); set by the superuser, in the database.
	_, err := su.Exec(p.ctx, `ALTER DEFAULT PRIVILEGES FOR ROLE `+owner+` GRANT SELECT ON LARGE OBJECTS TO `+role)
	require.NoError(t, err)
	_, err = su.Exec(p.ctx, `ALTER DEFAULT PRIVILEGES FOR ROLE `+owner+` IN SCHEMA public GRANT SELECT ON LARGE OBJECTS TO `+role)
	require.Error(t, err, "IN SCHEMA refused for large objects")
	var acl string
	require.NoError(t, su.QueryRow(p.ctx, `SELECT defaclacl::text FROM pg_default_acl
WHERE defaclrole = $1::regrole AND defaclobjtype = 'L' AND defaclnamespace = 0`, probeBase).Scan(&acl))
	t.Logf("pg_default_acl (L): %s", acl)
	require.Contains(t, acl, probeAccount)

	// The privilege applies to the large objects created afterwards by the
	// owner, not to those from before.
	after := newLO()
	require.NoError(t, readLO(after))
	require.ErrorContains(t, readLO(before), "permission denied")
	// Write stays refused (SELECT only).
	_, err = acct.Exec(p.ctx, `SELECT lo_put($1, 0, 'x'::bytea)`, after)
	require.ErrorContains(t, err, "permission denied")
	// Existing large objects: GRANT one by one.
	_, err = su.Exec(p.ctx, fmt.Sprintf(`GRANT SELECT ON LARGE OBJECT %d TO %s`, before, role))
	require.NoError(t, err)
	require.NoError(t, readLO(before))

	// Revocation exists in the same form.
	_, err = su.Exec(p.ctx, `ALTER DEFAULT PRIVILEGES FOR ROLE `+owner+` REVOKE SELECT ON LARGE OBJECTS FROM `+role)
	require.NoError(t, err)
	require.ErrorContains(t, readLO(newLO()), "permission denied")
}

func superPw(t *testing.T, s *testenv.Stack) string {
	t.Helper()
	u, err := url.Parse(s.AdminDSN)
	require.NoError(t, err)
	pw, _ := u.User.Password()
	return pw
}

// writeProbeCert writes fullchain.pem and privkey.pem (self-signed, localhost);
// sslmode=require does not check the certificate.
func writeProbeCert(t *testing.T, dir string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	tpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "localhost"},
		DNSNames: []string{"localhost"}, IPAddresses: []net.IP{net.ParseIP("127.0.0.1")},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	require.NoError(t, err)
	kb, err := x509.MarshalPKCS8PrivateKey(key)
	require.NoError(t, err)
	for name, data := range map[string][]byte{
		"fullchain.pem": pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		"privkey.pem":   pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: kb}),
	} {
		f := filepath.Join(dir, name)
		require.NoError(t, os.WriteFile(f, data, 0o644))
		require.NoError(t, os.Chmod(f, 0o644)) // readable by uid 1001 of the container
	}
}

// probeConsoleRelay returns a console DSN reachable from the host:
// hba.conf accepts it only from 127.0.0.1. Each connection goes through
// bash in a container that shares the PgBouncer network
// (same technique as poolersetup). Also returns the identifier of that container.
func probeConsoleRelay(t *testing.T, ctx context.Context, s *testenv.Stack) (string, string) {
	t.Helper()
	sc, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: testcontainers.ContainerRequest{
			Image: "postgres:18.7",
			Cmd:   []string{"sleep", "infinity"},
			HostConfigModifier: func(hc *container.HostConfig) {
				hc.NetworkMode = container.NetworkMode("container:" + s.PoolerContainerID)
				init := true // PID 1 relays SIGTERM: immediate stop
				hc.Init = &init
			},
		},
		Started: true,
	})
	testcontainers.CleanupContainer(t, sc)
	require.NoError(t, err)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })
	script := fmt.Sprintf("exec 3<>/dev/tcp/127.0.0.1/%d; cat <&3 & cat >&3", s.PoolerInternalPort)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				cmd := osexec.CommandContext(ctx, "docker", "exec", "-i", sc.GetContainerID(), "bash", "-c", script)
				cmd.Stdin, cmd.Stdout = c, c
				cmd.WaitDelay = time.Second
				_ = cmd.Run()
			}()
		}
	}()
	return fmt.Sprintf("postgres://pgbouncer_admin:%s@%s/pgbouncer?sslmode=disable", probeAdminPw, ln.Addr()), sc.GetContainerID()
}
