package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/firewall"
	"github.com/basalith/basalith/internal/install"
	"github.com/basalith/basalith/internal/ports"
	"github.com/basalith/basalith/internal/upgrade"
)

func TestFirewallBootCommand(t *testing.T) {
	called := false
	root := NewRootCommand(Deps{Out: io.Discard, Err: io.Discard,
		FirewallBoot: func(context.Context) error { called = true; return nil }})
	root.SetArgs([]string{"firewall", "boot"})
	require.NoError(t, root.Execute())
	assert.True(t, called)
}

// The group is visible; boot is run by systemd, not people.
func TestFirewallCommand_Visibility(t *testing.T) {
	root := NewRootCommand(Deps{})
	fw, _, err := root.Find([]string{"firewall"})
	require.NoError(t, err)
	assert.False(t, fw.Hidden)
	for _, sub := range []string{"boot"} {
		c, _, err := root.Find([]string{"firewall", sub})
		require.NoError(t, err)
		assert.True(t, c.Hidden, sub)
	}
	for _, sub := range []string{"open", "close", "refresh"} {
		c, _, err := root.Find([]string{"firewall", sub})
		require.NoError(t, err)
		assert.False(t, c.Hidden, sub)
	}
}

type setCall struct {
	p    firewall.PortProto
	open bool
}

type fakeFirewall struct {
	view      ports.View
	viewErr   error
	setErr    error
	sets      []setCall
	locked    *bool
	refreshed int
	added     []int
	refErr    error
}

func (f *fakeFirewall) Ports(context.Context) (ports.View, error) { return f.view, f.viewErr }

func (f *fakeFirewall) SetPort(_ context.Context, p firewall.PortProto, open bool) error {
	if f.locked != nil && !*f.locked {
		panic("SetPort without the lock")
	}
	f.sets = append(f.sets, setCall{p, open})
	return f.setErr
}

func (f *fakeFirewall) Refresh(context.Context) ([]int, error) {
	if f.locked != nil && !*f.locked {
		panic("Refresh without the lock")
	}
	f.refreshed++
	return f.added, f.refErr
}

// runFirewall runs "basalith firewall args..." as root with the fake service
// and a free lock; it returns the exit code, stdout and stderr.
func runFirewall(t *testing.T, svc *fakeFirewall, deps Deps, args ...string) (int, string, string) {
	t.Helper()
	old := firewallRefreshDelay
	firewallRefreshDelay = 0
	t.Cleanup(func() { firewallRefreshDelay = old })
	var out, errb bytes.Buffer
	deps.Out, deps.Err = &out, &errb
	if deps.IsRoot == nil {
		deps.IsRoot = func() bool { return true }
	}
	if deps.Firewall == nil {
		deps.Firewall = func() (FirewallService, func(), error) { return svc, func() {}, nil }
	}
	if deps.Lock == nil {
		locked := false
		svc.locked = &locked
		deps.Lock = func(context.Context, time.Duration) (func(), error) {
			locked = true
			return func() { locked = false }, nil
		}
	}
	root := NewRootCommand(deps)
	root.SetArgs(append([]string{"firewall"}, args...))
	code := Run(context.Background(), root)
	return code, out.String(), errb.String()
}

func TestFirewallList(t *testing.T) {
	svc := &fakeFirewall{view: ports.View{
		Mode: "nftables",
		Open: []ports.Entry{
			{Port: 22, Proto: "tcp", Program: "sshd", Origin: ports.OriginSSHOld, Command: "sudo basalith firewall close 22/tcp"},
			{Port: 443, Proto: "tcp", Program: "nginx", Origin: ports.OriginKept, Command: "sudo basalith firewall close 443/tcp"},
			{Port: 2222, Proto: "tcp", Program: "sshd", Origin: ports.OriginSSH},
		},
		Docker:  []ports.Entry{{Port: 8080, Proto: "tcp", Program: "docker-proxy", Origin: ports.OriginDocker}},
		Blocked: []ports.Entry{{Port: 51820, Proto: "udp", Program: "", Command: "sudo basalith firewall open 51820/udp"}},
	}}
	code, out, _ := runFirewall(t, svc, Deps{})
	require.Equal(t, 0, code)
	assert.Equal(t, `Open to the outside
  22/tcp    sshd   SSH, no longer used by sshd
    sudo basalith firewall close 22/tcp
  443/tcp   nginx  kept open
    sudo basalith firewall close 443/tcp
  2222/tcp  sshd   SSH

Published by Docker
  8080/tcp  docker-proxy  published by Docker

Listening, blocked by the firewall
  51820/udp  -
    sudo basalith firewall open 51820/udp
`, out)
}

func TestFirewallList_EmptyAndNote(t *testing.T) {
	svc := &fakeFirewall{view: ports.View{Mode: "ufw", Note: "UFW lets every port in by default: nothing is blocked."}}
	code, out, _ := runFirewall(t, svc, Deps{})
	require.Equal(t, 0, code)
	assert.Equal(t, `Open to the outside
  none

Published by Docker
  none

Listening, blocked by the firewall
  none

UFW lets every port in by default: nothing is blocked.
`, out)
}

// A note with a command: the command on its own line, indented like the
// commands of the lists.
func TestFirewallList_NoteCommand(t *testing.T) {
	svc := &fakeFirewall{view: ports.View{Mode: "nftables",
		Note:        "Basalith's firewall table is not loaded: nothing is filtered right now. To load it:",
		NoteCommand: "sudo systemctl restart basalith-firewall.service"}}
	code, out, _ := runFirewall(t, svc, Deps{})
	require.Equal(t, 0, code)
	assert.True(t, strings.HasSuffix(out, "\nBasalith's firewall table is not loaded: nothing is filtered right now. To load it:\n"+
		"    sudo systemctl restart basalith-firewall.service\n"), out)
}

func TestFirewall_NeedsRoot(t *testing.T) {
	for _, args := range [][]string{{}, {"open", "443"}, {"close", "443"}, {"refresh"}} {
		svc := &fakeFirewall{}
		code, _, errOut := runFirewall(t, svc, Deps{IsRoot: func() bool { return false }}, args...)
		assert.Equal(t, 1, code, args)
		assert.Contains(t, errOut, "sudo basalith firewall", args)
		assert.Empty(t, svc.sets)
		assert.Zero(t, svc.refreshed)
	}
}

func TestFirewallOpen(t *testing.T) {
	svc := &fakeFirewall{}
	code, out, _ := runFirewall(t, svc, Deps{}, "open", "51820/udp")
	require.Equal(t, 0, code)
	assert.Equal(t, []setCall{{firewall.PortProto{Port: 51820, Proto: "udp"}, true}}, svc.sets)
	assert.Equal(t, "51820/udp is open.\n", out)

	svc = &fakeFirewall{}
	code, out, _ = runFirewall(t, svc, Deps{}, "open", "443")
	require.Equal(t, 0, code)
	assert.Equal(t, []setCall{{firewall.PortProto{Port: 443, Proto: "tcp"}, true}}, svc.sets)
	assert.Equal(t, "443/tcp is open.\n", out)
}

func TestFirewallClose(t *testing.T) {
	svc := &fakeFirewall{}
	code, out, _ := runFirewall(t, svc, Deps{}, "close", "443/tcp")
	require.Equal(t, 0, code)
	assert.Equal(t, []setCall{{firewall.PortProto{Port: 443, Proto: "tcp"}, false}}, svc.sets)
	assert.Equal(t, "443/tcp is closed.\n", out)
}

func TestFirewallOpenClose_BadPort(t *testing.T) {
	for _, args := range [][]string{{"open", "0"}, {"close", "70000"}, {"open", "443/icmp"}, {"open"}, {"close", "1", "2"}} {
		svc := &fakeFirewall{}
		code, _, _ := runFirewall(t, svc, Deps{}, args...)
		assert.Equal(t, 1, code, args)
		assert.Empty(t, svc.sets, args)
	}
}

// Nothing to do: said, exit 0.
func TestFirewallOpenClose_NoChange(t *testing.T) {
	svc := &fakeFirewall{setErr: install.ErrPortAlreadyOpen}
	code, out, _ := runFirewall(t, svc, Deps{}, "open", "443")
	assert.Equal(t, 0, code)
	assert.Equal(t, "443/tcp is already open.\n", out)

	svc = &fakeFirewall{setErr: install.ErrPortNotOpen}
	code, out, _ = runFirewall(t, svc, Deps{}, "close", "51820/udp")
	assert.Equal(t, 0, code)
	assert.Equal(t, "51820/udp is not open.\n", out)
}

func TestFirewallOpenClose_Refused(t *testing.T) {
	svc := &fakeFirewall{setErr: &install.StepError{Cause: "5432/tcp is the Postgres port: Postgres is never opened to the Internet."}}
	code, out, errOut := runFirewall(t, svc, Deps{}, "open", "5432")
	assert.Equal(t, 1, code)
	assert.Empty(t, out)
	assert.Equal(t, "Error: 5432/tcp is the Postgres port: Postgres is never opened to the Internet.\n", errOut)

	svc = &fakeFirewall{setErr: &install.StepError{Cause: "nftables refused the firewall rules: nothing was applied.", Fix: "Look at the log."}}
	code, _, errOut = runFirewall(t, svc, Deps{}, "close", "443")
	assert.Equal(t, 1, code)
	assert.Equal(t, "Error: nftables refused the firewall rules: nothing was applied.\nLook at the log.\n", errOut)
}

// Another Basalith command holds the lock: the usual refusal, nothing done.
func TestFirewallOpenClose_Busy(t *testing.T) {
	for _, args := range [][]string{{"open", "443"}, {"close", "443"}, {"refresh"}} {
		svc := &fakeFirewall{}
		deps := Deps{Lock: func(context.Context, time.Duration) (func(), error) { return nil, upgrade.ErrBusy }}
		code, _, errOut := runFirewall(t, svc, deps, args...)
		assert.Equal(t, 1, code, args)
		assert.Contains(t, errOut, upgrade.ErrBusy.Error(), args)
		assert.Empty(t, svc.sets)
		assert.Zero(t, svc.refreshed)
	}
}

// The list does not take the lock: it only reads.
func TestFirewallList_NoLock(t *testing.T) {
	svc := &fakeFirewall{}
	deps := Deps{Lock: func(context.Context, time.Duration) (func(), error) { return nil, upgrade.ErrBusy }}
	code, _, _ := runFirewall(t, svc, deps)
	assert.Equal(t, 0, code)
}

func TestFirewallList_Error(t *testing.T) {
	svc := &fakeFirewall{viewErr: errors.New("ss failed")}
	code, _, errOut := runFirewall(t, svc, Deps{})
	assert.Equal(t, 1, code)
	assert.Equal(t, "Error: ss failed\n", errOut)
}

func TestFirewallRefresh(t *testing.T) {
	svc := &fakeFirewall{added: []int{2222}}
	code, out, _ := runFirewall(t, svc, Deps{}, "refresh")
	require.Equal(t, 0, code)
	assert.Equal(t, 1, svc.refreshed)
	assert.Equal(t, "SSH port 2222 added to the firewall.\n", out)

	svc = &fakeFirewall{added: []int{2222, 2223}}
	_, out, _ = runFirewall(t, svc, Deps{}, "refresh")
	assert.Equal(t, "SSH ports 2222, 2223 added to the firewall.\n", out)

	svc = &fakeFirewall{}
	code, out, _ = runFirewall(t, svc, Deps{}, "refresh")
	assert.Equal(t, 0, code)
	assert.Equal(t, "No new SSH port.\n", out)
}

// A failure keeps the old table: printed, exit 1.
func TestFirewallRefresh_Failure(t *testing.T) {
	svc := &fakeFirewall{refErr: &firewall.Error{Cause: "nftables refused the new rules: the old ones stay in place."}}
	code, _, errOut := runFirewall(t, svc, Deps{}, "refresh")
	assert.Equal(t, 1, code)
	assert.Equal(t, "Error: nftables refused the new rules: the old ones stay in place.\n", errOut)
}

// Several saves in a row: started by the path unit, refresh waits, then reads
// once. The wait stops with the command.
func TestFirewallRefresh_DelayCanceled(t *testing.T) {
	old := firewallRefreshDelay
	firewallRefreshDelay = time.Hour
	t.Cleanup(func() { firewallRefreshDelay = old })
	svc := &fakeFirewall{}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	root := NewRootCommand(Deps{Out: io.Discard, Err: io.Discard, IsRoot: func() bool { return true },
		FromTimer: func() bool { return true },
		Firewall:  func() (FirewallService, func(), error) { return svc, func() {}, nil }})
	root.SetArgs([]string{"firewall", "refresh"})
	code := Run(ctx, root)
	assert.Equal(t, 130, code)
	assert.Zero(t, svc.refreshed)
}

// Typed by a person (not started by systemd): no wait.
func TestFirewallRefresh_NoDelayByHand(t *testing.T) {
	old := firewallRefreshDelay
	firewallRefreshDelay = time.Hour
	t.Cleanup(func() { firewallRefreshDelay = old })
	svc := &fakeFirewall{}
	done := make(chan int, 1)
	go func() {
		root := NewRootCommand(Deps{Out: io.Discard, Err: io.Discard, IsRoot: func() bool { return true },
			FromTimer: func() bool { return false },
			Firewall:  func() (FirewallService, func(), error) { return svc, func() {}, nil }})
		root.SetArgs([]string{"firewall", "refresh"})
		done <- Run(context.Background(), root)
	}()
	select {
	case code := <-done:
		assert.Equal(t, 0, code)
		assert.Equal(t, 1, svc.refreshed)
	case <-time.After(10 * time.Second):
		t.Fatal("refresh waited without being started by systemd")
	}
}

// Started by systemd, refresh is never retried: it waits for the lock as long
// as it takes (a long install or update), never gives up. By hand, the
// bounded wait stays.
func TestFirewallRefresh_LockWait(t *testing.T) {
	for _, c := range []struct {
		systemd bool
		want    time.Duration
	}{{true, upgrade.WaitForever}, {false, firewallRefreshWait}} {
		var got time.Duration
		deps := Deps{FromTimer: func() bool { return c.systemd },
			Lock: func(_ context.Context, wait time.Duration) (func(), error) { got = wait; return func() {}, nil }}
		code, _, _ := runFirewall(t, &fakeFirewall{}, deps, "refresh")
		require.Equal(t, 0, code)
		assert.Equal(t, c.want, got, "systemd=%v", c.systemd)
	}
}
