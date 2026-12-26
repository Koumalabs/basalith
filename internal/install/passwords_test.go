package install

import (
	"context"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/cachesetup"
	"github.com/basalith/basalith/internal/config"
	"github.com/basalith/basalith/internal/modules"
	"github.com/basalith/basalith/internal/poolersetup"
	"github.com/basalith/basalith/internal/system"
)

const alterRole = "docker exec -i basalith-postgres psql"

// pwServer plays the servers a password opens. Postgres knows the last verifier
// it was given on stdin. PgBouncer knows what it last read in userlist.txt.
// Valkey accepts every password of its administrator's list.
type pwServer struct {
	fx *fixture
	// first is the Postgres password of the installation.
	first string
	// pooler is the password PgBouncer has in memory.
	pooler string
	// stale makes PgBouncer accept its first password as well.
	stale     string
	valkey    map[string]bool
	valkeyErr error
	poolerErr error
	killed    int
	logins    []string
}

const (
	hupPooler  = "docker exec basalith-pgbouncer sh -c kill -HUP 1"
	askProject = "docker exec basalith-postgres psql -X -U postgres -d postgres -tAc SELECT pg_try_advisory_lock"
)

func (fx *fixture) passwordServer(without ...modules.Name) *pwServer {
	fx.t.Helper()
	fx.installed(without...)
	return fx.serve()
}

// serve replaces the servers of an installed machine.
func (fx *fixture) serve() *pwServer {
	fx.t.Helper()
	conf := fx.conf()
	s := &pwServer{fx: fx, first: conf[keyPostgresPw], pooler: conf[keyAdminPw], valkey: map[string]bool{conf[keyValkeyPw]: true}}
	fx.fake.On(alterRole, out(""), nil)
	fx.fake.On(askProject, out("t\n"), nil)
	fx.fake.On(hupPooler, out(""), nil)
	fx.fake.Do(hupPooler, func() { s.pooler = s.userlist() })
	s.writeUserlist(s.pooler)
	fx.inst.hooks.login = s.login
	fx.inst.hooks.reload = s.reload
	pooler := fx.inst.hooks.pooler
	fx.inst.hooks.pooler = func(ctx context.Context, r system.Runner, f system.Files, c poolersetup.Config, auth, admin string, uid, gid int) (poolersetup.Result, error) {
		// As Ensure: the file, then a RELOAD that never needs the new password.
		s.writeUserlist(admin)
		s.pooler = admin
		return pooler(ctx, r, f, c, auth, admin, uid, gid)
	}
	setup := fx.inst.hooks.cache
	fx.inst.hooks.cache = func(ctx context.Context, r system.Runner, f system.Files, c cachesetup.Config, admin string) (cachesetup.Result, error) {
		// As Ensure: Valkey keeps the password it is given, and no other.
		if !s.valkey[admin] {
			return cachesetup.Result{}, errors.New("Valkey refuses the password of basalith.conf")
		}
		s.valkey = map[string]bool{admin: true}
		return setup(ctx, r, f, c, admin)
	}
	fx.inst.hooks.cacheAdmin = func(_ context.Context, pw string) (cacheAdmin, error) {
		if s.valkeyErr != nil {
			return nil, s.valkeyErr
		}
		if !s.valkey[pw] {
			return nil, errors.New("connect to Valkey: WRONGPASS invalid username-password pair or user is disabled.")
		}
		return (*fakeValkey)(s), nil
	}
	return s
}

func (s *pwServer) writeUserlist(admin string) {
	data, err := poolersetup.Userlist("auth-password", admin)
	require.NoError(s.fx.t, err)
	require.NoError(s.fx.t, s.fx.inst.Files.MkdirAll(poolersetup.ConfDir, 0o755, "", ""))
	require.NoError(s.fx.t, s.fx.inst.Files.Write(poolersetup.UserlistPath, data, 0o600, "", ""))
}

func (s *pwServer) userlist() string {
	_, rest, ok := strings.Cut(s.fx.read(poolersetup.UserlistPath), "\"pgbouncer_admin\" \"")
	require.True(s.fx.t, ok)
	pw, _, _ := strings.Cut(rest, "\"")
	return pw
}

// reload is RELOAD: only for who knows the password PgBouncer has in memory.
func (s *pwServer) reload(ctx context.Context, dsn string) error {
	if err := s.login(ctx, dsn); err != nil {
		return errors.New("PgBouncer console: SASL authentication failed")
	}
	s.pooler = s.userlist()
	return nil
}

type fakeValkey pwServer

func (v *fakeValkey) AllowPassword(_ context.Context, pw string) error {
	v.valkey[pw] = true
	return nil
}
func (v *fakeValkey) KeepPassword(_ context.Context, pw string) error {
	v.valkey = map[string]bool{pw: true}
	v.killed++
	return nil
}
func (v *fakeValkey) Close() {}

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
		if s.poolerErr != nil {
			return s.poolerErr
		}
		ok = pw == s.pooler || pw == s.stale
	default:
		s.fx.t.Errorf("unexpected login of %s", user)
	}
	if !ok {
		return &pgconn.PgError{Code: "28P01", Message: "password authentication failed"}
	}
	return nil
}

// opens says whether the passwords of basalith.conf open everything.
func (s *pwServer) opens() {
	t, conf := s.fx.t, s.fx.conf()
	t.Helper()
	assert.NoError(t, s.login(context.Background(), conf["BASALITH_ADMIN_DSN"]), "Postgres")
	assert.NoError(t, s.login(context.Background(), conf["BASALITH_POOLER_ADMIN_DSN"]), "PgBouncer")
	if s.fx.confSettings().Modules.On(modules.Cache) {
		assert.True(t, s.valkey[conf[keyValkeyPw]], "Valkey")
	}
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
		for _, k := range []string{keyPostgresPw, keyAdminPw, keyValkeyPw} {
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

func TestRotatePasswords_ChangesThem(t *testing.T) {
	fx := newFixture(t)
	s := fx.passwordServer()
	before, digest := fx.conf(), fx.state().SettingsDigest
	n := len(fx.fake.Lines())

	var lines []string
	err := fx.inst.RotatePasswords(context.Background(), PasswordOptions{Progress: func(l string) { lines = append(lines, l) }})
	require.NoError(t, err)

	after := fx.conf()
	// Valkey is off: its password still changes, or turning it on later would
	// use the one that leaked.
	for _, k := range []string{keyPostgresPw, keyAdminPw, keyValkeyPw} {
		assert.NotEqual(t, before[k], after[k], k)
		assert.Len(t, after[k], 32, k)
	}
	assert.NotEqual(t, after[keyPostgresPw], after[keyAdminPw])
	// The two others only open from the server, for roles without rights.
	for _, k := range []string{keyAuthPw, keyExplorerPw} {
		assert.Equal(t, before[k], after[k], k)
	}
	assert.Contains(t, after["BASALITH_ADMIN_DSN"], after[keyPostgresPw])
	assert.Contains(t, after["BASALITH_POOLER_ADMIN_DSN"], after[keyAdminPw])
	assert.True(t, verifies(t, s.verifier(), after[keyPostgresPw]))
	assert.Equal(t, digest, fx.state().SettingsDigest, "nothing is left pending")

	// New then old, for each.
	assert.Equal(t, []string{"postgres", "postgres", "pgbouncer_admin", "pgbouncer_admin"}, s.logins[len(s.logins)-4:])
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
	s.stale = before[keyAdminPw]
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
	s := fx.passwordServer()
	before := fx.conf()
	err := fx.inst.RotatePasswords(context.Background(), PasswordOptions{Apply: func(context.Context) error {
		s.poolerErr = errors.New("PgBouncer does not answer")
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

// The configuration cannot be applied, for a reason that lasts (Tailscale
// stopped): the old passwords do open everywhere, and the message says that.
func TestRotatePasswords_OldOnesBackButNotApplied(t *testing.T) {
	fx := newFixture(t)
	s := fx.passwordServer()
	before := fx.conf()
	err := fx.inst.RotatePasswords(context.Background(), PasswordOptions{Apply: func(context.Context) error {
		return &StepError{Cause: "Tailscale is not running on this server.", Fix: "Run sudo tailscale up."}
	}})
	require.Error(t, err)
	assert.Contains(t, errText(err), "Tailscale is not running")
	assert.Contains(t, errText(err), "The old passwords are back")
	assert.NotContains(t, errText(err), "could not be put back")
	assert.Contains(t, errText(err), "Run sudo tailscale up.")
	assert.Equal(t, before[keyPostgresPw], fx.conf()[keyPostgresPw])
	s.opens()
}

// The way back has its own time: the way forward may have used all of its own.
func TestRotatePasswords_WayBackHasItsOwnTime(t *testing.T) {
	fx := newFixture(t)
	fx.passwordServer()
	var ends []time.Time
	_ = fx.inst.RotatePasswords(context.Background(), PasswordOptions{Apply: func(ctx context.Context) error {
		end, ok := ctx.Deadline()
		require.True(t, ok)
		ends = append(ends, end)
		time.Sleep(5 * time.Millisecond)
		return errors.New("no")
	}})
	require.Len(t, ends, 2)
	assert.True(t, ends[1].After(ends[0]))
}

// With a certificate of its own, a server reloads PgBouncer before the step that
// gives it the new password.
func TestRotatePasswords_ProvidedCertificate(t *testing.T) {
	fx := newFixture(t)
	s := fx.passwordServer(modules.Certificate)
	before := fx.conf()
	require.NoError(t, fx.inst.RotatePasswords(context.Background(), PasswordOptions{}))
	assert.NotEqual(t, before[keyAdminPw], fx.conf()[keyAdminPw])
	s.opens()
}

// The same server, killed at each point: the command run again, install and
// upgrade all repair it.
func TestRotatePasswords_RepairedByEveryCommand(t *testing.T) {
	lost := func(c string) string { return strings.Repeat(c, 32) }
	cuts := map[string]func(s *pwServer, conf map[string]string){
		"after basalith.conf": func(s *pwServer, conf map[string]string) {},
		"after userlist.txt":  func(s *pwServer, conf map[string]string) { s.writeUserlist(conf[keyAdminPw]) },
		"twice": func(s *pwServer, conf map[string]string) {
			s.writeUserlist(lost("Q"))
			s.pooler = lost("R")
			s.first = lost("S")
		},
	}
	repairs := map[string]func(fx *fixture) error{
		"passwords rotate": func(fx *fixture) error {
			return fx.inst.RotatePasswords(context.Background(), PasswordOptions{})
		},
		"install": func(fx *fixture) error {
			in := fx.inputs()
			if !fx.confSettings().Modules.On(modules.Certificate) {
				in.Without, in.CertFile, in.KeyFile = []modules.Name{modules.Certificate}, providedCert, providedKey
			}
			_, err := fx.inst.Run(context.Background(), in)
			return err
		},
		"upgrade": func(fx *fixture) error {
			_, err := fx.inst.Reconcile(context.Background())
			return err
		},
	}
	for _, without := range [][]modules.Name{nil, {modules.Certificate}} {
		for cut, do := range cuts {
			for repair, run := range repairs {
				t.Run(fmt.Sprintf("%s then %s, without %v", cut, repair, without), func(t *testing.T) {
					fx := newFixture(t)
					s := fx.passwordServer(without...)
					conf := fx.conf()
					conf[keyPostgresPw], conf[keyAdminPw] = lost("Y"), lost("Z")
					conf["BASALITH_ADMIN_DSN"] = localDSN("postgres", lost("Y"), 5432, "postgres")
					conf["BASALITH_POOLER_ADMIN_DSN"] = localDSN("pgbouncer_admin", lost("Z"), 6432, "pgbouncer")
					fx.writeConf(conf)
					st := fx.state()
					st.SettingsDigest = ""
					require.NoError(t, st.Save())
					do(s, conf)
					require.NoError(t, run(fx))
					s.opens()
					assert.NotEmpty(t, fx.state().SettingsDigest)
				})
			}
		}
	}
}

// Same with the cache: Valkey accepts both passwords when the command is killed,
// and the old one opens from the Internet.
func TestRotatePasswords_CacheRepairedByEveryCommand(t *testing.T) {
	for name, run := range map[string]func(fx *fixture) error{
		"passwords rotate": func(fx *fixture) error {
			return fx.inst.RotatePasswords(context.Background(), PasswordOptions{})
		},
		"install": func(fx *fixture) error {
			_, err := fx.inst.Run(context.Background(), fx.inputs())
			return err
		},
		"upgrade": func(fx *fixture) error {
			_, err := fx.inst.Reconcile(context.Background())
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			fx := newFixture(t)
			s := fx.cacheServer()
			conf := fx.conf()
			conf[keyValkeyPw] = strings.Repeat("V", 32)
			s.valkey[conf[keyValkeyPw]] = true
			fx.writeConf(conf)
			st := fx.state()
			st.SettingsDigest = ""
			require.NoError(t, st.Save())
			require.NoError(t, run(fx))
			assert.Equal(t, map[string]bool{fx.conf()[keyValkeyPw]: true}, s.valkey)
		})
	}
}

// Killed right after the first write: the state says that a change is not
// finished, so that install does not answer "already done".
func TestRotatePasswords_MarksTheChange(t *testing.T) {
	fx := newFixture(t)
	fx.passwordServer()
	digest := "?"
	_ = fx.inst.RotatePasswords(context.Background(), PasswordOptions{Apply: func(context.Context) error {
		if digest == "?" {
			digest = fx.state().SettingsDigest
		}
		return nil
	}})
	assert.Empty(t, digest)
}

func (fx *fixture) cacheServer() *pwServer {
	fx.t.Helper()
	fx.installedWithCache()
	return fx.serve()
}

// The administrator of the cache opens from the Internet: it changes too, and
// what is connected with the old password is closed.
func TestRotatePasswords_Cache(t *testing.T) {
	fx := newFixture(t)
	s := fx.cacheServer()
	before := fx.conf()
	require.NoError(t, fx.inst.RotatePasswords(context.Background(), PasswordOptions{Apply: func(ctx context.Context) error {
		// Whatever happens here, the password of the file opens Valkey.
		assert.True(t, s.valkey[fx.conf()[keyValkeyPw]])
		assert.True(t, s.valkey[before[keyValkeyPw]])
		_, err := fx.inst.Reconcile(ctx)
		return err
	}}))
	after := fx.conf()
	assert.NotEqual(t, before[keyValkeyPw], after[keyValkeyPw])
	assert.Equal(t, map[string]bool{after[keyValkeyPw]: true}, s.valkey)
	assert.Equal(t, 1, s.killed)
	fx.noSecret(nil, nil, before, after)
}

func TestRotatePasswords_CacheFailure(t *testing.T) {
	t.Run("does not answer", func(t *testing.T) {
		fx := newFixture(t)
		s := fx.cacheServer()
		s.valkeyErr = errors.New("dial unix: connection refused")
		conf, digest := fx.read(config.DefaultFile), fx.state().SettingsDigest
		err := fx.inst.RotatePasswords(context.Background(), PasswordOptions{})
		require.Error(t, err)
		assert.Contains(t, errText(err), "Nothing was changed")
		assert.Contains(t, errText(err), "connection refused")
		assert.Equal(t, conf, fx.read(config.DefaultFile))
		assert.Equal(t, digest, fx.state().SettingsDigest)
		assert.Empty(t, s.verifier(), "Postgres was not told anything")
	})
	t.Run("later", func(t *testing.T) {
		fx := newFixture(t)
		s := fx.cacheServer()
		before, n := fx.conf(), 0
		err := fx.inst.RotatePasswords(context.Background(), PasswordOptions{Apply: func(ctx context.Context) error {
			if n++; n == 1 {
				return errors.New("no")
			}
			_, err := fx.inst.Reconcile(ctx)
			return err
		}})
		require.Error(t, err)
		assert.Contains(t, errText(err), "The old passwords are back")
		assert.Equal(t, map[string]bool{before[keyValkeyPw]: true}, s.valkey)
		s.opens()
	})
}

// A restore keeps the password it read when it started, and needs it at the end.
func TestRotatePasswords_DatabaseOperationRunning(t *testing.T) {
	fx := newFixture(t)
	fx.passwordServer()
	fx.fake.On(askProject, out("f\n"), nil)
	before := fx.snapshot()
	err := fx.inst.RotatePasswords(context.Background(), PasswordOptions{Start: func(context.Context) {
		t.Error("the checks would wait for the end of the restore, without a word")
	}})
	require.Error(t, err)
	assert.Contains(t, errText(err), "restore")
	assert.Contains(t, errText(err), "Nothing was changed")
	assert.Equal(t, before, fx.snapshot())
}

// What already fails is read before anything changes, and a database operation
// that starts meanwhile is seen.
func TestRotatePasswords_Start(t *testing.T) {
	fx := newFixture(t)
	fx.passwordServer()
	before := fx.snapshot()
	started := 0
	err := fx.inst.RotatePasswords(context.Background(), PasswordOptions{Start: func(context.Context) {
		started++
		assert.Equal(t, before, fx.snapshot())
		fx.fake.On(askProject, out("f\n"), nil)
	}})
	require.Error(t, err)
	assert.Equal(t, 1, started)
	assert.Equal(t, before, fx.snapshot())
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
