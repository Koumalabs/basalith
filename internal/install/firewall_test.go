package install

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/config"
	"github.com/basalith/basalith/internal/firewall"
	"github.com/basalith/basalith/internal/modules"
	"github.com/basalith/basalith/internal/system"
)

const (
	fwArm  = "systemd-run --unit=basalith-firewall-revert --on-active=120 --timer-property=AccuracySec=1s /usr/sbin/nft delete table inet basalith"
	fwLoad = "nft -f /etc/basalith/firewall.nft"
)

func (fx *fixture) setPort(s string, open bool) error {
	fx.t.Helper()
	p, err := firewall.ParsePortProto(s)
	require.NoError(fx.t, err)
	return fx.inst.SetFirewallPort(context.Background(), p, open)
}

// savedFirewall reads firewall.json.
func (fx *fixture) savedFirewall() firewall.Spec {
	fx.t.Helper()
	b, err := os.ReadFile(filepath.Join(fx.root, firewall.SpecPath))
	require.NoError(fx.t, err)
	var s firewall.Spec
	require.NoError(fx.t, json.Unmarshal(b, &s))
	return s
}

// probed notes the ports the SSH probe is built for.
func (fx *fixture) probed() *[]int {
	var ports []int
	fx.inst.hooks.sshProbe = func(p int) func(context.Context) error {
		ports = append(ports, p)
		return func(context.Context) error { return nil }
	}
	return &ports
}

// The settings digest matches basalith.conf: the next change is accepted.
func (fx *fixture) digestInLine() {
	fx.t.Helper()
	assert.Equal(fx.t, fx.confSettings().Digest(), fx.state().SettingsDigest)
}

// open: basalith.conf gets the port (UDP with /udp), the digest follows, and
// the rules are loaded behind the rollback timer and the SSH probe.
func TestSetFirewallPort_Open(t *testing.T) {
	fx := newFixture(t)
	fx.installed()
	probed := fx.probed()
	n := len(fx.fake.Lines())

	require.NoError(t, fx.setPort("443", true))
	require.NoError(t, fx.setPort("51820/udp", true))
	assert.Equal(t, "443,51820/udp", fx.conf()[config.KeyExtraPorts])
	fx.digestInLine()
	s := fx.savedFirewall()
	assert.Equal(t, []int{443}, s.ExtraPorts)
	assert.Equal(t, []int{51820}, s.ExtraUDPPorts)
	assert.Equal(t, []int{22}, s.SSHPorts)
	lines := fx.since(n)
	assert.Contains(t, lines, fwArm)
	assert.Contains(t, lines, fwLoad)
	assert.Equal(t, []int{22, 22}, *probed)
	b, err := os.ReadFile(filepath.Join(fx.root, firewall.NftPath))
	require.NoError(t, err)
	assert.Contains(t, string(b), "443")
	assert.Contains(t, string(b), "udp dport { 51820 } accept")
}

func TestSetFirewallPort_Close(t *testing.T) {
	fx := newFixture(t)
	fx.installed()
	require.NoError(t, fx.setPort("443/tcp", true))
	require.NoError(t, fx.setPort("51820/udp", true))
	n := len(fx.fake.Lines())

	require.NoError(t, fx.setPort("443", false))
	assert.Equal(t, "51820/udp", fx.conf()[config.KeyExtraPorts])
	require.NoError(t, fx.setPort("51820/udp", false))
	_, ok := fx.conf()[config.KeyExtraPorts]
	assert.False(t, ok, "an empty list is not written")
	fx.digestInLine()
	s := fx.savedFirewall()
	assert.Empty(t, s.ExtraPorts)
	assert.Empty(t, s.ExtraUDPPorts)
	assert.Contains(t, fx.since(n), fwLoad)
}

// Refusals: nothing is written, no rule is loaded.
func TestSetFirewallPort_Refusals(t *testing.T) {
	fx := newFixture(t)
	fx.installed()
	before := fx.snapshot()
	n := len(fx.fake.Lines())
	for _, c := range []struct {
		port string
		open bool
		msg  string
	}{
		{"5432", true, "5432/tcp is the Postgres port: Postgres is never opened to the Internet."},
		{"7400/tcp", true, "7400/tcp is the console port: the console is never opened to the Internet."},
		{"22", false, "22/tcp is an SSH port in use: closing it would cut your access."},
		{"6432", false, "Basalith uses 6432/tcp."},
		{"80", false, "Basalith uses 80/tcp."},
	} {
		err := fx.setPort(c.port, c.open)
		var se *StepError
		require.ErrorAs(t, err, &se, c.port)
		assert.Equal(t, c.msg, se.Cause, c.port)
		assert.Empty(t, se.Fix, c.port)
	}
	assert.Equal(t, before, fx.snapshot())
	assert.NotContains(t, fx.since(n), fwLoad)
}

// Nothing to change: said, nothing loaded.
func TestSetFirewallPort_NoChange(t *testing.T) {
	fx := newFixture(t)
	fx.installed()
	before := fx.snapshot()
	n := len(fx.fake.Lines())
	assert.ErrorIs(t, fx.setPort("6432", true), ErrPortAlreadyOpen)
	assert.ErrorIs(t, fx.setPort("80", true), ErrPortAlreadyOpen)
	assert.ErrorIs(t, fx.setPort("22", true), ErrPortAlreadyOpen)
	assert.ErrorIs(t, fx.setPort("443", false), ErrPortNotOpen)
	assert.ErrorIs(t, fx.setPort("22/udp", false), ErrPortNotOpen)
	assert.ErrorIs(t, fx.setPort("5432", false), ErrPortNotOpen)
	assert.Equal(t, before, fx.snapshot())
	assert.NotContains(t, fx.since(n), fwLoad)
	// UDP is never reserved: 5432/udp can be opened.
	require.NoError(t, fx.setPort("5432/udp", true))
	assert.Equal(t, "5432/udp", fx.conf()[config.KeyExtraPorts])
}

func TestSetFirewallPort_ModuleOff(t *testing.T) {
	fx := newFixture(t)
	fx.installed(modules.Firewall)
	for _, open := range []bool{true, false} {
		err := fx.setPort("443", open)
		var se *StepError
		require.ErrorAs(t, err, &se)
		assert.Equal(t, "The firewall is managed outside Basalith. To let Basalith manage it: sudo basalith module enable firewall", se.Cause)
	}
}

// basalith.conf edited and not applied: refused, like the other changes.
func TestSetFirewallPort_PendingEdit(t *testing.T) {
	fx := newFixture(t)
	fx.installed()
	conf := fx.conf()
	conf[config.KeyExtraPorts] = "3000"
	fx.writeConf(conf)
	assert.ErrorIs(t, fx.setPort("443", true), errPendingEdit)
}

// The table is not loaded and was never saved (UFW turned off since the
// install): loading it now would close the running services. Refused.
func TestSetFirewallPort_NotFiltering(t *testing.T) {
	fx := newFixture(t)
	fx.installed()
	require.NoError(t, os.Remove(filepath.Join(fx.root, firewall.SpecPath)))
	fx.tableAbsent()
	err := fx.setPort("443", true)
	var se *StepError
	require.ErrorAs(t, err, &se)
	assert.Contains(t, se.Fix, "sudo basalith install")
	_, ok := fx.conf()[config.KeyExtraPorts]
	assert.False(t, ok)
}

// The SSH probe fails: the rules are removed (the usual safety net),
// basalith.conf keeps the old list, and firewall.nft and firewall.json keep
// the last good rules (boot and refresh load them without a probe). The
// message names the probed port: one sshd uses now.
func TestSetFirewallPort_ProbeFails(t *testing.T) {
	fx := newFixture(t)
	fx.installed()
	fx.fake.On("sshd -T", out("port 2222\n"), nil)
	nftBefore, err := os.ReadFile(filepath.Join(fx.root, firewall.NftPath))
	require.NoError(t, err)
	jsonBefore, err := os.ReadFile(filepath.Join(fx.root, firewall.SpecPath))
	require.NoError(t, err)
	fx.inst.hooks.sshProbe = func(int) func(context.Context) error {
		return func(context.Context) error { return errors.New("refused") }
	}
	for _, c := range []struct {
		port string
		open bool
	}{{"443", true}, {"22", false}} {
		err := fx.setPort(c.port, c.open)
		var se *StepError
		require.ErrorAs(t, err, &se, c.port)
		assert.Contains(t, se.Cause, "SSH no longer answered on port 2222", c.port)
		assert.Contains(t, se.Fix, "sudo basalith firewall", c.port)
		b, _ := os.ReadFile(filepath.Join(fx.root, firewall.NftPath))
		assert.Equal(t, string(nftBefore), string(b), c.port)
		b, _ = os.ReadFile(filepath.Join(fx.root, firewall.SpecPath))
		assert.Equal(t, string(jsonBefore), string(b), c.port)
	}
	_, ok := fx.conf()[config.KeyExtraPorts]
	assert.False(t, ok)
	fx.digestInLine()
}

// sshd moved to 2222, refresh not run: 2222 is not in the rules, so it is not
// "already open"; open loads rules with it, without listing it in
// basalith.conf (it is an SSH port).
func TestSetFirewallPort_OpenSSHNotInRules(t *testing.T) {
	fx := newFixture(t)
	fx.installed()
	fx.fake.On("sshd -T", out("port 2222\n"), nil)
	n := len(fx.fake.Lines())
	require.NoError(t, fx.setPort("2222/tcp", true))
	assert.Equal(t, []int{22, 2222}, fx.savedFirewall().SSHPorts)
	assert.Contains(t, fx.since(n), fwLoad)
	b, err := os.ReadFile(filepath.Join(fx.root, firewall.NftPath))
	require.NoError(t, err)
	assert.Contains(t, string(b), "2222")
	_, ok := fx.conf()[config.KeyExtraPorts]
	assert.False(t, ok)
	assert.ErrorIs(t, fx.setPort("2222/tcp", true), ErrPortAlreadyOpen)
}

// UFW: a user DENY rule placed before Basalith's refuses the port. The port
// is recorded, but the command says it stays closed.
func TestSetFirewallPort_UFWDenied(t *testing.T) {
	fx := newFixture(t)
	fx.installed()
	fx.ufwActive("443/tcp                    DENY IN     Anywhere",
		"22/tcp                     ALLOW IN    Anywhere",
		"6432/tcp                   ALLOW IN    Anywhere                   # basalith",
		"80/tcp                     ALLOW IN    Anywhere                   # basalith",
		"443/tcp                    ALLOW IN    Anywhere                   # basalith")
	err := fx.setPort("443", true)
	var se *StepError
	require.ErrorAs(t, err, &se)
	assert.Contains(t, se.Cause, "443/tcp stays closed")
	assert.Contains(t, se.Cause, "DENY")
	assert.Contains(t, se.Fix, "sudo ufw status numbered")
	assert.Equal(t, "443", fx.conf()[config.KeyExtraPorts])
	fx.digestInLine()
}

// ssh.socket host: systemd has not been reloaded yet and still reports 22,
// sshd_config already says 2222. refresh adds 2222 (path unit fired by the
// config write, before daemon-reload).
func TestRefreshFirewall_SocketHost(t *testing.T) {
	fx := newFixture(t)
	fx.installed()
	fx.fake.On("systemctl is-active ssh.socket", out("active\n"), nil)
	fx.fake.On("systemctl show ssh.socket", out("Listen=[::]:22 (Stream)\n"), nil)
	fx.fake.On("sshd -T", out("port 2222\n"), nil)
	fx.sshdConfig("Include /etc/ssh/sshd_config.d/*.conf\nPort 2222\n")
	added, err := fx.inst.RefreshFirewall(context.Background())
	require.NoError(t, err)
	assert.Equal(t, []int{2222}, added)
	assert.Equal(t, []int{22, 2222}, fx.savedFirewall().SSHPorts)
}

// sshdConfig writes /etc/ssh/sshd_config under the fixture root.
func (fx *fixture) sshdConfig(body string) {
	fx.t.Helper()
	require.NoError(fx.t, os.MkdirAll(filepath.Join(fx.root, "etc/ssh"), 0o755))
	require.NoError(fx.t, fx.inst.Files.Write("/etc/ssh/sshd_config", []byte(body), 0o644, "", ""))
}

// ssh.socket moved to 2222 by "systemctl edit ssh.socket", sshd_config at its
// default (no Port line, sshd -T says 22). Once the user has closed 22, a
// refresh must not open it again.
func TestRefreshFirewall_SocketHostDefaultConfig(t *testing.T) {
	fx := newFixture(t)
	fx.installed()
	fx.fake.On("systemctl is-active ssh.socket", out("active\n"), nil)
	fx.fake.On("systemctl show ssh.socket", out("Listen=[::]:2222 (Stream)\n"), nil)
	fx.fake.On("sshd -T", out("port 22\n"), nil)
	fx.sshdConfig("Include /etc/ssh/sshd_config.d/*.conf\n#Port 22\n")
	added, err := fx.inst.RefreshFirewall(context.Background())
	require.NoError(t, err)
	assert.Equal(t, []int{2222}, added)

	require.NoError(t, fx.setPort("22", false))
	assert.Equal(t, []int{2222}, fx.savedFirewall().SSHPorts)

	added, err = fx.inst.RefreshFirewall(context.Background())
	require.NoError(t, err)
	assert.Empty(t, added)
	assert.Equal(t, []int{2222}, fx.savedFirewall().SSHPorts)
}

// UFW mode: refresh does nothing (SSH stays with the user's UFW rules).
func TestRefreshFirewall_UFW(t *testing.T) {
	fx := newFixture(t)
	fx.installed()
	fx.fake.On("sshd -T", out("port 2222\n"), nil)
	fx.ufwActive("22/tcp                     ALLOW IN    Anywhere")
	before := fx.snapshot()
	n := len(fx.fake.Lines())
	added, err := fx.inst.RefreshFirewall(context.Background())
	require.NoError(t, err)
	assert.Empty(t, added)
	assert.NotContains(t, fx.since(n), fwLoad)
	assert.Equal(t, before, fx.snapshot())
}

// Review Focus 2: sshd moves from 22 to 2222. refresh adds 2222 (22 stays);
// close 2222 is refused, close 22 removes it from the saved SSH ports.
func TestSetFirewallPort_SSHMoved(t *testing.T) {
	fx := newFixture(t)
	fx.installed()
	fx.fake.On("sshd -T", out("port 2222\n"), nil)
	n := len(fx.fake.Lines())

	added, err := fx.inst.RefreshFirewall(context.Background())
	require.NoError(t, err)
	assert.Equal(t, []int{2222}, added)
	assert.Equal(t, []int{22, 2222}, fx.savedFirewall().SSHPorts)
	lines := fx.since(n)
	assert.Contains(t, lines, fwLoad)
	assert.NotContains(t, lines, fwArm, "refresh loads without the rollback timer")

	added, err = fx.inst.RefreshFirewall(context.Background())
	require.NoError(t, err)
	assert.Empty(t, added)

	err = fx.setPort("2222", false)
	var se *StepError
	require.ErrorAs(t, err, &se)
	assert.Equal(t, "2222/tcp is an SSH port in use: closing it would cut your access.", se.Cause)

	probed := fx.probed()
	n = len(fx.fake.Lines())
	require.NoError(t, fx.setPort("22", false))
	assert.Equal(t, []int{2222}, fx.savedFirewall().SSHPorts)
	assert.Equal(t, []int{2222}, *probed)
	assert.Contains(t, fx.since(n), fwArm)
	_, ok := fx.conf()[config.KeyExtraPorts]
	assert.False(t, ok)
	assert.ErrorIs(t, fx.setPort("22", false), ErrPortNotOpen)
}

// An open with sshd moved and refresh not run yet keeps both SSH ports.
func TestSetFirewallPort_KeepsSavedAndCurrentSSH(t *testing.T) {
	fx := newFixture(t)
	fx.installed()
	fx.fake.On("sshd -T", out("port 2222\n"), nil)
	require.NoError(t, fx.setPort("443", true))
	assert.Equal(t, []int{22, 2222}, fx.savedFirewall().SSHPorts)
}

// UFW active: open adds the "basalith" rule, close removes it; the user's
// rules are never touched.
func TestSetFirewallPort_UFW(t *testing.T) {
	fx := newFixture(t)
	fx.installed()
	fx.ufwActive("22/tcp                     ALLOW IN    Anywhere",
		"6432/tcp                   ALLOW IN    Anywhere                   # basalith",
		"80/tcp                     ALLOW IN    Anywhere                   # basalith")
	n := len(fx.fake.Lines())
	require.NoError(t, fx.setPort("443", true))
	assert.Contains(t, fx.since(n), "ufw allow 443/tcp comment basalith")
	assert.Equal(t, "443", fx.conf()[config.KeyExtraPorts])
	fx.digestInLine()

	fx.ufwActive("22/tcp                     ALLOW IN    Anywhere",
		"6432/tcp                   ALLOW IN    Anywhere                   # basalith",
		"80/tcp                     ALLOW IN    Anywhere                   # basalith",
		"443/tcp                    ALLOW IN    Anywhere                   # basalith")
	n = len(fx.fake.Lines())
	require.NoError(t, fx.setPort("443", false))
	lines := fx.since(n)
	assert.Contains(t, lines, "ufw --force delete 4")
	assert.NotContains(t, lines, "ufw --force delete 1")
	_, ok := fx.conf()[config.KeyExtraPorts]
	assert.False(t, ok)
}

// UFW active and sshd moved to 2222: a Basalith rule left on 22 is closed
// by "close 22"; 2222 stays refused.
func TestSetFirewallPort_UFWStaleSSH(t *testing.T) {
	fx := newFixture(t)
	fx.installed()
	fx.fake.On("sshd -T", out("port 2222\n"), nil)
	fx.ufwActive("2222/tcp                   ALLOW IN    Anywhere",
		"22/tcp                     ALLOW IN    Anywhere                   # basalith",
		"6432/tcp                   ALLOW IN    Anywhere                   # basalith",
		"80/tcp                     ALLOW IN    Anywhere                   # basalith")
	// UFW mode keeps no firewall.json.
	require.NoError(t, os.Remove(filepath.Join(fx.root, firewall.SpecPath)))
	err := fx.setPort("2222", false)
	var se *StepError
	require.ErrorAs(t, err, &se)
	n := len(fx.fake.Lines())
	require.NoError(t, fx.setPort("22", false))
	lines := fx.since(n)
	assert.Contains(t, lines, "ufw --force delete 2")
	assert.NotContains(t, lines, "ufw --force delete 1")
}

// UFW: an SSH port sshd uses is opened by the user's UFW rules, never by
// Basalith. Allowed by a rule: already open; otherwise refused with the ufw
// command to run.
func TestSetFirewallPort_UFWSSHPort(t *testing.T) {
	fx := newFixture(t)
	fx.installed()
	fx.fake.On("sshd -T", out("port 2222\n"), nil)
	fx.ufwActive("22/tcp                     ALLOW IN    Anywhere",
		"6432/tcp                   ALLOW IN    Anywhere                   # basalith",
		"80/tcp                     ALLOW IN    Anywhere                   # basalith")
	before := fx.snapshot()
	err := fx.setPort("2222", true)
	var se *StepError
	require.ErrorAs(t, err, &se)
	assert.Equal(t, "2222/tcp is an SSH port: in UFW mode, SSH stays with your UFW rules.", se.Cause)
	assert.Equal(t, "Run sudo ufw allow 2222/tcp.", se.Fix)
	assert.Equal(t, before, fx.snapshot())

	fx.ufwActive("2222/tcp                   ALLOW IN    Anywhere",
		"6432/tcp                   ALLOW IN    Anywhere                   # basalith",
		"80/tcp                     ALLOW IN    Anywhere                   # basalith")
	assert.ErrorIs(t, fx.setPort("2222", true), ErrPortAlreadyOpen)
}

// SSH ports only guessed: the guess 22 is not reloaded as an SSH port (the
// answer stays "already open", like before) and close stays refused.
func TestSetFirewallPort_SSHGuessed(t *testing.T) {
	fx := newFixture(t)
	fx.installed()
	require.NoError(t, os.WriteFile(filepath.Join(fx.root, firewall.SpecPath), []byte(`{"ssh_ports":[2222],"pooler_port":6432}`), 0o644))
	fx.sshGuessed()
	n := len(fx.fake.Lines())
	assert.ErrorIs(t, fx.setPort("22", true), ErrPortAlreadyOpen)
	assert.NotContains(t, fx.since(n), fwLoad)
	var se *StepError
	require.ErrorAs(t, fx.setPort("22", false), &se)
	assert.Contains(t, se.Cause, "SSH port in use")
}

// The rules are confirmed and loaded, but a unit could not be enabled:
// basalith.conf still gets the port (a later update would otherwise undo it
// silently), and the units error is returned.
func TestSetFirewallPort_LoadedButUnitsFail(t *testing.T) {
	fx := newFixture(t)
	fx.installed()
	fx.fake.On("systemctl enable basalith-firewall.service", system.Result{}, errors.New("exit 1"))

	err := fx.setPort("443", true)
	var se *StepError
	require.ErrorAs(t, err, &se)
	assert.Contains(t, se.Cause, "will not be reloaded at reboot")
	assert.Contains(t, se.Fix, "sudo systemctl enable basalith-firewall.service")
	assert.Equal(t, "443", fx.conf()[config.KeyExtraPorts])
	fx.digestInLine()
	assert.Equal(t, []int{443}, fx.savedFirewall().ExtraPorts)
}

// SSH ports not detected: a saved SSH port may be the one sshd uses now, so
// close refuses it. Nothing is written, no rule is loaded.
func TestSetFirewallPort_CloseSavedSSHWhenNotDetected(t *testing.T) {
	fx := newFixture(t)
	fx.installed()
	require.NoError(t, os.WriteFile(filepath.Join(fx.root, firewall.SpecPath), []byte(`{"ssh_ports":[22,2222],"pooler_port":6432}`), 0o644))
	fx.sshGuessed()
	n := len(fx.fake.Lines())
	var se *StepError
	require.ErrorAs(t, fx.setPort("2222", false), &se)
	assert.Equal(t, "2222/tcp may be your SSH port: the SSH ports could not be detected, so it stays open.", se.Cause)
	assert.Equal(t, "Check that sshd is running (sudo sshd -T | grep -i ^port), then run sudo basalith firewall close 2222/tcp again.", se.Fix)
	assert.NotContains(t, fx.since(n), fwLoad)
	assert.Equal(t, []int{22, 2222}, fx.savedFirewall().SSHPorts)
}
