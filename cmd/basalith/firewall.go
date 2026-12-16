package main

import (
	"context"
	"os"

	"github.com/basalith/basalith/internal/cli"
	"github.com/basalith/basalith/internal/firewall"
	"github.com/basalith/basalith/internal/install"
	"github.com/basalith/basalith/internal/ports"
	"github.com/basalith/basalith/internal/system"
)

// firewallService connects "basalith firewall" to the machine's installer.
type firewallService struct{ i *install.Installer }

func (s firewallService) Ports(ctx context.Context) (ports.View, error) {
	return s.i.FirewallPorts(ctx)
}

func (s firewallService) SetPort(ctx context.Context, p firewall.PortProto, open bool) error {
	return s.i.SetFirewallPort(ctx, p, open)
}

func (s firewallService) Refresh(ctx context.Context) ([]int, error) {
	return s.i.RefreshFirewall(ctx)
}

// openFirewall prepares the installer for "basalith firewall". Its progress
// (commands run) goes to the install log, except under systemd ("firewall
// refresh", started by the path unit): it goes to the error output, in the
// unit's log. The command holds the common lock.
func openFirewall() (cli.FirewallService, func(), error) {
	if fromTimer() {
		return firewallService{newInstaller(os.Stderr, nil)}, func() {}, nil
	}
	logFile, err := install.OpenLog(system.Files{})
	if err != nil {
		return nil, nil, err
	}
	return firewallService{newInstaller(logFile, nil)}, func() { _ = logFile.Close() }, nil
}
