package install

import (
	"context"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net/url"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/config"
	"github.com/basalith/basalith/internal/system"
)

const alterRole = "docker exec -i basalith-postgres psql"

// pwServer plays the two servers a password opens: Postgres knows the last
// verifier it was given on stdin, PgBouncer the last password written for it.
type pwServer struct {
	fx *fixture
	// first is the Postgres password of the installation.
	first string
	// stale makes PgBouncer accept its first password as well.
	stale  bool
	logins []string
}

func (fx *fixture) passwordServer() *pwServer {
	fx.t.Helper()
	fx.installed()
	fx.fake.On(alterRole, out(""), nil)
	s := &pwServer{fx: fx, first: fx.conf()[keyPostgresPw]}
	fx.inst.hooks.login = s.login
	return s
}

func (s *pwServer) login(_ context.Context, dsn string) error {
	u, err := url.Parse(dsn)
	require.NoError(s.fx.t, err)
	pw, _ := u.User.Password()
	user := u.User.Username()
	s.logins = append(s.logins, user)
	ok := false
	switch user {
	case "postgres":
		if v := s.verifier(); v == "" {
			ok = pw == s.first
		} else {
			ok = verifies(s.fx.t, v, pw)
		}
	case "pgbouncer_admin":
		s.fx.mu.Lock()
		calls := s.fx.poolerCalls
		s.fx.mu.Unlock()
		ok = pw == calls[len(calls)-1].admin || s.stale && pw == calls[0].admin
	default:
		s.fx.t.Errorf("unexpected login of %s", user)
	}
	if !ok {
		return &pgconn.PgError{Code: "28P01", Message: "password authentication failed"}
	}
	return nil
}

// verifier returns the last one given to Postgres, "" without any.
func (s *pwServer) verifier() string {
	v := ""
	for _, c := range s.fx.fake.Calls() {
		if strings.HasPrefix(c.Line, alterRole) {
			_, rest, found := strings.Cut(c.StdinData, "ALTER ROLE postgres PASSWORD '")
			require.True(s.fx.t, found, c.StdinData)
			v, _, _ = strings.Cut(rest, "'")
		}
	}
	return v
}

// verifies computes the SCRAM-SHA-256 StoredKey again, as Postgres does.
func verifies(t *testing.T, verifier, pw string) bool {
	t.Helper()
	rest, ok := strings.CutPrefix(verifier, "SCRAM-SHA-256$4096:")
	require.True(t, ok, verifier)
	salt64, keys, _ := strings.Cut(rest, "$")
	stored, _, _ := strings.Cut(keys, ":")
	salt, err := base64.StdEncoding.DecodeString(salt64)
	require.NoError(t, err)
	salted, err := pbkdf2.Key(sha256.New, pw, salt, 4096, sha256.Size)
	require.NoError(t, err)
	h := hmac.New(sha256.New, salted)
	h.Write([]byte("Client Key"))
	sum := sha256.Sum256(h.Sum(nil))
	return base64.StdEncoding.EncodeToString(sum[:]) == stored
}

// noSecret checks that none of the passwords is in the log, in the lines, in
// the arguments of a command or in the error.
func (fx *fixture) noSecret(lines []string, err error, confs ...map[string]string) {
	fx.t.Helper()
	text := fx.log.String() + strings.Join(lines, "\n")
	if err != nil {
		text += errText(err)
	}
	for _, c := range fx.fake.Calls() {
		text += c.Line + "\n" + strings.Join(c.Cmd.Env, " ") + "\n"
		if strings.HasPrefix(c.Line, alterRole) {
			text += c.StdinData
		}
	}
	for _, conf := range confs {
		for _, k := range []string{keyPostgresPw, keyAdminPw} {
			require.NotEmpty(fx.t, conf[k])
			assert.NotContains(fx.t, text, conf[k], k)
		}
	}
}

func errText(err error) string {
	var se *StepError
	if errors.As(err, &se) {
		return se.Cause + " " + se.Fix
	}
	return err.Error()
}

func TestRotatePasswords_ChangesBoth(t *testing.T) {
	fx := newFixture(t)
	s := fx.passwordServer()
	before, digest := fx.conf(), fx.state().SettingsDigest
	n := len(fx.fake.Lines())

	var lines []string
	err := fx.inst.RotatePasswords(context.Background(), PasswordOptions{Progress: func(l string) { lines = append(lines, l) }})
	require.NoError(t, err)

	after := fx.conf()
	for _, k := range []string{keyPostgresPw, keyAdminPw} {
		assert.NotEqual(t, before[k], after[k], k)
		assert.Len(t, after[k], 32, k)
	}
	assert.NotEqual(t, after[keyPostgresPw], after[keyAdminPw])
	// The three others are given to roles and users that stay as they are.
	for _, k := range []string{keyAuthPw, keyExplorerPw, keyValkeyPw} {
		assert.Equal(t, before[k], after[k], k)
	}
	assert.Contains(t, after["BASALITH_ADMIN_DSN"], after[keyPostgresPw])
	assert.Contains(t, after["BASALITH_POOLER_ADMIN_DSN"], after[keyAdminPw])
	assert.True(t, verifies(t, s.verifier(), after[keyPostgresPw]))
	assert.Equal(t, digest, fx.state().SettingsDigest, "nothing is left pending")

	// New then old, for each.
	assert.Equal(t, []string{"postgres", "postgres", "pgbouncer_admin", "pgbouncer_admin"}, s.logins)
	for _, c := range fx.since(n) {
		assert.NotContains(t, c, "docker restart", "no database is restarted")
		assert.NotContains(t, c, "docker rm", c)
	}
	assert.Contains(t, strings.Join(lines, "\n"), "the old ones are refused")
	fx.noSecret(lines, nil, before, after)
}

// Killed after basalith.conf was written, before Postgres was told: the same
// command, run again, repairs it without knowing the current password.
func TestRotatePasswords_AfterACut(t *testing.T) {
	fx := newFixture(t)
	s := fx.passwordServer()
	cut := fx.conf()
	cut[keyPostgresPw] = strings.Repeat("Z", 32)
	fx.writeConf(cut)
	st := fx.state()
	st.SettingsDigest = ""
	require.NoError(t, st.Save())

	require.NoError(t, fx.inst.RotatePasswords(context.Background(), PasswordOptions{}))
	after := fx.conf()
	assert.True(t, verifies(t, s.verifier(), after[keyPostgresPw]))
	assert.NotEqual(t, cut[keyPostgresPw], after[keyPostgresPw])
	assert.NotEmpty(t, fx.state().SettingsDigest)
}

// Postgres refuses: basalith.conf is put back, and nothing else moved.
func TestRotatePasswords_PostgresRefuses(t *testing.T) {
	fx := newFixture(t)
	fx.passwordServer()
	fx.fake.On(alterRole, system.Result{}, exitErr(1, "ERROR:  cannot execute ALTER ROLE in a read-only transaction"))
	before, conf := fx.read(config.DefaultFile), fx.conf()
	applied := 0

	err := fx.inst.RotatePasswords(context.Background(), PasswordOptions{Apply: func(context.Context) error { applied++; return nil }})
	require.Error(t, err)
	assert.Contains(t, errText(err), "read-only transaction")
	assert.Contains(t, errText(err), "Nothing was changed")
	assert.Equal(t, before, fx.read(config.DefaultFile))
	assert.Zero(t, applied, "nothing to reapply")
	fx.noSecret(nil, err, conf)
}

// The checks fail with the new passwords: the old ones come back everywhere,
// and the configuration is applied again.
func TestRotatePasswords_FailurePutsTheOldOnesBack(t *testing.T) {
	fx := newFixture(t)
	s := fx.passwordServer()
	before := fx.conf()
	var during map[string]string
	applied := 0
	err := fx.inst.RotatePasswords(context.Background(), PasswordOptions{Apply: func(ctx context.Context) error {
		if applied++; applied == 1 {
			during = fx.conf()
			return errors.New("Checks are still failing after 90 s: Console: not answering")
		}
		_, err := fx.inst.Reconcile(ctx)
		return err
	}})
	require.Error(t, err)
	assert.Equal(t, 2, applied)
	assert.NotEqual(t, before[keyPostgresPw], during[keyPostgresPw])
	after := fx.conf()
	assert.Equal(t, before[keyPostgresPw], after[keyPostgresPw])
	assert.Equal(t, before[keyAdminPw], after[keyAdminPw])
	assert.True(t, verifies(t, s.verifier(), before[keyPostgresPw]))
	assert.Contains(t, errText(err), "Console: not answering")
	assert.Contains(t, errText(err), "The old passwords are back")
	assert.Contains(t, errText(err), LogPath, "says where the details are")
	fx.noSecret(nil, err, before, during)
}

// PgBouncer still opens with the old password: that is a failure, not a success.
func TestRotatePasswords_OldOneStillAccepted(t *testing.T) {
	fx := newFixture(t)
	s := fx.passwordServer()
	before := fx.conf()
	s.stale = true
	err := fx.inst.RotatePasswords(context.Background(), PasswordOptions{})
	require.Error(t, err)
	assert.Contains(t, errText(err), "The PgBouncer administrator still opens with its old password")
	assert.Equal(t, before[keyAdminPw], fx.conf()[keyAdminPw])
	fx.noSecret(nil, err, before)
}

// A server that does not answer proves nothing about the old password.
func TestRotatePasswords_RefusalMustComeFromTheServer(t *testing.T) {
	fx := newFixture(t)
	s := fx.passwordServer()
	n := 0
	fx.inst.hooks.login = func(ctx context.Context, dsn string) error {
		if n++; n == 2 {
			return errors.New("dial tcp 127.0.0.1:5432: i/o timeout")
		}
		return s.login(ctx, dsn)
	}
	err := fx.inst.RotatePasswords(context.Background(), PasswordOptions{})
	require.Error(t, err)
	assert.Contains(t, errText(err), "i/o timeout")
}

// The way back fails too: the error says so and gives the way out.
func TestRotatePasswords_WayBackFails(t *testing.T) {
	fx := newFixture(t)
	fx.passwordServer()
	before := fx.conf()
	err := fx.inst.RotatePasswords(context.Background(), PasswordOptions{Apply: func(context.Context) error {
		return errors.New("Docker does not answer")
	}})
	require.Error(t, err)
	assert.Contains(t, errText(err), "Docker does not answer")
	assert.Contains(t, errText(err), "could not be put back")
	assert.NotContains(t, errText(err), "The old passwords are back")
	assert.Contains(t, errText(err), "sudo basalith passwords rotate")
	// The file and Postgres agree all the same.
	assert.Equal(t, before[keyPostgresPw], fx.conf()[keyPostgresPw])
}

func TestRotatePasswords_InterruptedBefore(t *testing.T) {
	fx := newFixture(t)
	fx.passwordServer()
	before := fx.snapshot()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := fx.inst.RotatePasswords(ctx, PasswordOptions{})
	require.ErrorIs(t, err, ErrNothingChanged)
	assert.Equal(t, before, fx.snapshot())
}

// Once the first password is written, stopping would leave the console locked
// out of its database: the command goes to the end.
func TestRotatePasswords_InterruptedDuring(t *testing.T) {
	fx := newFixture(t)
	s := fx.passwordServer()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	err := fx.inst.RotatePasswords(ctx, PasswordOptions{Apply: func(ctx context.Context) error {
		cancel()
		require.NoError(t, ctx.Err())
		_, err := fx.inst.Reconcile(ctx)
		return err
	}})
	require.NoError(t, err)
	assert.True(t, verifies(t, s.verifier(), fx.conf()[keyPostgresPw]))
}

func TestRotatePasswords_Refusals(t *testing.T) {
	cases := map[string]struct {
		setup func(fx *fixture)
		want  string
	}{
		"installation not finished": {func(fx *fixture) { fx.markDone(1, 2, 3) }, errUnfinished.Error()},
		"basalith.conf edited and not applied": {func(fx *fixture) {
			conf := fx.conf()
			conf[config.KeyPoolerPort] = "7000"
			fx.writeConf(conf)
		}, errPendingEdit.Cause},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			fx := newFixture(t)
			fx.passwordServer()
			c.setup(fx)
			before, n := fx.snapshot(), len(fx.fake.Lines())
			err := fx.inst.RotatePasswords(context.Background(), PasswordOptions{})
			require.Error(t, err)
			assert.Contains(t, errText(err), c.want)
			assert.Equal(t, before, fx.snapshot())
			assert.Empty(t, fx.since(n))
		})
	}
}
