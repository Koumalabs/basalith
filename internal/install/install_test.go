package install

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/config"
	"github.com/basalith/basalith/internal/engine"
	"github.com/basalith/basalith/internal/firewall"
	"github.com/basalith/basalith/internal/guard"
	"github.com/basalith/basalith/internal/modules"
	"github.com/basalith/basalith/internal/pgsetup"
	"github.com/basalith/basalith/internal/poolersetup"
	"github.com/basalith/basalith/internal/store"
	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/units"
)

var stepTitles = []string{
	"Docker",
	"Firewall",
	"TLS certificate",
	"Postgres",
	"Pooler and its log copy",
	"Protection against password guessing",
	"Backups and monitoring",
	"Console and administrator account",
	"Cache",
}

func TestInstall_StepsInOrder(t *testing.T) {
	fx := newFixture(t)
	sum, err := fx.inst.Run(context.Background(), fx.inputs())
	require.NoError(t, err)

	evs := fx.drain()
	var titles []string
	for i, e := range ofKind(evs, StepStarted) {
		assert.Equal(t, i+1, e.Step)
		titles = append(titles, e.Title)
	}
	assert.Equal(t, stepTitles, titles)
	assert.Len(t, ofKind(evs, StepDone), 9)
	assert.Empty(t, ofKind(evs, StepFailed))
	require.Len(t, ofKind(evs, Finished), 1)
	assert.Equal(t, Finished, evs[len(evs)-1].Kind)

	st := fx.state()
	for n := 1; n <= 9; n++ {
		assert.True(t, st.IsDone(n), "step %d", n)
	}
	require.NotNil(t, st.Inputs, "copy for a rollback to an earlier version")
	assert.Equal(t, StateInputs{Domain: testDomain, Email: testEmail, AdminEmail: testEmail, PoolerPort: 6432}, *st.Inputs)
	assert.True(t, st.SettingsInConf)
	assert.Equal(t, fx.settings().Digest(), st.SettingsDigest)

	assert.Equal(t, "ssh -L 7400:127.0.0.1:7400 admin@"+testPublicIP, sum.SSHCommand)
	assert.Equal(t, "http://localhost:7400", sum.ConsoleURL)
	assert.Empty(t, sum.TailscaleURL)
	assert.Equal(t, testEmail, sum.AdminEmail)
	assert.Equal(t, "/var/log/basalith/", sum.LogDir)
	assert.False(t, sum.AdminExisted)
	assert.Equal(t, []string{testEmail}, fx.adminCreated)

	conf := fx.conf()
	assert.Equal(t, testDomain, conf["BASALITH_PUBLIC_HOST"])
	assert.Equal(t, "6432", conf["BASALITH_POOLER_PORT"])
	assert.Equal(t, "127.0.0.1", conf["BASALITH_BACKEND_HOST"])
	assert.Equal(t, "verify-full", conf["BASALITH_SSLMODE"])
	assert.Equal(t, "/etc/basalith/pgbouncer/aliases/projects.ini", conf["BASALITH_PGBOUNCER_PROJECTS_FILE"])
	assert.Equal(t, "127.0.0.1:7400", conf["BASALITH_CONSOLE_LISTEN"])
	assert.Equal(t, "postgres://postgres:"+conf["BASALITH_POSTGRES_PASSWORD"]+"@127.0.0.1:5432/postgres?sslmode=disable", conf["BASALITH_ADMIN_DSN"])
	assert.Equal(t, "postgres://pgbouncer_admin:"+conf["BASALITH_POOLER_ADMIN_PASSWORD"]+"@127.0.0.1:6432/pgbouncer?sslmode=disable", conf["BASALITH_POOLER_ADMIN_DSN"])
	for _, k := range []string{"BASALITH_POSTGRES_PASSWORD", "BASALITH_AUTH_PASSWORD", "BASALITH_POOLER_ADMIN_PASSWORD", "BASALITH_EXPLORER_PASSWORD"} {
		assert.Len(t, conf[k], 32, k)
	}
	st2, err := os.Stat(filepath.Join(fx.root, config.DefaultFile))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o640), st2.Mode().Perm())

	// The written configuration is readable by config.Load (the console).
	_, err = config.Load(filepath.Join(fx.root, config.DefaultFile))
	require.NoError(t, err)

	// The pooler receives the secrets of the file and the gid of the basalith-pgbouncer group.
	require.Len(t, fx.poolerCalls, 1)
	assert.Equal(t, poolerCall{6432, 5432, conf["BASALITH_AUTH_PASSWORD"], conf["BASALITH_POOLER_ADMIN_PASSWORD"], 997, 997}, fx.poolerCalls[0])
	assert.Equal(t, []engine.Secrets{{AuthPassword: conf["BASALITH_AUTH_PASSWORD"], ExplorerPassword: conf["BASALITH_EXPLORER_PASSWORD"]}}, fx.bootstraps)

	// The binary is installed where the units call it.
	bin, err := os.ReadFile(filepath.Join(fx.root, firewall.BinaryPath))
	require.NoError(t, err)
	assert.Equal(t, "#!test binary\n", string(bin))
	// The certificate is installed.
	_, err = os.Stat(filepath.Join(fx.root, poolersetup.CertFile))
	require.NoError(t, err)

	// Order of the units: collector and timers at step 7, then console.
	lines := fx.fake.Lines()
	backupIdx, consoleIdx := -1, -1
	for i, l := range lines {
		if strings.HasPrefix(l, "systemctl enable --now basalith-collector.service basalith-log-trim.timer") {
			backupIdx = i
		}
		if strings.HasPrefix(l, "systemctl enable --now basalith-console.service") {
			consoleIdx = i
		}
	}
	assert.True(t, backupIdx >= 0 && consoleIdx > backupIdx, "order of the units: %v", lines)
}

func TestStepTitles(t *testing.T) {
	titles := StepTitles()
	require.Len(t, titles, 9)
	assert.Equal(t, "Pooler and its log copy", titles[4])
	assert.Equal(t, "Backups and monitoring", titles[6])
}

// TestRun_CoreUnitsOrder: the core units are enabled during the step
// that concerns them, not at the console one. The number of the current step
// is read from the number of steps already noted done in the state.
func TestRun_CoreUnitsOrder(t *testing.T) {
	fx := newFixture(t)
	stepOf := map[string]int{}
	fx.inst.Runner = checkedRunner{Runner: fx.fake, onCall: func(line string) {
		if !strings.HasPrefix(line, "systemctl enable --now ") {
			return
		}
		st, err := Load(fx.inst.Files, StatePath)
		if err != nil {
			return
		}
		n := 1
		for st.IsDone(n) {
			n++
		}
		stepOf[strings.TrimPrefix(line, "systemctl enable --now ")] = n
	}}
	_, err := fx.inst.Run(context.Background(), fx.inputs())
	require.NoError(t, err)

	assert.Equal(t, 5, stepOf["basalith-pooler-log.service"], "log copy: step 5")
	assert.Equal(t, 7, stepOf["basalith-collector.service basalith-log-trim.timer basalith-inventory.timer basalith-updates-check.timer basalith-alerts-request.path"], "collector: step 7")
	assert.Equal(t, 8, stepOf["basalith-console.service"], "console: step 8")
}

func TestInstall_SecondRunDoesNothing(t *testing.T) {
	fx := newFixture(t)
	_, err := fx.inst.Run(context.Background(), fx.inputs())
	require.NoError(t, err)
	conf := fx.conf()
	fx.drain()
	before := len(fx.fake.Calls())

	_, err = fx.inst.Run(context.Background(), fx.inputs())
	require.NoError(t, err)
	evs := fx.drain()
	assert.Empty(t, ofKind(evs, StepStarted))
	assert.Len(t, ofKind(evs, StepDone), 9)
	assert.Equal(t, conf, fx.conf())
	// Only the read commands of the summary (SSH ports).
	for _, c := range fx.fake.Calls()[before:] {
		assert.True(t, isReadOnly(c.Line), c.Line)
	}
}

// Uid 999 held by another account (dnsmasq of docker.io), or a kept
// basalith-postgres on another uid (reinstall after "uninstall --keep-data"):
// the install goes through, Postgres runs as basalith-postgres, and nothing
// suggests deleting an account.
func TestInstall_PostgresRunsAsItsAccountWhenNot999(t *testing.T) {
	for name, uid := range map[string]string{"999 held by dnsmasq": "998", "kept account": "997"} {
		t.Run(name, func(t *testing.T) {
			fx := newFixture(t)
			fx.fake.On("getent passwd 999", out("dnsmasq:x:999:65534::/var/lib/misc:/usr/sbin/nologin\n"), nil)
			fx.fake.On("id -u basalith-postgres", out(uid+"\n"), nil)
			fx.fake.On("id -g basalith-postgres", out(uid+"\n"), nil)
			_, err := fx.inst.Run(context.Background(), fx.inputs())
			require.NoError(t, err)
			runs := 0
			for _, l := range fx.fake.Lines() {
				assert.NotContains(t, l, "userdel")
				if strings.HasPrefix(l, "docker run -d --name basalith-postgres ") {
					runs++
					assert.Contains(t, l, "--user "+uid+":"+uid+" ")
				}
			}
			assert.Equal(t, 1, runs)
			st, err := os.Stat(filepath.Join(fx.root, pgsetup.DataDir, "18/docker"))
			require.NoError(t, err)
			assert.Equal(t, os.FileMode(0o700), st.Mode().Perm())
			assert.NotContains(t, fx.log.String(), "userdel")
		})
	}
}

func TestInstall_ResumeSkipsDone(t *testing.T) {
	fx := newFixture(t)
	fx.markDone(1, 2, 3)
	_, err := fx.inst.Run(context.Background(), fx.inputs())
	require.NoError(t, err)

	lines := fx.fake.Lines()
	require.NotEmpty(t, lines)
	// Step 4 reads the uid of basalith-postgres (read only), then the container.
	assert.Equal(t, []string{"id -u basalith-postgres", "id -g basalith-postgres", "docker inspect -f {{.State.Status}} basalith-postgres"},
		lines[:3], "the first commands belong to step 4")
	for _, l := range lines {
		if l == "ufw status" {
			continue // reading of the summary: where SSH comes in
		}
		for _, p := range []string{"docker version", "useradd", "ufw", "nft", "systemd-run", "systemctl enable --now docker", "tailscale"} {
			assert.False(t, strings.HasPrefix(l, p), "command of steps 1 to 3: %s", l)
		}
	}
	assert.Equal(t, 0, fx.obtained)

	evs := fx.drain()
	started := ofKind(evs, StepStarted)
	require.Len(t, started, 6)
	assert.Equal(t, 4, started[0].Step)
	done := ofKind(evs, StepDone)
	require.Len(t, done, 9)
	for i := 0; i < 3; i++ {
		assert.Equal(t, i+1, done[i].Step)
		assert.Equal(t, DetailAlreadyDone, done[i].Detail)
	}
}

func TestInstall_ResumeMidStep(t *testing.T) {
	fx := newFixture(t)
	fx.markDone(1, 2, 3)
	// A first run wrote the secrets and created the Postgres container,
	// then stopped before marking step 4.
	secrets := knownSecrets
	fx.writeConf(secrets)
	fx.fake.On("docker inspect -f {{.State.Status}} basalith-postgres", out("running\n"), nil)
	fx.fake.On("docker inspect -f {{.Config.Image}} basalith-postgres", out(pgsetup.ImageDigest+"\n"), nil)
	// The Postgres configuration had not been written yet: restart.
	fx.fake.On("docker restart basalith-postgres", out(""), nil)

	_, err := fx.inst.Run(context.Background(), fx.inputs())
	require.NoError(t, err)

	for _, l := range fx.fake.Lines() {
		assert.False(t, strings.HasPrefix(l, "docker run"), l)
	}
	assert.True(t, fx.state().IsDone(4))
	conf := fx.conf()
	for k, v := range secrets {
		assert.Equal(t, v, conf[k], k)
	}
	require.Len(t, fx.poolerCalls, 1)
	assert.Equal(t, secrets["BASALITH_AUTH_PASSWORD"], fx.poolerCalls[0].auth)
	assert.Equal(t, secrets["BASALITH_POOLER_ADMIN_PASSWORD"], fx.poolerCalls[0].admin)
}

func TestInstall_FailureStopsAndExplains(t *testing.T) {
	fx := newFixture(t)
	fx.markDone(1, 2, 3)
	fx.fake.On("docker inspect -f {{.State.Status}} basalith-postgres", out("exited\n"), nil)
	fx.fake.On("docker inspect -f {{.Config.Image}} basalith-postgres", out(pgsetup.ImageDigest+"\n"), nil)
	fx.fake.On("docker start basalith-postgres", out(""), nil)
	fx.fake.On("docker exec basalith-postgres pg_isready", out("no response\n"), exitErr(2, ""))
	fx.fake.On("docker logs", system.Result{Stderr: []byte("FATAL: could not write lock file: No space left on device\n")}, nil)
	fx.fake.On("df", out("    Avail\n322122547\n"), nil)

	_, err := fx.inst.Run(context.Background(), fx.inputs())
	require.Error(t, err)
	var se *StepError
	require.ErrorAs(t, err, &se)

	evs := fx.drain()
	failed := ofKind(evs, StepFailed)
	require.Len(t, failed, 1)
	f := failed[0]
	assert.Equal(t, 4, f.Step)
	assert.Equal(t, "Postgres", f.Title)
	require.NotNil(t, f.Err)
	assert.Equal(t, "The container did not start: the disk is full (0.3 GB free).", f.Err.Cause)
	assert.Equal(t, "Free at least 5 GB, for example: sudo journalctl --vacuum-size=200M for the whole system journal.", f.Err.Fix)
	assert.Equal(t, "/var/log/basalith/install.log", f.Err.Log)
	assert.Equal(t, *f.Err, *se)

	assert.False(t, fx.state().IsDone(4))
	for _, e := range ofKind(evs, StepStarted) {
		assert.LessOrEqual(t, e.Step, 4, "nothing after the failed step")
	}
	assert.Empty(t, ofKind(evs, Finished))
	assert.Contains(t, fx.log.String(), "the disk is full")
}

func TestInstall_NoSecretInArgsOrLog(t *testing.T) {
	check := func(t *testing.T, fx *fixture, extra ...string) {
		t.Helper()
		conf := fx.conf()
		secrets := append([]string{testPassword}, extra...)
		for _, k := range []string{"BASALITH_POSTGRES_PASSWORD", "BASALITH_AUTH_PASSWORD", "BASALITH_POOLER_ADMIN_PASSWORD", "BASALITH_EXPLORER_PASSWORD"} {
			require.NotEmpty(t, conf[k])
			secrets = append(secrets, conf[k])
		}

		var journal strings.Builder
		journal.WriteString(fx.log.String())
		for _, c := range fx.fake.Calls() {
			for _, s := range secrets {
				assert.NotContains(t, c.Cmd.Name, s)
				for _, a := range c.Cmd.Args {
					assert.NotContains(t, a, s, "argument of %s", c.Cmd.Name)
				}
			}
			// What the real runner would write to install.log.
			journal.WriteString("$ " + system.CommandLine(c.Cmd) + "\n")
		}
		state, err := os.ReadFile(filepath.Join(fx.root, StatePath))
		require.NoError(t, err)
		var evText strings.Builder
		for _, e := range fx.drain() {
			evText.WriteString(e.Title + e.Detail)
			if e.Err != nil {
				evText.WriteString(e.Err.Cause + e.Err.Fix + e.Err.Log)
			}
		}
		require.NotEmpty(t, fx.log.String())
		// On disk, only basalith.conf carries a secret (the initdb environment
		// file is deleted). userlist.txt would carry one
		// in production too, but the pooler is replaced in this test.
		require.NoError(t, filepath.WalkDir(fx.root, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			data, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			if p == filepath.Join(fx.root, config.DefaultFile) {
				return nil
			}
			for _, s := range secrets {
				assert.NotContains(t, string(data), s, "secret in %s", p)
			}
			return nil
		}))
		_, err = os.Stat(filepath.Join(fx.root, pgsetup.ConfDir, "initdb.env"))
		assert.ErrorIs(t, err, fs.ErrNotExist, "environment file deleted")
		for _, s := range secrets {
			assert.NotContains(t, journal.String(), s, "log")
			assert.NotContains(t, string(state), s, "state")
			assert.NotContains(t, evText.String(), s, "events")
		}
	}

	t.Run("complete installation with Tailscale", func(t *testing.T) {
		fx := newFixture(t)
		fx.withTailscale()
		in := fx.inputs()
		in.UseTailscale = true
		sum, err := fx.inst.Run(context.Background(), in)
		require.NoError(t, err)
		assert.Equal(t, "http://"+testTSIP+":7400", sum.TailscaleURL)
		conf := fx.conf()
		assert.Equal(t, "127.0.0.1:7400,"+testTSIP+":7400", conf["BASALITH_CONSOLE_LISTEN"])
		assert.Equal(t, testTSName, conf["BASALITH_CONSOLE_HOSTS"])
		check(t, fx)
	})

	t.Run("a command whose error output cites a secret", func(t *testing.T) {
		fx := newFixture(t)
		fx.markDone(1, 2, 3)
		fx.writeConf(knownSecrets)
		pw := knownSecrets["BASALITH_POSTGRES_PASSWORD"]
		// A lower layer that lets a secret through: the installer
		// still masks everything it writes or sends.
		fx.fake.On("docker inspect -f {{.State.Status}} basalith-postgres", system.Result{},
			exitErr(1, "permission denied while reading POSTGRES_PASSWORD="+pw))
		_, err := fx.inst.Run(context.Background(), fx.inputs())
		var se *StepError
		require.ErrorAs(t, err, &se)
		assert.NotContains(t, se.Cause+se.Fix+se.Log, pw)
		assert.Contains(t, se.Cause, system.Masque, "the original error is kept, masked")
		assert.NotContains(t, fx.log.String(), pw)
		assert.Contains(t, fx.log.String(), "permission denied")
		failed := ofKind(fx.drain(), StepFailed)
		require.Len(t, failed, 1)
		assert.NotContains(t, failed[0].Err.Cause+failed[0].Err.Fix+failed[0].Detail+failed[0].Title, pw)
	})

	t.Run("an error that cites a secret", func(t *testing.T) {
		fx := newFixture(t)
		fx.inst.hooks.bootstrap = func(_ context.Context, dsn string, secrets engine.Secrets) error {
			return errors.New("connection refused for " + dsn + " (passwords " + secrets.AuthPassword + ", " + secrets.ExplorerPassword + ")")
		}
		_, err := fx.inst.Run(context.Background(), fx.inputs())
		require.Error(t, err)
		conf := fx.conf()
		assert.NotContains(t, err.Error(), conf["BASALITH_POSTGRES_PASSWORD"])
		assert.NotContains(t, err.Error(), conf["BASALITH_AUTH_PASSWORD"])
		assert.NotContains(t, err.Error(), conf["BASALITH_EXPLORER_PASSWORD"])
		check(t, fx)
	})
}

func TestInstall_CancelIsNotAStepFailure(t *testing.T) {
	fx := newFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	fx.poolerHook = func(context.Context) error {
		cancel()
		// What the real runner returns when the command is killed.
		return &system.ExitError{Cmd: "docker run", Code: -1}
	}
	_, err := fx.inst.Run(ctx, fx.inputs())
	require.ErrorIs(t, err, context.Canceled)
	evs := fx.drain()
	assert.Empty(t, ofKind(evs, StepFailed))
	assert.False(t, fx.state().IsDone(5))
}

func TestInstall_AdminAlreadyExists(t *testing.T) {
	fx := newFixture(t)
	fx.createAdmin = func(string, string) error { return store.ErrAdminExists }
	sum, err := fx.inst.Run(context.Background(), fx.inputs())
	require.NoError(t, err)
	assert.True(t, sum.AdminExisted)
	assert.True(t, fx.state().IsDone(8))
}

func TestInstall_SSHPortInCommand(t *testing.T) {
	fx := newFixture(t)
	fx.fake.On("sshd -T", out("port 2222\n"), nil)
	fx.markDone(1, 2, 3, 4, 5, 6, 7, 8)
	fx.writeConf(knownSecrets)
	sum, err := fx.inst.Run(context.Background(), fx.inputs())
	require.NoError(t, err)
	assert.Equal(t, "ssh -p 2222 -L 7400:127.0.0.1:7400 admin@"+testPublicIP, sum.SSHCommand)
}

func TestInstall_RefusesOtherDomainOnResume(t *testing.T) {
	fx := newFixture(t)
	fx.markDone(1)
	in := fx.inputs()
	in.Domain = "other.exemple.com"
	_, err := fx.inst.Run(context.Background(), in)
	require.Error(t, err)
	assert.Contains(t, err.Error(), testDomain)
	assert.Empty(t, fx.fake.Calls())
}

func TestInstall_AdminEmailDefaultsToEmail(t *testing.T) {
	fx := newFixture(t)
	in := fx.inputs()
	in.AdminEmail = ""
	sum, err := fx.inst.Run(context.Background(), in)
	require.NoError(t, err)
	assert.Equal(t, testEmail, sum.AdminEmail)

	fx2 := newFixture(t)
	in.AdminEmail = "other@exemple.com"
	sum, err = fx2.inst.Run(context.Background(), in)
	require.NoError(t, err)
	assert.Equal(t, "other@exemple.com", sum.AdminEmail)
	assert.Equal(t, []string{"other@exemple.com"}, fx2.adminCreated)
}

func TestToStepError(t *testing.T) {
	const pw = "SECRETSECRETSECRET"
	for _, c := range []struct {
		name       string
		err        error
		cause, fix string
	}{
		{"firewall", &firewall.Error{Cause: "nftables refused the rules.", Fix: "See the log."},
			"nftables refused the rules.", "See the log."},
		{"fail2ban, wrapped", fmt.Errorf("step: %w", &guard.Error{Cause: "fail2ban could not start.", Fix: "Run sudo systemctl status fail2ban."}),
			"fail2ban could not start.", "Run sudo systemctl status fail2ban."},
		{"units", &units.Error{Cause: "systemd did not reload its units.", Fix: "Run sudo systemctl daemon-reload."},
			"systemd did not reload its units.", "Run sudo systemctl daemon-reload."},
		{"apt busy", &system.AptError{Busy: true},
			"The package manager is busy (automatic updates).",
			"Wait a few minutes, then run sudo basalith install again."},
		{"apt failing", &system.AptError{},
			"The package install failed.",
			"Run sudo apt-get update to see the error, then run sudo basalith install again."},
		{"container start", &pgsetup.StartError{Cause: "The container did not start.", Fix: "Run sudo docker logs basalith-postgres."},
			"The container did not start.", "Run sudo docker logs basalith-postgres."},
		{"other error, masked", errors.New("connection refused (password " + pw + ")"),
			"Connection refused (password " + system.Masque + ").",
			"See the log (/var/log/basalith/install.log), then run sudo basalith install again."},
	} {
		t.Run(c.name, func(t *testing.T) {
			se := toStepError(c.err, []string{pw})
			assert.Equal(t, c.cause, se.Cause)
			assert.Equal(t, c.fix, se.Fix)
			assert.Equal(t, LogPath, se.Log)
		})
	}
}

func TestInstall_RefusesLostSecretsOnResume(t *testing.T) {
	const fix = "Put /etc/basalith/basalith.conf back from a backup of /etc/basalith (or from /var/lib/basalith/basalith.conf.kept, left by sudo basalith uninstall --keep-data), then run sudo basalith install again; without a backup, you have to start over from a blank server (sudo basalith uninstall --delete-data resets the machine)."
	check := func(t *testing.T, fx *fixture, cause string) {
		t.Helper()
		before := tree(t, filepath.Join(fx.root, "/etc"))
		_, err := fx.inst.Run(context.Background(), fx.inputs())
		var se *StepError
		require.ErrorAs(t, err, &se)
		assert.Equal(t, cause, se.Cause)
		assert.Equal(t, fix, se.Fix)
		assert.Equal(t, LogPath, se.Log)
		assert.Empty(t, fx.fake.Calls(), "no command")
		assert.Equal(t, before, tree(t, filepath.Join(fx.root, "/etc")), "no secret regenerated")
		failed := ofKind(fx.drain(), StepFailed)
		require.Len(t, failed, 1)
		assert.Equal(t, 0, failed[0].Step)
		assert.Equal(t, PrepTitle, failed[0].Title)
		assert.Equal(t, *se, *failed[0].Err)
		assert.Contains(t, fx.log.String(), cause)
	}

	t.Run("file absent, step 4 done", func(t *testing.T) {
		fx := newFixture(t)
		fx.markDone(1, 2, 3, 4)
		check(t, fx, "basalith.conf has disappeared while Postgres is already installed: its passwords are lost.")
	})
	t.Run("Postgres password absent from the file", func(t *testing.T) {
		fx := newFixture(t)
		fx.markDone(1, 2, 3, 4)
		fx.writeConf(map[string]string{"BASALITH_PUBLIC_HOST": testDomain})
		check(t, fx, "basalith.conf no longer contains BASALITH_POSTGRES_PASSWORD while Postgres is already installed: this password is lost.")
	})
	t.Run("pgbouncer_auth password absent, step 5 done", func(t *testing.T) {
		fx := newFixture(t)
		fx.markDone(1, 2, 3, 4, 5)
		fx.writeConf(map[string]string{"BASALITH_POSTGRES_PASSWORD": knownSecrets["BASALITH_POSTGRES_PASSWORD"]})
		check(t, fx, "basalith.conf no longer contains BASALITH_AUTH_PASSWORD while Postgres is already installed: this password is lost.")
	})
	t.Run("Postgres data present, step 4 not marked", func(t *testing.T) {
		fx := newFixture(t)
		fx.markDone(1, 2, 3)
		require.NoError(t, os.MkdirAll(filepath.Join(fx.root, pgsetup.DataDir, "18"), 0o700))
		check(t, fx, "basalith.conf has disappeared while Postgres is already installed: its passwords are lost.")
	})
	t.Run("brand new data volume (lost+found only): normal installation", func(t *testing.T) {
		fx := newFixture(t)
		require.NoError(t, os.MkdirAll(filepath.Join(fx.root, pgsetup.DataDir, "lost+found"), 0o700))
		_, err := fx.inst.Run(context.Background(), fx.inputs())
		require.NoError(t, err)
		assert.Len(t, fx.conf()["BASALITH_POSTGRES_PASSWORD"], 32)
	})
	t.Run("pooler password absent: regenerated", func(t *testing.T) {
		fx := newFixture(t)
		fx.markDone(1, 2, 3, 4, 5)
		fx.writeConf(map[string]string{
			"BASALITH_POSTGRES_PASSWORD": knownSecrets["BASALITH_POSTGRES_PASSWORD"],
			"BASALITH_AUTH_PASSWORD":     knownSecrets["BASALITH_AUTH_PASSWORD"],
		})
		_, err := fx.inst.Run(context.Background(), fx.inputs())
		require.NoError(t, err)
		assert.Len(t, fx.conf()["BASALITH_POOLER_ADMIN_PASSWORD"], 32)
	})
	// Basalith owns basalith_explorer and resets its password at
	// bootstrap: a lost password is regenerated, even after step 5.
	t.Run("explorer password absent, step 5 done: regenerated", func(t *testing.T) {
		fx := newFixture(t)
		fx.markDone(1, 2, 3, 4, 5)
		fx.writeConf(map[string]string{
			"BASALITH_POSTGRES_PASSWORD":     knownSecrets["BASALITH_POSTGRES_PASSWORD"],
			"BASALITH_AUTH_PASSWORD":         knownSecrets["BASALITH_AUTH_PASSWORD"],
			"BASALITH_POOLER_ADMIN_PASSWORD": knownSecrets["BASALITH_POOLER_ADMIN_PASSWORD"],
		})
		_, err := fx.inst.Run(context.Background(), fx.inputs())
		require.NoError(t, err)
		pw := fx.conf()["BASALITH_EXPLORER_PASSWORD"]
		assert.Len(t, pw, 32)
		assert.Equal(t, knownSecrets["BASALITH_AUTH_PASSWORD"], fx.conf()["BASALITH_AUTH_PASSWORD"])
		// Step 5 is done: the bootstrap is not rerun here, the console
		// does it at its start with the new password.
		assert.NotContains(t, fx.log.String(), pw)
	})
}

func TestInstall_PrepFailuresAreStepErrors(t *testing.T) {
	t.Run("Tailscale chosen but stopped", func(t *testing.T) {
		fx := newFixture(t)
		in := fx.inputs()
		in.UseTailscale = true
		_, err := fx.inst.Run(context.Background(), in)
		var se *StepError
		require.ErrorAs(t, err, &se)
		assert.Equal(t, "Tailscale is not running on this server.", se.Cause)
		assert.Equal(t, "Run sudo tailscale up, or run again without --tailscale.", se.Fix)
		assert.Equal(t, LogPath, se.Log)
		failed := ofKind(fx.drain(), StepFailed)
		require.Len(t, failed, 1)
		assert.Equal(t, PrepTitle, failed[0].Title)
	})
	t.Run("canceled during the Tailscale search", func(t *testing.T) {
		fx := newFixture(t)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		in := fx.inputs()
		in.UseTailscale = true
		_, err := fx.inst.Run(ctx, in)
		require.ErrorIs(t, err, context.Canceled)
		assert.Empty(t, ofKind(fx.drain(), StepFailed))
	})
	t.Run("unreadable state", func(t *testing.T) {
		fx := newFixture(t)
		require.NoError(t, os.MkdirAll(filepath.Join(fx.root, "/var/lib/basalith"), 0o711))
		require.NoError(t, os.WriteFile(filepath.Join(fx.root, StatePath), []byte("not json"), 0o600))
		_, err := fx.inst.Run(context.Background(), fx.inputs())
		var se *StepError
		require.ErrorAs(t, err, &se)
		assert.Contains(t, se.Fix, StatePath)
		assert.Equal(t, LogPath, se.Log)
	})
	t.Run("other domain on resume", func(t *testing.T) {
		fx := newFixture(t)
		fx.markDone(1)
		in := fx.inputs()
		in.Domain = "other.exemple.com"
		_, err := fx.inst.Run(context.Background(), in)
		var se *StepError
		require.ErrorAs(t, err, &se)
		assert.Equal(t, "Run sudo basalith install --domain "+testDomain+" again.", se.Fix)
	})
}

func TestStepDetail_Redacted(t *testing.T) {
	ch := make(chan Event, 1)
	log := &syncBuffer{}
	r := &run{i: &Installer{Events: ch, Log: log}, ctx: context.Background(), step: 4, title: "Postgres", redact: []string{"SECRETSECRET"}}
	r.detail("setting with SECRETSECRET")
	e := <-ch
	assert.Equal(t, StepDetail, e.Kind)
	assert.Equal(t, "setting with "+system.Masque, e.Detail)
	assert.NotContains(t, log.String(), "SECRETSECRET")
}

func TestInstall_RestoresConfKeptByUninstall(t *testing.T) {
	fx := newFixture(t)
	require.NoError(t, os.MkdirAll(filepath.Join(fx.root, pgsetup.DataDir, "18"), 0o700))
	data, err := config.FormatFile(map[string]string{
		"BASALITH_POSTGRES_PASSWORD": knownSecrets["BASALITH_POSTGRES_PASSWORD"],
		"BASALITH_AUTH_PASSWORD":     knownSecrets["BASALITH_AUTH_PASSWORD"],
	})
	require.NoError(t, err)
	kept := filepath.Join(fx.root, ConfKeptPath)
	require.NoError(t, os.MkdirAll(filepath.Dir(kept), 0o711))
	require.NoError(t, os.WriteFile(kept, data, 0o600))

	_, err = fx.inst.Run(context.Background(), fx.inputs())
	require.NoError(t, err)
	// The passwords taken back are those of the kept database, not new ones.
	assert.Equal(t, knownSecrets["BASALITH_POSTGRES_PASSWORD"], fx.conf()["BASALITH_POSTGRES_PASSWORD"])
	assert.Equal(t, knownSecrets["BASALITH_AUTH_PASSWORD"], fx.conf()["BASALITH_AUTH_PASSWORD"])
	assert.Contains(t, fx.log.String(), "configuration taken back from the previous uninstall")
	_, err = os.Stat(kept)
	assert.True(t, os.IsNotExist(err), "the copy is deleted once the installation is finished")
}

func TestInstall_ConfKeptKeptWhenInstallFails(t *testing.T) {
	fx := newFixture(t)
	require.NoError(t, os.MkdirAll(filepath.Join(fx.root, pgsetup.DataDir, "18"), 0o700))
	// Unreadable copy: the installation refuses and the copy stays.
	kept := filepath.Join(fx.root, ConfKeptPath)
	require.NoError(t, os.MkdirAll(filepath.Dir(kept), 0o711))
	require.NoError(t, os.WriteFile(kept, []byte("not a conf file"), 0o600))
	_, err := fx.inst.Run(context.Background(), fx.inputs())
	require.Error(t, err)
	_, serr := os.Stat(kept)
	assert.NoError(t, serr)
}

func TestInstall_ConfKeptNotRestoredWithoutPostgresData(t *testing.T) {
	fx := newFixture(t)
	kept := filepath.Join(fx.root, ConfKeptPath)
	require.NoError(t, os.MkdirAll(filepath.Dir(kept), 0o711))
	require.NoError(t, os.WriteFile(kept, []byte("BASALITH_POSTGRES_PASSWORD=ANCIEN\n"), 0o600))

	_, err := fx.inst.Run(context.Background(), fx.inputs())
	require.NoError(t, err)
	assert.NotEqual(t, "OLD", fx.conf()["BASALITH_POSTGRES_PASSWORD"], "no data: the copy is ignored")
	assert.Contains(t, fx.log.String(), "ignored")
	_, serr := os.Stat(kept)
	assert.NoError(t, serr, "the copy is left")
}

func TestInstall_ConfKeptRefusedWhenUntrusted(t *testing.T) {
	good := "BASALITH_POSTGRES_PASSWORD=ANCIEN\nBASALITH_AUTH_PASSWORD=ANCIEN2\n"
	for name, setup := range map[string]func(t *testing.T, kept string){
		"symbolic link": func(t *testing.T, kept string) {
			target := filepath.Join(filepath.Dir(kept), "other")
			require.NoError(t, os.WriteFile(target, []byte(good), 0o600))
			require.NoError(t, os.Symlink(target, kept))
		},
		"permissions too wide": func(t *testing.T, kept string) {
			require.NoError(t, os.WriteFile(kept, []byte(good), 0o644))
			require.NoError(t, os.Chmod(kept, 0o644))
		},
		"hard link": func(t *testing.T, kept string) {
			other := filepath.Join(filepath.Dir(kept), "hard")
			require.NoError(t, os.WriteFile(other, []byte(good), 0o600))
			require.NoError(t, os.Link(other, kept))
		},
	} {
		t.Run(name, func(t *testing.T) {
			fx := newFixture(t)
			require.NoError(t, os.MkdirAll(filepath.Join(fx.root, pgsetup.DataDir, "18"), 0o700))
			kept := filepath.Join(fx.root, ConfKeptPath)
			require.NoError(t, os.MkdirAll(filepath.Dir(kept), 0o711))
			setup(t, kept)

			_, err := fx.inst.Run(context.Background(), fx.inputs())
			var se *StepError
			require.ErrorAs(t, err, &se)
			assert.Contains(t, se.Cause, ConfKeptPath)
			_, serr := os.Stat(filepath.Join(fx.root, config.DefaultFile))
			assert.True(t, os.IsNotExist(serr), "nothing is restored")
		})
	}
}

// confSettings reads the settings of basalith.conf.
func (fx *fixture) confSettings() config.Settings {
	fx.t.Helper()
	s, err := config.ParseSettings(fx.conf())
	require.NoError(fx.t, err)
	return s
}

// asInstalled makes the commands answer as on an already installed machine
// (Postgres runs on the right image), for the redone steps.
func (fx *fixture) asInstalled() {
	fx.fake.On("docker inspect -f {{.State.Status}} basalith-postgres", out("running\n"), nil)
	fx.fake.On("docker inspect -f {{.Config.Image}} basalith-postgres", out(pgsetup.ImageDigest+"\n"), nil)
	fx.fake.On("docker restart basalith-postgres", out(""), nil)
	fx.fake.On("docker exec basalith-postgres psql", out(""), nil)
}

func TestRun_WritesSettingsToConf(t *testing.T) {
	fx := newFixture(t)
	in := fx.inputs()
	in.PoolerPort = 7000
	_, err := fx.inst.Run(context.Background(), in)
	require.NoError(t, err)

	conf := fx.conf()
	assert.Equal(t, "7000", conf["BASALITH_POOLER_PORT"])
	assert.Equal(t, "5432", conf["BASALITH_POSTGRES_PORT"])
	assert.Equal(t, "7400", conf["BASALITH_CONSOLE_PORT"])
	for _, k := range []string{"BASALITH_MODULE_CERTIFICATE", "BASALITH_MODULE_FIREWALL", "BASALITH_MODULE_PROTECTION", "BASALITH_MODULE_BACKUPS", "BASALITH_MODULE_CONSOLE"} {
		assert.Equal(t, "on", conf[k], k)
	}
	assert.Equal(t, "off", conf["BASALITH_MODULE_ALERTS"])
	assert.Equal(t, testEmail, conf["BASALITH_ACME_EMAIL"])
	assert.Equal(t, testEmail, conf["BASALITH_ADMIN_EMAIL"])

	raw, err := os.ReadFile(filepath.Join(fx.root, StatePath))
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"settingsDigest"`)
	fx.assertInputsMirrorConf()

	// The modules view is written for the console.
	v, err := modules.ReadView(fx.inst.Files)
	require.NoError(t, err)
	assert.True(t, v.Modules[modules.Certificate])
	assert.False(t, v.Modules[modules.Alerts])
}

func TestRun_AlertChannelsInView(t *testing.T) {
	fx := newFixture(t)
	fx.inst.AlertChannels = func() ([]string, error) { return []string{"telegram"}, nil }
	_, err := fx.inst.Run(context.Background(), fx.inputs())
	require.NoError(t, err)
	v, err := modules.ReadView(fx.inst.Files)
	require.NoError(t, err)
	assert.Equal(t, []string{"telegram"}, v.AlertChannels)

	// On error: no channel, the installation continues.
	fx = newFixture(t)
	fx.inst.AlertChannels = func() ([]string, error) { return []string{"telegram"}, errors.New("unreadable") }
	_, err = fx.inst.Run(context.Background(), fx.inputs())
	require.NoError(t, err)
	v, err = modules.ReadView(fx.inst.Files)
	require.NoError(t, err)
	assert.Empty(t, v.AlertChannels)
}

func TestRun_HandEditKeptWithoutFlag(t *testing.T) {
	fx := newFixture(t)
	fx.writeConf(map[string]string{"BASALITH_POOLER_PORT": "7000"})
	in := fx.inputs()
	in.PoolerPort = 0
	_, err := fx.inst.Run(context.Background(), in)
	require.NoError(t, err)
	require.Len(t, fx.poolerCalls, 1)
	assert.Equal(t, 7000, fx.poolerCalls[0].port)
	assert.Equal(t, "7000", fx.conf()["BASALITH_POOLER_PORT"])
}

func TestRun_FlagsWrittenToConf(t *testing.T) {
	fx := newFixture(t)
	in := fx.inputs()
	in.PostgresPort, in.ConsolePort = 5433, 7500
	in.Without = []modules.Name{modules.Backups}
	in.ExtraPorts = []int{8080, 443}
	_, err := fx.inst.Run(context.Background(), in)
	require.NoError(t, err)
	s := fx.confSettings()
	assert.Equal(t, 5433, s.PostgresPort)
	assert.Equal(t, 7500, s.ConsolePort)
	assert.False(t, s.Modules.On(modules.Backups))
	assert.True(t, s.Modules.On(modules.Certificate))
	assert.Equal(t, []int{443, 8080}, s.ExtraPorts)
}

func TestPreview_FlagOverridesConfAndSaysSo(t *testing.T) {
	fx := newFixture(t)
	s := fx.settings()
	s.PoolerPort = 7000
	fx.writeConf(confWith(s, nil))
	fx.markDone(1, 2, 3, 4, 5)
	before := tree(t, fx.root)

	in := fx.inputs()
	in.PoolerPort = 7100
	p, err := fx.inst.Preview(in)
	require.NoError(t, err)
	assert.Equal(t, []SettingChange{{"BASALITH_POOLER_PORT", "7000", "7100"}}, p.Changes)
	assert.Equal(t, 7100, p.Settings.PoolerPort)
	require.Len(t, p.Warnings, 1)
	assert.Equal(t, "The pooler port changes from 7000 to 7100: the app URLs change (DATABASE_URL and DIRECT_URL). Copy them again from the console once the installation is finished.", p.Warnings[0])
	assert.Contains(t, p.Warnings[0], "the app URLs change")
	assert.Equal(t, before, tree(t, fx.root), "read only")
	assert.Empty(t, fx.fake.Calls())
}

// Emptying the list is a change: Put no longer writes the empty key, the
// preview must still show it.
func TestPreview_ClearedExtraPortsListed(t *testing.T) {
	fx := newFixture(t)
	s := fx.settings()
	s.ExtraPorts = []int{443}
	fx.writeConf(confWith(s, nil))
	fx.markDone(1, 2, 3, 4, 5)
	in := fx.inputs()
	in.ExtraPorts = []int{}
	p, err := fx.inst.Preview(in)
	require.NoError(t, err)
	assert.Equal(t, []SettingChange{{config.KeyExtraPorts, "443", ""}}, p.Changes)

	// UDP ports kept by --open-ports: only the TCP part changes.
	s.ExtraUDPPorts = []int{51820}
	fx.writeConf(confWith(s, nil))
	p, err = fx.inst.Preview(in)
	require.NoError(t, err)
	assert.Equal(t, []SettingChange{{config.KeyExtraPorts, "443,51820/udp", "51820/udp"}}, p.Changes)
}

// The last UDP port removed: the key goes from "443,51820/udp" to "443", and
// from "51820/udp" to empty, both seen as changes.
func TestSettingValues_ExtraPortsAlwaysPresent(t *testing.T) {
	s := config.DefaultSettings()
	assert.Equal(t, "", settingValues(s)[config.KeyExtraPorts])
	assert.Contains(t, settingValues(s), config.KeyExtraPorts)
	s.ExtraUDPPorts = []int{51820}
	assert.Equal(t, "51820/udp", settingValues(s)[config.KeyExtraPorts])
	s.ExtraPorts = []int{443}
	assert.Equal(t, "443,51820/udp", settingValues(s)[config.KeyExtraPorts])
}

func TestPreview_PostgresPortWarning(t *testing.T) {
	fx := newFixture(t)
	fx.writeConf(confWith(fx.settings(), nil))
	fx.markDone(1, 2, 3, 4)
	in := fx.inputs()
	in.PostgresPort = 5433
	p, err := fx.inst.Preview(in)
	require.NoError(t, err)
	assert.Equal(t, []SettingChange{{"BASALITH_POSTGRES_PORT", "5432", "5433"}}, p.Changes)
	assert.Equal(t, []string{"The Postgres port changes from 5432 to 5433: Postgres will restart (a few seconds of refused connections)."}, p.Warnings)

	// Step 4 not done yet: nothing to warn about.
	fx = newFixture(t)
	fx.writeConf(confWith(fx.settings(), nil))
	fx.markDone(1, 2, 3)
	p, err = fx.inst.Preview(in)
	require.NoError(t, err)
	assert.Len(t, p.Changes, 1)
	assert.Empty(t, p.Warnings)
}

// TestPreview_WithReenablesModuleOffInConf: a module at off in
// basalith.conf, checked again in the interface (With), is enabled again.
func TestPreview_WithReenablesModuleOffInConf(t *testing.T) {
	fx := newFixture(t)
	fx.writeConf(map[string]string{modules.Backups.Key(): "off", modules.Protection.Key(): "off"})
	in := fx.inputs()
	in.With = []modules.Name{modules.Backups}
	p, err := fx.inst.Preview(in)
	require.NoError(t, err)
	assert.True(t, p.Settings.Modules.On(modules.Backups), "checked again: enabled again")
	assert.False(t, p.Settings.Modules.On(modules.Protection), "not given: the state of the file")

	// Without wins if a module is in both lists.
	in.Without = []modules.Name{modules.Backups}
	p, err = fx.inst.Preview(in)
	require.NoError(t, err)
	assert.False(t, p.Settings.Modules.On(modules.Backups))
}

func TestPreview_FreshInstallNoChanges(t *testing.T) {
	fx := newFixture(t)
	p, err := fx.inst.Preview(fx.inputs())
	require.NoError(t, err)
	assert.Empty(t, p.Changes)
	assert.Empty(t, p.Warnings)
	assert.Equal(t, fx.settings(), p.Settings)
}

func TestRun_InvalidConfChangesNothing(t *testing.T) {
	fx := newFixture(t)
	fx.writeConf(confWith(fx.settings(), map[string]string{"BASALITH_CONSOLE_PORT": "6432"}))
	fx.markDone(1, 2, 3, 4, 5, 6, 7, 8)
	confPath := filepath.Join(fx.root, config.DefaultFile)
	before, err := os.ReadFile(confPath)
	require.NoError(t, err)

	in := fx.inputs()
	in.PoolerPort = 0
	_, err = fx.inst.Run(context.Background(), in)
	var se *StepError
	require.ErrorAs(t, err, &se)
	assert.True(t, strings.HasPrefix(se.Cause, "basalith.conf is invalid: "), se.Cause)
	assert.Contains(t, se.Cause, "BASALITH_CONSOLE_PORT")
	assert.Contains(t, se.Cause, "BASALITH_POOLER_PORT")
	assert.True(t, strings.HasSuffix(se.Cause, "."), se.Cause)
	assert.Equal(t, "Fix /etc/basalith/basalith.conf, then run sudo basalith install again.", se.Fix)
	for _, l := range fx.fake.Lines() {
		for _, p := range []string{"docker", "nft", "ufw", "systemctl enable"} {
			assert.False(t, strings.HasPrefix(l, p), l)
		}
	}
	after, err := os.ReadFile(confPath)
	require.NoError(t, err)
	assert.Equal(t, before, after, "basalith.conf identical byte for byte")
	_, err = os.Stat(filepath.Join(fx.root, modules.ViewPath))
	assert.ErrorIs(t, err, fs.ErrNotExist)
	failed := ofKind(fx.drain(), StepFailed)
	require.Len(t, failed, 1)
	assert.Equal(t, PrepTitle, failed[0].Title)

	// Preview says the same thing.
	_, err = fx.inst.Preview(in)
	require.ErrorAs(t, err, &se)
	assert.Contains(t, se.Cause, "BASALITH_CONSOLE_PORT")

	// An option that fixes the file: accepted.
	in.ConsolePort = 7400
	_, err = fx.inst.Preview(in)
	require.NoError(t, err)
}

func TestPrepare_MigratesStateInputs(t *testing.T) {
	fx := reconcileFixture(t)
	done := map[string]string{}
	for n := 1; n <= 8; n++ {
		done[strconv.Itoa(n)] = "2026-11-11T10:00:00Z"
	}
	fx.writeState(map[string]any{
		"version": 1,
		"inputs":  map[string]any{"domain": testDomain, "email": testEmail, "adminEmail": "admin@exemple.com", "poolerPort": 7000, "useTailscale": false},
		"done":    done,
	})
	// The file of an earlier version: the secrets, without the new keys.
	fx.writeConf(knownSecrets)

	_, err := fx.inst.Reconcile(context.Background())
	require.NoError(t, err)
	conf := fx.conf()
	assert.Equal(t, testDomain, conf["BASALITH_PUBLIC_HOST"])
	assert.Equal(t, testEmail, conf["BASALITH_ACME_EMAIL"])
	assert.Equal(t, "admin@exemple.com", conf["BASALITH_ADMIN_EMAIL"])
	assert.Equal(t, "7000", conf["BASALITH_POOLER_PORT"])
	assert.Equal(t, "off", conf["BASALITH_CONSOLE_TAILSCALE"])
	require.Len(t, fx.poolerCalls, 1)
	assert.Equal(t, 7000, fx.poolerCalls[0].port)

	raw, err := os.ReadFile(filepath.Join(fx.root, StatePath))
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"settingsInConf": true`)
	fx.assertInputsMirrorConf()
	assert.Len(t, fx.state().Done, 9, "the progress is kept")
	assert.Equal(t, fx.confSettings().Digest(), fx.state().SettingsDigest)
}

func TestPrepare_ConfWinsOverLegacyState(t *testing.T) {
	fx := newFixture(t)
	s := fx.settings()
	s.PoolerPort = 7000
	fx.writeConf(confWith(s, nil))
	fx.writeState(map[string]any{
		"version": 1,
		"inputs":  map[string]any{"domain": testDomain, "email": testEmail, "adminEmail": testEmail, "poolerPort": 6432},
		"done":    map[string]string{},
	})
	in := fx.inputs()
	in.PoolerPort = 0
	_, err := fx.inst.Run(context.Background(), in)
	require.NoError(t, err)
	require.Len(t, fx.poolerCalls, 1)
	assert.Equal(t, 7000, fx.poolerCalls[0].port)
}

func TestRun_UnchangedSettingsSkipsDoneSteps(t *testing.T) {
	fx := newFixture(t)
	_, err := fx.inst.Run(context.Background(), fx.inputs())
	require.NoError(t, err)
	fx.drain()
	before := len(fx.fake.Calls())

	in := fx.inputs()
	in.PoolerPort = 0 // not given: the value of the file
	_, err = fx.inst.Run(context.Background(), in)
	require.NoError(t, err)
	evs := fx.drain()
	done := ofKind(evs, StepDone)
	require.Len(t, done, 9)
	for _, e := range done {
		assert.Equal(t, DetailAlreadyDone, e.Detail, "step %d", e.Step)
	}
	assert.Empty(t, ofKind(evs, StepStarted))
	for _, c := range fx.fake.Calls()[before:] {
		assert.False(t, strings.HasPrefix(c.Line, "docker run"), c.Line)
	}
}

func TestRun_HandEditRedoesDoneSteps(t *testing.T) {
	fx := newFixture(t)
	_, err := fx.inst.Run(context.Background(), fx.inputs())
	require.NoError(t, err)
	oldDigest := fx.state().SettingsDigest
	require.NotEmpty(t, oldDigest)
	fx.drain()
	fx.asInstalled()
	before := len(fx.fake.Calls())

	conf := fx.conf()
	conf["BASALITH_POOLER_PORT"] = "7000"
	fx.writeConf(conf)

	in := fx.inputs()
	in.PoolerPort = 0
	_, err = fx.inst.Run(context.Background(), in)
	require.NoError(t, err)

	evs := fx.drain()
	assert.Len(t, ofKind(evs, StepStarted), 9, "all the done steps are redone")
	for _, e := range ofKind(evs, StepDone) {
		assert.NotEqual(t, DetailAlreadyDone, e.Detail, "step %d", e.Step)
	}
	var lines []string
	for _, c := range fx.fake.Calls()[before:] {
		lines = append(lines, c.Line)
	}
	assert.Equal(t, 1, countPrefix(lines, "systemctl restart basalith-console.service"))
	assert.Zero(t, countPrefix(lines, "docker run"), "Postgres is not recreated")
	assert.Equal(t, []string{testEmail}, fx.adminCreated, "createAdmin is not called again")
	assert.Equal(t, 1, fx.obtained, "the valid certificate is kept")
	require.Len(t, fx.poolerCalls, 2)
	assert.Equal(t, 7000, fx.poolerCalls[1].port)
	assert.Contains(t, fx.conf()["BASALITH_POOLER_ADMIN_DSN"], "127.0.0.1:7000")
	st := fx.state()
	assert.NotEqual(t, oldDigest, st.SettingsDigest)
	assert.Equal(t, fx.confSettings().Digest(), st.SettingsDigest)
	assert.Len(t, st.Done, 9)

	// A third run, without change: everything is "already done".
	_, err = fx.inst.Run(context.Background(), in)
	require.NoError(t, err)
	assert.Empty(t, ofKind(fx.drain(), StepStarted))
}

func TestRun_RedoInterruptedRedoesAgain(t *testing.T) {
	fx := newFixture(t)
	_, err := fx.inst.Run(context.Background(), fx.inputs())
	require.NoError(t, err)
	oldDigest := fx.state().SettingsDigest
	fx.asInstalled()
	fx.drain()

	// The run that applies 7000 stops at step 5: the digest stays
	// the old one, and the next one still redoes the done steps.
	fx.poolerHook = func(context.Context) error { return errors.New("pooler down") }
	in := fx.inputs()
	in.PoolerPort = 7000
	_, err = fx.inst.Run(context.Background(), in)
	require.Error(t, err)
	assert.NotEqual(t, oldDigest, fx.state().SettingsDigest)
	assert.Empty(t, fx.state().SettingsDigest, "cleared before the first redone step")
	fx.drain()

	fx.poolerHook = nil
	in.PoolerPort = 0
	_, err = fx.inst.Run(context.Background(), in)
	require.NoError(t, err)
	assert.Len(t, ofKind(fx.drain(), StepStarted), 9)
	assert.Equal(t, 7000, fx.poolerCalls[len(fx.poolerCalls)-1].port)
	assert.Equal(t, fx.confSettings().Digest(), fx.state().SettingsDigest)
}

func TestRun_ResumeKeepsDoneSteps(t *testing.T) {
	fx := newFixture(t)
	// First run: step 4 fails, steps 1 to 3 are done.
	fx.fake.On("docker run", system.Result{}, exitErr(125, "docker: boom"))
	fx.fake.On("docker logs", out(""), nil)
	_, err := fx.inst.Run(context.Background(), fx.inputs())
	require.Error(t, err)
	st := fx.state()
	require.Equal(t, 3, st.DoneCount())
	require.Equal(t, fx.settings().Digest(), st.SettingsDigest, "digest of the settings at the start")
	fx.drain()

	fx.fake.On("docker run", out("0123456789ab\n"), nil)
	in := fx.inputs()
	in.PoolerPort = 0
	_, err = fx.inst.Run(context.Background(), in)
	require.NoError(t, err)
	evs := fx.drain()
	done := ofKind(evs, StepDone)
	require.Len(t, done, 9)
	for i := 0; i < 3; i++ {
		assert.Equal(t, DetailAlreadyDone, done[i].Detail)
	}
	var started []int
	for _, e := range ofKind(evs, StepStarted) {
		started = append(started, e.Step)
	}
	assert.Equal(t, []int{4, 5, 6, 7, 8, 9}, started)
	assert.Equal(t, []string{testEmail}, fx.adminCreated)
	assert.Equal(t, 1, fx.obtained)
}

func TestRun_ReapplyCreatesAdminWhenStep8NotDone(t *testing.T) {
	fx := newFixture(t)
	fx.markDone(1, 2, 3, 4, 5, 6, 7)
	fx.writeConf(knownSecrets)
	fx.asInstalled()
	in := fx.inputs()
	in.PoolerPort = 7000 // change: the done steps are redone
	_, err := fx.inst.Run(context.Background(), in)
	require.NoError(t, err)
	assert.Equal(t, []string{testEmail}, fx.adminCreated, "step 8 never done creates the account")
	assert.Len(t, ofKind(fx.drain(), StepStarted), 9)
}

func TestPrepare_OtherDomainRefused(t *testing.T) {
	fx := newFixture(t)
	fx.writeConf(confWith(fx.settings(), nil))
	// A state without "inputs": only basalith.conf says the domain.
	fx.writeState(map[string]any{"version": 1, "done": map[string]string{"1": "2026-11-11T10:00:00Z"}})
	in := fx.inputs()
	in.Domain = "other.exemple.com"
	_, err := fx.inst.Run(context.Background(), in)
	var se *StepError
	require.ErrorAs(t, err, &se)
	assert.Equal(t, "The installation started is for db.exemple.com.", se.Cause)
	assert.Equal(t, "Run sudo basalith install --domain db.exemple.com again.", se.Fix)
	assert.Empty(t, fx.fake.Calls())
}

func TestSaved_ReadsConf(t *testing.T) {
	fx := newFixture(t)
	s := fx.settings()
	s.PoolerPort, s.AdminEmail, s.Tailscale = 7000, "admin@exemple.com", true
	fx.writeConf(confWith(s, nil))
	fx.markDone(1, 2)
	in, done, err := fx.inst.Saved()
	require.NoError(t, err)
	assert.Equal(t, 2, done)
	assert.Equal(t, Inputs{Domain: testDomain, Email: testEmail, AdminEmail: "admin@exemple.com", PoolerPort: 7000, UseTailscale: true}, in)
}

// assertInputsMirrorConf checks that the written state keeps, for an earlier
// version, the choices of basalith.conf.
func (fx *fixture) assertInputsMirrorConf() {
	fx.t.Helper()
	s := fx.confSettings()
	raw, err := os.ReadFile(filepath.Join(fx.root, StatePath))
	require.NoError(fx.t, err)
	// What an earlier version reads: the same JSON, without the new fields.
	var legacy struct {
		Inputs StateInputs `json:"inputs"`
	}
	require.NoError(fx.t, json.Unmarshal(raw, &legacy))
	assert.Equal(fx.t, StateInputs{Domain: s.PublicHost, Email: s.ACMEEmail, AdminEmail: s.AdminEmail,
		PoolerPort: s.PoolerPort, UseTailscale: s.Tailscale}, legacy.Inputs)
}

func TestState_InputsFollowConfForOlderBinary(t *testing.T) {
	fx := newFixture(t)
	fx.withTailscale()
	in := fx.inputs()
	in.UseTailscale = true
	_, err := fx.inst.Run(context.Background(), in)
	require.NoError(t, err)
	fx.assertInputsMirrorConf()

	// After a change made by hand and applied, the copy follows.
	fx.asInstalled()
	conf := fx.conf()
	conf["BASALITH_POOLER_PORT"] = "7000"
	conf["BASALITH_ADMIN_EMAIL"] = "admin@exemple.com"
	fx.writeConf(conf)
	_, err = fx.inst.Reconcile(context.Background())
	require.NoError(t, err)
	fx.assertInputsMirrorConf()
	assert.Equal(t, 7000, fx.state().Inputs.PoolerPort)
}

func TestPrepare_InputsNotRereadOnceInConf(t *testing.T) {
	fx := newFixture(t)
	in := fx.inputs()
	in.PoolerPort = 7000
	_, err := fx.inst.Run(context.Background(), in)
	require.NoError(t, err)
	require.Equal(t, 7000, fx.state().Inputs.PoolerPort)

	// The key removed by hand takes its default value: the copy of
	// the state is not read back.
	conf := fx.conf()
	delete(conf, "BASALITH_POOLER_PORT")
	fx.writeConf(conf)
	in.PoolerPort = 0
	p, err := fx.inst.Preview(in)
	require.NoError(t, err)
	assert.Equal(t, 6432, p.Settings.PoolerPort)
}

func TestRun_RevertAfterInterruptedRedoRedoesAll(t *testing.T) {
	fx := newFixture(t)
	_, err := fx.inst.Run(context.Background(), fx.inputs())
	require.NoError(t, err)
	fx.asInstalled()
	fx.drain()

	// The pooler goes to 7000, then step 6 fails: pooler and firewall
	// are already on 7000.
	fx.fake.On("fail2ban-client", system.Result{}, exitErr(1, "fail2ban: boom"))
	in := fx.inputs()
	in.PoolerPort = 7000
	_, err = fx.inst.Run(context.Background(), in)
	require.Error(t, err)
	require.Equal(t, 7000, fx.poolerCalls[len(fx.poolerCalls)-1].port)
	fx.drain()

	// The user goes back to 6432: nothing must be skipped, otherwise the pooler
	// would stay on 7000 while basalith.conf says 6432.
	fx.fake.On("fail2ban-client", out(""), nil)
	in.PoolerPort = 6432
	_, err = fx.inst.Run(context.Background(), in)
	require.NoError(t, err)
	evs := fx.drain()
	assert.Len(t, ofKind(evs, StepStarted), 9)
	for _, e := range ofKind(evs, StepDone) {
		assert.NotEqual(t, DetailAlreadyDone, e.Detail, "step %d", e.Step)
	}
	assert.Equal(t, 6432, fx.poolerCalls[len(fx.poolerCalls)-1].port)
	assert.Equal(t, fx.settings().Digest(), fx.state().SettingsDigest)
}

func TestRun_InterruptedReconcileRedoesAll(t *testing.T) {
	fx := reconcileFixture(t)
	fx.poolerHook = func(context.Context) error { return errors.New("pooler down") }
	_, err := fx.inst.Reconcile(context.Background())
	require.Error(t, err)
	assert.Empty(t, fx.state().SettingsDigest)
	fx.drain()

	fx.poolerHook = nil
	in := fx.inputs()
	in.PoolerPort = 0
	_, err = fx.inst.Run(context.Background(), in)
	require.NoError(t, err)
	assert.Len(t, ofKind(fx.drain(), StepStarted), 9, "an interrupted reconcile is redone")
}

// keptCopy prepares a reinstallation after "uninstall --keep-data": some
// Postgres data, the copy of basalith.conf with the pooler on 7000, neither
// basalith.conf nor state.
func (fx *fixture) keptCopy() {
	fx.t.Helper()
	require.NoError(fx.t, os.MkdirAll(filepath.Join(fx.root, pgsetup.DataDir, "18"), 0o700))
	s := fx.settings()
	s.PoolerPort = 7000
	data, err := config.FormatFile(confWith(s, nil))
	require.NoError(fx.t, err)
	kept := filepath.Join(fx.root, ConfKeptPath)
	require.NoError(fx.t, os.MkdirAll(filepath.Dir(kept), 0o711))
	require.NoError(fx.t, os.WriteFile(kept, data, 0o600))
}

func TestPreview_ReadsConfKeptLikeRun(t *testing.T) {
	fx := newFixture(t)
	fx.keptCopy()
	in := fx.inputs()
	in.PoolerPort = 0

	p, err := fx.inst.Preview(in)
	require.NoError(t, err)
	assert.Equal(t, 7000, p.Settings.PoolerPort)
	saved, _, err := fx.inst.Saved()
	require.NoError(t, err)
	assert.Equal(t, 7000, saved.PoolerPort, "the TUI probes the resumed port")
	s, err := fx.inst.settings(in)
	require.NoError(t, err)
	assert.Equal(t, 7000, s.PoolerPort)
	in.PoolerPort = 7100
	p, err = fx.inst.Preview(in)
	require.NoError(t, err)
	assert.Equal(t, []SettingChange{{"BASALITH_POOLER_PORT", "7000", "7100"}}, p.Changes)
	_, err = os.Stat(filepath.Join(fx.root, config.DefaultFile))
	assert.ErrorIs(t, err, fs.ErrNotExist, "read only")

	// The checks announce the port taken back.
	in.PoolerPort = 0
	res := fx.inst.Checks(context.Background(), in)
	assert.Contains(t, res[len(res)-1].Detail, "7000")

	_, err = fx.inst.Run(context.Background(), in)
	require.NoError(t, err)
	require.NotEmpty(t, fx.poolerCalls)
	assert.Equal(t, 7000, fx.poolerCalls[0].port)
}

func TestPreview_ConfKeptUntrustedRefused(t *testing.T) {
	fx := newFixture(t)
	fx.keptCopy()
	require.NoError(t, os.Chmod(filepath.Join(fx.root, ConfKeptPath), 0o644))
	_, err := fx.inst.Preview(fx.inputs())
	var se *StepError
	require.ErrorAs(t, err, &se)
	assert.Contains(t, se.Cause, ConfKeptPath)
}

func TestRun_PostgresPort5433(t *testing.T) {
	fx := newFixture(t)
	in := fx.inputs()
	in.PostgresPort = 5433
	_, err := fx.inst.Run(context.Background(), in)
	require.NoError(t, err)

	conf := fx.conf()
	assert.Equal(t, "5433", conf["BASALITH_POSTGRES_PORT"])
	assert.Contains(t, conf["BASALITH_ADMIN_DSN"], "127.0.0.1:5433")
	assert.Equal(t, "5433", conf["BASALITH_BACKEND_PORT"])
	runs := 0
	for _, l := range fx.fake.Lines() {
		if strings.HasPrefix(l, "docker run") && strings.Contains(l, pgsetup.ImageDigest) {
			runs++
			assert.Contains(t, l, "--env PGPORT=5433")
		}
	}
	assert.Equal(t, 1, runs)
	raw, err := os.ReadFile(filepath.Join(fx.root, pgsetup.ConfPath))
	require.NoError(t, err)
	assert.Contains(t, string(raw), "port = 5433\n")
	assert.Contains(t, string(raw), "listen_addresses = '127.0.0.1'\n")
	require.Len(t, fx.poolerCalls, 1)
	assert.Equal(t, 5433, fx.poolerCalls[0].backendPort)
	assert.Equal(t, []int{5433}, fx.repoints, "the aliases are repointed after PgBouncer")
}

func TestRun_ConsolePort7500(t *testing.T) {
	fx := newFixture(t)
	in := fx.inputs()
	in.ConsolePort = 7500
	sum, err := fx.inst.Run(context.Background(), in)
	require.NoError(t, err)

	assert.Contains(t, sum.SSHCommand, "-L 7500:127.0.0.1:7500")
	assert.Equal(t, "http://localhost:7500", sum.ConsoleURL)
	assert.Equal(t, "127.0.0.1:7500", fx.conf()["BASALITH_CONSOLE_LISTEN"])
	var detail string
	for _, e := range ofKind(fx.drain(), StepDone) {
		if e.Step == 8 {
			detail = e.Detail
		}
	}
	assert.Contains(t, detail, "127.0.0.1:7500")
	assert.NotContains(t, detail, "7400")
}

func TestRun_ConsolePort7500_Tailscale(t *testing.T) {
	fx := newFixture(t)
	fx.withTailscale()
	in := fx.inputs()
	in.ConsolePort, in.UseTailscale = 7500, true
	sum, err := fx.inst.Run(context.Background(), in)
	require.NoError(t, err)
	assert.Equal(t, "127.0.0.1:7500,"+testTSIP+":7500", fx.conf()["BASALITH_CONSOLE_LISTEN"])
	assert.Equal(t, "http://"+testTSIP+":7500", sum.TailscaleURL)
}

func TestRun_HandEditConsolePortRedoesSteps(t *testing.T) {
	fx := newFixture(t)
	_, err := fx.inst.Run(context.Background(), fx.inputs())
	require.NoError(t, err)
	oldDigest := fx.state().SettingsDigest
	fx.drain()
	fx.asInstalled()
	before := len(fx.fake.Calls())

	conf := fx.conf()
	conf["BASALITH_CONSOLE_PORT"] = "7500"
	fx.writeConf(conf)

	in := fx.inputs()
	in.PoolerPort = 0
	_, err = fx.inst.Run(context.Background(), in)
	require.NoError(t, err)

	evs := fx.drain()
	assert.Len(t, ofKind(evs, StepStarted), 9, "all the done steps are redone")
	var lines []string
	for _, c := range fx.fake.Calls()[before:] {
		lines = append(lines, c.Line)
	}
	assert.Equal(t, 1, countPrefix(lines, "systemctl restart basalith-console.service"))
	assert.Zero(t, countPrefix(lines, "docker run"), "Postgres is not recreated")
	assert.Equal(t, []string{testEmail}, fx.adminCreated, "createAdmin is not called again")
	assert.Equal(t, "127.0.0.1:7500", fx.conf()["BASALITH_CONSOLE_LISTEN"])
	st := fx.state()
	assert.NotEqual(t, oldDigest, st.SettingsDigest)
	assert.Equal(t, fx.confSettings().Digest(), st.SettingsDigest)
}

func TestRun_HandEditPostgresPortRecreatesOnce(t *testing.T) {
	fx := newFixture(t)
	_, err := fx.inst.Run(context.Background(), fx.inputs())
	require.NoError(t, err)
	fx.drain()
	fx.asInstalled()
	fx.fake.On("docker stop", out(""), nil)
	fx.fake.On("docker rm", out(""), nil)
	before := len(fx.fake.Calls())

	conf := fx.conf()
	conf["BASALITH_POSTGRES_PORT"] = "5433"
	fx.writeConf(conf)
	in := fx.inputs()
	in.PoolerPort = 0
	_, err = fx.inst.Run(context.Background(), in)
	require.NoError(t, err)

	var lines []string
	for _, c := range fx.fake.Calls()[before:] {
		lines = append(lines, c.Line)
	}
	assert.Equal(t, 1, countPrefix(lines, "docker rm basalith-postgres"))
	assert.Equal(t, 1, countPrefix(lines, "docker run"))
	assert.Contains(t, fx.conf()["BASALITH_ADMIN_DSN"], "127.0.0.1:5433")
	assert.Equal(t, 5433, fx.repoints[len(fx.repoints)-1])
}

// The pooler changes port: the firewall (step 2) opens the new port
// before PgBouncer is moved there (step 5), never after.
func TestRun_PoolerPortChangeOpensFirewallFirst(t *testing.T) {
	fx := newFixture(t)
	_, err := fx.inst.Run(context.Background(), fx.inputs())
	require.NoError(t, err)
	fx.drain()
	fx.asInstalled()

	var nftAtPooler string
	fx.poolerHook = func(context.Context) error {
		b, err := os.ReadFile(filepath.Join(fx.root, firewall.NftPath))
		require.NoError(t, err)
		nftAtPooler = string(b)
		return nil
	}
	in := fx.inputs()
	in.PoolerPort = 7000
	_, err = fx.inst.Run(context.Background(), in)
	require.NoError(t, err)
	assert.Contains(t, nftAtPooler, "tcp dport { 80, 7000 } accept")
}

// stepDetail returns the end detail of step n.
func stepDetail(evs []Event, n int) string {
	for _, e := range ofKind(evs, StepDone) {
		if e.Step == n {
			return e.Detail
		}
	}
	return ""
}

func TestStepFirewall_Disabled(t *testing.T) {
	fx := newFixture(t)
	s := fx.settings()
	s.Modules[modules.Firewall] = false
	fx.writeConf(confWith(s, nil))
	// A previous installation, with the module, left its units.
	fx.firewallUnits()

	_, err := fx.inst.Run(context.Background(), fx.inputs())
	require.NoError(t, err)
	lines := fx.fake.Lines()
	for _, l := range lines {
		assert.False(t, strings.HasPrefix(l, "nft -f"), l)
		assert.False(t, strings.HasPrefix(l, "systemd-run"), l)
		assert.False(t, strings.HasPrefix(l, "systemctl enable basalith-firewall"), l)
	}
	// firewall.Remove: rollback disarmed, table removed.
	assert.Contains(t, lines, "systemctl stop basalith-firewall-revert.timer")
	assert.Contains(t, lines, "nft delete table inet basalith")
	fx.firewallUnitsRemoved(lines)
	// The binary is installed anyway.
	_, statErr := os.Stat(filepath.Join(fx.root, firewall.BinaryPath))
	assert.NoError(t, statErr)
	assert.Equal(t, "disabled: open the pooler port (6432) and SSH (22) yourself in your firewall or your hosting provider's",
		stepDetail(fx.drain(), 2))
}

func TestStepFirewall_CertificateOffClosesHTTP(t *testing.T) {
	fx := newFixture(t)
	fx.providedOff()
	provide(t, fx.root, testDomain, 80)
	_, err := fx.inst.Run(context.Background(), fx.inputs())
	require.NoError(t, err)
	nft := fx.read(firewall.NftPath)
	assert.Contains(t, nft, "tcp dport { 6432 } accept")
	assert.NotContains(t, nft, " 80")
	assert.Equal(t, "open ports: 22 (SSH), 6432 · console on localhost only", stepDetail(fx.drain(), 2))
}

func TestStepFirewall_ExtraPorts(t *testing.T) {
	fx := newFixture(t)
	in := fx.inputs()
	in.ExtraPorts = []int{8443, 3000}
	_, err := fx.inst.Run(context.Background(), in)
	require.NoError(t, err)
	assert.Contains(t, fx.read(firewall.NftPath), "tcp dport { 80, 3000, 6432, 8443 } accept")
	assert.Equal(t, "open ports: 22 (SSH), 80, 3000, 6432, 8443 · console on localhost only", stepDetail(fx.drain(), 2))
}

// The UDP ports of basalith.conf are opened, and kept when --open-ports
// replaces the TCP list.
func TestStepFirewall_UDPPorts(t *testing.T) {
	fx := newFixture(t)
	s := fx.settings()
	s.ExtraPorts, s.ExtraUDPPorts = []int{8080}, []int{51820}
	fx.writeConf(confWith(s, nil))
	in := fx.inputs()
	in.ExtraPorts = []int{8443}
	_, err := fx.inst.Run(context.Background(), in)
	require.NoError(t, err)
	assert.Equal(t, "8443,51820/udp", fx.conf()[config.KeyExtraPorts])
	nft := fx.read(firewall.NftPath)
	assert.Contains(t, nft, "tcp dport { 80, 6432, 8443 } accept")
	assert.Contains(t, nft, "udp dport { 51820 } accept")
	assert.Equal(t, "open ports: 22 (SSH), 80, 6432, 8443, 51820/udp · console on localhost only", stepDetail(fx.drain(), 2))
}

func TestFirewallDetail_UDP(t *testing.T) {
	got := firewallDetail(firewall.Report{Mode: "ufw", Ports: []int{80}, UDPPorts: []int{51820}, DeniedUDP: []int{53}}, []int{22})
	assert.Equal(t, "UFW, open ports: 80, 51820/udp; SSH stays with your UFW rules · 53/udp: refused by your UFW rule (DENY or REJECT), placed before Basalith's: this port stays closed", got)
}

func TestStepFirewall_UFW(t *testing.T) {
	fx := newFixture(t)
	fx.fake.On("ufw status", out("Status: active\n"), nil)
	fx.fake.On("ufw status numbered", out("Status: active\n\n     To                         Action      From\n     --                         ------      ----\n"+
		"[ 1] 22/tcp                     ALLOW IN    Anywhere\n"+
		"[ 2] 6432/tcp                   ALLOW IN    203.0.113.4\n"+
		"[ 3] 22/tcp (v6)                ALLOW IN    Anywhere (v6)\n"+
		"[ 4] 6432/tcp (v6)              ALLOW IN    2001:db8::4\n\n"), nil)
	fx.fake.On("ufw allow", out(""), nil)
	// A previous installation in nftables mode left its units.
	fx.firewallUnits()

	_, err := fx.inst.Run(context.Background(), fx.inputs())
	require.NoError(t, err)
	lines := fx.fake.Lines()
	assert.Contains(t, lines, "ufw allow 80/tcp comment basalith")
	assert.NotContains(t, lines, "ufw allow 6432/tcp comment basalith", "the limited user rule is kept")
	assert.Contains(t, lines, "nft delete table inet basalith")
	fx.firewallUnitsRemoved(lines)
	assert.Equal(t, "UFW, open ports: 80; SSH stays with your UFW rules · 6432: your UFW rule is kept (from 203.0.113.4) · console on localhost only",
		stepDetail(fx.drain(), 2))
}

// fwUnitNames: the four firewall units of the nftables mode.
var fwUnitNames = []string{"basalith-firewall.service", "basalith-firewall-nftables.service",
	"basalith-firewall-ssh.path", "basalith-firewall-ssh.service"}

// firewallUnits writes the firewall units, as an installation in nftables
// mode leaves them.
func (fx *fixture) firewallUnits() {
	fx.t.Helper()
	for _, u := range fwUnitNames {
		require.NoError(fx.t, fx.inst.Files.Write(units.UnitDir+"/"+u, []byte("[Unit]\n"), 0o644, "root", "root"))
	}
}

// firewallUnitsRemoved checks that each firewall unit was disabled and its
// file removed.
func (fx *fixture) firewallUnitsRemoved(lines []string) {
	fx.t.Helper()
	for _, u := range fwUnitNames {
		assert.Contains(fx.t, lines, "systemctl disable --now "+u)
		_, err := os.Stat(filepath.Join(fx.root, units.UnitDir, u))
		assert.True(fx.t, os.IsNotExist(err), u)
	}
}

// In nftables mode, the install writes the four units and enables them;
// the path unit starts at once.
func TestStepFirewall_WritesUnits(t *testing.T) {
	fx := newFixture(t)
	_, err := fx.inst.Run(context.Background(), fx.inputs())
	require.NoError(t, err)
	for _, u := range fwUnitNames {
		_, err := os.Stat(filepath.Join(fx.root, units.UnitDir, u))
		assert.NoError(t, err, u)
	}
	lines := fx.fake.Lines()
	assert.Contains(t, lines, "systemctl enable basalith-firewall.service")
	assert.Contains(t, lines, "systemctl enable --now basalith-firewall-ssh.path")
	assert.Contains(t, lines, "systemctl enable basalith-firewall-nftables.service")
}

// ufwActive makes UFW answer, active, with these numbered lines.
func (fx *fixture) ufwActive(rules ...string) {
	listing := "Status: active\n\n     To                         Action      From\n     --                         ------      ----\n"
	for i, r := range rules {
		listing += fmt.Sprintf("[%2d] %s\n", i+1, r)
	}
	fx.fake.On("ufw status", out("Status: active\n"), nil)
	fx.fake.On("ufw status numbered", out(listing+"\n"), nil)
	fx.fake.On("ufw status verbose", out("Status: active\nDefault: deny (incoming), allow (outgoing), disabled (routed)\n"), nil)
	fx.fake.On("ufw allow", out(""), nil)
	fx.fake.On("ufw --force delete", out(""), nil)
}

// sshGuessed: neither ss nor sshd -T give a port, 22 is only a guess.
func (fx *fixture) sshGuessed() {
	fx.fake.On("sshd -T", system.Result{}, exitErr(1, ""))
}

const guessNote = "SSH ports not found"

func noUFWDelete(t *testing.T, lines []string) {
	t.Helper()
	for _, l := range lines {
		assert.False(t, strings.HasPrefix(l, "ufw --force delete"), l)
	}
}

func TestStepFirewall_DisabledGuessedSSHKeepsUFWRules(t *testing.T) {
	fx := newFixture(t)
	s := fx.settings()
	s.Modules[modules.Firewall] = false
	fx.writeConf(confWith(s, nil))
	fx.ufwActive("2222/tcp                   ALLOW IN    Anywhere                   # basalith",
		"2222/tcp (v6)              ALLOW IN    Anywhere (v6)              # basalith")
	fx.sshGuessed()
	_, err := fx.inst.Run(context.Background(), fx.inputs())
	require.NoError(t, err)
	noUFWDelete(t, fx.fake.Lines())
	assert.Equal(t, "disabled: open the pooler port (6432) and SSH yourself in your firewall or your hosting provider's · "+
		"SSH ports not found: no Basalith UFW rule was removed, so as not to risk cutting SSH; "+
		"remove the # basalith rules yourself (sudo ufw status numbered)", stepDetail(fx.drain(), 2))
}

func TestStepFirewall_DisabledFoundSSHRemovesUFWRules(t *testing.T) {
	fx := newFixture(t)
	s := fx.settings()
	s.Modules[modules.Firewall] = false
	fx.writeConf(confWith(s, nil))
	fx.ufwActive("6432/tcp                   ALLOW IN    Anywhere                   # basalith")
	_, err := fx.inst.Run(context.Background(), fx.inputs())
	require.NoError(t, err)
	assert.Contains(t, fx.fake.Lines(), "ufw --force delete 1")
}

func TestStepFirewall_UFWGuessedSSHKeepsStaleRules(t *testing.T) {
	fx := newFixture(t)
	fx.ufwActive("2222/tcp                   ALLOW IN    Anywhere                   # basalith",
		"2222/tcp (v6)              ALLOW IN    Anywhere (v6)              # basalith")
	fx.sshGuessed()
	_, err := fx.inst.Run(context.Background(), fx.inputs())
	require.NoError(t, err)
	lines := fx.fake.Lines()
	noUFWDelete(t, lines)
	assert.Contains(t, lines, "ufw allow 6432/tcp comment basalith", "the additions are made anyway")
	assert.Contains(t, stepDetail(fx.drain(), 2),
		"SSH ports not found: the old Basalith UFW rules are kept, so as not to risk cutting SSH")
}

func TestStepFirewall_NftGuessedSSHStillOpens22(t *testing.T) {
	fx := newFixture(t)
	fx.sshGuessed()
	_, err := fx.inst.Run(context.Background(), fx.inputs())
	require.NoError(t, err)
	assert.Contains(t, fx.read(firewall.NftPath), "tcp dport { 22 } accept")
	assert.NotContains(t, stepDetail(fx.drain(), 2), guessNote)
}

func TestStepFirewall_RestrictedHTTPWarnsAboutRenewal(t *testing.T) {
	fx := newFixture(t)
	fx.ufwActive("80/tcp                     ALLOW IN    203.0.113.0/24",
		"80/tcp (v6)                ALLOW IN    2001:db8::/32")
	_, err := fx.inst.Run(context.Background(), fx.inputs())
	require.NoError(t, err)
	assert.NotContains(t, fx.fake.Lines(), "ufw allow 80/tcp comment basalith")
	assert.Contains(t, stepDetail(fx.drain(), 2),
		"80: your UFW rule is kept (from 203.0.113.0/24); warning: the Let's Encrypt renewal needs port 80 open to everyone")
}

func TestStepGuard_DisabledRemovesJail(t *testing.T) {
	fx := newFixture(t)
	// A previous installation, with the module, left the jail.
	for _, p := range []string{guard.JailPath, guard.FilterPath} {
		require.NoError(t, os.MkdirAll(filepath.Join(fx.root, filepath.Dir(p)), 0o755))
	}
	require.NoError(t, fx.inst.Files.Write(guard.JailPath, guard.Jail(guard.Ports{Pooler: 6432}), 0o644, "root", "root"))
	require.NoError(t, fx.inst.Files.Write(guard.FilterPath, guard.Filter(), 0o644, "root", "root"))
	in := fx.inputs()
	in.Without = []modules.Name{modules.Protection}
	_, err := fx.inst.Run(context.Background(), in)
	require.NoError(t, err)
	for _, p := range []string{guard.JailPath, guard.FilterPath} {
		_, statErr := os.Stat(filepath.Join(fx.root, p))
		assert.True(t, os.IsNotExist(statErr), p)
	}
	lines := fx.fake.Lines()
	assert.Contains(t, lines, "fail2ban-client reload")
	for _, l := range lines {
		assert.False(t, strings.HasPrefix(l, "apt-get"), "the fail2ban package stays: %s", l)
	}
	assert.Equal(t, "disabled", stepDetail(fx.drain(), 6))
}

func TestStepBackups_DisabledKeepsFiles(t *testing.T) {
	fx := newFixture(t)
	// A previous backup and the units of a previous installation.
	witness := "/var/lib/basalith/backups/app/2026-11-12.dump"
	require.NoError(t, os.MkdirAll(filepath.Join(fx.root, filepath.Dir(witness)), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(fx.root, witness), []byte("dump"), 0o600))
	bs, bt := units.BackupUnits()
	require.NoError(t, fx.inst.Files.Write(units.UnitDir+"/"+units.BackupService, bs, 0o644, "root", "root"))
	require.NoError(t, fx.inst.Files.Write(units.UnitDir+"/"+units.BackupTimer, bt, 0o644, "root", "root"))

	in := fx.inputs()
	in.Without = []modules.Name{modules.Backups}
	_, err := fx.inst.Run(context.Background(), in)
	require.NoError(t, err)

	data, err := os.ReadFile(filepath.Join(fx.root, witness))
	require.NoError(t, err, "the backups already made remain")
	assert.Equal(t, "dump", string(data))
	lines := fx.fake.Lines()
	for _, l := range lines {
		assert.False(t, strings.HasPrefix(l, "rm "), l)
		assert.NotContains(t, l, "/var/lib/basalith/backups")
		assert.False(t, strings.HasPrefix(l, "systemctl enable") && strings.Contains(l, "basalith-backup"), l)
	}
	assert.Contains(t, lines, "systemctl disable --now basalith-backup.timer")
	assert.Contains(t, lines, "systemctl enable --now basalith-collector.service basalith-log-trim.timer basalith-inventory.timer basalith-updates-check.timer basalith-alerts-request.path")
	for _, n := range []string{units.BackupService, units.BackupTimer} {
		_, statErr := os.Stat(filepath.Join(fx.root, units.UnitDir, n))
		assert.True(t, os.IsNotExist(statErr), n)
	}
	_, statErr := os.Stat(filepath.Join(fx.root, units.UnitDir, units.CollectorService))
	assert.NoError(t, statErr)
	assert.Equal(t, "backups disabled (those already made stay in /var/lib/basalith/backups) · metrics collected · security updates every night at 04:00",
		stepDetail(fx.drain(), 7))
}

func TestStepBackups_AlertsOnEnablesTimer(t *testing.T) {
	fx := newFixture(t)
	fx.installed()
	for _, n := range []string{units.AlertsService, units.AlertsTimer} {
		_, statErr := os.Stat(filepath.Join(fx.root, units.UnitDir, n))
		assert.True(t, os.IsNotExist(statErr), "module disabled: no unit %s", n)
	}
	// The console request units (basalith-alerts-request.*)
	// are core: only those of the module count here.
	for _, l := range fx.fake.Lines() {
		for _, u := range []string{units.AlertsService, units.AlertsTimer} {
			assert.NotContains(t, l, u, "module disabled: systemd is not called")
		}
	}

	fx.inst.AlertChannels = func() ([]string, error) { return []string{"telegram"}, nil }
	n := len(fx.fake.Lines())
	_, err := fx.apply(modules.Alerts, true, ModuleOptions{})
	require.NoError(t, err)
	assert.Contains(t, fx.since(n), "systemctl enable --now basalith-alerts.timer")
	for _, u := range []string{units.AlertsService, units.AlertsTimer} {
		_, statErr := os.Stat(filepath.Join(fx.root, units.UnitDir, u))
		assert.NoError(t, statErr, u)
	}

	n = len(fx.fake.Lines())
	_, err = fx.apply(modules.Alerts, false, ModuleOptions{})
	require.NoError(t, err)
	lines := fx.since(n)
	assert.Contains(t, lines, "systemctl disable --now basalith-alerts.timer")
	assert.Contains(t, lines, "systemctl disable --now basalith-alerts.service")
	for _, l := range lines {
		assert.False(t, strings.HasPrefix(l, "systemctl enable") &&
			(strings.Contains(l, units.AlertsService) || strings.Contains(l, units.AlertsTimer)), l)
	}
	for _, u := range []string{units.AlertsService, units.AlertsTimer} {
		_, statErr := os.Stat(filepath.Join(fx.root, units.UnitDir, u))
		assert.True(t, os.IsNotExist(statErr), u)
	}
}

func TestStepConsole_DisabledNoAdmin(t *testing.T) {
	fx := newFixture(t)
	cu := units.ConsoleUnit()
	require.NoError(t, fx.inst.Files.Write(units.UnitDir+"/"+units.ConsoleService, cu, 0o644, "root", "root"))
	in := fx.inputs()
	in.Without = []modules.Name{modules.Console}
	_, err := fx.inst.Run(context.Background(), in)
	require.NoError(t, err)
	assert.Empty(t, fx.adminCreated, "no account created")
	lines := fx.fake.Lines()
	assert.Contains(t, lines, "systemctl disable --now basalith-console.service")
	for _, l := range lines {
		assert.False(t, strings.HasPrefix(l, "systemctl enable") && strings.Contains(l, units.ConsoleService), l)
	}
	_, statErr := os.Stat(filepath.Join(fx.root, units.UnitDir, units.ConsoleService))
	assert.True(t, os.IsNotExist(statErr))
	assert.Equal(t, "disabled: everything goes through the command line", stepDetail(fx.drain(), 8))
}

func TestRun_ConsoleOffNoPasswordNeeded(t *testing.T) {
	fx := newFixture(t)
	in := fx.inputs()
	in.AdminPassword = ""
	in.Without = []modules.Name{modules.Console}
	_, err := fx.inst.Run(context.Background(), in)
	require.NoError(t, err)
	assert.Empty(t, fx.adminCreated)
}

func TestRun_ConsoleOnPasswordStillRequired(t *testing.T) {
	fx := newFixture(t)
	in := fx.inputs()
	in.AdminPassword = "abc123" // not a word of the message: it would be masked
	_, err := fx.inst.Run(context.Background(), in)
	var se *StepError
	require.ErrorAs(t, err, &se)
	assert.Equal(t, "Administrator password too short: 12 characters minimum.", se.Cause)
	assert.Equal(t, "Choose a password of at least 12 characters, or install without the console (--without console), then run sudo basalith install again.", se.Fix)
	assert.Empty(t, fx.fake.Lines(), "nothing is run")
	_, statErr := os.Stat(filepath.Join(fx.root, config.DefaultFile))
	assert.True(t, os.IsNotExist(statErr), "nothing is written")

	// Step 8 already done: no account to create, no password asked.
	fx = newFixture(t)
	fx.markDone(1, 2, 3, 4, 5, 6, 7, 8)
	fx.writeConf(knownSecrets)
	fx.asInstalled()
	in = fx.inputs()
	in.AdminPassword = ""
	_, err = fx.inst.Run(context.Background(), in)
	require.NoError(t, err)
}

// TestRun_ModulesOffLeaveNoUnits: without certificate or firewall, the next
// steps rewrite neither the renewal units nor the firewall one
// that steps 2 and 3 removed.
func TestRun_ModulesOffLeaveNoUnits(t *testing.T) {
	fx := newFixture(t)
	s := fx.settings()
	s.Modules[modules.Certificate] = false
	s.Modules[modules.Firewall] = false
	s.TLSCertFile, s.TLSKeyFile = providedCert, providedKey
	fx.writeConf(confWith(s, nil))
	provide(t, fx.root, testDomain, 80)
	cs, ct := units.CertRenewUnits()
	require.NoError(t, fx.inst.Files.Write(units.UnitDir+"/"+units.CertRenewService, cs, 0o644, "root", "root"))
	require.NoError(t, fx.inst.Files.Write(units.UnitDir+"/"+units.CertRenewTimer, ct, 0o644, "root", "root"))
	require.NoError(t, fx.inst.Files.Write(firewall.UnitPath, firewall.Unit(), 0o644, "root", "root"))

	_, err := fx.inst.Run(context.Background(), fx.inputs())
	require.NoError(t, err)
	matches, err := filepath.Glob(filepath.Join(fx.root, units.UnitDir, "basalith-cert-renew.*"))
	require.NoError(t, err)
	assert.Empty(t, matches)
	_, statErr := os.Stat(filepath.Join(fx.root, firewall.UnitPath))
	assert.True(t, os.IsNotExist(statErr))
	_, statErr = os.Stat(filepath.Join(fx.root, units.UnitDir, units.CollectorService))
	assert.NoError(t, statErr, "the collector is a core unit")
}

func TestRun_ConsoleOffSummary(t *testing.T) {
	fx := newFixture(t)
	fx.withTailscale()
	in := fx.inputs()
	in.UseTailscale = true
	in.Without = []modules.Name{modules.Console}
	sum, err := fx.inst.Run(context.Background(), in)
	require.NoError(t, err)
	assert.True(t, sum.ConsoleOff)
	assert.Empty(t, sum.SSHCommand)
	assert.Empty(t, sum.ConsoleURL)
	assert.Empty(t, sum.TailscaleURL)
	assert.Empty(t, sum.AdminEmail)
	assert.Equal(t, LogDir, sum.LogDir)
}

// TestStepConsole_RedoWithoutAdmin: the console enabled after an
// installation done without it (step 8 done, no account, no
// password) does not make the step fail: it says how to create the account.
func TestStepConsole_RedoWithoutAdmin(t *testing.T) {
	fx := newFixture(t)
	fx.markDone(1, 2, 3, 4, 5, 6, 7, 8)
	fx.writeConf(knownSecrets)
	fx.asInstalled()
	fx.noAdmin = true
	in := fx.inputs()
	in.AdminPassword = ""
	in.PoolerPort = 7000 // change: the done steps are redone
	sum, err := fx.inst.Run(context.Background(), in)
	require.NoError(t, err)
	assert.Empty(t, fx.adminCreated)
	assert.True(t, sum.NoAdmin)
	assert.Equal(t, "console on 127.0.0.1:7400 · no administrator account: create one with sudo basalith admin create "+testEmail,
		stepDetail(fx.drain(), 8))

	// An account exists: unchanged, as before.
	fx = newFixture(t)
	fx.markDone(1, 2, 3, 4, 5, 6, 7, 8)
	fx.writeConf(knownSecrets)
	fx.asInstalled()
	sum, err = fx.inst.Run(context.Background(), in)
	require.NoError(t, err)
	assert.False(t, sum.NoAdmin)
	assert.Equal(t, "console on 127.0.0.1:7400 · administrator account unchanged", stepDetail(fx.drain(), 8))
}

func TestNeedsPassword_SameRuleAsPrepare(t *testing.T) {
	on := config.DefaultSettings()
	off := config.DefaultSettings()
	off.Modules[modules.Console] = false
	assert.True(t, NeedsPassword(on, 0))
	assert.True(t, NeedsPassword(on, 7))
	assert.False(t, NeedsPassword(on, 8))
	assert.False(t, NeedsPassword(off, 0))
}

func TestStepGuard_RemoveFailureHasFix(t *testing.T) {
	fx := newFixture(t)
	for _, p := range []string{guard.JailPath, guard.FilterPath} {
		require.NoError(t, os.MkdirAll(filepath.Join(fx.root, filepath.Dir(p)), 0o755))
	}
	require.NoError(t, fx.inst.Files.Write(guard.JailPath, guard.Jail(guard.Ports{Pooler: 6432}), 0o644, "root", "root"))
	fx.fake.On("fail2ban-client reload", out(""), exitErr(1, "boom"))
	in := fx.inputs()
	in.Without = []modules.Name{modules.Protection}
	_, err := fx.inst.Run(context.Background(), in)
	var se *StepError
	require.ErrorAs(t, err, &se)
	assert.True(t, strings.HasPrefix(se.Cause, "The Basalith fail2ban jail could not be removed: "), se.Cause)
	assert.Equal(t, "Look at sudo fail2ban-client status, then run sudo basalith install again.", se.Fix)
}

// TestStepConsole_OffReloadsUnits: without the console, step 8 rewrites
// the unit files anyway (WriteUnits): systemd must read them again
// afterwards, otherwise it says "changed on disk" and keeps the old version
// (observed on the VM of task 16: NeedDaemonReload=yes for all the
// basalith units after "upgrade" with the console disabled).
func TestStepConsole_OffReloadsUnits(t *testing.T) {
	fx := newFixture(t)
	in := fx.inputs()
	in.Without = []modules.Name{modules.Console}
	_, err := fx.inst.Run(context.Background(), in)
	require.NoError(t, err)
	lastEnable, lastReload := -1, -1
	for i, l := range fx.fake.Lines() {
		switch {
		case strings.HasPrefix(l, "systemctl enable --now "+units.CollectorService):
			lastEnable = i
		case l == "systemctl daemon-reload":
			lastReload = i
		}
	}
	require.GreaterOrEqual(t, lastEnable, 0, "step 7 played")
	assert.Greater(t, lastReload, lastEnable, "daemon-reload after the rewrite of the unit files of step 8")
}

// I-4 (D3): basalith.conf modified by hand (pooler and Postgres
// ports), then "install" without an option. Preview compares with the
// applied ports (those the last installation wrote in the DSNs of
// basalith.conf), not with the file itself: it announces the URL change and
// the restart, as with --pooler-port.
func TestPreview_HandEditedPortsWarn(t *testing.T) {
	fx := newFixture(t)
	fx.installed()
	conf := fx.conf()
	conf["BASALITH_POOLER_PORT"] = "6433"
	conf["BASALITH_POSTGRES_PORT"] = "5433"
	fx.writeConf(conf)
	before := tree(t, fx.root)
	n := len(fx.fake.Lines())

	in := fx.inputs()
	in.PoolerPort, in.PostgresPort = 0, 0
	p, err := fx.inst.Preview(in)
	require.NoError(t, err)
	assert.Empty(t, p.Changes, "the options change nothing")
	assert.Equal(t, []string{
		"The pooler port changes from 6432 to 6433: the app URLs change (DATABASE_URL and DIRECT_URL). Copy them again from the console once the installation is finished.",
		"The Postgres port changes from 5432 to 5433: Postgres will restart (a few seconds of refused connections).",
	}, p.Warnings)
	assert.Equal(t, before, tree(t, fx.root), "read only")
	assert.Len(t, fx.fake.Lines(), n, "no command")

	// Once applied (the installation rewrites the DSNs), nothing more to announce.
	conf["BASALITH_BACKEND_PORT"] = "5433"
	conf["BASALITH_POOLER_ADMIN_DSN"] = strings.Replace(conf["BASALITH_POOLER_ADMIN_DSN"], ":6432/", ":6433/", 1)
	fx.writeConf(conf)
	p, err = fx.inst.Preview(in)
	require.NoError(t, err)
	assert.Empty(t, p.Warnings)
}

// M-8: a wanted port refused by a DENY rule of the user, placed
// before Basalith's, is not announced open: it is reported.
func TestFirewallDetail_DeniedPort(t *testing.T) {
	got := firewallDetail(firewall.Report{Mode: "ufw", Ports: []int{80}, Denied: []int{6432}}, []int{22})
	assert.Equal(t, "UFW, open ports: 80; SSH stays with your UFW rules · 6432: refused by your UFW rule (DENY or REJECT), placed before Basalith's: this port stays closed", got)
}

// M-10: "install --email" alone does not replace a distinct
// administrator email already written in basalith.conf (and does not rerun
// all the steps by changing the digest).
func TestMerge_EmailKeepsDistinctAdminEmail(t *testing.T) {
	fx := newFixture(t)
	s := fx.settings()
	s.AdminEmail = "admin@exemple.com"
	fx.writeConf(confWith(s, nil))
	in := fx.inputs()
	in.Email = testEmail
	p, err := fx.inst.Preview(in)
	require.NoError(t, err)
	assert.Equal(t, "admin@exemple.com", p.Settings.AdminEmail)
	assert.Empty(t, p.Changes)

	// N-6: --admin-email given, equal to --email, does replace that of the
	// file (it is not a copy).
	given := in
	given.AdminEmail = testEmail
	p, err = fx.inst.Preview(given)
	require.NoError(t, err)
	assert.Equal(t, testEmail, p.Settings.AdminEmail)
	assert.NotEmpty(t, p.Changes)

	// Without an administrator email in the file: that of Let's Encrypt.
	s.AdminEmail = ""
	fx.writeConf(confWith(s, nil))
	p, err = fx.inst.Preview(in)
	require.NoError(t, err)
	assert.Equal(t, testEmail, p.Settings.AdminEmail)
}

// M-11: a BASALITH_PUBLIC_HOST written by hand in capitals or with a
// trailing dot is the same domain as --domain db.exemple.com.
func TestMerge_DomainComparedNormalized(t *testing.T) {
	for _, host := range []string{"DB.Exemple.com", "db.exemple.com.", " db.exemple.com "} {
		fx := newFixture(t)
		s := fx.settings()
		s.PublicHost = host
		vals := confWith(s, nil)
		vals["BASALITH_PUBLIC_HOST"] = host
		fx.writeConf(vals)
		fx.markDone(1)
		in := fx.inputs()
		in.Domain = "db.exemple.com"
		_, err := fx.inst.Preview(in)
		assert.NoError(t, err, host)
	}
	fx := newFixture(t)
	fx.writeConf(confWith(fx.settings(), nil))
	fx.markDone(1)
	in := fx.inputs()
	in.Domain = "other.exemple.com"
	_, err := fx.inst.Preview(in)
	var se *StepError
	require.ErrorAs(t, err, &se, "another domain is still refused")
}

// SSH comes in, according to UFW, only through an interface or to an address: the
// tunnel command does not give the public IP.
func TestSummary_SSHTargetFollowsUFW(t *testing.T) {
	const tunnel = "ssh -L 7400:127.0.0.1:7400 "
	for name, c := range map[string]struct {
		rule      string
		tailscale bool
		want      string
	}{
		"open to all":                   {"22/tcp                     ALLOW IN    Anywhere", false, "admin@" + testPublicIP},
		"limited to a source":           {"22/tcp                     ALLOW IN    198.51.100.7", false, "admin@" + testPublicIP},
		"OpenSSH profile":               {"OpenSSH                    ALLOW IN    Anywhere", false, "admin@" + testPublicIP},
		"unknown interface":             {"22 on wg0                  ALLOW IN    Anywhere", false, "<your-ssh-access>"},
		"tailscale0, without Tailscale": {"22 on tailscale0           ALLOW IN    Anywhere", false, "<your-ssh-access>"},
		"tailscale0":                    {"22 on tailscale0           ALLOW IN    Anywhere", true, "admin@" + testTSIP},
		"profile on tailscale0":         {"OpenSSH on tailscale0      ALLOW IN    Anywhere", true, "admin@" + testTSIP},
		"destination address":           {"100.64.0.1 22/tcp          ALLOW IN    Anywhere", false, "admin@100.64.0.1"},
		"whole interface":               {"Anywhere on tailscale0     ALLOW IN    Anywhere", true, "admin@" + testTSIP},
		"a whole other interface":       {"Anywhere on wg0            ALLOW IN    Anywhere", false, "<your-ssh-access>"},
	} {
		t.Run(name, func(t *testing.T) {
			fx := newFixture(t)
			if c.tailscale {
				fx.withTailscale()
			}
			fx.ufwActive(c.rule)
			sum, err := fx.inst.Run(context.Background(), fx.inputs())
			require.NoError(t, err)
			assert.Equal(t, tunnel+c.want, sum.SSHCommand)
		})
	}
}

func poolConf(fx *fixture, extra map[string]string) map[string]string {
	return confWith(fx.settings(), extra)
}

func TestRun_PoolFromSettings(t *testing.T) {
	fx := newFixture(t)
	fx.writeConf(poolConf(fx, map[string]string{
		"BASALITH_POOL_SIZE": "20", "BASALITH_PG_MAX_CONNECTIONS": "200", "BASALITH_POOL_MODE": "session",
		"BASALITH_POOL_RESERVE": "2", "BASALITH_POOL_CLIENTS": "300",
	}))
	_, err := fx.inst.Run(context.Background(), fx.inputs())
	require.NoError(t, err)

	require.Len(t, fx.poolerCfgs, 1)
	ini := string(fx.poolerCfgs[0].Ini())
	for _, l := range []string{"default_pool_size = 20", "reserve_pool_size = 2", "pool_mode = session", "max_client_conn = 300"} {
		assert.Contains(t, ini, l+"\n")
	}
	raw, err := os.ReadFile(filepath.Join(fx.root, pgsetup.ConfPath))
	require.NoError(t, err)
	assert.Contains(t, string(raw), "max_connections = 200\n")
	var detail string
	for _, e := range ofKind(fx.drain(), StepDone) {
		if strings.Contains(e.Detail, "mode ") {
			detail = e.Detail
		}
	}
	assert.Contains(t, detail, "mode session")
	// Values outside the default are kept in basalith.conf.
	assert.Equal(t, "20", fx.conf()["BASALITH_POOL_SIZE"])
}

func TestRun_PoolDefaultsWriteNoPoolKeys(t *testing.T) {
	fx := newFixture(t)
	_, err := fx.inst.Run(context.Background(), fx.inputs())
	require.NoError(t, err)
	for _, k := range config.PoolKeys() {
		assert.NotContains(t, fx.conf(), k)
	}
	ini := string(fx.poolerCfgs[0].Ini())
	assert.Contains(t, ini, "default_pool_size = 10\n")
	assert.Contains(t, ini, "pool_mode = transaction\n")
	raw, err := os.ReadFile(filepath.Join(fx.root, pgsetup.ConfPath))
	require.NoError(t, err)
	assert.Contains(t, string(raw), "max_connections = 100\n")
}

func TestRun_PoolOutOfBoundsStopsBeforeAnyFile(t *testing.T) {
	fx := newFixture(t)
	fx.writeConf(poolConf(fx, map[string]string{"BASALITH_POOL_SIZE": "600"}))
	_, err := fx.inst.Run(context.Background(), fx.inputs())
	var se *StepError
	require.ErrorAs(t, err, &se)
	assert.Contains(t, se.Cause, "BASALITH_POOL_SIZE is \"600\": it must be an integer between 1 and 500")
	assert.Equal(t, invalidConfFix, se.Fix)
	assert.Empty(t, fx.poolerCfgs, "PgBouncer is not touched")
	assert.NoFileExists(t, filepath.Join(fx.root, pgsetup.ConfPath))
	assert.NoFileExists(t, filepath.Join(fx.root, poolersetup.IniPath))
	for _, l := range fx.fake.Lines() {
		assert.False(t, strings.HasPrefix(l, "docker"), l)
	}
}

// A basalith.conf with an old French key: the key is not read any more (the
// default value applies) and nothing is converted.
func TestReconcile_IgnoresFrenchConfKeys(t *testing.T) {
	fx := reconcileFixture(t)
	conf := fx.conf()
	delete(conf, "BASALITH_POOL_SIZE")
	conf["BASALITH_POOL_TAILLE"] = "20"
	fx.writeConf(conf)

	_, err := fx.inst.Reconcile(context.Background())
	require.NoError(t, err)
	def := strconv.Itoa(config.DefaultSettings().Pool.PoolSize)
	assert.NotContains(t, fx.conf(), "BASALITH_POOL_SIZE", "default value, not written")
	require.NotEmpty(t, fx.poolerCfgs)
	assert.Contains(t, string(fx.poolerCfgs[0].Ini()), "default_pool_size = "+def+"\n")
	assert.NotContains(t, fx.log.String(), "converted to English")
}

// The detail of a step already done is a fixed value that the CLI and the
// TUI compare: it never follows the wording of other messages.
func TestDetailAlreadyDone(t *testing.T) {
	assert.Equal(t, "already done", DetailAlreadyDone)
}

func TestValidate_DomainOrIP(t *testing.T) {
	ok := func(domain, ip string) Inputs {
		return Inputs{Domain: domain, IP: ip, Email: "a@example.com"}
	}
	require.NoError(t, ok("db.example.com", "").Validate())
	require.NoError(t, ok("", "203.0.113.5").Validate())
	require.NoError(t, ok("", "2001:db8::10").Validate())
	require.NoError(t, ok("", "").Validate(), "no domain, no IP: prepare fills in the detected IP")

	assert.Equal(t, "2001:db8::10", normalize(ok("", "[2001:db8::10]")).Domain)
	assert.Equal(t, "2001:db8::10", normalize(ok("", "[2001:db8::10]")).IP)
	assert.Equal(t, "203.0.113.5", normalize(ok("", " 203.0.113.5 ")).Domain)
	assert.Empty(t, normalize(ok("db.example.com", "203.0.113.5")).IP, "a domain wins")
	require.NoError(t, ok("", " 203.0.113.5 ").Validate())

	// A private address (local network, VPN) is accepted; one that no other
	// machine can reach is refused.
	for _, ip := range []string{"10.0.0.4", "172.16.3.4", "192.168.64.3", "100.64.1.1", "fd00::1"} {
		require.NoError(t, ok("", ip).Validate(), ip)
	}
	for _, ip := range []string{"127.0.0.1", "::1", "fe80::1", "169.254.1.1", "0.0.0.0", "224.0.0.1", "255.255.255.255"} {
		err := ok("", ip).Validate()
		require.Error(t, err, ip)
		assert.Contains(t, err.Error(), "cannot be reached from another machine (loopback, link-local or multicast address). Give this server's IP address", ip)
	}
	err := ok("", "203.0.113.5:6432").Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid IP address")
}

func TestIPMode(t *testing.T) {
	on := modules.Defaults()
	off := modules.Defaults()
	off[modules.Certificate] = false
	assert.True(t, IPMode(config.Settings{PublicHost: "203.0.113.5", Modules: on}))
	assert.True(t, IPMode(config.Settings{PublicHost: "2001:db8::10", Modules: on}))
	assert.False(t, IPMode(config.Settings{PublicHost: "203.0.113.5", Modules: off}))
	assert.False(t, IPMode(config.Settings{PublicHost: "db.example.com", Modules: on}))
	assert.True(t, IsIPHost("[2001:db8::10]"))
	assert.False(t, IsIPHost("db.example.com"))
}

// TestRun_AutoRebootOffByDefault: a new install without a choice leaves
// automatic restarts off, and the key out of basalith.conf (an older binary
// refuses an unknown key).
func TestRun_AutoRebootOffByDefault(t *testing.T) {
	fx := newFixture(t)
	sum, err := fx.inst.Run(context.Background(), fx.inputs())
	require.NoError(t, err)
	assert.NotContains(t, fx.conf(), config.KeyUpdatesReboot)
	assert.False(t, fx.confSettings().UpdatesReboot)
	assert.Equal(t, AutoRebootOff, sum.AutoReboot)
}

// TestRun_AutoRebootChosen: --auto-reboot writes the key, and the summary says so.
func TestRun_AutoRebootChosen(t *testing.T) {
	fx := newFixture(t)
	in := fx.inputs()
	on := true
	in.AutoReboot = &on
	sum, err := fx.inst.Run(context.Background(), in)
	require.NoError(t, err)
	assert.Equal(t, "on", fx.conf()[config.KeyUpdatesReboot])
	assert.True(t, fx.confSettings().UpdatesReboot)
	assert.Equal(t, AutoRebootOn, sum.AutoReboot)
}

// TestPreview_AutoRebootKeptOnReinstall: re-installing over a file with the
// option on keeps it without a choice; --no-auto-reboot turns it off.
func TestPreview_AutoRebootKeptOnReinstall(t *testing.T) {
	fx := newFixture(t)
	s := fx.settings()
	s.UpdatesReboot = true
	fx.writeConf(confWith(s, nil))
	fx.markDone(1, 2, 3, 4, 5, 6, 7, 8, 9)

	p, err := fx.inst.Preview(fx.inputs())
	require.NoError(t, err)
	assert.True(t, p.Settings.UpdatesReboot, "no choice: the value of the file")

	in := fx.inputs()
	off := false
	in.AutoReboot = &off
	p, err = fx.inst.Preview(in)
	require.NoError(t, err)
	assert.False(t, p.Settings.UpdatesReboot)
	assert.Contains(t, p.Changes, SettingChange{config.KeyUpdatesReboot, "on", "off"})
}

func TestPreview_AutoRebootNewInstallOff(t *testing.T) {
	fx := newFixture(t)
	p, err := fx.inst.Preview(fx.inputs())
	require.NoError(t, err)
	assert.False(t, p.Settings.UpdatesReboot)
}
