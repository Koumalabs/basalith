package install

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/acme"
	"github.com/basalith/basalith/internal/cachesetup"
	"github.com/basalith/basalith/internal/certfile"
	"github.com/basalith/basalith/internal/config"
	"github.com/basalith/basalith/internal/firewall"
	"github.com/basalith/basalith/internal/guard"
	"github.com/basalith/basalith/internal/modules"
	"github.com/basalith/basalith/internal/poolersetup"
	"github.com/basalith/basalith/internal/system"
)

// installed does a complete installation with these modules disabled (and
// the provided certificate if certificate is one of them), then makes the
// commands answer as on an installed machine: PgBouncer is running.
func (fx *fixture) installed(without ...modules.Name) {
	fx.t.Helper()
	in := fx.inputs()
	in.Without = without
	for _, n := range without {
		if n == modules.Certificate {
			provide(fx.t, fx.root, testDomain, 80)
			in.CertFile, in.KeyFile = providedCert, providedKey
		}
	}
	_, err := fx.inst.Run(context.Background(), in)
	require.NoError(fx.t, err)
	fx.drain()
	fx.asInstalled()
	fx.fake.On("docker inspect -f {{.State.Status}} basalith-pgbouncer", out("running\n"), nil)
	// PgBouncer is running: RELOAD succeeds (the tests that follow replace it).
	fx.inst.hooks.reload = func(context.Context, string) error { return nil }
}

// since returns the commands run since the n-th.
func (fx *fixture) since(n int) []string { return fx.fake.Lines()[n:] }

// snapshot returns the content of each file of the machine.
func (fx *fixture) snapshot() map[string]string {
	fx.t.Helper()
	files := map[string]string{}
	require.NoError(fx.t, filepath.WalkDir(fx.root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		files[strings.TrimPrefix(p, fx.root)] = string(b)
		return nil
	}))
	return files
}

func (fx *fixture) view() modules.View {
	fx.t.Helper()
	v, err := modules.ReadView(fx.inst.Files)
	require.NoError(fx.t, err)
	return v
}

func (fx *fixture) apply(n modules.Name, enable bool, o ModuleOptions) ([]string, error) {
	fx.t.Helper()
	p, err := fx.inst.PlanModule(context.Background(), n, enable, o)
	require.NoError(fx.t, err)
	return fx.inst.ApplyModule(context.Background(), p)
}

func TestPlanModule_DisableCertificate_Invalid(t *testing.T) {
	cases := map[string]struct {
		write func(t *testing.T, root string)
		cause string
	}{
		"wrong domain": {
			write: func(t *testing.T, root string) { provide(t, root, "other.example.com", 80) },
			cause: "The provided certificate does not cover db.exemple.com (it covers: other.example.com).",
		},
		"expired": {
			write: func(t *testing.T, root string) { provide(t, root, testDomain, -2) },
			cause: "The provided certificate expired on",
		},
		"key that does not match": {
			write: func(t *testing.T, root string) {
				provide(t, root, testDomain, 80)
				_, other, _, err := selfSigned(t, testDomain, time.Now().Add(80*24*time.Hour))
				require.NoError(t, err)
				require.NoError(t, os.WriteFile(filepath.Join(root, providedKey), other, 0o600))
			},
			cause: "The key " + providedKey + " does not match the certificate " + providedCert + ".",
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			fx := newFixture(t)
			fx.installed()
			c.write(t, fx.root)
			before := fx.snapshot()
			_, err := fx.inst.PlanModule(context.Background(), modules.Certificate, false,
				ModuleOptions{CertFile: providedCert, KeyFile: providedKey})
			var ce *certfile.Error
			require.ErrorAs(t, err, &ce)
			assert.Contains(t, ce.Cause, c.cause)
			assert.Equal(t, before, fx.snapshot(), "no file written")
		})
	}
}

func TestPlanModule_DisableCertificate_NoPaths(t *testing.T) {
	fx := newFixture(t)
	fx.installed()
	_, err := fx.inst.PlanModule(context.Background(), modules.Certificate, false, ModuleOptions{})
	var se *StepError
	require.ErrorAs(t, err, &se)
	assert.Contains(t, se.Fix, "--cert")
}

func TestApplyModule_DisableCertificate(t *testing.T) {
	fx := newFixture(t)
	fx.installed()
	cert, _ := provide(t, fx.root, testDomain, 80)
	reloads := 0
	fx.inst.hooks.reload = func(context.Context, string) error { reloads++; return nil }
	n := len(fx.fake.Lines())

	lines, err := fx.apply(modules.Certificate, false, ModuleOptions{CertFile: providedCert, KeyFile: providedKey})
	require.NoError(t, err)
	cmds := fx.since(n)
	assert.Contains(t, cmds, "systemctl disable --now basalith-cert-renew.timer")
	assert.Equal(t, string(cert), fx.read(poolersetup.CertFile), "copy written")
	assert.Equal(t, 1, reloads)
	for _, l := range cmds {
		assert.False(t, strings.HasPrefix(l, "docker restart"), l)
		assert.False(t, strings.HasPrefix(l, "docker rm"), l)
	}
	assert.Contains(t, strings.Join(lines, "\n"), DeployHookLine)
	assert.Contains(t, strings.Join(lines, "\n"), DeployHookScript)
	conf := fx.conf()
	assert.Equal(t, "off", conf["BASALITH_MODULE_CERTIFICATE"])
	assert.Equal(t, providedCert, conf["BASALITH_TLS_CERT_FILE"])
	assert.Equal(t, providedKey, conf["BASALITH_TLS_KEY_FILE"])
	assert.NotContains(t, fx.read(firewall.NftPath), " 80", "80 closed again")
	assert.False(t, fx.view().Modules[modules.Certificate])
	assert.Equal(t, fx.confSettings().Digest(), fx.state().SettingsDigest)
}

func TestPlanModule_EnableCertificate_Port80Busy(t *testing.T) {
	fx := newFixture(t)
	fx.installed(modules.Certificate)
	fx.fake.On("ss -ltnpH", out(`LISTEN 0 511 0.0.0.0:80 0.0.0.0:* users:(("nginx",pid=1234,fd=6))`+"\n"), nil)
	reachable := fx.reachable

	_, err := fx.inst.PlanModule(context.Background(), modules.Certificate, true, ModuleOptions{})
	var se *StepError
	require.ErrorAs(t, err, &se)
	assert.Equal(t, "nginx is listening on 80, wanted by Let's Encrypt (certificate module).", se.Cause)
	assert.NotContains(t, strings.ToLower(se.Fix), "stop")
	assert.Equal(t, reachable, fx.reachable, "PlanModule does not call Let's Encrypt")
}

func TestApplyModule_EnableCertificate(t *testing.T) {
	fx := newFixture(t)
	fx.installed(modules.Certificate)
	var order []string
	var obtained []byte
	fx.inst.hooks.reachable = func(context.Context, acme.Options, string) error {
		assert.Contains(t, fx.read(firewall.NftPath), "80, ", "80 open before the test")
		order = append(order, "reachable")
		return nil
	}
	fx.inst.hooks.obtain = func(_ context.Context, _ acme.Options, domain string) ([]byte, []byte, time.Time, error) {
		order = append(order, "obtain")
		c, k, na, err := selfSigned(t, domain, time.Now().Add(90*24*time.Hour))
		obtained = c
		return c, k, na, err
	}
	reloadAt := -1 // commands run at the time of the RELOAD
	fx.inst.hooks.reload = func(context.Context, string) error {
		reloadAt = len(fx.fake.Lines())
		assert.Equal(t, string(obtained), fx.read(poolersetup.CertFile), "installed before RELOAD")
		assert.Equal(t, SourceACMEPending+"\n", fx.read(CertSourcePath), "marked to reload until the RELOAD")
		order = append(order, "reload")
		return nil
	}
	n := len(fx.fake.Lines())

	_, err := fx.apply(modules.Certificate, true, ModuleOptions{})
	require.NoError(t, err)
	assert.Equal(t, []string{"reachable", "obtain", "reload"}, order)
	cmds := fx.since(n)
	nft := indexOf(cmds, "nft -f")
	timer := indexOf(cmds, "systemctl enable --now basalith-cert-renew.timer")
	require.GreaterOrEqual(t, nft, 0, "%v", cmds)
	assert.GreaterOrEqual(t, timer, reloadAt-n, "timer enabled after RELOAD")
	for _, l := range cmds {
		assert.False(t, strings.HasPrefix(l, "docker restart"), l)
		assert.False(t, strings.HasPrefix(l, "docker rm"), l)
	}
	assert.Equal(t, "on", fx.conf()["BASALITH_MODULE_CERTIFICATE"])
	assert.True(t, fx.view().Modules[modules.Certificate])
	assert.Equal(t, fx.confSettings().Digest(), fx.state().SettingsDigest)
}

func TestApplyModule_EnableCertificate_UnreachableRestores(t *testing.T) {
	fx := newFixture(t)
	fx.installed(modules.Certificate)
	fx.inst.hooks.reachable = func(context.Context, acme.Options, string) error {
		return errors.New("connection refused")
	}
	obtained := fx.obtained
	n := len(fx.fake.Lines())

	_, err := fx.apply(modules.Certificate, true, ModuleOptions{})
	var se *StepError
	require.ErrorAs(t, err, &se)
	assert.NotContains(t, se.Cause, "connection refused", "the raw text stays in the log")
	assert.Equal(t, "off", fx.conf()["BASALITH_MODULE_CERTIFICATE"])
	assert.Equal(t, 2, countPrefix(fx.since(n), "nft -f"), "step 2 is replayed with the old value")
	assert.NotContains(t, fx.read(firewall.NftPath), " 80", "80 closed again")
	assert.Equal(t, obtained, fx.obtained, "obtain never called")
	assert.False(t, fx.view().Modules[modules.Certificate])
	assert.Equal(t, fx.confSettings().Digest(), fx.state().SettingsDigest, "nothing is pending")
}

func TestPlanModule_PendingHandEditRefused(t *testing.T) {
	fx := newFixture(t)
	fx.installed()
	conf := fx.conf()
	conf["BASALITH_POOLER_PORT"] = "7000"
	fx.writeConf(conf)
	before := fx.snapshot()

	_, err := fx.inst.PlanModule(context.Background(), modules.Protection, false, ModuleOptions{})
	var se *StepError
	require.ErrorAs(t, err, &se)
	assert.Equal(t, "basalith.conf was modified since the last installation.", se.Cause)
	assert.Equal(t, "First run sudo basalith install again to apply it, then run this command again.", se.Fix)

	// ApplyModule redoes the check: a plan from before the modification is refused.
	_, err = fx.inst.ApplyModule(context.Background(), ModulePlan{Module: modules.Protection})
	require.ErrorAs(t, err, &se)
	assert.Equal(t, "basalith.conf was modified since the last installation.", se.Cause)
	assert.Equal(t, before, fx.snapshot(), "nothing written")
}

func TestApplyModule_DisableFirewall_RemovesOnlyOurs(t *testing.T) {
	fx := newFixture(t)
	fx.installed()
	// The pooler and port 80 are also opened by rules of
	// the user (I-1: otherwise, the change is refused).
	fx.ufwActive("6432/tcp                   ALLOW IN    Anywhere                   # basalith",
		"443/tcp                    ALLOW IN    Anywhere",
		"6432/tcp                   ALLOW IN    203.0.113.10",
		"80/tcp                     ALLOW IN    Anywhere",
		"6432/tcp (v6)              ALLOW IN    Anywhere (v6)",
		"80/tcp (v6)                ALLOW IN    Anywhere (v6)")
	n := len(fx.fake.Lines())

	p, err := fx.inst.PlanModule(context.Background(), modules.Firewall, false, ModuleOptions{})
	require.NoError(t, err)
	assert.True(t, p.StrongConfirm)
	_, err = fx.inst.ApplyModule(context.Background(), p)
	require.NoError(t, err)
	cmds := fx.since(n)
	assert.Contains(t, cmds, "ufw --force delete 1")
	for _, k := range []string{"2", "3", "4", "5", "6"} {
		assert.NotContains(t, cmds, "ufw --force delete "+k, "the user's rules stay")
	}
	assert.Contains(t, cmds, "nft delete table inet basalith")
	assert.Equal(t, "off", fx.conf()["BASALITH_MODULE_FIREWALL"])
}

func TestPlanModule_EnableFirewall_SSHNotFound(t *testing.T) {
	fx := newFixture(t)
	fx.installed(modules.Firewall)
	fx.sshGuessed()
	_, err := fx.inst.PlanModule(context.Background(), modules.Firewall, true, ModuleOptions{})
	var se *StepError
	require.ErrorAs(t, err, &se)
	assert.Contains(t, se.Cause, "SSH ports of this server")
}

func TestPlanModule_EnableFirewall_Reserved(t *testing.T) {
	fx := newFixture(t)
	fx.installed(modules.Firewall)
	fx.tableAbsent()
	fx.fake.On("ss -ltnupH", out(`tcp LISTEN 0 511 0.0.0.0:5432 0.0.0.0:* users:(("postgres",pid=1234,fd=6))`+"\n"), nil)
	p, err := fx.inst.PlanModule(context.Background(), modules.Firewall, true, ModuleOptions{})
	require.NoError(t, err)
	require.Len(t, p.Reserved, 1)
	assert.Equal(t, 5432, p.Reserved[0].Port)
	assert.Empty(t, p.Keep)
}

func TestApplyModule_DisableBackupsKeepsBackups(t *testing.T) {
	fx := newFixture(t)
	fx.installed()
	witness := "/var/lib/basalith/backups/app/2026-11-12.dump"
	require.NoError(t, os.MkdirAll(filepath.Join(fx.root, filepath.Dir(witness)), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(fx.root, witness), []byte("dump"), 0o600))
	n := len(fx.fake.Lines())

	_, err := fx.apply(modules.Backups, false, ModuleOptions{})
	require.NoError(t, err)
	assert.Equal(t, "dump", fx.read(witness))
	cmds := fx.since(n)
	assert.Contains(t, cmds, "systemctl disable --now basalith-backup.timer")
	assert.Equal(t, 1, countPrefix(cmds, "systemctl restart basalith-console.service"), "the console reads backupsEnabled again")
	assert.Equal(t, "off", fx.conf()["BASALITH_MODULE_BACKUPS"])

	// And enabled again: the console is restarted again.
	n = len(fx.fake.Lines())
	_, err = fx.apply(modules.Backups, true, ModuleOptions{})
	require.NoError(t, err)
	cmds = fx.since(n)
	assert.Contains(t, cmds, "systemctl enable --now basalith-backup.timer")
	assert.Equal(t, 1, countPrefix(cmds, "systemctl restart basalith-console.service"))
}

func TestApplyModule_BackupsConsoleOffNoRestart(t *testing.T) {
	fx := newFixture(t)
	fx.installed(modules.Console)
	n := len(fx.fake.Lines())
	_, err := fx.apply(modules.Backups, false, ModuleOptions{})
	require.NoError(t, err)
	assert.Zero(t, countPrefix(fx.since(n), "systemctl restart basalith-console.service"))
}

func TestApplyModule_ConsoleEnableWithoutAdmin(t *testing.T) {
	const line = "Create the account: sudo basalith admin create " + testEmail
	fx := newFixture(t)
	fx.installed(modules.Console)
	fx.noAdmin = true
	lines, err := fx.apply(modules.Console, true, ModuleOptions{})
	require.NoError(t, err)
	assert.Contains(t, lines, line)
	assert.Contains(t, fx.since(0), "systemctl enable --now basalith-console.service")
	assert.Empty(t, fx.adminCreated)

	fx = newFixture(t)
	fx.installed(modules.Console)
	lines, err = fx.apply(modules.Console, true, ModuleOptions{})
	require.NoError(t, err)
	assert.NotContains(t, lines, line)
}

func TestApplyModule_KeepsAlertChannelsInView(t *testing.T) {
	fx := newFixture(t)
	fx.installed()
	fx.inst.AlertChannels = func() ([]string, error) { return []string{"telegram"}, nil }
	_, err := fx.apply(modules.Protection, false, ModuleOptions{})
	require.NoError(t, err)
	v := fx.view()
	assert.Equal(t, []string{"telegram"}, v.AlertChannels)
	assert.False(t, v.Modules[modules.Protection])
}

func TestPlanModule_AlertsNeedsChannel(t *testing.T) {
	fx := newFixture(t)
	fx.installed()
	_, err := fx.inst.PlanModule(context.Background(), modules.Alerts, true, ModuleOptions{})
	var se *StepError
	require.ErrorAs(t, err, &se)
	assert.Equal(t, "No alert channel is configured.", se.Cause)
	assert.Equal(t, "Run sudo basalith alerts configure telegram (or discord), then run again.", se.Fix)

	fx.inst.AlertChannels = func() ([]string, error) { return []string{"discord"}, nil }
	p, err := fx.inst.PlanModule(context.Background(), modules.Alerts, true, ModuleOptions{})
	require.NoError(t, err)
	assert.False(t, p.Noop)
}

func TestPlanModule_Noop(t *testing.T) {
	fx := newFixture(t)
	fx.installed(modules.Certificate)
	p, err := fx.inst.PlanModule(context.Background(), modules.Certificate, false, ModuleOptions{})
	require.NoError(t, err)
	assert.True(t, p.Noop)
	p, err = fx.inst.PlanModule(context.Background(), modules.Protection, true, ModuleOptions{})
	require.NoError(t, err)
	assert.True(t, p.Noop)

	before := fx.snapshot()
	lines, err := fx.inst.ApplyModule(context.Background(), p)
	require.NoError(t, err)
	assert.Empty(t, lines)
	assert.Equal(t, before, fx.snapshot())
}

func TestApplyModule_LockBusy(t *testing.T) {
	fx := newFixture(t)
	fx.installed()
	busy := errors.New("lock held")
	fx.inst.Lock = func() (func(), error) { return nil, busy }
	p, err := fx.inst.PlanModule(context.Background(), modules.Protection, false, ModuleOptions{})
	require.NoError(t, err)
	before := fx.snapshot()
	n := len(fx.fake.Lines())
	_, err = fx.inst.ApplyModule(context.Background(), p)
	require.ErrorIs(t, err, busy)
	assert.Equal(t, before, fx.snapshot(), "nothing written")
	assert.Empty(t, fx.since(n), "no command")
}

func TestApplyModule_LockReleased(t *testing.T) {
	fx := newFixture(t)
	fx.installed()
	held, released := 0, 0
	fx.inst.Lock = func() (func(), error) { held++; return func() { released++ }, nil }
	_, err := fx.apply(modules.Protection, false, ModuleOptions{})
	require.NoError(t, err)
	assert.Equal(t, 1, held)
	assert.Equal(t, 1, released)
}

func TestPlanModule_Unfinished(t *testing.T) {
	fx := newFixture(t)
	fx.markDone(1, 2, 3, 4, 5)
	fx.writeConf(confWith(fx.settings(), nil))
	_, err := fx.inst.PlanModule(context.Background(), modules.Protection, false, ModuleOptions{})
	require.ErrorIs(t, err, errUnfinished)
}

func TestApplyModule_ProtectionReplaysOnlyStep6(t *testing.T) {
	fx := newFixture(t)
	fx.installed()
	var poolers, bootstraps = len(fx.poolerCalls), len(fx.bootstraps)
	n := len(fx.fake.Lines())
	lines, err := fx.apply(modules.Protection, false, ModuleOptions{})
	require.NoError(t, err)
	assert.Equal(t, []string{"Protection against password guessing: disabled"}, lines)
	assert.Equal(t, poolers, len(fx.poolerCalls), "PgBouncer is not touched")
	assert.Equal(t, bootstraps, len(fx.bootstraps))
	for _, l := range fx.since(n) {
		assert.False(t, strings.HasPrefix(l, "nft"), l)
		assert.False(t, strings.HasPrefix(l, "docker"), l)
	}
}

// --- tour de correction 1 --------------------------------------------------

// Let's Encrypt refuses after a successful test (limit, CAA, outage): everything is
// put back as before, like for an unreachable port 80.
func TestApplyModule_EnableCertificate_ObtainFailureRestores(t *testing.T) {
	fx := newFixture(t)
	fx.installed(modules.Certificate)
	provided := fx.read(poolersetup.CertFile)
	fx.inst.hooks.obtain = func(context.Context, acme.Options, string) ([]byte, []byte, time.Time, error) {
		return nil, nil, time.Time{}, errors.New("urn:ietf:params:acme:error:rateLimited: too many certificates")
	}
	n := len(fx.fake.Lines())

	_, err := fx.apply(modules.Certificate, true, ModuleOptions{})
	var se *StepError
	require.ErrorAs(t, err, &se)
	assert.Contains(t, se.Cause, "The certificate module stays disabled: nothing changed.")
	assert.NotContains(t, se.Fix, "Enter")
	assert.Equal(t, "off", fx.conf()["BASALITH_MODULE_CERTIFICATE"])
	assert.Equal(t, 2, countPrefix(fx.since(n), "nft -f"))
	assert.NotContains(t, fx.read(firewall.NftPath), " 80", "80 closed again")
	assert.Equal(t, provided, fx.read(poolersetup.CertFile), "the provided certificate is still served")
	assert.False(t, fx.view().Modules[modules.Certificate])
	assert.Equal(t, fx.confSettings().Digest(), fx.state().SettingsDigest, "nothing is pending")
}

// The Let's Encrypt certificate is installed but PgBouncer does not reload it:
// the provided certificate is put back in place and reloaded.
func TestApplyModule_EnableCertificate_ReloadFailureRestoresProvided(t *testing.T) {
	fx := newFixture(t)
	fx.installed(modules.Certificate)
	provided := fx.read(poolersetup.CertFile)
	reloads := 0
	fx.inst.hooks.reload = func(context.Context, string) error {
		reloads++
		if reloads == 1 {
			return errors.New("connection refused")
		}
		return nil
	}
	_, err := fx.apply(modules.Certificate, true, ModuleOptions{})
	var se *StepError
	require.ErrorAs(t, err, &se)
	assert.Equal(t, "off", fx.conf()["BASALITH_MODULE_CERTIFICATE"])
	assert.Equal(t, provided, fx.read(poolersetup.CertFile))
	assert.Equal(t, SourceProvided+"\n", fx.read(CertSourcePath))
	assert.Equal(t, 2, reloads, "the provided certificate is reloaded")
}

// A failed RELOAD after a new Let's Encrypt certificate leaves a
// marker: the next run reloads, even if the certificate is kept.
func TestStepCert_ACMEReloadFailureRetried(t *testing.T) {
	fx := newFixture(t)
	fx.installed()
	fx.served(10, SourceACME) // to renew
	fail := true
	reloads := 0
	fx.inst.hooks.reload = func(context.Context, string) error {
		reloads++
		if fail {
			return errors.New("connection refused")
		}
		return nil
	}
	_, err := fx.inst.Reconcile(context.Background())
	require.Error(t, err)
	assert.Equal(t, SourceACMEPending+"\n", fx.read(CertSourcePath))
	fx.drain()

	fail = false
	obtained := fx.obtained
	_, err = fx.inst.Reconcile(context.Background())
	require.NoError(t, err)
	assert.Equal(t, obtained, fx.obtained, "the valid certificate is kept")
	assert.Equal(t, 2, reloads, "reloaded at the next run")
	assert.Equal(t, SourceACME+"\n", fx.read(CertSourcePath))
}

func TestPlanModule_UnfinishedChangeRefused(t *testing.T) {
	fx := newFixture(t)
	fx.installed()
	st := fx.state()
	st.SettingsDigest = ""
	require.NoError(t, st.Save())
	_, err := fx.inst.PlanModule(context.Background(), modules.Protection, false, ModuleOptions{})
	var se *StepError
	require.ErrorAs(t, err, &se)
	assert.Equal(t, "The last module or settings change did not finish.", se.Cause)
	assert.Equal(t, "First run sudo basalith install again to apply it, then run this command again.", se.Fix)
}

func TestApplyModule_ConsoleAccountLineOnce(t *testing.T) {
	fx := newFixture(t)
	fx.installed(modules.Console)
	fx.noAdmin = true
	lines, err := fx.apply(modules.Console, true, ModuleOptions{})
	require.NoError(t, err)
	assert.Equal(t, 1, strings.Count(strings.Join(lines, "\n"), "admin create"), "%v", lines)
}

// A failed change does not make modules.json believe that it is
// applied: the view stays the old one and basalith.conf is more recent.
func TestApplyModule_FailureKeepsOldView(t *testing.T) {
	fx := newFixture(t)
	fx.installed()
	fx.fake.On("fail2ban-client", system.Result{}, exitErr(1, "fail2ban en panne"))
	_, err := fx.apply(modules.Protection, false, ModuleOptions{})
	require.Error(t, err)
	assert.True(t, fx.view().Modules[modules.Protection], "the old state")
	ci, err := os.Stat(filepath.Join(fx.root, config.DefaultFile))
	require.NoError(t, err)
	vi, err := os.Stat(filepath.Join(fx.root, modules.ViewPath))
	require.NoError(t, err)
	assert.True(t, ci.ModTime().After(vi.ModTime()), "module list reports it as late")
}

// C-1: module enable firewall --yes with UFW active adds no rule
// on a listening port that the user's UFW closes.
func TestApplyModule_EnableFirewall_UFWAddsNoListeningPort(t *testing.T) {
	fx := newFixture(t)
	fx.installed(modules.Firewall)
	fx.ufwActive("22/tcp                     ALLOW IN    Anywhere")
	fx.tableAbsent()
	fx.fake.On("ss -ltnupH", out(`tcp LISTEN 0 511 0.0.0.0:6379 0.0.0.0:* users:(("redis-server",pid=1234,fd=6))`+"\n"), nil)
	n := len(fx.fake.Lines())

	p, err := fx.inst.PlanModule(context.Background(), modules.Firewall, true, ModuleOptions{})
	require.NoError(t, err)
	assert.Empty(t, p.Keep)
	assert.Empty(t, p.Reserved)
	assert.Contains(t, p.Actions, UFWNotice)
	_, err = fx.inst.ApplyModule(context.Background(), p)
	require.NoError(t, err)
	for _, l := range fx.since(n) {
		assert.NotContains(t, l, "6379", l)
	}
	assert.Empty(t, fx.conf()["BASALITH_FIREWALL_EXTRA_PORTS"])
}

// I-1: with UFW active, disabling the firewall removes the "basalith" rules
// and UFW would close the pooler right away (and the certificate's 80). As long
// as no user rule opens them, the change is refused,
// with the exact command to run first; --yes changes nothing (the refusal
// comes from the plan), and ApplyModule redoes the check.
func TestPlanModule_DisableFirewall_UFWRefusesWithoutUserRule(t *testing.T) {
	fx := newFixture(t)
	fx.installed()
	fx.ufwActive("22/tcp                     ALLOW IN    Anywhere",
		"6432/tcp                   ALLOW IN    Anywhere                   # basalith",
		"80/tcp                     ALLOW IN    Anywhere                   # basalith",
		"22/tcp (v6)                ALLOW IN    Anywhere (v6)",
		"6432/tcp (v6)              ALLOW IN    Anywhere (v6)              # basalith",
		"80/tcp (v6)                ALLOW IN    Anywhere (v6)              # basalith")
	before := fx.snapshot()
	n := len(fx.fake.Lines())

	_, err := fx.inst.PlanModule(context.Background(), modules.Firewall, false, ModuleOptions{})
	var se *StepError
	require.ErrorAs(t, err, &se)
	assert.Equal(t, "UFW is active and none of your UFW rules opens ports 80, 6432: without the firewall module, Basalith removes its rules and UFW would close them right away.", se.Cause)
	assert.Equal(t, "First run sudo ufw allow 80/tcp and sudo ufw allow 6432/tcp, then run sudo basalith module disable firewall again.", se.Fix)

	_, err = fx.inst.ApplyModule(context.Background(), ModulePlan{Module: modules.Firewall, StrongConfirm: true})
	require.ErrorAs(t, err, &se)
	assert.Contains(t, se.Cause, "UFW is active")
	for _, l := range fx.since(n) {
		assert.False(t, strings.HasPrefix(l, "ufw --force delete"), l)
	}
	assert.Equal(t, before, fx.snapshot(), "nothing written")

	// A single port to open: the singular text.
	fx.ufwActive("6432/tcp                   ALLOW IN    Anywhere                   # basalith",
		"80/tcp                     ALLOW IN    Anywhere",
		"80/tcp (v6)                ALLOW IN    Anywhere (v6)")
	_, err = fx.inst.PlanModule(context.Background(), modules.Firewall, false, ModuleOptions{})
	require.ErrorAs(t, err, &se)
	assert.Equal(t, "UFW is active and none of your UFW rules opens port 6432: without the firewall module, Basalith removes its rules and UFW would close it right away.", se.Cause)
	assert.Equal(t, "First run sudo ufw allow 6432/tcp, then run sudo basalith module disable firewall again.", se.Fix)
}

// M-9: a failed RELOAD after "module enable certificate" puts the
// provided certificate back; the next attempt reuses the Let's
// Encrypt certificate already obtained (kept in ACMEDir) instead of asking for a new
// (limit of 5 duplicates per week).
func TestApplyModule_EnableCertificate_RetryReusesObtainedCert(t *testing.T) {
	fx := newFixture(t)
	fx.installed(modules.Certificate)
	reloads := 0
	fx.inst.hooks.reload = func(context.Context, string) error {
		reloads++
		if reloads == 1 {
			return errors.New("connection refused")
		}
		return nil
	}
	_, err := fx.apply(modules.Certificate, true, ModuleOptions{})
	require.Error(t, err)
	obtained := fx.obtained
	require.Equal(t, 1, obtained)

	_, err = fx.apply(modules.Certificate, true, ModuleOptions{})
	require.NoError(t, err)
	assert.Equal(t, obtained, fx.obtained, "no new request to Let's Encrypt")
	assert.Equal(t, "on", fx.conf()["BASALITH_MODULE_CERTIFICATE"])
	assert.Equal(t, SourceACME+"\n", fx.read(CertSourcePath))
	notAfter, ok := currentCert(fx.inst.Files, testDomain, time.Now())
	require.True(t, ok)
	assert.Greater(t, time.Until(notAfter), 80*24*time.Hour)
	fi, err := os.Stat(filepath.Join(fx.root, lastCertKey))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), fi.Mode().Perm())
}

// n1Rules: UFW active, the pooler and 80 opened only by the
// "basalith" rules; SSH by a user rule.
var n1Rules = []string{
	"22/tcp                     ALLOW IN    Anywhere",
	"6432/tcp                   ALLOW IN    Anywhere                   # basalith",
	"80/tcp                     ALLOW IN    Anywhere                   # basalith",
	"22/tcp (v6)                ALLOW IN    Anywhere (v6)",
	"6432/tcp (v6)              ALLOW IN    Anywhere (v6)              # basalith",
	"80/tcp (v6)                ALLOW IN    Anywhere (v6)              # basalith",
}

const n1Cause = "UFW is active and none of your UFW rules opens port 6432: without the firewall module, Basalith removes its rules and UFW would close it right away."

// assertN1Refused checks the I-1 refusal from before step 1: same cause,
// no step run, no rule removed, no file modified.
func assertN1Refused(t *testing.T, fx *fixture, err error, before map[string]string, n int, fix string) {
	t.Helper()
	var se *StepError
	require.ErrorAs(t, err, &se)
	assert.Equal(t, n1Cause, se.Cause)
	assert.Equal(t, fix, se.Fix)
	for _, l := range fx.since(n) {
		assert.False(t, strings.HasPrefix(l, "ufw --force delete"), l)
		assert.False(t, strings.HasPrefix(l, "ufw allow"), l)
	}
	assert.Equal(t, before, fx.snapshot(), "nothing written")
	evs := fx.drain()
	require.NotEmpty(t, evs)
	for _, e := range evs {
		assert.NotEqual(t, StepStarted, e.Kind, "no step run")
	}
	last := evs[len(evs)-1]
	assert.Equal(t, StepFailed, last.Kind)
	assert.Equal(t, 0, last.Step)
	assert.Equal(t, PrepTitle, last.Title)
}

// N-1: "install --without firewall" (command line, or box unchecked
// in the TUI: same Inputs) refuses like "module disable firewall"
// as long as no user rule opens the pooler.
func TestRun_WithoutFirewall_UFWRefusesWithoutUserRule(t *testing.T) {
	fx := newFixture(t)
	fx.installed(modules.Certificate)
	fx.ufwActive(n1Rules...)
	before := fx.snapshot()
	n := len(fx.fake.Lines())
	fx.drain()

	in := fx.inputs()
	in.Without = []modules.Name{modules.Certificate, modules.Firewall}
	in.CertFile, in.KeyFile = providedCert, providedKey
	_, err := fx.inst.Run(context.Background(), in)
	assertN1Refused(t, fx, err, before, n,
		"First run sudo ufw allow 6432/tcp, then run sudo basalith install again.")
}

// N-1: BASALITH_MODULE_FIREWALL="off" written by hand, then "install".
func TestRun_FirewallOffByHand_UFWRefusesWithoutUserRule(t *testing.T) {
	fx := newFixture(t)
	fx.installed(modules.Certificate)
	fx.ufwActive(n1Rules...)
	conf := fx.conf()
	conf["BASALITH_MODULE_FIREWALL"] = "off"
	fx.writeConf(conf)
	before := fx.snapshot()
	n := len(fx.fake.Lines())
	fx.drain()

	in := fx.inputs()
	in.Without = []modules.Name{modules.Certificate}
	in.CertFile, in.KeyFile = providedCert, providedKey
	_, err := fx.inst.Run(context.Background(), in)
	assertN1Refused(t, fx, err, before, n,
		"First run sudo ufw allow 6432/tcp, then run sudo basalith install again.")
}

// N-1: "upgrade apply" (Reconcile) with the module off in the file.
func TestReconcile_FirewallOff_UFWRefusesWithoutUserRule(t *testing.T) {
	fx := newFixture(t)
	fx.installed(modules.Certificate)
	fx.ufwActive(n1Rules...)
	conf := fx.conf()
	conf["BASALITH_MODULE_FIREWALL"] = "off"
	fx.writeConf(conf)
	before := fx.snapshot()
	n := len(fx.fake.Lines())
	fx.drain()

	_, err := fx.inst.Reconcile(context.Background())
	assertN1Refused(t, fx, err, before, n,
		"First run sudo ufw allow 6432/tcp, then run sudo basalith upgrade again.")
}

// N-1, what is not refused: a user rule opens the pooler,
// or the firewall was never put in place (new installation without firewall).
func TestRun_WithoutFirewall_UFWAllowedCases(t *testing.T) {
	fx := newFixture(t)
	fx.installed(modules.Certificate)
	fx.ufwActive(append(n1Rules, "6432/tcp                   ALLOW IN    Anywhere",
		"6432/tcp (v6)              ALLOW IN    Anywhere (v6)")...)
	in := fx.inputs()
	in.Without = []modules.Name{modules.Certificate, modules.Firewall}
	in.CertFile, in.KeyFile = providedCert, providedKey
	_, err := fx.inst.Run(context.Background(), in)
	require.NoError(t, err)
	assert.False(t, fx.view().Modules[modules.Firewall])

	fresh := newFixture(t)
	fresh.ufwActive(n1Rules...)
	in = fresh.inputs()
	in.Without = []modules.Name{modules.Firewall}
	_, err = fresh.inst.Run(context.Background(), in)
	require.NoError(t, err, "new installation: nothing was opened by Basalith")
}

// N-1: FirewallOffCheck is the check that "upgrade" does with the
// binary in place, before any change.
func TestFirewallOffCheck(t *testing.T) {
	fx := newFixture(t)
	fx.installed(modules.Certificate)
	fx.ufwActive(n1Rules...)
	require.NoError(t, fx.inst.FirewallOffCheck(context.Background()), "module active: nothing to refuse")

	conf := fx.conf()
	conf["BASALITH_MODULE_FIREWALL"] = "off"
	fx.writeConf(conf)
	before := fx.snapshot()
	err := fx.inst.FirewallOffCheck(context.Background())
	var se *StepError
	require.ErrorAs(t, err, &se)
	assert.Equal(t, n1Cause, se.Cause)
	assert.Equal(t, "First run sudo ufw allow 6432/tcp, then run sudo basalith upgrade again.", se.Fix)
	assert.Equal(t, before, fx.snapshot())
}

// The updates module: its timer follows the module (step 7), and its key
// is only written at off (an old binary refuses an unknown key).
func TestApplyModule_Updates(t *testing.T) {
	fx := newFixture(t)
	fx.installed()
	assert.NotContains(t, fx.conf(), "BASALITH_MODULE_UPDATES")
	assert.NotContains(t, fx.conf(), config.KeyUpdatesTime)
	assert.Contains(t, fx.read("/etc/systemd/system/basalith-updates-auto.timer"), "OnCalendar=*-*-* 04:00:00\n")
	assert.True(t, fx.view().Modules[modules.Updates])
	// An installation marks the announcement: the summary already shows the module.
	_, err := os.Stat(filepath.Join(fx.root, UpdatesNoticePath))
	require.NoError(t, err)

	n := len(fx.fake.Lines())
	_, err = fx.apply(modules.Updates, false, ModuleOptions{})
	require.NoError(t, err)
	assert.Contains(t, fx.since(n), "systemctl disable --now basalith-updates-auto.timer")
	assert.Equal(t, "off", fx.conf()["BASALITH_MODULE_UPDATES"])
	_, err = os.Stat(filepath.Join(fx.root, "/etc/systemd/system/basalith-updates-auto.timer"))
	assert.True(t, os.IsNotExist(err))
	assert.False(t, fx.view().Modules[modules.Updates])

	n = len(fx.fake.Lines())
	_, err = fx.apply(modules.Updates, true, ModuleOptions{})
	require.NoError(t, err)
	assert.Contains(t, fx.since(n), "systemctl enable --now basalith-updates-auto.timer")
	assert.NotContains(t, fx.conf(), "BASALITH_MODULE_UPDATES", "back to the default value: key removed")
	assert.Contains(t, fx.read("/etc/systemd/system/basalith-updates-auto.timer"), "OnCalendar=*-*-* 04:00:00\n")
}

// Changing the slot in basalith.conf then rerunning the installation rewrites
// the timer and restarts it (systemd does not otherwise recompute the next
// run).
func TestModuleChange_UpdatesHour(t *testing.T) {
	fx := newFixture(t)
	fx.installed()
	conf := fx.conf()
	conf[config.KeyUpdatesTime] = "05:30"
	fx.writeConf(conf)

	// Waiting for installation: a module change is refused.
	_, err := fx.inst.PlanModule(context.Background(), modules.Protection, false, ModuleOptions{})
	require.Error(t, err)

	n := len(fx.fake.Lines())
	_, err = fx.inst.Run(context.Background(), fx.inputs())
	require.NoError(t, err)
	fx.drain()
	assert.Contains(t, fx.read("/etc/systemd/system/basalith-updates-auto.timer"), "OnCalendar=*-*-* 05:30:00\n")
	assert.Contains(t, fx.since(n), "systemctl restart basalith-updates-auto.timer")
	assert.Equal(t, "05:30", fx.conf()[config.KeyUpdatesTime])
	assert.Equal(t, "05:30", fx.view().UpdatesTime)

	// A slot during the backup is refused before any change.
	conf = fx.conf()
	conf[config.KeyUpdatesTime] = "03:15"
	fx.writeConf(conf)
	_, err = fx.inst.Run(context.Background(), fx.inputs())
	var se *StepError
	require.ErrorAs(t, err, &se)
	assert.Contains(t, se.Cause, "BASALITH_UPDATES_TIME falls during the nightly backup")
	fx.drain()
}

func TestApplyModule_CacheEnableDisable(t *testing.T) {
	fx := newFixture(t)
	calls := fx.fakeCache()
	fx.installed()
	require.Empty(t, calls.ensure)

	p, err := fx.inst.PlanModule(context.Background(), modules.Cache, true, ModuleOptions{})
	require.NoError(t, err)
	assert.False(t, p.StrongConfirm)
	lines, err := fx.inst.ApplyModule(context.Background(), p)
	require.NoError(t, err)
	assert.Equal(t, "on", fx.conf()[modules.Cache.Key()])
	require.Len(t, calls.ensure, 1)
	assert.Equal(t, 6380, calls.ensure[0].Port)
	assert.Contains(t, fx.read(firewall.NftPath), "meter basalith_cache4")
	assert.Contains(t, fx.read(firewall.NftPath), "tcp dport { 80, 6380, 6432 } accept")
	assert.True(t, fx.view().Modules[modules.Cache])
	assert.Equal(t, fx.confSettings().Digest(), fx.state().SettingsDigest)
	assert.Contains(t, strings.Join(lines, "\n"), "Valkey on port 6380")

	// The ACL folder holds the cache users.
	require.NoError(t, fx.inst.Files.MkdirAll(cachesetup.ACLDir, 0o700, "", ""))
	require.NoError(t, fx.inst.Files.Write(cachesetup.ACLFile, []byte("user myapp on\n"), 0o600, "", ""))

	p, err = fx.inst.PlanModule(context.Background(), modules.Cache, false, ModuleOptions{})
	require.NoError(t, err)
	assert.True(t, p.StrongConfirm)
	assert.Equal(t, CacheRemovePhrase, p.ConfirmPhrase)
	assert.Equal(t, "remove cache", CacheRemovePhrase)

	// Without the typed confirmation: refused, nothing changes.
	_, err = fx.inst.ApplyModule(context.Background(), p)
	var se *StepError
	require.ErrorAs(t, err, &se)
	assert.Contains(t, se.Fix, "remove cache")
	assert.Zero(t, calls.removed)
	assert.Equal(t, "on", fx.conf()[modules.Cache.Key()])
	_, err = os.Stat(filepath.Join(fx.root, cachesetup.ACLFile))
	require.NoError(t, err)

	p.Confirmation = CacheRemovePhrase
	_, err = fx.inst.ApplyModule(context.Background(), p)
	require.NoError(t, err)
	assert.Equal(t, 1, calls.removed)
	_, err = os.Stat(filepath.Join(fx.root, cachesetup.ACLDir))
	assert.True(t, errors.Is(err, fs.ErrNotExist), "the ACL folder is removed")
	assert.NotContains(t, fx.read(firewall.NftPath), "6380")
	assert.Empty(t, fx.conf()[modules.Cache.Key()], "off is the default: not written")
	assert.False(t, fx.view().Modules[modules.Cache])
	assert.Equal(t, fx.confSettings().Digest(), fx.state().SettingsDigest)
}

func TestPlanModule_EnableCache_PortBusy(t *testing.T) {
	fx := newFixture(t)
	fx.fakeCache()
	fx.installed()
	fx.fake.On("ss -ltnpH", out(`LISTEN 0 511 0.0.0.0:6380 0.0.0.0:* users:(("redis-server",pid=1234,fd=6))`+"\n"), nil)
	_, err := fx.inst.PlanModule(context.Background(), modules.Cache, true, ModuleOptions{})
	var se *StepError
	require.ErrorAs(t, err, &se)
	assert.Contains(t, se.Cause, "redis-server is listening on 6380")
	assert.Contains(t, se.Fix, config.KeyCachePort)
}

// The plan says which port opens, with its limit (nftables), and what to
// open at the hosting provider.
func TestPlanModule_EnableCache_Actions(t *testing.T) {
	fx := newFixture(t)
	fx.fakeCache()
	fx.installed()
	p, err := fx.inst.PlanModule(context.Background(), modules.Cache, true, ModuleOptions{})
	require.NoError(t, err)
	all := strings.Join(append(p.Actions, p.Expect...), "\n")
	assert.Contains(t, all, "6380")
	assert.Contains(t, all, "30 new connections per second")
	assert.Contains(t, all, "fail2ban watches port 6380: 5 logins refused in 10 minutes ban the IP address from the cache for an hour")

	fx.installed(modules.Protection)
	p, err = fx.inst.PlanModule(context.Background(), modules.Cache, true, ModuleOptions{})
	require.NoError(t, err)
	assert.NotContains(t, strings.Join(p.Actions, "\n"), "fail2ban", "the protection module is off")
}

// The cache jail follows both modules, whichever changes.
func TestApplyModule_CacheJail(t *testing.T) {
	fx := newFixture(t)
	fx.fakeCache()
	fx.installed()
	jails := func() string { return fx.read(guard.JailPath) }
	exists := func(p string) bool {
		_, err := os.Stat(filepath.Join(fx.root, p))
		return err == nil
	}
	apply := func(m modules.Name, on bool) []string {
		t.Helper()
		p, err := fx.inst.PlanModule(context.Background(), m, on, ModuleOptions{})
		require.NoError(t, err)
		p.Confirmation = p.ConfirmPhrase
		lines, err := fx.inst.ApplyModule(context.Background(), p)
		require.NoError(t, err)
		return lines
	}
	require.NotContains(t, jails(), "basalith-valkey")

	lines := apply(modules.Cache, true)
	assert.Equal(t, string(guard.Jail(guard.Ports{Pooler: 6432, Cache: 6380})), jails())
	assert.True(t, exists(guard.CacheFilterPath))
	assert.Contains(t, strings.Join(lines, "\n"), "fail2ban watches ports 6432 and 6380")

	apply(modules.Protection, false)
	assert.False(t, exists(guard.JailPath))
	assert.False(t, exists(guard.CacheFilterPath))

	apply(modules.Protection, true)
	assert.Contains(t, jails(), "[basalith-valkey]")

	apply(modules.Cache, false)
	assert.Equal(t, string(guard.Jail(guard.Ports{Pooler: 6432})), jails())
	assert.False(t, exists(guard.CacheFilterPath))

	apply(modules.Protection, false)
	apply(modules.Cache, true)
	assert.False(t, exists(guard.JailPath), "no jail without the protection module")
}

// fail2ban that fails comes last: Valkey runs and its readers know about it.
func TestApplyModule_CacheJailFailsLast(t *testing.T) {
	fx := newFixture(t)
	calls := fx.fakeCache()
	fx.installed()
	fx.fake.On("fail2ban-client", system.Result{}, exitErr(1, "boom"))
	n := len(fx.fake.Lines())
	_, err := fx.apply(modules.Cache, true, ModuleOptions{})
	var se *StepError
	require.ErrorAs(t, err, &se)
	assert.Contains(t, se.Cause, "fail2ban")
	assert.Len(t, calls.ensure, 1)
	assert.Contains(t, strings.Join(fx.since(n), "\n"), "basalith-collector.service")
}

// A failed removal puts the module back on, with nothing pending: the
// disable can be run again.
func TestApplyModule_CacheDisableRemovalFails(t *testing.T) {
	fx := newFixture(t)
	calls := fx.installedWithCache()
	fx.inst.hooks.removeCache = func(context.Context, system.Runner) error {
		return errors.New("docker: daemon not responding")
	}
	p, err := fx.inst.PlanModule(context.Background(), modules.Cache, false, ModuleOptions{})
	require.NoError(t, err)
	p.Confirmation = CacheRemovePhrase
	_, err = fx.inst.ApplyModule(context.Background(), p)
	var se *StepError
	require.ErrorAs(t, err, &se)
	assert.Contains(t, se.Cause, "The cache module stays enabled.")
	assert.Contains(t, se.Fix, "sudo basalith module disable cache again")
	assert.Equal(t, "on", fx.conf()[modules.Cache.Key()])
	assert.True(t, fx.view().Modules[modules.Cache])
	assert.Equal(t, fx.confSettings().Digest(), fx.state().SettingsDigest, "nothing pending")

	fx.inst.hooks.removeCache = func(context.Context, system.Runner) error { calls.removed++; return nil }
	p, err = fx.inst.PlanModule(context.Background(), modules.Cache, false, ModuleOptions{})
	require.NoError(t, err)
	p.Confirmation = CacheRemovePhrase
	_, err = fx.inst.ApplyModule(context.Background(), p)
	require.NoError(t, err)
	assert.Equal(t, 1, calls.removed)
	assert.Empty(t, fx.conf()[modules.Cache.Key()])
}

// With the cache on and the firewall off, Valkey listens publicly: enabling
// the firewall must not offer its port for the extra ports list.
func TestPlanModule_EnableFirewall_CachePortNotOffered(t *testing.T) {
	fx := newFixture(t)
	fx.fakeCache()
	in := fx.inputs()
	in.With = []modules.Name{modules.Cache}
	in.Without = []modules.Name{modules.Firewall}
	_, err := fx.inst.Run(context.Background(), in)
	require.NoError(t, err)
	fx.asInstalled()
	fx.tableAbsent()
	fx.fake.On("ss -ltnupH", out(`tcp LISTEN 0 511 0.0.0.0:6380 0.0.0.0:* users:(("valkey-server",pid=1234,fd=6))`+"\n"+
		`tcp LISTEN 0 511 0.0.0.0:443 0.0.0.0:* users:(("caddy",pid=1235,fd=6))`+"\n"), nil)
	p, err := fx.inst.PlanModule(context.Background(), modules.Firewall, true, ModuleOptions{})
	require.NoError(t, err)
	assert.Equal(t, []Keep{tcpKeep(443, "caddy")}, p.Keep)
}

// The console and the collector read the cache module at their start: both
// are restarted after enable and after disable.
func TestApplyModule_CacheRestartsConsoleAndCollector(t *testing.T) {
	fx := newFixture(t)
	fx.fakeCache()
	fx.installed()
	n := len(fx.fake.Lines())
	lines, err := fx.apply(modules.Cache, true, ModuleOptions{})
	require.NoError(t, err)
	cmds := fx.since(n)
	assert.Equal(t, 1, countPrefix(cmds, "systemctl restart basalith-console.service"), "the console reads the cache module again")
	assert.Equal(t, 1, countPrefix(cmds, "systemctl restart basalith-collector.service"), "the collector starts its watchdog")
	assert.Contains(t, strings.Join(lines, "\n"), "console and collector restarted")

	n = len(fx.fake.Lines())
	p, err := fx.inst.PlanModule(context.Background(), modules.Cache, false, ModuleOptions{})
	require.NoError(t, err)
	p.Confirmation = CacheRemovePhrase
	_, err = fx.inst.ApplyModule(context.Background(), p)
	require.NoError(t, err)
	cmds = fx.since(n)
	assert.Equal(t, 1, countPrefix(cmds, "systemctl restart basalith-console.service"))
	assert.Equal(t, 1, countPrefix(cmds, "systemctl restart basalith-collector.service"))
}

func TestApplyModule_CacheConsoleOffRestartsCollectorOnly(t *testing.T) {
	fx := newFixture(t)
	fx.fakeCache()
	fx.installed(modules.Console)
	n := len(fx.fake.Lines())
	_, err := fx.apply(modules.Cache, true, ModuleOptions{})
	require.NoError(t, err)
	cmds := fx.since(n)
	assert.Zero(t, countPrefix(cmds, "systemctl restart basalith-console.service"))
	assert.Equal(t, 1, countPrefix(cmds, "systemctl restart basalith-collector.service"))
}

// Disabling the cache leaves nothing of Valkey: its configuration, its
// socket and its admin password go with the container and its users.
func TestRemoveCache_CleansLeftovers(t *testing.T) {
	fx := newFixture(t)
	fx.installedWithCache()
	require.NoError(t, fx.inst.Files.MkdirAll(cachesetup.ConfDir, 0o755, "", ""))
	require.NoError(t, fx.inst.Files.Write(cachesetup.ConfPath, []byte("port 6380\n"), 0o644, "", ""))
	require.NoError(t, fx.inst.Files.MkdirAll(cachesetup.SocketDir, 0o750, "", ""))
	require.NoError(t, fx.inst.Files.Write(cachesetup.Socket, nil, 0o600, "", ""))
	require.NotEmpty(t, fx.conf()[keyValkeyPw])

	p, err := fx.inst.PlanModule(context.Background(), modules.Cache, false, ModuleOptions{})
	require.NoError(t, err)
	p.Confirmation = CacheRemovePhrase
	_, err = fx.inst.ApplyModule(context.Background(), p)
	require.NoError(t, err)

	for _, path := range []string{cachesetup.ConfPath, cachesetup.ConfDir, cachesetup.Socket, cachesetup.ACLDir} {
		_, err := os.Lstat(filepath.Join(fx.root, path))
		assert.ErrorIs(t, err, fs.ErrNotExist, path)
	}
	_, ok := fx.conf()[keyValkeyPw]
	assert.False(t, ok, "the admin password of a removed Valkey is not kept")
}
