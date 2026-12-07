package install

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/acme"
	"github.com/basalith/basalith/internal/config"
	"github.com/basalith/basalith/internal/modules"
	"github.com/basalith/basalith/internal/poolersetup"
	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/system/systemtest"
)

type renewFix struct {
	t     *testing.T
	root  string
	files system.Files
	fake  *systemtest.Fake
	d     RenewDeps
	order []string
	opts  acme.Options
}

// newRenewFix installs a certificate that expires in oldDays days.
func newRenewFix(t *testing.T, oldDays int) *renewFix {
	t.Helper()
	root := t.TempDir()
	fx := &renewFix{t: t, root: root, files: system.Files{Root: root}, fake: systemtest.New(t)}
	// By default, no PgBouncer container: the DSN of basalith.conf is used as is.
	fx.fake.On("docker inspect -f {{.State.Pid}} basalith-pgbouncer", system.Result{}, exitErr(1, "Error: No such object: basalith-pgbouncer"))
	require.NoError(t, fx.files.MkdirAll("/etc/basalith/tls", 0o755, "", ""))
	require.NoError(t, fx.files.MkdirAll("/var/lib/basalith", 0o755, "", ""))
	old, _, _, err := selfSigned(t, testDomain, time.Now().Add(time.Duration(oldDays)*24*time.Hour))
	require.NoError(t, err)
	require.NoError(t, fx.files.Write(poolersetup.CertFile, old, 0o644, "", ""))

	fx.d = RenewDeps{
		Files:  fx.files,
		Runner: fx.fake,
		Config: config.Config{
			Settings:            config.Settings{PublicHost: testDomain, ACMEEmail: testEmail, Modules: modules.Defaults()},
			PoolerAdminDSN:      "postgres://pgbouncer_admin:admin-secret-xyz@127.0.0.1:6432/pgbouncer",
			PoolerAdminPassword: "admin-secret-xyz",
		},
		Now: time.Now,
		Obtain: func(_ context.Context, o acme.Options, domain string) ([]byte, []byte, time.Time, error) {
			fx.order = append(fx.order, "obtain")
			fx.opts = o
			assert.Equal(t, testDomain, domain)
			return selfSigned(t, domain, time.Now().Add(89*24*time.Hour))
		},
		Reload: func(_ context.Context, dsn string) error {
			// The files are already installed when PgBouncer reloads.
			got, err := os.ReadFile(filepath.Join(root, poolersetup.CertFile))
			require.NoError(t, err)
			_, notAfter, err := acme.NeedsRenewal(got, time.Now())
			require.NoError(t, err)
			assert.Greater(t, time.Until(notAfter), 80*24*time.Hour, "the new certificate is in place before RELOAD")
			_, err = os.Stat(filepath.Join(root, poolersetup.KeyFile))
			assert.NoError(t, err, "the key too")
			assert.Equal(t, fx.d.Config.PoolerAdminDSN, dsn)
			fx.order = append(fx.order, "reload")
			return nil
		},
	}
	return fx
}

func TestCertRenew_NothingToDo(t *testing.T) {
	fx := newRenewFix(t, 60)
	res, err := RenewCert(context.Background(), fx.d, false)
	require.NoError(t, err)
	assert.False(t, res.Renewed)
	assert.WithinDuration(t, time.Now().Add(60*24*time.Hour), res.NotAfter, time.Minute)
	assert.Empty(t, fx.order, "neither Let's Encrypt nor PgBouncer")
}

func TestCertRenew_ReloadsPooler(t *testing.T) {
	fx := newRenewFix(t, 20)
	res, err := RenewCert(context.Background(), fx.d, false)
	require.NoError(t, err)
	assert.True(t, res.Renewed)
	assert.Equal(t, []string{"obtain", "reload"}, fx.order)
	assert.WithinDuration(t, time.Now().Add(89*24*time.Hour), res.NotAfter, time.Minute)
	assert.Equal(t, testEmail, fx.opts.Email, "account email taken from basalith.conf")
	assert.Equal(t, ACMEDir, fx.opts.AccountDir)
}

func TestCertRenew_ForceSkipsNeedsRenewal(t *testing.T) {
	fx := newRenewFix(t, 60)
	res, err := RenewCert(context.Background(), fx.d, true)
	require.NoError(t, err)
	assert.True(t, res.Renewed)
	assert.Equal(t, []string{"obtain", "reload"}, fx.order)
}

func TestCertRenew_MissingCertIsObtained(t *testing.T) {
	fx := newRenewFix(t, 60)
	require.NoError(t, os.Remove(filepath.Join(fx.root, poolersetup.CertFile)))
	res, err := RenewCert(context.Background(), fx.d, false)
	require.NoError(t, err)
	assert.True(t, res.Renewed)
}

func TestCertRenew_ObtainFailureExplained(t *testing.T) {
	fx := newRenewFix(t, 5)
	fx.d.Obtain = func(context.Context, acme.Options, string) ([]byte, []byte, time.Time, error) {
		return nil, nil, time.Time{}, errors.New("dial tcp 203.0.113.10:80: connect: connection refused PRIVATE KEY MIIB-secret")
	}
	fx.d.Reload = func(context.Context, string) error { t.Fatal("no RELOAD without a new certificate"); return nil }
	_, err := RenewCert(context.Background(), fx.d, false)
	var se *StepError
	require.ErrorAs(t, err, &se)
	assert.Contains(t, se.Cause, "The certificate was not renewed")
	assert.NotEmpty(t, se.Fix)
	assert.NotContains(t, se.Cause+se.Fix, "MIIB-secret")
}

func TestCertRenew_ReloadFailureKeepsNewCert(t *testing.T) {
	fx := newRenewFix(t, 5)
	fx.d.Reload = func(context.Context, string) error {
		return errors.New("RELOAD: admin password admin-secret-xyz refused")
	}
	_, err := RenewCert(context.Background(), fx.d, false)
	var se *StepError
	require.ErrorAs(t, err, &se)
	assert.Contains(t, se.Cause, "PgBouncer did not reload it")
	assert.Equal(t, "Run sudo basalith cert renew: it redoes the reload without cutting connections.", se.Fix)
	assert.NotContains(t, se.Fix, "docker restart", "a restart would cut the connections")
	assert.NotContains(t, se.Cause+se.Fix, "admin-secret-xyz")
}

func TestCertRenew_Cancelled(t *testing.T) {
	fx := newRenewFix(t, 5)
	ctx, cancel := context.WithCancel(context.Background())
	fx.d.Obtain = func(context.Context, acme.Options, string) ([]byte, []byte, time.Time, error) {
		cancel()
		return nil, nil, time.Time{}, context.Canceled
	}
	_, err := RenewCert(ctx, fx.d, false)
	assert.ErrorIs(t, err, context.Canceled)
}

func TestRenewCert_EmailFromConf(t *testing.T) {
	fx := newRenewFix(t, 5)
	fx.d.Config.ACMEEmail = "acme@exemple.com"
	// An old state, unreadable or from another email, no longer has any effect.
	require.NoError(t, os.WriteFile(filepath.Join(fx.root, StatePath),
		[]byte(`{"version":1,"inputs":{"email":"`+testEmail+`"},"done":{}}`), 0o600))
	res, err := RenewCert(context.Background(), fx.d, false)
	require.NoError(t, err)
	assert.True(t, res.Renewed)
	assert.Equal(t, "acme@exemple.com", fx.opts.Email)

	require.NoError(t, os.WriteFile(filepath.Join(fx.root, StatePath), []byte("{not json"), 0o600))
	_, err = RenewCert(context.Background(), fx.d, true)
	require.NoError(t, err)
}

// poolerListensOn: the PgBouncer container is running (PID 4242) and listens on port.
func (fx *renewFix) poolerListensOn(port int) {
	fx.fake.On("docker inspect -f {{.State.Pid}} basalith-pgbouncer", out("4242\n"), nil)
	fx.fake.On("ss -ltnpH", out(fmt.Sprintf("LISTEN 0 128 0.0.0.0:%d 0.0.0.0:* users:((\"pgbouncer\",pid=4242,fd=6))\n", port)), nil)
}

// "cert renew" (the timer) and "cert reload" reload PgBouncer on the
// port where it really listens. BASALITH_POOLER_ADMIN_DSN is rewritten at
// step 1: between an installation stopped before step 5 and the next one,
// it already points to the new port, where nothing listens.
func TestCertCommands_ReloadUseRunningPoolerPort(t *testing.T) {
	const want = "postgres://pgbouncer_admin:admin-secret-xyz@127.0.0.1:6432/pgbouncer"
	for name, run := range map[string]func(fx *renewFix) error{
		"renew": func(fx *renewFix) error { _, err := RenewCert(context.Background(), fx.d, true); return err },
		"reload": func(fx *renewFix) error {
			fx.provided(85)
			_, err := ReloadCert(context.Background(), fx.d)
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			fx := newRenewFix(t, 5)
			fx.d.Config.PoolerAdminDSN = "postgres://pgbouncer_admin:admin-secret-xyz@127.0.0.1:6433/pgbouncer"
			fx.poolerListensOn(6432)
			var got []string
			fx.d.Reload = func(_ context.Context, dsn string) error {
				got = append(got, dsn)
				return nil
			}
			require.NoError(t, run(fx))
			assert.Equal(t, []string{want}, got)
		})
	}
}

// I-2: the marker says "acme-reload" as long as PgBouncer has not
// reloaded the renewed certificate; the next run of the timer redoes the
// RELOAD without asking for a certificate again.
func TestCertRenew_ReloadFailureRetriedNextRun(t *testing.T) {
	fx := newRenewFix(t, 5)
	reload := fx.d.Reload
	fx.d.Reload = func(context.Context, string) error { return errors.New("connection refused") }
	_, err := RenewCert(context.Background(), fx.d, false)
	require.Error(t, err)
	assert.Equal(t, SourceACMEPending, servedSource(fx.files), "not served yet")

	fx.order = nil
	fx.d.Reload = reload
	res, err := RenewCert(context.Background(), fx.d, false)
	require.NoError(t, err)
	assert.Equal(t, []string{"reload"}, fx.order, "no new request to Let's Encrypt")
	assert.False(t, res.Renewed)
	assert.True(t, res.Reloaded)
	assert.WithinDuration(t, time.Now().Add(89*24*time.Hour), res.NotAfter, time.Minute)
	assert.Equal(t, SourceACME, servedSource(fx.files))

	// Then, nothing more to do.
	fx.order = nil
	res, err = RenewCert(context.Background(), fx.d, false)
	require.NoError(t, err)
	assert.Empty(t, fx.order)
	assert.False(t, res.Reloaded)
}

// I-2: "acme" is only written after a successful RELOAD.
func TestCertRenew_MarkerAfterReload(t *testing.T) {
	fx := newRenewFix(t, 5)
	reload := fx.d.Reload
	fx.d.Reload = func(ctx context.Context, dsn string) error {
		assert.Equal(t, SourceACMEPending, servedSource(fx.files), "before the RELOAD")
		return reload(ctx, dsn)
	}
	_, err := RenewCert(context.Background(), fx.d, false)
	require.NoError(t, err)
	assert.Equal(t, SourceACME, servedSource(fx.files))
}

// withCache turns the cache module on, with Valkey running.
func (fx *renewFix) withCache() *[]string {
	fx.d.Config.Modules = modules.Defaults()
	fx.d.Config.Modules[modules.Cache] = true
	fx.d.Config.ValkeyAdminPassword = "valkey-secret-xyz"
	fx.d.Config.ValkeySocket = "/run/basalith/valkey/valkey.sock"
	fx.fake.On("docker inspect -f {{.State.Status}} basalith-valkey", out("running\n"), nil)
	var calls []string
	fx.d.ReloadCache = func(_ context.Context, socket, pw, cert, key string) error {
		assert.Equal(fx.t, "valkey-secret-xyz", pw)
		calls = append(calls, socket+"|"+cert+"|"+key)
		fx.order = append(fx.order, "reload valkey")
		return nil
	}
	return &calls
}

func TestReloadRenewed_ReloadsValkey(t *testing.T) {
	fx := newRenewFix(t, 5)
	calls := fx.withCache()
	res, err := RenewCert(context.Background(), fx.d, false)
	require.NoError(t, err)
	assert.True(t, res.Renewed)
	assert.Equal(t, []string{"obtain", "reload", "reload valkey"}, fx.order)
	assert.Equal(t, []string{"/run/basalith/valkey/valkey.sock|" + poolersetup.CertFile + "|" + poolersetup.KeyFile}, *calls)
	assert.Equal(t, SourceACME, servedSource(fx.files))

	// Module off: never Valkey.
	fx = newRenewFix(t, 5)
	fx.d.ReloadCache = func(context.Context, string, string, string, string) error {
		t.Fatal("no Valkey reload with the module off")
		return nil
	}
	_, err = RenewCert(context.Background(), fx.d, false)
	require.NoError(t, err)
	for _, l := range fx.fake.Lines() {
		assert.NotContains(t, l, "basalith-valkey")
	}
}

func TestReloadRenewed_ValkeyStoppedNotReloaded(t *testing.T) {
	fx := newRenewFix(t, 5)
	fx.withCache()
	fx.fake.On("docker inspect -f {{.State.Status}} basalith-valkey", system.Result{}, exitErr(1, "Error: No such object: basalith-valkey"))
	_, err := RenewCert(context.Background(), fx.d, false)
	require.NoError(t, err)
	assert.Equal(t, []string{"obtain", "reload"}, fx.order, "Valkey reads the new files when it starts")
}

func TestReloadRenewed_ValkeyFailureStaysPending(t *testing.T) {
	fx := newRenewFix(t, 5)
	fx.withCache()
	fx.d.ReloadCache = func(context.Context, string, string, string, string) error {
		return errors.New("connect: valkey-secret-xyz refused")
	}
	_, err := RenewCert(context.Background(), fx.d, false)
	var se *StepError
	require.ErrorAs(t, err, &se)
	assert.Contains(t, se.Cause, "the cache (Valkey) did not reload it")
	assert.Equal(t, ReloadRenewedFix, se.Fix)
	assert.NotContains(t, se.Cause+se.Fix, "valkey-secret-xyz")
	assert.Equal(t, SourceACMEPending, servedSource(fx.files))

	// cert renew redoes the reloads, without a new request.
	calls := fx.withCache()
	fx.order = nil
	res, err := RenewCert(context.Background(), fx.d, false)
	require.NoError(t, err)
	assert.True(t, res.Reloaded)
	assert.Equal(t, []string{"reload", "reload valkey"}, fx.order)
	assert.Len(t, *calls, 1)
	assert.Equal(t, SourceACME, servedSource(fx.files))
}

func TestRenewCert_SelfSignedPendingReloadsValkey(t *testing.T) {
	fx := selfSignedRenewFix(t, SourceSelfSignedPending)
	calls := fx.withCache()
	fx.d.Config.PublicHost = testPublicIP
	res, err := RenewCert(context.Background(), fx.d, false)
	require.NoError(t, err)
	assert.True(t, res.Reloaded)
	assert.True(t, res.SelfSigned)
	assert.Equal(t, []string{"reload", "reload valkey"}, fx.order)
	assert.Len(t, *calls, 1)
	assert.Equal(t, SourceSelfSigned, servedSource(fx.files))
}

// The result says whether Valkey reloaded the certificate too: cert renew
// and cert reload say so.
func TestRenewCert_ResultSaysValkey(t *testing.T) {
	fx := newRenewFix(t, 5)
	fx.withCache()
	res, err := RenewCert(context.Background(), fx.d, false)
	require.NoError(t, err)
	assert.True(t, res.Valkey)

	fx = newRenewFix(t, 5)
	res, err = RenewCert(context.Background(), fx.d, false)
	require.NoError(t, err)
	assert.False(t, res.Valkey, "module off")

	fx = newRenewFix(t, 5)
	fx.withCache()
	fx.fake.On("docker inspect -f {{.State.Status}} basalith-valkey", system.Result{}, exitErr(1, "Error: No such object: basalith-valkey"))
	res, err = RenewCert(context.Background(), fx.d, false)
	require.NoError(t, err)
	assert.False(t, res.Valkey, "Valkey stopped: nothing reloaded")

	fx = newRenewFix(t, 60)
	fx.provided(85)
	fx.withCache()
	fx.d.Config.Modules[modules.Certificate] = false
	rr, err := ReloadCert(context.Background(), fx.d)
	require.NoError(t, err)
	assert.True(t, rr.Valkey)
}
