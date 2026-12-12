package install

import (
	"context"
	"errors"
	"slices"

	"github.com/basalith/basalith/internal/config"
	"github.com/basalith/basalith/internal/firewall"
	"github.com/basalith/basalith/internal/hostcheck"
	"github.com/basalith/basalith/internal/modules"
	"github.com/basalith/basalith/internal/ports"
)

// ErrPortAlreadyOpen and ErrPortNotOpen: SetFirewallPort has nothing to
// change. Nothing was written nor loaded.
var (
	ErrPortAlreadyOpen = errors.New("the port is already open")
	ErrPortNotOpen     = errors.New("the port is not open")
)

// MsgFirewallOff: open and close refuse while the firewall module is off.
const MsgFirewallOff = "The firewall is managed outside Basalith. To let Basalith manage it: sudo basalith module enable firewall"

// FirewallPorts reads the three port lists of "basalith firewall" (the same
// as the console's Ports page), with the settings of basalith.conf. Read only.
func (i *Installer) FirewallPorts(ctx context.Context) (ports.View, error) {
	b, err := i.base()
	if err != nil {
		return ports.View{}, err
	}
	set, err := parseSettings(withLegacy(b.conf, b.st))
	if err != nil {
		return ports.View{}, &StepError{Cause: "basalith.conf is invalid: " + err.Error() + ".", Fix: confFix}
	}
	return ports.Collect(ctx, i.Host, i.Runner, i.Files, set)
}

// SetFirewallPort opens or closes p ("basalith firewall open|close"): it
// changes the list of kept ports (BASALITH_FIREWALL_EXTRA_PORTS), then
// reloads the rules with the usual safety net (nftables: rollback timer and
// SSH probe; UFW: only the rules commented "basalith" are added or removed),
// and only then writes basalith.conf and the settings digest. The caller
// holds the common lock.
//
// Refused: the firewall module off, a basalith.conf edited and not applied,
// Postgres and the console (open), an SSH port sshd uses now and the ports
// of Basalith (close). Closing an SSH port sshd no longer uses removes it
// from the saved SSH ports: it is the only way one goes away. Opening an SSH
// port sshd uses but the rules do not open yet reloads them with it, without
// listing it in basalith.conf. With UFW, a user DENY or REJECT rule placed
// before Basalith's keeps an opened port closed: the port is recorded, and
// an error says so.
func (i *Installer) SetFirewallPort(ctx context.Context, p firewall.PortProto, open bool) error {
	b, cur, err := i.moduleBase()
	if err != nil {
		return err
	}
	if !cur.Modules.On(modules.Firewall) {
		return &StepError{Cause: MsgFirewallOff}
	}
	d := cur.WithDefaultPorts()
	tcp := p.Proto == "tcp"
	if open && tcp {
		switch p.Port {
		case d.PostgresPort:
			return &StepError{Cause: p.String() + " is the Postgres port: Postgres is never opened to the Internet."}
		case d.ConsolePort:
			return &StepError{Cause: p.String() + " is the console port: the console is never opened to the Internet."}
		}
	}
	// found false: 22 is only a guess, and is refused like a port in use.
	sshNow, found, err := hostcheck.FindSSHPorts(ctx, i.Runner, i.Files)
	if err != nil {
		return err
	}
	if !open && tcp && slices.Contains(sshNow, p.Port) {
		return &StepError{Cause: p.String() + " is an SSH port in use: closing it would cut your access."}
	}
	if !open && tcp && basalithPort(d, p.Port) {
		return &StepError{Cause: "Basalith uses " + p.String() + "."}
	}
	mode, err := firewall.Mode(ctx, i.Runner)
	if err != nil {
		return err
	}
	saved, err := savedSSH(i.Files, d.PostgresPort, d.ConsolePort)
	if err != nil {
		// Without them, the reload would drop the saved SSH ports.
		return &StepError{Cause: firewall.SpecPath + " is unreadable: its SSH ports would be lost.",
			Fix: "Run sudo basalith install again: it writes the file again. Then run this command again."}
	}
	if !open && tcp && !found && slices.Contains(saved, p.Port) {
		// sshd not read: a saved SSH port may be the one it uses now.
		return &StepError{Cause: p.String() + " may be your SSH port: the SSH ports could not be detected, so it stays open.",
			Fix: "Check that sshd is running (sudo sshd -T | grep -i ^port), then run sudo basalith firewall close " + p.String() + " again."}
	}
	var ufwAllowed, ufwOurs []firewall.PortProto
	if mode == "ufw" {
		if ufwAllowed, ufwOurs, err = firewall.UFWAllowed(ctx, i.Runner); err != nil {
			return err
		}
	}

	next := cur
	list := &next.ExtraPorts
	if !tcp {
		list = &next.ExtraUDPPorts
	}
	listed := slices.Contains(*list, p.Port)
	// saved: the SSH ports the loaded rules open (nftables mode only).
	inSaved := tcp && slices.Contains(saved, p.Port)
	changed := false
	// sshPort: a port sshd uses now. A guess (22, found false) is not one.
	sshPort := found && tcp && slices.Contains(sshNow, p.Port)
	if open {
		switch {
		case !found && tcp && slices.Contains(sshNow, p.Port):
			// The guess is in every reload already: nothing to change.
			return ErrPortAlreadyOpen
		case sshPort && mode == "ufw":
			// SSH stays with the user's UFW rules: Basalith never opens it.
			if slices.Contains(ufwAllowed, p) {
				return ErrPortAlreadyOpen
			}
			return &StepError{Cause: p.String() + " is an SSH port: in UFW mode, SSH stays with your UFW rules.",
				Fix: "Run sudo ufw allow " + p.String() + "."}
		case listed || (tcp && (inSaved || basalithPort(d, p.Port))):
			return ErrPortAlreadyOpen
		}
		// nftables: an SSH port sshd uses but the rules do not open yet
		// (refresh not run) is added by the reload below (ssh = sshNow ∪
		// saved), without being listed in basalith.conf.
		if !sshPort {
			*list = append(slices.Clone(*list), p.Port)
			slices.Sort(*list)
			changed = true
		}
	} else {
		// IP mode: 80 is no longer Basalith's, but rules loaded by a
		// version before may still open it: closing it reloads them.
		httpLoaded := false
		if p == http80 && closesHTTP(d) && mode != "ufw" {
			if httpLoaded, err = i.rulesOpenHTTP(ctx); err != nil {
				return err
			}
		}
		if !listed && !inSaved && !httpLoaded && !slices.Contains(ufwOurs, p) {
			return ErrPortNotOpen
		}
		*list = slices.DeleteFunc(slices.Clone(*list), func(n int) bool { return n == p.Port })
		changed = listed
		if tcp {
			saved = slices.DeleteFunc(saved, func(n int) bool { return n == p.Port })
		}
	}

	if mode == "nftables" {
		filtering, err := firewall.Filtering(ctx, i.Runner)
		if err != nil {
			return err
		}
		if !filtering && !firewall.Saved(i.Files) {
			return &StepError{Cause: "The Basalith firewall is not loaded: loading it now would close the services already running.",
				Fix: "Run sudo basalith install: it keeps every open port and loads the firewall. Then run this command again."}
		}
	}

	verb := "close"
	if open {
		verb = "open"
	}
	cmd := "sudo basalith firewall " + verb + " " + p.String()
	i.logf("%s", cmd)
	// IP mode: rules loaded by a version before may open 80 for a site
	// already running on it (the update did not run yet): it is kept, unless
	// this command closes it.
	var closing []firewall.PortProto
	if !open {
		closing = []firewall.PortProto{p}
	}
	if k, err := i.keepHTTP(ctx, &next, closing); err != nil {
		return &StepError{Cause: "Cannot check whether a program is using port 80: " + shortErr(err) + ".",
			Fix: "Check that ss (iproute2) and nft work (sudo ss -ltnup, sudo nft list tables), then run " + cmd + " again."}
	} else if k != nil {
		i.logf("   %s", KeepHTTPLine(*k))
		changed = true
	}
	ssh := append(slices.Clone(sshNow), saved...)
	slices.Sort(ssh)
	spec := ports.SpecOf(next, slices.Compact(ssh))
	spec.SSHGuessed = !found
	spec.ProbePort = sshNow[0]
	_, _, spec.Tailscale = hostcheck.Tailscale(ctx, i.Runner)
	h := i.hooks.withDefaults()
	rep, err := firewall.ApplyReport(ctx, i.Runner, i.Files, spec, h.sshProbe(sshNow[0]))
	if err != nil && rep.Loaded {
		// The rules are confirmed and stay loaded with firewall.json: only
		// a unit failed. basalith.conf must follow them, otherwise the
		// next update would silently undo the change. The fix of the
		// units error (sudo basalith install again) stays as it is.
		se := toStepError(err, nil)
		i.logf("   rules loaded, but: %s", se.Cause)
		if changed {
			if confErr, stateErr := i.putKeys(b, next, []string{config.KeyExtraPorts}); confErr != nil || stateErr != nil {
				return &StepError{Cause: se.Cause + " The port list could not be saved either (" + errors.Join(confErr, stateErr).Error() + ").",
					Fix: "Run sudo basalith install again."}
			}
		}
		return se
	}
	if err != nil {
		se := toStepError(err, nil)
		se.Fix = retargetFix(se.Fix, "run "+cmd+" again")
		i.logf("   failed: %s", se.Cause)
		return se
	}
	if !open && rep.StaleKept {
		return &StepError{Cause: "The SSH ports were not found: the Basalith UFW rule of " + p.String() + " is kept, so as not to risk cutting SSH.",
			Fix: "Remove it yourself: sudo ufw status numbered, then sudo ufw delete <number>."}
	}
	if !changed {
		// Only the SSH ports of the rules changed (an old SSH port closed,
		// a new one opened, or a UFW rule): basalith.conf stays as it is.
		i.logf("   done")
		return nil
	}
	if confErr, stateErr := i.putKeys(b, next, []string{config.KeyExtraPorts}); confErr != nil {
		return &StepError{Cause: "The firewall rules are loaded, but basalith.conf could not be written (" + confErr.Error() + "): the next sudo basalith install will put the old port list back.",
			Fix: "Run " + cmd + " again."}
	} else if stateErr != nil {
		return &StepError{Cause: "The firewall rules are loaded and basalith.conf is written, but the install state could not be saved (" + stateErr.Error() + ").",
			Fix: "Run sudo basalith install: it applies the new list."}
	}
	denied := rep.Denied
	if !tcp {
		denied = rep.DeniedUDP
	}
	if open && slices.Contains(denied, p.Port) {
		i.logf("   refused by a UFW DENY or REJECT rule")
		return &StepError{Cause: p.String() + " is recorded, but your UFW rule (DENY or REJECT), placed before Basalith's, refuses it: " + p.String() + " stays closed.",
			Fix: "See your rules with sudo ufw status numbered, and delete that rule if the port must be open."}
	}
	i.logf("   done")
	return nil
}

// basalithPort says whether Basalith opens port for itself: the pooler, the
// cache (cache module) and 80 (certificate module with a domain).
func basalithPort(d config.Settings, port int) bool {
	return port == d.PoolerPort ||
		(d.Modules.On(modules.Cache) && port == d.CachePort) ||
		(!closesHTTP(d) && port == 80)
}

// RefreshFirewall adds the SSH ports sshd uses now to the saved rules and
// loads them without probe ("basalith firewall refresh"); it never removes
// one. Ports that are only a guess add nothing (hostcheck.CandidateSSHPorts). Only in nftables mode: with
// UFW, SSH stays with the user's rules. It returns the ports added.
func (i *Installer) RefreshFirewall(ctx context.Context) ([]int, error) {
	mode, err := firewall.Mode(ctx, i.Runner)
	if err != nil || mode != "nftables" {
		return nil, err
	}
	// Every source (sshd -T, the ssh.socket drop-ins): the path unit fires
	// before sshd or systemd takes the new port.
	found, err := hostcheck.CandidateSSHPorts(ctx, i.Runner, i.Files)
	if err != nil || len(found) == 0 {
		return nil, err
	}
	added, err := firewall.Refresh(ctx, i.Runner, i.Files, found)
	if len(added) > 0 {
		i.logf("firewall refresh: SSH ports added: %s", firewall.JoinPorts(added))
	}
	return added, err
}
