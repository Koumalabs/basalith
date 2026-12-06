package install

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/acme"
	"github.com/basalith/basalith/internal/hostcheck"
	"github.com/basalith/basalith/internal/modules"
	"github.com/basalith/basalith/internal/poolersetup"
	"github.com/basalith/basalith/internal/units"
)

// Paths of the provided certificate, as certbot leaves them.
const (
	providedCert = "/etc/letsencrypt/live/db.exemple.com/fullchain.pem"
	providedKey  = "/etc/letsencrypt/live/db.exemple.com/privkey.pem"
)

// provide writes a provided certificate for domain, valid for days days, and
// returns it with its key.
func provide(t *testing.T, root, domain string, days int) (certPEM, keyPEM []byte) {
	t.Helper()
	c, k, _, err := selfSigned(t, domain, time.Now().Add(time.Duration(days)*24*time.Hour))
	require.NoError(t, err)
	for p, data := range map[string][]byte{providedCert: c, providedKey: k} {
		full := filepath.Join(root, p)
		require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o755))
		require.NoError(t, os.WriteFile(full, data, 0o600))
	}
	return c, k
}

// notAfterOf reads the end of validity of certPEM, as the code reads it:
// the expected date is not recomputed with time.Now(), whose day may
// differ (local zone, second truncated in the certificate).
func notAfterOf(t *testing.T, certPEM []byte) time.Time {
	t.Helper()
	b, _ := pem.Decode(certPEM)
	require.NotNil(t, b)
	c, err := x509.ParseCertificate(b.Bytes)
	require.NoError(t, err)
	return c.NotAfter
}

// providedOff writes a basalith.conf without the certificate module, with the
// provided certificate.
func (fx *fixture) providedOff() {
	fx.t.Helper()
	s := fx.settings()
	s.Modules[modules.Certificate] = false
	s.TLSCertFile, s.TLSKeyFile = providedCert, providedKey
	fx.writeConf(confWith(s, nil))
}

// served installs a copy served by PgBouncer, with its origin marker
// (empty: no marker).
func (fx *fixture) served(days int, source string) []byte {
	fx.t.Helper()
	c, k, _, err := selfSigned(fx.t, testDomain, time.Now().Add(time.Duration(days)*24*time.Hour))
	require.NoError(fx.t, err)
	require.NoError(fx.t, acme.Install(fx.inst.Files, poolersetup.TLSDir, c, k))
	if source != "" {
		require.NoError(fx.t, fx.inst.Files.Write(CertSourcePath, []byte(source+"\n"), 0o644, "root", "root"))
	}
	return c
}

func (fx *fixture) read(p string) string {
	fx.t.Helper()
	b, err := os.ReadFile(filepath.Join(fx.root, p))
	require.NoError(fx.t, err)
	return string(b)
}

func TestStepCert_ProvidedCopiesAndRemovesTimer(t *testing.T) {
	fx := newFixture(t)
	fx.providedOff()
	cert, key := provide(t, fx.root, testDomain, 80)
	// A previous installation, with the certificate module, left its timer.
	cs, ct := units.CertRenewUnits()
	require.NoError(t, fx.inst.Files.Write(units.UnitDir+"/"+units.CertRenewService, cs, 0o644, "root", "root"))
	require.NoError(t, fx.inst.Files.Write(units.UnitDir+"/"+units.CertRenewTimer, ct, 0o644, "root", "root"))

	sum, err := fx.inst.Run(context.Background(), fx.inputs())
	require.NoError(t, err)
	assert.Zero(t, fx.obtained, "Let's Encrypt is never called")
	assert.Equal(t, string(key), fx.read(poolersetup.KeyFile))
	assert.Equal(t, string(cert), fx.read(poolersetup.CertFile))
	assert.Equal(t, "provided\n", fx.read(CertSourcePath))
	ki, err := os.Stat(filepath.Join(fx.root, poolersetup.KeyFile))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o640), ki.Mode().Perm())
	ci, err := os.Stat(filepath.Join(fx.root, poolersetup.CertFile))
	require.NoError(t, err)
	assert.False(t, ci.ModTime().Before(ki.ModTime()), "the key is written before the certificate")

	lines := fx.fake.Lines()
	assert.Contains(t, lines, "systemctl disable --now basalith-cert-renew.timer")
	assert.Contains(t, lines, "systemctl disable --now basalith-cert-renew.service")
	for _, l := range lines {
		assert.False(t, strings.HasPrefix(l, "systemctl enable") && strings.Contains(l, units.CertRenewTimer), l)
	}
	// PgBouncer is not running yet: nothing to reload.
	assert.Contains(t, lines, "docker inspect -f {{.State.Status}} basalith-pgbouncer")
	assert.True(t, sum.ProvidedCert)

	var detail string
	for _, e := range ofKind(fx.drain(), StepDone) {
		if e.Step == 3 {
			detail = e.Detail
		}
	}
	assert.Equal(t, "provided certificate ("+providedCert+"), valid until "+englishDate(notAfterOf(t, cert)), detail)
}

func TestStepCert_ProvidedReloadsRunningPooler(t *testing.T) {
	fx := newFixture(t)
	fx.providedOff()
	provide(t, fx.root, testDomain, 80)
	fx.fake.On("docker inspect -f {{.State.Status}} basalith-pgbouncer", out("running\n"), nil)
	var reloaded []string
	fx.inst.hooks.reload = func(_ context.Context, dsn string) error {
		// The provided certificate is in place before RELOAD, marked "to reload".
		assert.Equal(t, SourcePending+"\n", fx.read(CertSourcePath))
		reloaded = append(reloaded, dsn)
		return nil
	}
	_, err := fx.inst.Run(context.Background(), fx.inputs())
	require.NoError(t, err)
	require.Len(t, reloaded, 1)
	assert.Equal(t, fx.conf()["BASALITH_POOLER_ADMIN_DSN"], reloaded[0])
	assert.Equal(t, "provided\n", fx.read(CertSourcePath), "reloaded: marked provided")
}

// poolerIni writes the pgbouncer.ini left by a previous run.
func (fx *fixture) poolerIni(port int) {
	fx.t.Helper()
	ini := filepath.Join(fx.root, poolersetup.IniPath)
	require.NoError(fx.t, os.MkdirAll(filepath.Dir(ini), 0o755))
	require.NoError(fx.t, os.WriteFile(ini, []byte(fmt.Sprintf("[pgbouncer]\nlisten_addr = *\nlisten_port = %d\n", port)), 0o640))
}

// poolerListensOn: the PgBouncer container is running (PID 4242) and listens on
// port, as docker inspect and ss show.
func (fx *fixture) poolerListensOn(port int) {
	fx.t.Helper()
	fx.fake.On("docker inspect -f {{.State.Status}} basalith-pgbouncer", out("running\n"), nil)
	fx.fake.On("docker inspect -f {{.State.Pid}} basalith-pgbouncer", out("4242\n"), nil)
	fx.fake.On("ss -ltnpH", out(fmt.Sprintf("LISTEN 0 128 0.0.0.0:%d 0.0.0.0:* users:((\"pgbouncer\",pid=4242,fd=6))\n", port)), nil)
}

// The pgbouncer.ini of a previous run: at the port in service (6432), or
// already at the new one (6433) when step 5 was interrupted after writing
// it and before the restart of PgBouncer.
var iniCases = []struct {
	name string
	ini  int
}{
	{"ini on the port in service", 6432},
	{"resume after an interrupted step 5: ini at the new port", 6433},
}

// Pooler port changed in basalith.conf (6432 → 6433): at step 3,
// PgBouncer still listens on the old port (step 5 restarts it on the
// new one). The RELOAD targets the port where it really listens (ss, PID of the
// container), and not that of BASALITH_POOLER_ADMIN_DSN nor that of
// pgbouncer.ini (observed on the VM of task 16: "connection refused" on
// 6433, installation stopped at step 3).
func TestStepCert_ProvidedReloadUsesRunningPoolerPort(t *testing.T) {
	for _, tc := range iniCases {
		t.Run(tc.name, func(t *testing.T) {
			fx := newFixture(t)
			s := fx.settings()
			s.Modules[modules.Certificate] = false
			s.TLSCertFile, s.TLSKeyFile = providedCert, providedKey
			s.PoolerPort = 6433
			fx.writeConf(confWith(s, nil))
			provide(t, fx.root, testDomain, 80)
			fx.poolerIni(tc.ini)
			fx.poolerListensOn(6432)
			var reloaded []string
			fx.inst.hooks.reload = func(_ context.Context, dsn string) error {
				reloaded = append(reloaded, dsn)
				return nil
			}
			in := fx.inputs()
			in.PoolerPort = 6433
			_, err := fx.inst.Run(context.Background(), in)
			require.NoError(t, err)
			require.NotEmpty(t, reloaded)
			assert.Contains(t, reloaded[0], "@127.0.0.1:6432/", "RELOAD on the port where PgBouncer still listens")
			assert.Contains(t, fx.conf()["BASALITH_POOLER_ADMIN_DSN"], "@127.0.0.1:6433/")
		})
	}
}

// Twin of the previous one for the Let's Encrypt path (reloadACME): a
// certificate renewed during a port change is reloaded on the
// port where PgBouncer still listens.
func TestStepCert_ACMEReloadUsesRunningPoolerPort(t *testing.T) {
	for _, tc := range iniCases {
		t.Run(tc.name, func(t *testing.T) {
			fx := newFixture(t)
			fx.installed()
			fx.served(10, SourceACME) // to renew
			vals := fx.conf()
			s := fx.confSettings()
			s.PoolerPort = 6433
			s.Put(vals)
			fx.writeConf(vals)
			fx.poolerIni(tc.ini)
			fx.poolerListensOn(6432)
			var reloaded []string
			fx.inst.hooks.reload = func(_ context.Context, dsn string) error {
				reloaded = append(reloaded, dsn)
				return nil
			}
			_, err := fx.inst.Reconcile(context.Background())
			require.NoError(t, err)
			require.NotEmpty(t, reloaded, "certificate renewed: RELOAD")
			assert.Contains(t, reloaded[0], "@127.0.0.1:6432/", "RELOAD on the port where PgBouncer still listens")
			assert.Contains(t, fx.conf()["BASALITH_POOLER_ADMIN_DSN"], "@127.0.0.1:6433/")
		})
	}
}

// A failed RELOAD at step 3 leaves the "to reload" marker, without
// quoting a secret; the resume reloads and marks provided.
func TestStepCert_ProvidedReloadFailureStaysPending(t *testing.T) {
	fx := newFixture(t)
	fx.providedOff()
	provide(t, fx.root, testDomain, 80)
	fx.fake.On("docker inspect -f {{.State.Status}} basalith-pgbouncer", out("running\n"), nil)
	fail := true
	fx.inst.hooks.reload = func(context.Context, string) error {
		if fail {
			return errors.New("RELOAD: refused for " + fx.conf()["BASALITH_POOLER_ADMIN_PASSWORD"])
		}
		return nil
	}
	_, err := fx.inst.Run(context.Background(), fx.inputs())
	var se *StepError
	require.ErrorAs(t, err, &se)
	assert.Contains(t, se.Cause, "PgBouncer did not reload it")
	assert.NotContains(t, se.Cause, fx.conf()["BASALITH_POOLER_ADMIN_PASSWORD"])
	assert.NotContains(t, fx.log.String(), fx.conf()["BASALITH_POOLER_ADMIN_PASSWORD"])
	assert.Equal(t, SourcePending+"\n", fx.read(CertSourcePath))

	fail = false
	_, err = fx.inst.Run(context.Background(), fx.inputs())
	require.NoError(t, err)
	assert.Equal(t, "provided\n", fx.read(CertSourcePath))
}

// Stop between the marker and the copy (provided path): the copy is never
// taken for a Let's Encrypt certificate.
func TestStepCert_ProvidedCopyFailureNeverACME(t *testing.T) {
	fx := newFixture(t)
	fx.providedOff()
	provide(t, fx.root, testDomain, 80)
	fx.served(80, SourceACME)
	// The key cannot be written: the write stops after the marker.
	require.NoError(t, os.Remove(filepath.Join(fx.root, poolersetup.KeyFile)))
	require.NoError(t, os.Mkdir(filepath.Join(fx.root, poolersetup.KeyFile), 0o755))
	_, err := fx.inst.Run(context.Background(), fx.inputs())
	require.Error(t, err)
	assert.Equal(t, SourcePending+"\n", fx.read(CertSourcePath))
	_, ok := currentCert(fx.inst.Files, testDomain, time.Now())
	assert.False(t, ok, "Let's Encrypt would replace it")
}

// Stop during the Let's Encrypt copy: the acme marker is not yet
// written, so the previous provided copy is never kept as acme.
func TestStepCert_LetsEncryptCopyFailureKeepsMarker(t *testing.T) {
	fx := newFixture(t)
	fx.served(80, SourceProvided)
	require.NoError(t, os.Remove(filepath.Join(fx.root, poolersetup.KeyFile)))
	require.NoError(t, os.Mkdir(filepath.Join(fx.root, poolersetup.KeyFile), 0o755))
	_, err := fx.inst.Run(context.Background(), fx.inputs())
	require.Error(t, err)
	assert.Equal(t, 1, fx.obtained)
	assert.Equal(t, "provided\n", fx.read(CertSourcePath))
}

func TestStepCert_ProvidedInvalidStops(t *testing.T) {
	fx := newFixture(t)
	fx.providedOff()
	provide(t, fx.root, "other.example.com", 80)
	old := fx.served(60, "acme")

	_, err := fx.inst.Run(context.Background(), fx.inputs())
	var se *StepError
	require.ErrorAs(t, err, &se)
	assert.Equal(t, "The provided certificate does not cover db.exemple.com (it covers: other.example.com).", se.Cause)
	assert.Equal(t, "Request a certificate for db.exemple.com (for example sudo certbot certonly --nginx -d db.exemple.com), then try again.", se.Fix)
	assert.Equal(t, string(old), fx.read(poolersetup.CertFile), "the copy stays intact")
	assert.Equal(t, "acme\n", fx.read(CertSourcePath))
	assert.Zero(t, fx.obtained)
	failed := ofKind(fx.drain(), StepFailed)
	require.Len(t, failed, 1)
	assert.Equal(t, 3, failed[0].Step)
}

func TestStepCert_LetsEncryptEnablesTimer(t *testing.T) {
	fx := newFixture(t)
	_, err := fx.inst.Run(context.Background(), fx.inputs())
	require.NoError(t, err)
	lines := fx.fake.Lines()
	timer := indexOf(lines, "systemctl enable --now basalith-cert-renew.timer")
	postgres := indexOf(lines, "docker run")
	require.GreaterOrEqual(t, timer, 0, "timer enabled: %v", lines)
	assert.Less(t, timer, postgres, "by step 3, before Postgres (step 4)")
	assert.Equal(t, 1, countPrefix(lines, "systemctl enable --now basalith-cert-renew.timer"))
	for _, l := range lines[postgres:] {
		assert.NotContains(t, l, units.CertRenewTimer, "step 8 no longer enables it")
	}
	assert.Equal(t, "acme\n", fx.read(CertSourcePath))
	assert.FileExists(t, filepath.Join(fx.root, units.UnitDir, units.CertRenewTimer))
}

func TestStepCert_LetsEncryptReplacesProvidedCopy(t *testing.T) {
	t.Run("provided copy: replaced", func(t *testing.T) {
		fx := newFixture(t)
		fx.served(80, "provided")
		_, err := fx.inst.Run(context.Background(), fx.inputs())
		require.NoError(t, err)
		assert.Equal(t, 1, fx.obtained)
		assert.Equal(t, "acme\n", fx.read(CertSourcePath))
	})
	t.Run("Let's Encrypt copy: kept", func(t *testing.T) {
		fx := newFixture(t)
		fx.served(80, "acme")
		_, err := fx.inst.Run(context.Background(), fx.inputs())
		require.NoError(t, err)
		assert.Zero(t, fx.obtained)
	})
	t.Run("without marker (previous installation): kept", func(t *testing.T) {
		fx := newFixture(t)
		fx.served(80, "")
		_, err := fx.inst.Run(context.Background(), fx.inputs())
		require.NoError(t, err)
		assert.Zero(t, fx.obtained)
	})
}

func TestChecks_ProvidedCert(t *testing.T) {
	t.Run("valid", func(t *testing.T) {
		fx := newFixture(t)
		fx.providedOff()
		cert, _ := provide(t, fx.root, testDomain, 80)
		res := fx.inst.Checks(context.Background(), fx.inputs())
		assert.Equal(t, "provided-cert", res[4].ID)
		assert.Equal(t, "Provided certificate", res[4].Title)
		assert.Equal(t, hostcheck.OK, res[4].Status, res[4].Detail)
		assert.Equal(t, "covers "+testDomain+", valid until "+FormatDate(notAfterOf(t, cert)), res[4].Detail)
	})
	t.Run("expired: blocking, before any change", func(t *testing.T) {
		fx := newFixture(t)
		fx.providedOff()
		provide(t, fx.root, testDomain, -2)
		res := fx.inst.Checks(context.Background(), fx.inputs())
		assert.Equal(t, hostcheck.Failed, res[4].Status)
		assert.True(t, res[4].Blocking)
		assert.True(t, strings.HasPrefix(res[4].Detail, "The provided certificate expired on "), res[4].Detail)
		assert.Equal(t, "Renew it (for example sudo certbot renew), then try again.", res[4].Fix)
		assert.Zero(t, fx.reachable)
	})
}

// --- ReloadCert -------------------------------------------------------------

// providedRenew sets fx for a provided certificate (module disabled), valid for days days.
func (fx *renewFix) provided(days int) (certPEM, keyPEM []byte) {
	fx.t.Helper()
	fx.d.Config.Modules[modules.Certificate] = false
	fx.d.Config.TLSCertFile, fx.d.Config.TLSKeyFile = providedCert, providedKey
	return provide(fx.t, fx.root, testDomain, days)
}

func (fx *renewFix) read(p string) string {
	fx.t.Helper()
	b, err := os.ReadFile(filepath.Join(fx.root, p))
	require.NoError(fx.t, err)
	return string(b)
}

func TestReloadCert_RefusesWhenModuleOn(t *testing.T) {
	fx := newRenewFix(t, 60)
	_, err := ReloadCert(context.Background(), fx.d)
	var se *StepError
	require.ErrorAs(t, err, &se)
	assert.Equal(t, "The certificate module is active: Basalith manages the certificate itself.", se.Cause)
	assert.Equal(t, "To renew it: sudo basalith cert renew --force.", se.Fix)
	assert.Empty(t, fx.order)
}

func TestReloadCert_InvalidKeepsOld(t *testing.T) {
	fx := newRenewFix(t, 60)
	old := fx.read(poolersetup.CertFile)
	fx.provided(-3)
	var log bytes.Buffer
	fx.d.Log = &log
	_, err := ReloadCert(context.Background(), fx.d)
	var se *StepError
	require.ErrorAs(t, err, &se)
	assert.True(t, strings.HasPrefix(se.Cause, "The provided certificate expired on "), se.Cause)
	assert.Equal(t, "Renew it (for example sudo certbot renew), then try again.", se.Fix)
	assert.Equal(t, old, fx.read(poolersetup.CertFile), "the old copy is kept")
	assert.Empty(t, fx.order, "no reload")
	line := strings.TrimSpace(log.String())
	ts, rest, ok := strings.Cut(line, " ")
	require.True(t, ok, line)
	_, perr := time.Parse(time.RFC3339, ts)
	assert.NoError(t, perr, "timestamped line: %s", line)
	assert.Equal(t, "cert reload: refused: "+se.Cause, rest)
}

func TestReloadCert_CopiesThenReloads(t *testing.T) {
	fx := newRenewFix(t, 60)
	cert, key := fx.provided(85)
	reload := fx.d.Reload
	fx.d.Reload = func(ctx context.Context, dsn string) error {
		assert.Equal(t, string(key), fx.read(poolersetup.KeyFile), "key copied before RELOAD")
		assert.Equal(t, string(cert), fx.read(poolersetup.CertFile), "certificate copied before RELOAD")
		assert.Equal(t, SourcePending+"\n", fx.read(CertSourcePath))
		return reload(ctx, dsn)
	}
	res, err := ReloadCert(context.Background(), fx.d)
	require.NoError(t, err)
	assert.True(t, res.Changed)
	assert.WithinDuration(t, time.Now().Add(85*24*time.Hour), res.NotAfter, time.Minute)
	assert.Equal(t, []string{"reload"}, fx.order)
	ki, err := os.Stat(filepath.Join(fx.root, poolersetup.KeyFile))
	require.NoError(t, err)
	ci, err := os.Stat(filepath.Join(fx.root, poolersetup.CertFile))
	require.NoError(t, err)
	assert.False(t, ci.ModTime().Before(ki.ModTime()), "the key is written before the certificate")
}

func TestReloadCert_UnchangedNoReload(t *testing.T) {
	fx := newRenewFix(t, 60)
	fx.provided(85)
	_, err := ReloadCert(context.Background(), fx.d)
	require.NoError(t, err)
	require.Equal(t, []string{"reload"}, fx.order)

	res, err := ReloadCert(context.Background(), fx.d)
	require.NoError(t, err)
	assert.False(t, res.Changed)
	assert.WithinDuration(t, time.Now().Add(85*24*time.Hour), res.NotAfter, time.Minute)
	assert.Equal(t, []string{"reload"}, fx.order, "identical copy: no reload")
}

func TestReloadCert_ReloadFailure(t *testing.T) {
	fx := newRenewFix(t, 60)
	fx.provided(85)
	fx.d.Reload = func(context.Context, string) error {
		return assert.AnError
	}
	_, err := ReloadCert(context.Background(), fx.d)
	var se *StepError
	require.ErrorAs(t, err, &se)
	assert.Contains(t, se.Cause, "PgBouncer did not reload it")
	assert.NotContains(t, se.Cause, "admin-secret-xyz")
	assert.Equal(t, SourcePending+"\n", fx.read(CertSourcePath))

	// New try, identical files: the missed reload is redone.
	fx.d.Reload = func(context.Context, string) error {
		fx.order = append(fx.order, "reload")
		return nil
	}
	res, err := ReloadCert(context.Background(), fx.d)
	require.NoError(t, err)
	assert.True(t, res.Changed)
	assert.Equal(t, []string{"reload"}, fx.order)
	assert.Equal(t, "provided\n", fx.read(CertSourcePath))
}

func TestReloadCert_CopyFailureRefusedAndPending(t *testing.T) {
	fx := newRenewFix(t, 60)
	fx.provided(85)
	var log bytes.Buffer
	fx.d.Log = &log
	require.NoError(t, os.Mkdir(filepath.Join(fx.root, poolersetup.KeyFile), 0o755))
	_, err := ReloadCert(context.Background(), fx.d)
	var se *StepError
	require.ErrorAs(t, err, &se)
	assert.True(t, strings.HasPrefix(se.Cause, "The provided certificate could not be copied to "+poolersetup.TLSDir+": "), se.Cause)
	assert.Contains(t, se.Cause, "privkey.pem", "the cause gives the error")
	assert.Contains(t, log.String(), "cert reload: refused: "+se.Cause)
	assert.Empty(t, fx.order, "no reload")
	assert.Equal(t, SourcePending+"\n", fx.read(CertSourcePath), "never taken for acme")
}

func TestRenewCert_RefusesWhenModuleOff(t *testing.T) {
	fx := newRenewFix(t, 5)
	fx.provided(85)
	_, err := RenewCert(context.Background(), fx.d, true)
	var se *StepError
	require.ErrorAs(t, err, &se)
	assert.Equal(t, "The certificate module is disabled: your certificate is managed outside Basalith.", se.Cause)
	assert.Equal(t, "After it is renewed, run sudo basalith cert reload.", se.Fix)
	assert.Empty(t, fx.order, "neither Let's Encrypt nor reload")
}

func TestRenewCert_WritesACMESource(t *testing.T) {
	fx := newRenewFix(t, 5)
	_, err := RenewCert(context.Background(), fx.d, false)
	require.NoError(t, err)
	assert.Equal(t, "acme\n", fx.read(CertSourcePath))
}

func TestReloadCert_ReloadsValkey(t *testing.T) {
	fx := newRenewFix(t, 60)
	fx.provided(85)
	calls := fx.withCache()
	fx.d.Config.Modules[modules.Certificate] = false
	res, err := ReloadCert(context.Background(), fx.d)
	require.NoError(t, err)
	assert.True(t, res.Changed)
	assert.Equal(t, []string{"reload", "reload valkey"}, fx.order)
	assert.Len(t, *calls, 1)
	assert.Equal(t, SourceProvided+"\n", fx.read(CertSourcePath))
}

func TestReloadCert_ValkeyFailureRetried(t *testing.T) {
	fx := newRenewFix(t, 60)
	fx.provided(85)
	fx.withCache()
	fx.d.Config.Modules[modules.Certificate] = false
	fx.d.ReloadCache = func(context.Context, string, string, string, string) error {
		return errors.New("valkey-secret-xyz refused")
	}
	_, err := ReloadCert(context.Background(), fx.d)
	var se *StepError
	require.ErrorAs(t, err, &se)
	assert.Contains(t, se.Cause, "the cache (Valkey) did not reload it")
	assert.NotContains(t, se.Cause+se.Fix, "valkey-secret-xyz")
	assert.Equal(t, SourcePending+"\n", fx.read(CertSourcePath), "the next cert reload redoes it")

	calls := fx.withCache()
	fx.d.Config.Modules[modules.Certificate] = false
	res, err := ReloadCert(context.Background(), fx.d)
	require.NoError(t, err)
	assert.True(t, res.Changed)
	assert.Len(t, *calls, 1)
}

// Step 3 redone with a renewed Let's Encrypt certificate: PgBouncer and Valkey
// both reload it.
func TestStepCert_ACMEReloadsValkey(t *testing.T) {
	fx := newFixture(t)
	calls := fx.fakeCache()
	fx.installed()
	vals := fx.conf()
	vals[modules.Cache.Key()] = "on"
	fx.writeConf(vals)
	fx.fake.On("docker inspect -f {{.State.Status}} basalith-valkey", out("running\n"), nil)
	fx.served(10, SourceACME) // to renew
	_, err := fx.inst.Reconcile(context.Background())
	require.NoError(t, err)
	require.Len(t, calls.reloads, 1)
	assert.Equal(t, "/run/basalith/valkey/valkey.sock|"+poolersetup.CertFile+"|"+poolersetup.KeyFile, calls.reloads[0])
	assert.Equal(t, SourceACME+"\n", fx.read(CertSourcePath))
}
