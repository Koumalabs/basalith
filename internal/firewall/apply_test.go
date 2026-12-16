package firewall_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/firewall"
	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/system/systemtest"
)

var spec = firewall.Spec{SSHPorts: []int{22}, PoolerPort: 6432}

const (
	stopTimer = "systemctl stop basalith-firewall-revert.timer"
	reset     = "systemctl reset-failed basalith-firewall-revert.service basalith-firewall-revert.timer"
	arm       = "systemd-run --unit=basalith-firewall-revert --on-active=120 --timer-property=AccuracySec=1s /usr/sbin/nft delete table inet basalith"
	nftVer    = "nft --version"
	load      = "nft -f /etc/basalith/firewall.nft"
	del       = "nft delete table inet basalith"
)

// enableUnits: after a good probe, the units are written then enabled. The
// path unit starts now (it watches the sshd configuration); the nftables unit
// starts only if nftables.service is active, so that "systemctl start
// nftables" still pulls it (and reloads the table) when it is not.
var enableUnits = []string{
	"systemctl daemon-reload",
	"systemctl enable basalith-firewall.service",
	"systemctl enable --now basalith-firewall-ssh.path",
	"systemctl enable basalith-firewall-nftables.service",
	"systemctl is-active --quiet nftables.service",
	"systemctl start basalith-firewall-nftables.service",
}

func nftFake(t *testing.T) *systemtest.Fake {
	return systemtest.New(t).
		On("ufw status", system.Result{}, fmt.Errorf("could not run: %w", exec.ErrNotFound)).
		On("systemctl", system.Result{}, nil).
		On("systemd-run", system.Result{}, nil).
		On("nft", system.Result{}, nil)
}

// newRoot simulates a machine: /etc/systemd/system always exists.
func newRoot(t *testing.T) string {
	root := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, "etc/systemd/system"), 0o755))
	return root
}

func okProbe(context.Context) error   { return nil }
func failProbe(context.Context) error { return errors.New("refused") }

func TestApply_ArmsAndDisarmsRevert(t *testing.T) {
	root := newRoot(t)
	fk := nftFake(t)
	require.NoError(t, firewall.Apply(context.Background(), fk, system.Files{Root: root}, spec, okProbe))
	assert.Equal(t, append([]string{"ufw status", nftVer, stopTimer, reset, arm, load, stopTimer}, enableUnits...), fk.Lines())

	rules, err := os.ReadFile(filepath.Join(root, "etc/basalith/firewall.nft"))
	require.NoError(t, err)
	assert.Contains(t, string(rules), "policy drop")
	for name, want := range map[string][]byte{
		"basalith-firewall.service":          firewall.Unit(),
		"basalith-firewall-nftables.service": firewall.NftablesUnit(),
		"basalith-firewall-ssh.path":         firewall.SSHPathUnit(),
		"basalith-firewall-ssh.service":      firewall.SSHServiceUnit(),
	} {
		unit, err := os.ReadFile(filepath.Join(root, "etc/systemd/system", name))
		require.NoError(t, err, name)
		assert.Equal(t, string(want), string(unit), name)
	}
	st, err := os.Stat(filepath.Join(root, "etc/basalith/firewall.nft"))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o644), st.Mode().Perm())
}

func TestApply_Idempotent(t *testing.T) {
	root := newRoot(t)
	fk := nftFake(t)
	for range 2 {
		require.NoError(t, firewall.Apply(context.Background(), fk, system.Files{Root: root}, spec, okProbe))
	}
	n := 0
	for _, l := range fk.Lines() {
		if l == arm {
			n++
		}
	}
	assert.Equal(t, 2, n)
}

func TestApply_ProbeFailureRemovesRules(t *testing.T) {
	root := newRoot(t)
	fk := nftFake(t)
	err := firewall.Apply(context.Background(), fk, system.Files{Root: root}, spec, failProbe)
	var fe *firewall.Error
	require.ErrorAs(t, err, &fe)
	assert.Equal(t, "After the firewall was enabled, SSH no longer answered on port 22: the rules were removed.", fe.Cause)
	assert.Equal(t, "Check the SSH port (sudo ss -tlnp | grep sshd), then run sudo basalith install again.", fe.Fix)
	assert.Equal(t, []string{"ufw status", nftVer, stopTimer, reset, arm, load, del}, fk.Lines())
	_, statErr := os.Stat(filepath.Join(root, "etc/systemd/system/basalith-firewall.service"))
	assert.True(t, os.IsNotExist(statErr))
}

// A refused load leaves the files of the last good rules: boot and refresh
// load them without a probe, so they must never hold rejected rules.
func TestApply_FailureRestoresSavedFiles(t *testing.T) {
	root := newRoot(t)
	fk := nftFake(t)
	require.NoError(t, firewall.Apply(context.Background(), fk, system.Files{Root: root}, spec, okProbe))
	nftBefore, err := os.ReadFile(filepath.Join(root, "etc/basalith/firewall.nft"))
	require.NoError(t, err)
	jsonBefore, err := os.ReadFile(filepath.Join(root, "etc/basalith/firewall.json"))
	require.NoError(t, err)

	moved := firewall.Spec{SSHPorts: []int{2222}, PoolerPort: 6432}
	for name, run := range map[string]struct {
		fk    *systemtest.Fake
		probe func(context.Context) error
	}{
		"probe":  {nftFake(t), failProbe},
		"nft -f": {nftFake(t).On(load, system.Result{}, &system.ExitError{Code: 1}), okProbe},
		"arm":    {nftFake(t).On("systemd-run", system.Result{}, &system.ExitError{Code: 1}), okProbe},
		"disarm": {nftFake(t).On(stopTimer, system.Result{}, &system.ExitError{Code: 1}), okProbe},
	} {
		require.Error(t, firewall.Apply(context.Background(), run.fk, system.Files{Root: root}, moved, run.probe), name)
		b, _ := os.ReadFile(filepath.Join(root, "etc/basalith/firewall.nft"))
		assert.Equal(t, string(nftBefore), string(b), name)
		b, _ = os.ReadFile(filepath.Join(root, "etc/basalith/firewall.json"))
		assert.Equal(t, string(jsonBefore), string(b), name)
	}
}

// The saved rules cannot be put back: the error says so.
func TestApply_RestoreFailureIsReported(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores the permissions")
	}
	root := newRoot(t)
	require.NoError(t, firewall.Apply(context.Background(), nftFake(t), system.Files{Root: root}, spec, okProbe))
	dir := filepath.Join(root, "etc/basalith")
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	// The probe fails after the new files are written, and the folder
	// becomes read-only: they cannot be put back.
	probe := func(context.Context) error {
		require.NoError(t, os.Chmod(dir, 0o500))
		return errors.New("refused")
	}
	moved := firewall.Spec{SSHPorts: []int{2222}, PoolerPort: 6432}
	err := firewall.Apply(context.Background(), nftFake(t), system.Files{Root: root}, moved, probe)
	var fe *firewall.Error
	require.ErrorAs(t, err, &fe)
	assert.Contains(t, fe.Cause, "SSH no longer answered")
	assert.Contains(t, fe.Cause, "could not be put back")
}

// A failed first load leaves no file: boot has nothing to load.
func TestApply_FirstFailureLeavesNoFile(t *testing.T) {
	root := newRoot(t)
	require.Error(t, firewall.Apply(context.Background(), nftFake(t), system.Files{Root: root}, spec, failProbe))
	for _, p := range []string{"etc/basalith/firewall.nft", "etc/basalith/firewall.json"} {
		_, err := os.Stat(filepath.Join(root, p))
		assert.True(t, os.IsNotExist(err), p)
	}
}

// The probe failure names the port that was probed, not the first saved one.
func TestApply_ProbeFailureNamesProbePort(t *testing.T) {
	s := firewall.Spec{SSHPorts: []int{22, 2222}, ProbePort: 2222, PoolerPort: 6432}
	err := firewall.Apply(context.Background(), nftFake(t), system.Files{Root: newRoot(t)}, s, failProbe)
	var fe *firewall.Error
	require.ErrorAs(t, err, &fe)
	assert.Contains(t, fe.Cause, "on port 2222")
}

func TestApply_ProbeFailureAndDeleteFailure(t *testing.T) {
	fk := nftFake(t).On(del, system.Result{}, errors.New("boom"))
	err := firewall.Apply(context.Background(), fk, system.Files{Root: t.TempDir()}, spec, failProbe)
	var fe *firewall.Error
	require.ErrorAs(t, err, &fe)
	assert.Contains(t, fe.Cause, "the automatic removal failed: it will happen in 2 minutes.")
}

func TestApply_DisarmFailureRemovesRules(t *testing.T) {
	root := newRoot(t)
	fk := nftFake(t)
	// The first "stop" (cleanup) succeeds; the second one must fail.
	// A rule cannot count: we make every "stop" fail after
	// the arming by telling them apart by order, through a wrapping Runner.
	run := &failAfterArm{Fake: fk}
	err := firewall.Apply(context.Background(), run, system.Files{Root: root}, spec, okProbe)
	require.Error(t, err)
	lines := fk.Lines()
	assert.Equal(t, del, lines[len(lines)-1])
	_, statErr := os.Stat(filepath.Join(root, "etc/systemd/system/basalith-firewall.service"))
	assert.True(t, os.IsNotExist(statErr))
}

type failAfterArm struct {
	*systemtest.Fake
	armed bool
}

func (f *failAfterArm) Run(ctx context.Context, c system.Cmd) (system.Result, error) {
	res, err := f.Fake.Run(ctx, c)
	if c.Name == "systemd-run" {
		f.armed = true
	}
	if f.armed && c.Name == "systemctl" && len(c.Args) > 0 && c.Args[0] == "stop" {
		return res, &system.ExitError{Code: 1}
	}
	return res, err
}

func TestApply_RefusesInvalidSpecBeforeAnyCommand(t *testing.T) {
	fk := systemtest.New(t)
	err := firewall.Apply(context.Background(), fk, system.Files{Root: t.TempDir()}, firewall.Spec{PoolerPort: 6432}, okProbe)
	require.Error(t, err)
	assert.Empty(t, fk.Lines())
}

func TestApply_UFWMode(t *testing.T) {
	u := newUFW(t, nil, nil)
	root := t.TempDir()
	require.NoError(t, firewall.Apply(context.Background(), u, system.Files{Root: root}, spec, okProbe))
	assert.Equal(t, []string{"ufw status", "ufw status numbered",
		"ufw allow 80/tcp comment basalith", "ufw allow 6432/tcp comment basalith",
		"ufw status numbered", del}, u.Lines())
	_, err := os.Stat(filepath.Join(root, "etc"))
	assert.True(t, os.IsNotExist(err), "no file in ufw mode")
}

func TestMode(t *testing.T) {
	ctx := context.Background()
	m, err := firewall.Mode(ctx, systemtest.New(t).On("ufw status", system.Result{Stdout: []byte("Status: inactive\n")}, nil))
	require.NoError(t, err)
	assert.Equal(t, "nftables", m)

	m, err = firewall.Mode(ctx, systemtest.New(t).On("ufw status", system.Result{Stdout: []byte("status: active\n")}, nil))
	require.NoError(t, err)
	assert.Equal(t, "nftables", m, "case sensitive")

	m, err = firewall.Mode(ctx, systemtest.New(t).On("ufw status", system.Result{}, fmt.Errorf("could not run \"ufw status\": %w", exec.ErrNotFound)))
	require.NoError(t, err)
	assert.Equal(t, "nftables", m)

	_, err = firewall.Mode(ctx, systemtest.New(t).On("ufw status", system.Result{}, &system.ExitError{Code: 1, Stderr: "ERROR: you need to be root"}))
	require.Error(t, err)
}

func TestDefaultProbe(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer l.Close()
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	assert.NoError(t, firewall.DefaultProbe(l.Addr().(*net.TCPAddr).Port)(context.Background()))
	// Port 1 (tcpmux): closed on any test machine.
	assert.Error(t, firewall.DefaultProbe(1)(context.Background()))
}

func TestMode_ForcesCLocale(t *testing.T) {
	fk := systemtest.New(t).On("ufw status", system.Result{Stdout: []byte("Status: active\n")}, nil)
	_, err := firewall.Mode(context.Background(), fk)
	require.NoError(t, err)
	env := fk.Calls()[0].Cmd.Env
	assert.Contains(t, env, "LC_ALL=C")
	assert.Contains(t, env, "LANG=C")
	assert.Contains(t, env, "LANGUAGE=C")
}

func TestApply_NftLoadFailure(t *testing.T) {
	fk := nftFake(t).On(load, system.Result{}, &system.ExitError{Code: 1})
	err := firewall.Apply(context.Background(), fk, system.Files{Root: newRoot(t)}, spec, okProbe)
	var fe *firewall.Error
	require.ErrorAs(t, err, &fe)
	assert.NotEmpty(t, fe.Fix)
	assert.Equal(t, []string{"ufw status", nftVer, stopTimer, reset, arm, load, stopTimer}, fk.Lines())
}

func TestApply_ArmFailureRemovesLeftoverTable(t *testing.T) {
	fk := nftFake(t).On("systemd-run", system.Result{}, &system.ExitError{Code: 1})
	err := firewall.Apply(context.Background(), fk, system.Files{Root: newRoot(t)}, spec, okProbe)
	var fe *firewall.Error
	require.ErrorAs(t, err, &fe)
	assert.NotEmpty(t, fe.Fix)
	assert.Equal(t, []string{"ufw status", nftVer, stopTimer, reset, arm, del}, fk.Lines())
}

func TestApply_DisarmAndDeleteBothFail(t *testing.T) {
	fk := nftFake(t).On(del, system.Result{}, errors.New("boom"))
	err := firewall.Apply(context.Background(), &failAfterArm{Fake: fk}, system.Files{Root: newRoot(t)}, spec, okProbe)
	var fe *firewall.Error
	require.ErrorAs(t, err, &fe)
	assert.Contains(t, fe.Cause, "in 2 minutes")
	assert.NotEmpty(t, fe.Fix)
}

const (
	aptInstall = "apt-get -o DPkg::Lock::Timeout=120 install -y --no-install-recommends nftables"
	aptUpdate  = "apt-get -o DPkg::Lock::Timeout=120 update"
)

func noNft(t *testing.T) *systemtest.Fake {
	return nftFake(t).On(nftVer, system.Result{}, fmt.Errorf("could not run: %w", exec.ErrNotFound))
}

func TestApply_InstallsNftWhenMissing(t *testing.T) {
	fk := noNft(t).On(aptInstall, system.Result{}, nil)
	require.NoError(t, firewall.Apply(context.Background(), fk, system.Files{Root: newRoot(t)}, spec, okProbe))
	lines := fk.Lines()
	assert.Equal(t, []string{"ufw status", nftVer, aptInstall, stopTimer}, lines[:4])
	assert.Contains(t, fk.Calls()[2].Cmd.Env, "DEBIAN_FRONTEND=noninteractive")
}

func TestApply_InstallRetriesAfterUpdate(t *testing.T) {
	// The most recent rule wins: we count the installs.
	fk := noNft(t).On(aptUpdate, system.Result{}, nil)
	run := &failFirstInstall{Fake: fk.On(aptInstall, system.Result{}, nil)}
	require.NoError(t, firewall.Apply(context.Background(), run, system.Files{Root: newRoot(t)}, spec, okProbe))
	assert.Equal(t, []string{"ufw status", nftVer, aptInstall, aptUpdate, aptInstall, stopTimer}, fk.Lines()[:6])
}

type failFirstInstall struct {
	*systemtest.Fake
	n int
}

func (f *failFirstInstall) Run(ctx context.Context, c system.Cmd) (system.Result, error) {
	res, err := f.Fake.Run(ctx, c)
	if c.Name == "apt-get" && c.Args[len(c.Args)-2] != "update" && len(c.Args) > 3 && c.Args[2] == "install" {
		f.n++
		if f.n == 1 {
			return res, &system.ExitError{Code: 100, Stderr: "E: Failed to fetch"}
		}
	}
	return res, err
}

func TestApply_InstallFailsTwice(t *testing.T) {
	cases := map[string]struct{ stderr, fixPart string }{
		"lock":  {"E: Could not get lock /var/lib/dpkg/lock-frontend", "Wait a few minutes"},
		"other": {"E: Unable to locate package SECRET-LEAK", "sudo apt-get update && sudo apt-get install nftables"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			fk := noNft(t).On(aptUpdate, system.Result{}, nil).
				On(aptInstall, system.Result{}, &system.ExitError{Code: 100, Stderr: c.stderr})
			err := firewall.Apply(context.Background(), fk, system.Files{Root: newRoot(t)}, spec, okProbe)
			var fe *firewall.Error
			require.ErrorAs(t, err, &fe)
			assert.Contains(t, fe.Fix, c.fixPart)
			assert.NotContains(t, fe.Cause+fe.Fix, "SECRET-LEAK")
			assert.Equal(t, []string{"ufw status", nftVer, aptInstall, aptUpdate, aptInstall}, fk.Lines())
		})
	}
}

func TestApply_ErrorsCarryFixes(t *testing.T) {
	ctx := context.Background()
	asErr := func(t *testing.T, err error) *firewall.Error {
		var fe *firewall.Error
		require.ErrorAs(t, err, &fe)
		assert.NotEmpty(t, fe.Fix)
		return fe
	}
	t.Run("ufw status", func(t *testing.T) {
		fk := systemtest.New(t).On("ufw status", system.Result{}, &system.ExitError{Code: 1})
		asErr(t, firewall.Apply(ctx, fk, system.Files{Root: newRoot(t)}, spec, okProbe))
	})
	t.Run("ufw allow", func(t *testing.T) {
		fk := systemtest.New(t).On("ufw status", system.Result{Stdout: []byte("Status: active")}, nil).
			On("ufw allow", system.Result{}, &system.ExitError{Code: 1})
		fe := asErr(t, firewall.Apply(ctx, fk, system.Files{Root: newRoot(t)}, spec, okProbe))
		assert.Contains(t, fe.Fix, "sudo ufw allow 80/tcp comment basalith")
	})
	t.Run("nft version", func(t *testing.T) {
		fk := nftFake(t).On(nftVer, system.Result{}, &system.ExitError{Code: 1})
		asErr(t, firewall.Apply(ctx, fk, system.Files{Root: newRoot(t)}, spec, okProbe))
	})
	t.Run("write nft", func(t *testing.T) {
		// Root without write permission: MkdirAll fails.
		root := t.TempDir()
		require.NoError(t, os.Chmod(root, 0o500))
		t.Cleanup(func() { _ = os.Chmod(root, 0o700) })
		if os.Geteuid() == 0 {
			t.Skip("root ignores the permissions")
		}
		asErr(t, firewall.Apply(ctx, nftFake(t), system.Files{Root: root}, spec, okProbe))
	})
	t.Run("unit write", func(t *testing.T) {
		root := t.TempDir() // no etc/systemd/system
		fe := asErr(t, firewall.Apply(ctx, nftFake(t), system.Files{Root: root}, spec, okProbe))
		assert.Contains(t, fe.Cause, "will not be reloaded at reboot")
	})
	t.Run("daemon-reload", func(t *testing.T) {
		fk := nftFake(t).On("systemctl daemon-reload", system.Result{}, &system.ExitError{Code: 1})
		fe := asErr(t, firewall.Apply(ctx, fk, system.Files{Root: newRoot(t)}, spec, okProbe))
		assert.Equal(t, "The firewall is active, but will not be reloaded at reboot: reloading systemd failed.", fe.Cause)
		assert.Equal(t, "Run \"sudo systemctl daemon-reload\", then run sudo basalith install again.", fe.Fix)
	})
	t.Run("enable path", func(t *testing.T) {
		fk := nftFake(t).On("systemctl enable --now basalith-firewall-ssh.path", system.Result{}, &system.ExitError{Code: 1})
		fe := asErr(t, firewall.Apply(ctx, fk, system.Files{Root: newRoot(t)}, spec, okProbe))
		assert.Equal(t, "The firewall is active, but a new SSH port will not be added to it automatically: enabling basalith-firewall-ssh.path failed.", fe.Cause)
		assert.Equal(t, "Run \"sudo systemctl enable --now basalith-firewall-ssh.path\", then run sudo basalith install again.", fe.Fix)
	})
	t.Run("enable nftables unit", func(t *testing.T) {
		fk := nftFake(t).On("systemctl enable basalith-firewall-nftables.service", system.Result{}, &system.ExitError{Code: 1})
		fe := asErr(t, firewall.Apply(ctx, fk, system.Files{Root: newRoot(t)}, spec, okProbe))
		assert.Equal(t, "The firewall is active, but a restart of nftables would remove it: enabling basalith-firewall-nftables.service failed.", fe.Cause)
		assert.Equal(t, "Run \"sudo systemctl enable basalith-firewall-nftables.service\", then run sudo basalith install again.", fe.Fix)
	})
	t.Run("start nftables unit", func(t *testing.T) {
		fk := nftFake(t).On("systemctl start basalith-firewall-nftables.service", system.Result{}, &system.ExitError{Code: 1})
		fe := asErr(t, firewall.Apply(ctx, fk, system.Files{Root: newRoot(t)}, spec, okProbe))
		assert.Equal(t, "The firewall is active, but a reload of nftables would remove it: starting basalith-firewall-nftables.service failed.", fe.Cause)
		assert.Equal(t, "Look at \"sudo journalctl -u basalith-firewall-nftables.service -n 50\", then run sudo basalith install again.", fe.Fix)
	})
	t.Run("enable", func(t *testing.T) {
		fk := nftFake(t).On("systemctl enable", system.Result{}, &system.ExitError{Code: 1})
		fe := asErr(t, firewall.Apply(ctx, fk, system.Files{Root: newRoot(t)}, spec, okProbe))
		assert.Equal(t, "The firewall is active, but will not be reloaded at reboot: enabling basalith-firewall.service failed.", fe.Cause)
		assert.Equal(t, "Run \"sudo systemctl enable basalith-firewall.service\", then run sudo basalith install again.", fe.Fix)
	})
}

// nftables.service inactive (disabled on the host): the nftables unit is
// enabled but not started. Started now, it would stay active, and a later
// "systemctl start nftables" (which flushes the ruleset) would not run it
// again.
func TestApply_NftablesInactive(t *testing.T) {
	fk := nftFake(t).On("systemctl is-active --quiet nftables.service", system.Result{}, &system.ExitError{Code: 3})
	require.NoError(t, firewall.Apply(context.Background(), fk, system.Files{Root: newRoot(t)}, spec, okProbe))
	lines := fk.Lines()
	assert.Contains(t, lines, "systemctl enable basalith-firewall-nftables.service")
	assert.NotContains(t, lines, "systemctl start basalith-firewall-nftables.service")
}

func TestApply_ArmFailureCauseSaysUnfiltered(t *testing.T) {
	fk := nftFake(t).On("systemd-run", system.Result{}, &system.ExitError{Code: 1})
	err := firewall.Apply(context.Background(), fk, system.Files{Root: newRoot(t)}, spec, okProbe)
	var fe *firewall.Error
	require.ErrorAs(t, err, &fe)
	assert.Contains(t, fe.Cause, "removed")
	assert.Contains(t, fe.Cause, "is not filtered")
}

func TestApply_WritesSpecJSON(t *testing.T) {
	root := newRoot(t)
	require.NoError(t, firewall.Apply(context.Background(), nftFake(t), system.Files{Root: root},
		firewall.Spec{SSHPorts: []int{22}, PoolerPort: 6432, Tailscale: true}, okProbe))
	data, err := os.ReadFile(filepath.Join(root, "etc/basalith/firewall.json"))
	require.NoError(t, err)
	var got firewall.Spec
	require.NoError(t, json.Unmarshal(data, &got))
	assert.Equal(t, firewall.Spec{SSHPorts: []int{22}, PoolerPort: 6432, Tailscale: true}, got)
}

func bootRoot(t *testing.T, specJSON string) string {
	root := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, "etc/basalith"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(root, "etc/basalith/firewall.nft"), []byte("old\n"), 0o644))
	if specJSON != "" {
		require.NoError(t, os.WriteFile(filepath.Join(root, "etc/basalith/firewall.json"), []byte(specJSON), 0o644))
	}
	return root
}

const storedSpec = `{"ssh_ports":[22],"pooler_port":6432,"tailscale":false}`

func TestBoot_UnionOfPorts(t *testing.T) {
	root := bootRoot(t, storedSpec)
	fk := systemtest.New(t).On("nft", system.Result{}, nil)
	err := firewall.Boot(context.Background(), fk, system.Files{Root: root},
		func(context.Context) ([]int, error) { return []int{2222, 22}, nil })
	require.NoError(t, err)
	assert.Equal(t, []string{load}, fk.Lines())
	b, _ := os.ReadFile(filepath.Join(root, "etc/basalith/firewall.nft"))
	assert.Contains(t, string(b), "tcp dport { 22, 2222 } accept")
}

func TestBoot_OldSpecKeepsHTTP(t *testing.T) {
	// firewall.json from a previous version: neither extra_ports nor close_http.
	root := bootRoot(t, storedSpec)
	fk := systemtest.New(t).On("nft", system.Result{}, nil)
	require.NoError(t, firewall.Boot(context.Background(), fk, system.Files{Root: root}, nil))
	b, _ := os.ReadFile(filepath.Join(root, "etc/basalith/firewall.nft"))
	assert.Contains(t, string(b), "tcp dport { 80, 6432 } accept")

	root = bootRoot(t, `{"ssh_ports":[22],"pooler_port":6432,"extra_ports":[3000],"close_http":true}`)
	require.NoError(t, firewall.Boot(context.Background(), fk, system.Files{Root: root}, nil))
	b, _ = os.ReadFile(filepath.Join(root, "etc/basalith/firewall.nft"))
	assert.Contains(t, string(b), "tcp dport { 3000, 6432 } accept")
}

func TestBoot_DiscoverErrorKeepsStoredPorts(t *testing.T) {
	root := bootRoot(t, `{"ssh_ports":[2200],"pooler_port":6432}`)
	fk := systemtest.New(t).On("nft", system.Result{}, nil)
	err := firewall.Boot(context.Background(), fk, system.Files{Root: root},
		func(context.Context) ([]int, error) { return nil, errors.New("ss absent") })
	require.NoError(t, err)
	b, _ := os.ReadFile(filepath.Join(root, "etc/basalith/firewall.nft"))
	assert.Contains(t, string(b), "tcp dport { 2200 } accept")
}

func TestBoot_MissingJSONLoadsExistingFile(t *testing.T) {
	root := bootRoot(t, "")
	fk := systemtest.New(t).On("nft", system.Result{}, nil)
	called := false
	err := firewall.Boot(context.Background(), fk, system.Files{Root: root},
		func(context.Context) ([]int, error) { called = true; return []int{22}, nil })
	require.NoError(t, err)
	assert.False(t, called)
	assert.Equal(t, []string{load}, fk.Lines())
	b, _ := os.ReadFile(filepath.Join(root, "etc/basalith/firewall.nft"))
	assert.Equal(t, "old\n", string(b))
}

func TestBoot_WriteFailureLoadsOldFile(t *testing.T) {
	root := bootRoot(t, storedSpec)
	// A folder in place of the target file makes the rename fail.
	nft := filepath.Join(root, "etc/basalith/firewall.nft")
	require.NoError(t, os.Remove(nft))
	require.NoError(t, os.Mkdir(nft, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(nft, "x"), nil, 0o644))
	fk := systemtest.New(t).On("nft", system.Result{}, nil)
	err := firewall.Boot(context.Background(), fk, system.Files{Root: root}, nil)
	require.Error(t, err)
	assert.Equal(t, []string{load}, fk.Lines(), "the old file is loaded despite the write failure")
}

func TestBoot_DiscoverIsBounded(t *testing.T) {
	root := bootRoot(t, `{"ssh_ports":[2200],"pooler_port":6432}`)
	fk := systemtest.New(t).On("nft", system.Result{}, nil)
	firewall.SetDiscoverTimeout(t, 50*time.Millisecond)
	err := firewall.Boot(context.Background(), fk, system.Files{Root: root},
		func(ctx context.Context) ([]int, error) { <-ctx.Done(); return nil, ctx.Err() })
	require.NoError(t, err)
	b, _ := os.ReadFile(filepath.Join(root, "etc/basalith/firewall.nft"))
	assert.Contains(t, string(b), "tcp dport { 2200 } accept")
	assert.Equal(t, []string{load}, fk.Lines())
}

func TestFirewallRemove_Idempotent(t *testing.T) {
	root := newRoot(t)
	ctx := context.Background()
	fk := nftFake(t)
	require.NoError(t, firewall.Apply(ctx, fk, system.Files{Root: root}, spec, okProbe))

	// First time: the table exists.
	fk = nftFake(t)
	got, err := firewall.Remove(ctx, fk, system.Files{Root: root}, []int{22})
	require.NoError(t, err)
	assert.Equal(t, "nftables", got.Mode)
	assert.Equal(t, []string{"ufw status", stopTimer, del}, fk.Lines())
	for _, p := range []string{"etc/basalith/firewall.nft", "etc/basalith/firewall.json"} {
		_, err := os.Stat(filepath.Join(root, p))
		assert.True(t, os.IsNotExist(err), p)
	}

	// Second time: table and files missing, no error.
	fk = systemtest.New(t).
		On("ufw status", system.Result{}, fmt.Errorf("not found: %w", exec.ErrNotFound)).
		On("systemctl", system.Result{}, nil).
		On("nft", system.Result{}, &system.ExitError{Code: 1, Stderr: "Error: Could not process rule: No such file or directory"})
	_, err = firewall.Remove(ctx, fk, system.Files{Root: root}, []int{22})
	require.NoError(t, err)

	// nft missing from the machine: nothing to remove either.
	fk = systemtest.New(t).
		On("ufw status", system.Result{}, fmt.Errorf("not found: %w", exec.ErrNotFound)).
		On("systemctl", system.Result{}, nil).
		On("nft", system.Result{}, fmt.Errorf("not found: %w", exec.ErrNotFound))
	_, err = firewall.Remove(ctx, fk, system.Files{Root: root}, []int{22})
	require.NoError(t, err)

	// Another nft error is passed up.
	fk = systemtest.New(t).
		On("ufw status", system.Result{}, fmt.Errorf("not found: %w", exec.ErrNotFound)).
		On("systemctl", system.Result{}, nil).
		On("nft", system.Result{}, &system.ExitError{Code: 1, Stderr: "Operation not permitted"})
	_, err = firewall.Remove(ctx, fk, system.Files{Root: root}, []int{22})
	assert.Error(t, err)
}

// ufwSim simulates UFW with its real numbering: all the IPv4 rules,
// then all the IPv6 rules. "ufw allow" adds the IPv4 rule at the end of the
// IPv4 block (which shifts every "(v6)" number) and the IPv6 rule at the end.
type ufwSim struct {
	t      *testing.T
	mu     sync.Mutex
	v4, v6 []string
	lines  []string
	envs   map[string][]string
	fail   map[string]error
	// policy: inbound policy written by "ufw status verbose"
	// ("deny"...); empty: the Default line is missing.
	policy string
}

func newUFW(t *testing.T, v4, v6 []string) *ufwSim {
	return &ufwSim{t: t, v4: v4, v6: v6, envs: map[string][]string{}, fail: map[string]error{}}
}

func basalith4(port string) string {
	return fmt.Sprintf("%-26s ALLOW IN    %-26s # basalith", port, "Anywhere")
}

func basalith6(port string) string {
	return fmt.Sprintf("%-26s ALLOW IN    %-26s # basalith", port+" (v6)", "Anywhere (v6)")
}

func (u *ufwSim) render() string {
	out := "Status: active\n\n     To                         Action      From\n     --                         ------      ----\n"
	for i, r := range append(append([]string{}, u.v4...), u.v6...) {
		out += fmt.Sprintf("[%2d] %s\n", i+1, r)
	}
	return out + "\n"
}

// rules returns all the rules, numbers removed, to compare the final state.
func (u *ufwSim) rules() []string {
	u.mu.Lock()
	defer u.mu.Unlock()
	var out []string
	for _, r := range append(append([]string{}, u.v4...), u.v6...) {
		out = append(out, strings.Join(strings.Fields(r), " "))
	}
	return out
}

func (u *ufwSim) Lines() []string {
	u.mu.Lock()
	defer u.mu.Unlock()
	return append([]string(nil), u.lines...)
}

func (u *ufwSim) Run(_ context.Context, c system.Cmd) (system.Result, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	line := strings.Join(append([]string{c.Name}, c.Args...), " ")
	u.lines = append(u.lines, line)
	u.envs[line] = c.Env
	if err, ok := u.fail[line]; ok {
		return system.Result{}, err
	}
	switch {
	case line == "ufw status":
		return system.Result{Stdout: []byte("Status: active\n")}, nil
	case line == "ufw status numbered":
		return system.Result{Stdout: []byte(u.render())}, nil
	case line == "ufw status verbose":
		out := "Status: active\nLogging: on (low)\n"
		if u.policy != "" {
			out += "Default: " + u.policy + " (incoming), allow (outgoing), disabled (routed)\n"
		}
		return system.Result{Stdout: []byte(out + "New profiles: skip\n")}, nil
	case strings.HasPrefix(line, "ufw allow proto tcp from "), strings.HasPrefix(line, "ufw allow proto udp from "):
		// "ufw allow proto tcp from 0.0.0.0/0 to any port N comment basalith":
		// a single family, displayed as an "N/tcp ... Anywhere" rule.
		require.Len(u.t, c.Args, 11, line)
		require.Equal(u.t, []string{"to", "any", "port"}, c.Args[5:8], line)
		require.Equal(u.t, []string{"comment", "basalith"}, c.Args[9:], line)
		rule := c.Args[8] + "/" + c.Args[2]
		switch c.Args[4] {
		case "0.0.0.0/0":
			if r := basalith4(rule); !slices.Contains(u.v4, r) {
				u.v4 = append(u.v4, r)
			}
		case "::/0":
			if r := basalith6(rule); !slices.Contains(u.v6, r) {
				u.v6 = append(u.v6, r)
			}
		default:
			u.t.Errorf("unexpected source: %s", line)
		}
		return system.Result{}, nil
	case strings.HasPrefix(line, "ufw allow "):
		require.Len(u.t, c.Args, 4, line)
		require.Equal(u.t, []string{"comment", "basalith"}, c.Args[2:], line)
		if r := basalith4(c.Args[1]); !slices.Contains(u.v4, r) {
			u.v4 = append(u.v4, r)
		}
		if r := basalith6(c.Args[1]); !slices.Contains(u.v6, r) {
			u.v6 = append(u.v6, r)
		}
		return system.Result{}, nil
	case strings.HasPrefix(line, "ufw --force delete "):
		n, err := strconv.Atoi(c.Args[2])
		require.NoError(u.t, err)
		switch {
		case n >= 1 && n <= len(u.v4):
			u.v4 = slices.Delete(u.v4, n-1, n)
		case n > len(u.v4) && n <= len(u.v4)+len(u.v6):
			k := n - len(u.v4)
			u.v6 = slices.Delete(u.v6, k-1, k)
		default:
			return system.Result{}, &system.ExitError{Code: 1, Stderr: "ERROR: Could not find rule"}
		}
		return system.Result{}, nil
	case c.Name == "systemctl":
		return system.Result{}, nil
	case c.Name == "nft":
		return system.Result{}, &system.ExitError{Code: 1, Stderr: "Error: No such file or directory"}
	}
	u.t.Errorf("unexpected command: %s", line)
	return system.Result{}, errors.New("unexpected command")
}

func ufwCalls(lines []string) []string {
	var out []string
	for _, l := range lines {
		if strings.HasPrefix(l, "ufw allow") || strings.HasPrefix(l, "ufw --force delete") {
			out = append(out, l)
		}
	}
	return out
}

func flat(rules ...string) []string {
	var out []string
	for _, r := range rules {
		out = append(out, strings.Join(strings.Fields(r), " "))
	}
	return out
}

const (
	user22   = "22/tcp                     ALLOW IN    Anywhere"
	user22v6 = "22/tcp (v6)                ALLOW IN    Anywhere (v6)"
	user80   = "80/tcp                     ALLOW IN    Anywhere"
	user80v6 = "80/tcp (v6)                ALLOW IN    Anywhere (v6)"
)

func TestApplyUFW_AddsCommented(t *testing.T) {
	u := newUFW(t, []string{user22, basalith4("80/tcp")}, []string{user22v6, basalith6("80/tcp")})
	require.NoError(t, firewall.Apply(context.Background(), u, system.Files{Root: t.TempDir()}, spec, okProbe))
	assert.Equal(t, []string{"ufw allow 6432/tcp comment basalith"}, ufwCalls(u.Lines()))
	assert.Contains(t, u.envs["ufw status numbered"], "LC_ALL=C")
}

func TestApplyUFW_ExtraPortsAndNoHTTP(t *testing.T) {
	u := newUFW(t, []string{user22}, []string{user22v6})
	s := firewall.Spec{SSHPorts: []int{22}, PoolerPort: 6432, ExtraPorts: []int{8443, 22, 3000}, CloseHTTP: true}
	require.NoError(t, firewall.Apply(context.Background(), u, system.Files{Root: t.TempDir()}, s, okProbe))
	// Never a Basalith rule on an SSH port: that one stays the user's.
	assert.Equal(t, []string{
		"ufw allow 3000/tcp comment basalith",
		"ufw allow 6432/tcp comment basalith",
		"ufw allow 8443/tcp comment basalith",
	}, ufwCalls(u.Lines()))
}

func TestApplyUFW_KeepsUserIdenticalRule(t *testing.T) {
	u := newUFW(t, []string{user80, basalith4("6432/tcp")}, []string{user80v6, basalith6("6432/tcp")})
	rep, err := firewall.ApplyReport(context.Background(), u, system.Files{Root: t.TempDir()}, spec, okProbe)
	require.NoError(t, err)
	assert.Empty(t, ufwCalls(u.Lines()))
	assert.Equal(t, "ufw", rep.Mode)
	assert.Empty(t, rep.UserRules, "a rule open to all calls for no remark")
}

func TestApplyUFW_KeepsRestrictedUserRule(t *testing.T) {
	// The pooler, 80 and a port of the list limited by the user: Basalith
	// does not add its rule open to all, and says so.
	u := newUFW(t, []string{
		"6432/tcp                   ALLOW IN    203.0.113.4",
		"80/tcp on eth0             ALLOW IN    Anywhere",
		"3000                       ALLOW IN    10.0.0.0/8",
	}, []string{
		"6432/tcp (v6)              ALLOW IN    2001:db8::4",
		"80/tcp (v6) on eth0        ALLOW IN    Anywhere (v6)",
		"3000 (v6)                  ALLOW IN    fd00::/8",
	})
	s := firewall.Spec{SSHPorts: []int{22}, PoolerPort: 6432, ExtraPorts: []int{3000}}
	rep, err := firewall.ApplyReport(context.Background(), u, system.Files{Root: t.TempDir()}, s, okProbe)
	require.NoError(t, err)
	assert.Empty(t, ufwCalls(u.Lines()))
	assert.Equal(t, []firewall.UserRule{
		{Port: 80, From: "Anywhere", Iface: "eth0"},
		{Port: 3000, From: "10.0.0.0/8"},
		{Port: 6432, From: "203.0.113.4"},
	}, rep.UserRules)
	assert.Equal(t, "6432: your UFW rule is kept (from 203.0.113.4)", rep.UserRules[2].String())
	assert.Equal(t, "80: your UFW rule is kept (on eth0)", rep.UserRules[0].String())
}

func TestApplyUFW_ReaddsMissingHalf(t *testing.T) {
	// The IPv6 half of the Basalith rule was removed by hand: "ufw
	// allow" adds it back (the IPv4 half, already there, is skipped by ufw).
	u := newUFW(t, []string{user22, basalith4("80/tcp"), basalith4("6432/tcp")},
		[]string{user22v6, basalith6("80/tcp")})
	require.NoError(t, firewall.Apply(context.Background(), u, system.Files{Root: t.TempDir()}, spec, okProbe))
	assert.Equal(t, []string{"ufw allow 6432/tcp comment basalith"}, ufwCalls(u.Lines()))
	assert.Contains(t, u.rules(), flat(basalith6("6432/tcp"))[0])
	assert.Len(t, u.rules(), 6)
}

func TestApplyUFW_RemovesStaleBasalithRule(t *testing.T) {
	u := newUFW(t,
		[]string{user22, basalith4("6432/tcp"), basalith4("80/tcp"), "5000/tcp                   ALLOW IN    Anywhere                   # mine"},
		[]string{user22v6, basalith6("6432/tcp"), basalith6("80/tcp")})
	s := firewall.Spec{SSHPorts: []int{22}, PoolerPort: 7000}
	require.NoError(t, firewall.Apply(context.Background(), u, system.Files{Root: t.TempDir()}, s, okProbe))
	calls := ufwCalls(u.Lines())
	require.NotEmpty(t, calls)
	assert.Equal(t, "ufw allow 7000/tcp comment basalith", calls[0], "the new port is opened before the old one is closed")
	// After the addition, the rule "6432 (v6)" is number 7 (and no longer 6, which became
	// "22 (v6)"); then the IPv4 6432 is number 2.
	assert.Equal(t, []string{"ufw --force delete 7", "ufw --force delete 2"}, calls[1:])
	assert.Equal(t, flat(user22, basalith4("80/tcp"), "5000/tcp ALLOW IN Anywhere # mine", basalith4("7000/tcp"),
		user22v6, basalith6("80/tcp"), basalith6("7000/tcp")), u.rules())
}

func TestApplyUFW_ShiftNeverDeletesUserSSHv6(t *testing.T) {
	// With a single read, "delete 4" (the 6432 v6 read before the addition)
	// would have targeted "22/tcp (v6)" once 7000 was added.
	u := newUFW(t, []string{user22, basalith4("6432/tcp")}, []string{user22v6, basalith6("6432/tcp")})
	s := firewall.Spec{SSHPorts: []int{22}, PoolerPort: 7000, CloseHTTP: true}
	require.NoError(t, firewall.Apply(context.Background(), u, system.Files{Root: t.TempDir()}, s, okProbe))
	assert.NotContains(t, u.Lines(), "ufw --force delete 4")
	assert.Equal(t, flat(user22, basalith4("7000/tcp"), user22v6, basalith6("7000/tcp")), u.rules())
}

func TestApplyUFW_NeverDeletesSSHPort(t *testing.T) {
	// sshd was moved to an old port of the list: its rule stays.
	u := newUFW(t, []string{basalith4("6432/tcp"), basalith4("80/tcp"), basalith4("2222/tcp")},
		[]string{basalith6("6432/tcp"), basalith6("80/tcp"), basalith6("2222/tcp")})
	s := firewall.Spec{SSHPorts: []int{2222}, PoolerPort: 6432}
	require.NoError(t, firewall.Apply(context.Background(), u, system.Files{Root: t.TempDir()}, s, okProbe))
	assert.Empty(t, ufwCalls(u.Lines()))
}

// Application profiles, ranges, interfaces, destinations: never
// Basalith's, even if commented "basalith", so never deleted.
var foreignRules4 = []string{
	"OpenSSH                    ALLOW IN    Anywhere",
	"Nginx Full                 ALLOW IN    Anywhere                   # basalith",
	"6000:6010/tcp              ALLOW IN    Anywhere                   # basalith",
	"9000/tcp on eth0           ALLOW IN    Anywhere                   # basalith",
	"10.0.0.5 9100/tcp          ALLOW IN    Anywhere                   # basalith",
	"9200/tcp                   ALLOW IN    192.0.2.0/24               # basalith",
	"9300/tcp                   DENY IN     Anywhere                   # basalith",
}

var foreignRules6 = []string{
	"OpenSSH (v6)               ALLOW IN    Anywhere (v6)",
	"Nginx Full (v6)            ALLOW IN    Anywhere (v6)              # basalith",
}

func TestApplyUFW_ForeignShapesNeverDeleted(t *testing.T) {
	u := newUFW(t, append([]string{user22}, foreignRules4...), append([]string{user22v6}, foreignRules6...))
	require.NoError(t, firewall.Apply(context.Background(), u, system.Files{Root: t.TempDir()}, spec, okProbe))
	for _, l := range ufwCalls(u.Lines()) {
		assert.NotContains(t, l, "delete", l)
	}
	for _, r := range flat(foreignRules4...) {
		assert.Contains(t, u.rules(), r)
	}
	for _, r := range flat(foreignRules6...) {
		assert.Contains(t, u.rules(), r)
	}
}

func TestRemoveUFW_ForeignShapesNeverDeleted(t *testing.T) {
	u := newUFW(t, append([]string{user22}, foreignRules4...), append([]string{user22v6}, foreignRules6...))
	got, err := firewall.Remove(context.Background(), u, system.Files{Root: newRoot(t)}, []int{22})
	require.NoError(t, err)
	assert.Empty(t, got.UFWRules)
	assert.Empty(t, ufwCalls(u.Lines()))
}

func TestApplyUFW_ReadFailure(t *testing.T) {
	u := newUFW(t, nil, nil)
	u.fail["ufw status numbered"] = &system.ExitError{Code: 1}
	err := firewall.Apply(context.Background(), u, system.Files{Root: t.TempDir()}, spec, okProbe)
	var fe *firewall.Error
	require.ErrorAs(t, err, &fe)
	assert.NotEmpty(t, fe.Fix)
	assert.Empty(t, ufwCalls(u.Lines()))
}

func TestApplyUFW_RemovesLeftoverNftTable(t *testing.T) {
	// A previous install in nftables mode left its table and its
	// files: once the UFW rules are in place, they are removed.
	root := newRoot(t)
	for _, p := range []string{"etc/basalith/firewall.nft", "etc/basalith/firewall.json"} {
		require.NoError(t, os.MkdirAll(filepath.Dir(filepath.Join(root, p)), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(root, p), []byte("old\n"), 0o644))
	}
	u := newUFW(t, []string{user22}, []string{user22v6})
	require.NoError(t, firewall.Apply(context.Background(), u, system.Files{Root: root}, spec, okProbe))
	lines := u.Lines()
	last := slices.Index(lines, "ufw allow 6432/tcp comment basalith")
	delIdx := slices.Index(lines, del)
	assert.True(t, last >= 0 && delIdx > last, "table removed after the UFW rules: %v", lines)
	for _, p := range []string{"etc/basalith/firewall.nft", "etc/basalith/firewall.json"} {
		_, err := os.Stat(filepath.Join(root, p))
		assert.True(t, os.IsNotExist(err), p)
	}
}

func TestRemoveUFW_OnlyCommented(t *testing.T) {
	u := newUFW(t, []string{user22, user80, basalith4("7000/tcp")}, []string{user22v6, user80v6, basalith6("7000/tcp")})
	got, err := firewall.Remove(context.Background(), u, system.Files{Root: newRoot(t)}, []int{22})
	require.NoError(t, err)
	assert.Equal(t, "ufw", got.Mode)
	assert.Equal(t, []string{"7000/tcp"}, got.UFWRules)
	assert.Equal(t, []string{"ufw --force delete 6", "ufw --force delete 3"}, ufwCalls(u.Lines()))
	assert.Equal(t, flat(user22, user80, user22v6, user80v6), u.rules())
	for _, l := range u.Lines() {
		assert.NotContains(t, l, "80/tcp", "the user's rule is never quoted")
	}
	// The nftables table is also removed if it exists, in both modes.
	assert.Contains(t, u.Lines(), del)
}

func TestRemoveUFW_KeepsSSHPortAndTriesAll(t *testing.T) {
	u := newUFW(t, []string{basalith4("2222/tcp"), basalith4("80/tcp"), basalith4("6432/tcp")}, nil)
	u.fail["ufw --force delete 3"] = &system.ExitError{Code: 1, Stderr: "ERROR"}
	got, err := firewall.Remove(context.Background(), u, system.Files{Root: newRoot(t)}, []int{2222})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "6432/tcp")
	assert.Equal(t, []string{"80/tcp"}, got.UFWRules)
	assert.Equal(t, []string{"ufw --force delete 3", "ufw --force delete 2"}, ufwCalls(u.Lines()))
}

func TestRemoveUFW_RefusesWithoutSSHPorts(t *testing.T) {
	u := newUFW(t, []string{user22, basalith4("6432/tcp")}, []string{user22v6, basalith6("6432/tcp")})
	got, err := firewall.Remove(context.Background(), u, system.Files{Root: newRoot(t)}, nil)
	require.ErrorIs(t, err, firewall.ErrSSHPortsUnknown)
	assert.True(t, got.UFWSkipped)
	assert.Empty(t, ufwCalls(u.Lines()))
	assert.Len(t, u.rules(), 4)
	// The rest (nftables table) is removed anyway.
	assert.Contains(t, u.Lines(), del)
}

func TestApplyUFW_UserRestrictionWinsOverOldBasalithRule(t *testing.T) {
	restricted := "6432/tcp                   ALLOW IN    203.0.113.4"
	u := newUFW(t, []string{user22, basalith4("80/tcp"), basalith4("6432/tcp"), restricted},
		[]string{user22v6, basalith6("80/tcp"), basalith6("6432/tcp")})
	require.NoError(t, firewall.Apply(context.Background(), u, system.Files{Root: t.TempDir()}, spec, okProbe))
	// Limited rule: the port is the user's in both families.
	assert.Equal(t, flat(user22, basalith4("80/tcp"), restricted, user22v6, basalith6("80/tcp")), u.rules())
}

func TestApplyUFW_GuessedSSHDeletesNothing(t *testing.T) {
	// Assumed SSH ports (22): sshd may be on 2222, where Basalith has a
	// rule. The additions are made, no deletion.
	u := newUFW(t, []string{basalith4("6432/tcp"), basalith4("2222/tcp")},
		[]string{basalith6("6432/tcp"), basalith6("2222/tcp")})
	s := firewall.Spec{SSHPorts: []int{22}, SSHGuessed: true, PoolerPort: 7000, CloseHTTP: true}
	rep, err := firewall.ApplyReport(context.Background(), u, system.Files{Root: t.TempDir()}, s, okProbe)
	require.NoError(t, err)
	assert.Equal(t, []string{"ufw allow 7000/tcp comment basalith"}, ufwCalls(u.Lines()))
	assert.True(t, rep.StaleKept)
	assert.Contains(t, u.rules(), flat(basalith4("2222/tcp"))[0])
}

func TestApplyUFW_OwnershipPerFamily(t *testing.T) {
	// User rule open to all in IPv6 only: Basalith
	// completes IPv4, with an addition limited to this family.
	userV6 := "6432/tcp (v6)              ALLOW IN    Anywhere (v6)"
	u := newUFW(t, []string{user22, basalith4("80/tcp")}, []string{user22v6, basalith6("80/tcp"), userV6})
	rep, err := firewall.ApplyReport(context.Background(), u, system.Files{Root: t.TempDir()}, spec, okProbe)
	require.NoError(t, err)
	assert.Equal(t, []string{"ufw allow proto tcp from 0.0.0.0/0 to any port 6432 comment basalith"}, ufwCalls(u.Lines()))
	assert.Contains(t, rep.Ports, 6432)
	assert.Empty(t, rep.UserRules)

	// An old Basalith IPv6 rule is surplus next to the user's;
	// the IPv4 one is kept.
	u = newUFW(t, []string{user22, basalith4("80/tcp"), basalith4("6432/tcp")},
		[]string{user22v6, basalith6("80/tcp"), basalith6("6432/tcp"), userV6})
	require.NoError(t, firewall.Apply(context.Background(), u, system.Files{Root: t.TempDir()}, spec, okProbe))
	assert.Equal(t, flat(user22, basalith4("80/tcp"), basalith4("6432/tcp"), user22v6, basalith6("80/tcp"), userV6), u.rules())
}

func TestApplyUFW_RestrictedInOneFamilyOwnsBoth(t *testing.T) {
	// Limited rule in IPv6 only: the port is the user's in both
	// families. Nothing is added, the old Basalith rules of the port
	// go away from both families.
	userV6 := "6432/tcp (v6)              ALLOW IN    2001:db8::/32"
	u := newUFW(t, []string{user22, basalith4("80/tcp"), basalith4("6432/tcp")},
		[]string{user22v6, basalith6("80/tcp"), basalith6("6432/tcp"), userV6})
	rep, err := firewall.ApplyReport(context.Background(), u, system.Files{Root: t.TempDir()}, spec, okProbe)
	require.NoError(t, err)
	for _, l := range ufwCalls(u.Lines()) {
		assert.False(t, strings.HasPrefix(l, "ufw allow"), l)
	}
	assert.Equal(t, flat(user22, basalith4("80/tcp"), user22v6, basalith6("80/tcp"), userV6), u.rules())
	assert.Equal(t, []int{80}, rep.Ports, "the user's port is not presented as opened by Basalith")
	assert.Equal(t, []firewall.UserRule{{Port: 6432, From: "2001:db8::/32"}}, rep.UserRules)

	// Same thing without an old rule: no IPv4 addition.
	u = newUFW(t, []string{user22, basalith4("80/tcp")}, []string{user22v6, basalith6("80/tcp"), userV6})
	require.NoError(t, firewall.Apply(context.Background(), u, system.Files{Root: t.TempDir()}, spec, okProbe))
	assert.Empty(t, ufwCalls(u.Lines()))
}

func TestApplyUFW_RestrictedGuessedSSHDeletesNothing(t *testing.T) {
	userV6 := "6432/tcp (v6)              ALLOW IN    2001:db8::/32"
	u := newUFW(t, []string{user22, basalith4("80/tcp"), basalith4("6432/tcp")},
		[]string{user22v6, basalith6("80/tcp"), basalith6("6432/tcp"), userV6})
	s := spec
	s.SSHGuessed = true
	require.NoError(t, firewall.Apply(context.Background(), u, system.Files{Root: t.TempDir()}, s, okProbe))
	assert.Empty(t, ufwCalls(u.Lines()))
}

func TestApplyUFW_IPv6Disabled(t *testing.T) {
	// IPV6=no: no IPv6 half is expected, nothing is rerun.
	root := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, "etc/default"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(root, "etc/default/ufw"), []byte("# x\nIPV6=no\nDEFAULT_INPUT_POLICY=\"DROP\"\n"), 0o644))
	u := newUFW(t, []string{user22, basalith4("80/tcp"), basalith4("6432/tcp")}, nil)
	require.NoError(t, firewall.Apply(context.Background(), u, system.Files{Root: root}, spec, okProbe))
	assert.Empty(t, ufwCalls(u.Lines()))
}

func TestRemoveUFW_GuessedSSHDeletesNothing(t *testing.T) {
	// The same refusal as an empty list: the caller must not pass a
	// supposition (hostcheck.FindSSHPorts).
	u := newUFW(t, []string{basalith4("2222/tcp")}, []string{basalith6("2222/tcp")})
	got, err := firewall.Remove(context.Background(), u, system.Files{Root: newRoot(t)}, nil)
	require.ErrorIs(t, err, firewall.ErrSSHPortsUnknown)
	assert.True(t, got.UFWSkipped)
	assert.Empty(t, ufwCalls(u.Lines()))
}

func TestUFWIPv6Setting(t *testing.T) {
	// Without an expected IPv6 half, nothing is rerun; otherwise, the missing IPv6
	// is added back.
	for name, c := range map[string]struct {
		file string
		on   bool
	}{
		"absent":                 {"", true},
		"no":                     {"IPV6=no\n", false},
		"guillemets":             {"IPV6=\"no\"\n", false},
		"apostrophes and spaces": {"IPV6 = 'no'  \n", false},
		"comment":                {"IPV6=no # no IPv6\n", false},
		"the last one wins":      {"IPV6=no\nIPV6=yes\n", true},
		"the last one, no":       {"IPV6=yes\n# IPV6=yes\nIPV6=\"no\" # fin\n", false},
		"yes":                    {"IPV6=yes\n", true},
		// M-7: ufw only enables IPv6 with "yes".
		"false":          {"IPV6=false\n", false},
		"empty":          {"IPV6=\n", false},
		"YES majuscules": {"IPV6=YES\n", true},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			if c.file != "" {
				require.NoError(t, os.MkdirAll(filepath.Join(root, "etc/default"), 0o755))
				require.NoError(t, os.WriteFile(filepath.Join(root, "etc/default/ufw"), []byte(c.file), 0o644))
			}
			u := newUFW(t, []string{user22, basalith4("80/tcp"), basalith4("6432/tcp")}, nil)
			require.NoError(t, firewall.Apply(context.Background(), u, system.Files{Root: root}, spec, okProbe))
			if c.on {
				assert.Equal(t, []string{"ufw allow 80/tcp comment basalith", "ufw allow 6432/tcp comment basalith"}, ufwCalls(u.Lines()))
			} else {
				assert.Empty(t, ufwCalls(u.Lines()))
			}
		})
	}
}

// I-1: before removing the Basalith UFW rules (firewall module
// disabled), the ports they open and that no user rule
// opens, in each family managed by UFW, would be closed
// right away.
func TestUFWUncovered(t *testing.T) {
	user6432 := "6432/tcp                   ALLOW IN    Anywhere"
	user6432v6 := "6432/tcp (v6)              ALLOW IN    Anywhere (v6)"
	limited6432 := "6432/tcp                   ALLOW IN    203.0.113.10"
	for name, c := range map[string]struct {
		v4, v6 []string
		want   []int
	}{
		"only the basalith rules": {[]string{user22, basalith4("80/tcp"), basalith4("6432/tcp")},
			[]string{user22v6, basalith6("80/tcp"), basalith6("6432/tcp")}, []int{80, 6432}},
		"user rules": {[]string{user22, user80, user6432, basalith4("6432/tcp")},
			[]string{user22v6, user80v6, user6432v6}, nil},
		"IPv4 only": {[]string{user22, user80, user6432}, []string{user22v6, user80v6}, []int{6432}},
		"limited user rule": {[]string{user22, user80, limited6432},
			[]string{user22v6, user80v6, "6432/tcp (v6)              ALLOW IN    2001:db8::4"}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			u := newUFW(t, c.v4, c.v6)
			got, err := firewall.UFWUncovered(context.Background(), u, system.Files{Root: t.TempDir()}, spec)
			require.NoError(t, err)
			assert.Equal(t, c.want, got)
			assert.Empty(t, ufwCalls(u.Lines()), "read-only")
		})
	}
}

// M-8: a user DENY or REJECT rule before the Basalith one
// wins: the port is not announced open, it is flagged.
func TestApplyUFW_UserDenyBeforeOursReported(t *testing.T) {
	deny := "6432/tcp                   DENY IN     Anywhere"
	u := newUFW(t, []string{user22, deny, basalith4("80/tcp")}, []string{user22v6, basalith6("80/tcp")})
	rep, err := firewall.ApplyReport(context.Background(), u, system.Files{Root: t.TempDir()}, spec, okProbe)
	require.NoError(t, err)
	assert.Equal(t, []int{80}, rep.Ports)
	assert.Equal(t, []int{6432}, rep.Denied)

	// After the Basalith rule, the DENY does not win.
	u = newUFW(t, []string{user22, basalith4("80/tcp"), basalith4("6432/tcp"), "6432/tcp                   REJECT IN   Anywhere"},
		[]string{user22v6, basalith6("80/tcp"), basalith6("6432/tcp")})
	rep, err = firewall.ApplyReport(context.Background(), u, system.Files{Root: t.TempDir()}, spec, okProbe)
	require.NoError(t, err)
	assert.Equal(t, []int{80, 6432}, rep.Ports)
	assert.Empty(t, rep.Denied)

	// An outbound rule (DENY OUT) does not refuse inbound traffic.
	u = newUFW(t, []string{user22, "6432/tcp                   DENY OUT    Anywhere", basalith4("80/tcp")},
		[]string{user22v6, basalith6("80/tcp")})
	rep, err = firewall.ApplyReport(context.Background(), u, system.Files{Root: t.TempDir()}, spec, okProbe)
	require.NoError(t, err)
	assert.Empty(t, rep.Denied)
}

func TestUFWPortClosed(t *testing.T) {
	const deny80 = "80/tcp                     DENY IN     Anywhere"
	for name, c := range map[string]struct {
		v4, v6  []string
		verbose string // policy read by "ufw status verbose"; empty: absent
		file    string // DEFAULT_INPUT_POLICY of /etc/default/ufw; empty: file absent
		want    firewall.PortBlock
		limited string
	}{
		"no rule":        {v4: []string{user22}, verbose: "deny", want: firewall.PortBlock{Closed: true}},
		"basalith rule":  {v4: []string{user22, basalith4("80/tcp")}, verbose: "deny"},
		"user rule":      {v4: []string{user22, user80}, verbose: "deny"},
		"IPv6 only":      {v4: []string{user22}, v6: []string{user80v6}, verbose: "deny", want: firewall.PortBlock{Closed: true}},
		"refusal before": {v4: []string{deny80, user80}, verbose: "deny", want: firewall.PortBlock{Closed: true, DeniedFirst: true}},
		"refusal before a limited rule": {v4: []string{deny80, "80/tcp                     ALLOW IN    203.0.113.4"}, verbose: "deny",
			want: firewall.PortBlock{Closed: true, DeniedFirst: true}},
		"politique allow":         {v4: []string{user22}, verbose: "allow"},
		"politique reject":        {v4: []string{user22}, verbose: "reject", want: firewall.PortBlock{Closed: true}},
		"file policy":             {v4: []string{user22}, file: "DROP", want: firewall.PortBlock{Closed: true}},
		"ACCEPT file":             {v4: []string{user22}, file: "ACCEPT"},
		"unknown policy":          {v4: []string{user22}},
		"limited rule, address":   {v4: []string{user22, "80/tcp                     ALLOW IN    203.0.113.4"}, verbose: "deny", want: firewall.PortBlock{Closed: true}, limited: "80: your UFW rule is kept (from 203.0.113.4)"},
		"limited rule, interface": {v4: []string{user22, "80/tcp on tailscale0       ALLOW IN    Anywhere"}, verbose: "deny", want: firewall.PortBlock{Closed: true}, limited: "80: your UFW rule is kept (on tailscale0)"},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			if c.file != "" {
				require.NoError(t, os.MkdirAll(filepath.Join(root, "etc/default"), 0o755))
				require.NoError(t, os.WriteFile(filepath.Join(root, "etc/default/ufw"), []byte("IPV6=yes\nDEFAULT_INPUT_POLICY=\""+c.file+"\"\n"), 0o644))
			}
			u := newUFW(t, c.v4, c.v6)
			u.policy = c.verbose
			got, err := firewall.UFWPortClosed(context.Background(), u, system.Files{Root: root}, 80)
			require.NoError(t, err)
			lim := ""
			if got.Limited != nil {
				lim = got.Limited.String()
			}
			assert.Equal(t, c.limited, lim)
			got.Limited = nil
			assert.Equal(t, c.want, got)
			assert.Empty(t, ufwCalls(u.Lines()), "read-only")
		})
	}
	// Without UFW: nothing is closed by UFW.
	got, err := firewall.UFWPortClosed(context.Background(), nftFake(t), system.Files{Root: t.TempDir()}, 80)
	require.NoError(t, err)
	assert.False(t, got.Closed)
}

// A rule on all the ports of an interface ("ufw allow in on
// tailscale0") limits SSH to that interface, like for doctor.
func TestUFWSSHScope_InterfaceWide(t *testing.T) {
	u := newUFW(t, []string{"Anywhere on tailscale0     ALLOW IN    Anywhere"}, []string{"Anywhere (v6) on tailscale0 ALLOW IN    Anywhere (v6)"})
	sc, err := firewall.UFWSSHScope(context.Background(), u, []int{22})
	require.NoError(t, err)
	assert.Equal(t, firewall.SSHScope{Iface: "tailscale0"}, sc)
	// An outbound rule does not count.
	u = newUFW(t, []string{"Anywhere on tailscale0     ALLOW OUT   Anywhere"}, nil)
	sc, err = firewall.UFWSSHScope(context.Background(), u, []int{22})
	require.NoError(t, err)
	assert.Equal(t, firewall.SSHScope{}, sc)
}

func TestApplyUFW_UDPPort(t *testing.T) {
	u := newUFW(t, []string{user22, basalith4("80/tcp"), basalith4("6432/tcp")},
		[]string{user22v6, basalith6("80/tcp"), basalith6("6432/tcp")})
	s := firewall.Spec{SSHPorts: []int{22}, PoolerPort: 6432, ExtraUDPPorts: []int{51820}}
	rep, err := firewall.ApplyReport(context.Background(), u, system.Files{Root: t.TempDir()}, s, okProbe)
	require.NoError(t, err)
	assert.Equal(t, []string{"ufw allow 51820/udp comment basalith"}, ufwCalls(u.Lines()))
	assert.Equal(t, []int{51820}, rep.UDPPorts)
	assert.Equal(t, []int{80, 6432}, rep.Ports, "a UDP port is not a TCP one")
	assert.Contains(t, u.rules(), flat(basalith4("51820/udp"))[0])
	assert.Contains(t, u.rules(), flat(basalith6("51820/udp"))[0])

	// Applied again: nothing to do.
	u.lines = nil
	require.NoError(t, firewall.Apply(context.Background(), u, system.Files{Root: t.TempDir()}, s, okProbe))
	assert.Empty(t, ufwCalls(u.Lines()))
}

func TestApplyUFW_RemovesDroppedUDPPort(t *testing.T) {
	u := newUFW(t, []string{user22, basalith4("80/tcp"), basalith4("6432/tcp"), basalith4("51820/udp")},
		[]string{user22v6, basalith6("80/tcp"), basalith6("6432/tcp"), basalith6("51820/udp")})
	require.NoError(t, firewall.Apply(context.Background(), u, system.Files{Root: t.TempDir()}, spec, okProbe))
	assert.Equal(t, []string{"ufw --force delete 8", "ufw --force delete 4"}, ufwCalls(u.Lines()))
	assert.Equal(t, flat(user22, basalith4("80/tcp"), basalith4("6432/tcp"),
		user22v6, basalith6("80/tcp"), basalith6("6432/tcp")), u.rules())
}

func TestApplyUFW_UDPOwnershipIsPerProtocol(t *testing.T) {
	// A user rule on 51820/tcp opens nothing in UDP; a bare "53" (both
	// protocols) is the user's: Basalith adds nothing on it.
	u := newUFW(t, []string{user22, basalith4("80/tcp"), basalith4("6432/tcp"),
		"51820/tcp                  ALLOW IN    Anywhere",
		"53                         ALLOW IN    Anywhere"},
		[]string{user22v6, basalith6("80/tcp"), basalith6("6432/tcp"),
			"51820/tcp (v6)             ALLOW IN    Anywhere (v6)",
			"53 (v6)                    ALLOW IN    Anywhere (v6)"})
	s := firewall.Spec{SSHPorts: []int{22}, PoolerPort: 6432, ExtraUDPPorts: []int{53, 51820}}
	rep, err := firewall.ApplyReport(context.Background(), u, system.Files{Root: t.TempDir()}, s, okProbe)
	require.NoError(t, err)
	assert.Equal(t, []string{"ufw allow 51820/udp comment basalith"}, ufwCalls(u.Lines()))
	assert.Equal(t, []int{53, 51820}, rep.UDPPorts)
}

func TestRemoveUFW_RemovesUDPRules(t *testing.T) {
	u := newUFW(t, []string{user22, basalith4("51820/udp")}, []string{user22v6, basalith6("51820/udp")})
	got, err := firewall.Remove(context.Background(), u, system.Files{Root: newRoot(t)}, []int{22})
	require.NoError(t, err)
	assert.Equal(t, []string{"51820/udp"}, got.UFWRules)
	assert.Equal(t, flat(user22, user22v6), u.rules())
}

func TestApplyReport_NftUDPPorts(t *testing.T) {
	root := newRoot(t)
	s := firewall.Spec{SSHPorts: []int{22}, PoolerPort: 6432, ExtraUDPPorts: []int{51820, 53}}
	rep, err := firewall.ApplyReport(context.Background(), nftFake(t), system.Files{Root: root}, s, okProbe)
	require.NoError(t, err)
	assert.Equal(t, []int{53, 51820}, rep.UDPPorts)
	data, err := os.ReadFile(filepath.Join(root, "etc/basalith/firewall.json"))
	require.NoError(t, err)
	var got firewall.Spec
	require.NoError(t, json.Unmarshal(data, &got))
	assert.Equal(t, []int{51820, 53}, got.ExtraUDPPorts, "kept for boot")
}
