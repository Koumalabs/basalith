package install

import (
	"context"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/basalith/basalith/internal/cachesetup"
	"github.com/basalith/basalith/internal/certfile"
	"github.com/basalith/basalith/internal/config"
	"github.com/basalith/basalith/internal/firewall"
	"github.com/basalith/basalith/internal/hostcheck"
	"github.com/basalith/basalith/internal/modules"
	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/units"
)

// ModuleOptions are the options of "basalith module enable|disable":
// the provided certificate (disable certificate) and the ACME authority (tests,
// Pebble; empty: Let's Encrypt).
type ModuleOptions struct {
	CertFile, KeyFile string
	ACMEDirectory     string
	ACMECACert        []byte
}

// ModulePlan says what a module change will do, before doing it.
type ModulePlan struct {
	Module modules.Name
	Enable bool
	// Noop: the module is already in the wanted state, nothing to do.
	Noop bool
	// StrongConfirm: the confirmation is typed in full (disabling the
	// firewall: SSH is no longer protected by Basalith; disabling the cache:
	// its users are deleted). ConfirmPhrase is what to type; empty: the
	// module name.
	StrongConfirm bool
	ConfirmPhrase string
	// Confirmation is what the user typed, filled by the caller. Disabling
	// the cache is refused unless it is CacheRemovePhrase.
	Confirmation string
	// Actions: what Basalith will do; Expect: what the user
	// takes care of afterwards.
	Actions, Expect []string
	// Keep: the ports that stay open when the table starts filtering
	// (enable firewall); ClosePorts: those of Keep the user chose to close.
	// Every other one is added to the extra lists.
	Keep       []Keep
	ClosePorts []firewall.PortProto
	// Reserved: the programs on the Postgres or console port,
	// closed with no question possible (enable firewall).
	Reserved []Reserved
	// CertFile, KeyFile: the provided certificate, written to basalith.conf
	// (disable certificate); empty: those of the configuration.
	CertFile, KeyFile string

	// acme: the ACME authority of the options (tests, Pebble). Only PlanModule
	// fills it: a plan built another way uses Let's Encrypt.
	acme ModuleOptions
}

// CacheRemovePhrase is typed to disable the cache module: Valkey and every
// cache user are deleted.
const CacheRemovePhrase = "remove cache"

// errPendingEdit: basalith.conf changed since the last installation;
// replaying the steps of a single module would apply the rest halfway.
var errPendingEdit = &StepError{
	Cause: "basalith.conf was modified since the last installation.",
	Fix:   "First run sudo basalith install again to apply it, then run this command again.",
}

// errChangeUnfinished: the last run that redid steps
// (installation, update or module) stopped before the end; the digest
// was left cleared.
var errChangeUnfinished = &StepError{
	Cause: "The last module or settings change did not finish.",
	Fix:   errPendingEdit.Fix,
}

// moduleBase reads the state and basalith.conf, and refuses an installation that is not
// finished or a basalith.conf that was modified and not applied yet. Read only.
func (i *Installer) moduleBase() (baseline, config.Settings, error) {
	b, err := i.base()
	if err != nil {
		return baseline{}, config.Settings{}, err
	}
	for n := range steps {
		if !b.st.IsDone(n + 1) {
			return baseline{}, config.Settings{}, errUnfinished
		}
	}
	if b.st.SettingsDigest == "" {
		return baseline{}, config.Settings{}, errChangeUnfinished
	}
	cur, err := parseSettings(withLegacy(b.conf, b.st))
	if err != nil || cur.Digest() != b.st.SettingsDigest {
		return baseline{}, config.Settings{}, errPendingEdit
	}
	return b, cur, nil
}

// edit writes the plan's change into the basalith.conf values: the module key
// and the provided certificate given. The ports kept open are added by
// prepare (keepOpen).
func (p ModulePlan) edit(conf map[string]string) {
	conf[p.Module.Key()] = onOff(p.Enable)
	if p.CertFile != "" {
		conf[config.KeyTLSCertFile] = p.CertFile
	}
	if p.KeyFile != "" {
		conf[config.KeyTLSKeyFile] = p.KeyFile
	}
}

// moduleSettings returns the settings basalith.conf would have with the plan's
// change, without writing anything; a change that would make it invalid is refused.
func moduleSettings(b baseline, cur config.Settings, p ModulePlan) (config.Settings, error) {
	conf := maps.Clone(b.conf)
	p.edit(conf)
	next, err := parseSettings(withLegacy(conf, b.st))
	if err != nil {
		return config.Settings{}, &StepError{Cause: "This change would make basalith.conf invalid: " + err.Error() + ".",
			Fix: "Fix the setting in question in " + config.DefaultFile + ", apply it with sudo basalith install, then run this command again."}
	}
	return next, nil
}

// PlanModule says what enabling or disabling the module would do, and checks its
// prerequisites, without writing anything or running anything that changes the machine.
func (i *Installer) PlanModule(ctx context.Context, name modules.Name, enable bool, o ModuleOptions) (ModulePlan, error) {
	p := ModulePlan{Module: name, Enable: enable, acme: o,
		CertFile: strings.TrimSpace(o.CertFile), KeyFile: strings.TrimSpace(o.KeyFile)}
	if name != modules.Certificate || enable {
		p.CertFile, p.KeyFile = "", ""
	}
	b, cur, err := i.moduleBase()
	if err != nil {
		return p, err
	}
	if cur.Modules.On(name) == enable {
		p.Noop = true
		return p, nil
	}
	if name == modules.Certificate && !enable {
		if (p.CertFile == "" && cur.TLSCertFile == "") || (p.KeyFile == "" && cur.TLSKeyFile == "") {
			return p, &StepError{Cause: "Without the certificate module, Basalith serves your own certificate: you must provide it, with its key.",
				Fix: "Run again with --cert (full certificate, chain included) and --key, for example: sudo basalith module disable certificate --cert /etc/letsencrypt/live/" + cur.PublicHost + "/fullchain.pem --key /etc/letsencrypt/live/" + cur.PublicHost + "/privkey.pem"}
		}
	}
	next, err := moduleSettings(b, cur, p)
	if err != nil {
		return p, err
	}
	info := modules.DescribeAt(name, next.UpdatesHour)
	if name == modules.Certificate && IPMode(next) {
		// No domain: no Let's Encrypt, nothing on port 80.
		info.WhenOn = "a self-signed certificate for the IP address, renewed by Basalith"
	}
	if enable {
		p.Actions = append(p.Actions, "Basalith enables the "+string(name)+" module: "+info.WhenOn+".")
	} else {
		p.Actions = append(p.Actions, "Basalith disables the "+string(name)+" module: "+info.WhenOff+".")
		if e := next.Expect(name, nil); e != modules.NothingToDo {
			p.Expect = append(p.Expect, capitalize(e)+".")
		}
	}

	switch {
	case name == modules.Certificate && !enable:
		if _, err := certfile.Check(i.Files, next.TLSCertFile, next.TLSKeyFile, next.PublicHost, i.now()); err != nil {
			return p, err
		}
		if closesHTTP(cur) {
			// IP mode: a self-signed certificate, renewed without Let's
			// Encrypt and without port 80.
			p.Actions = append(p.Actions, "The provided certificate is copied for PgBouncer, which reloads it without cutting connections; the automatic renewal is stopped.")
			break
		}
		p.Actions = append(p.Actions, "The provided certificate is copied for PgBouncer, which reloads it without cutting connections; the Let's Encrypt renewal is stopped.")
		if cur.Modules.On(modules.Firewall) && !slices.Contains(cur.ExtraPorts, httpPort) {
			p.Actions = append(p.Actions, "Port 80 is closed again.")
		}
	case name == modules.Certificate && enable && closesHTTP(next):
		// IP mode: Basalith makes the certificate itself, nothing listens
		// on 80 and Let's Encrypt is never called.
		p.Actions = append(p.Actions, "A self-signed certificate for "+next.PublicHost+" replaces yours; PgBouncer reloads it without cutting connections.")
	case name == modules.Certificate && enable:
		program, busy, err := i.Host.Holder(ctx, httpPort)
		if err != nil {
			return p, &StepError{Cause: "Cannot list the listening ports (ss): " + shortErr(err) + ".",
				Fix: "Install iproute2 (sudo apt-get install iproute2), then run again."}
		}
		if busy {
			// Never "stop it": the program is the user's; the module stays off.
			return p, &StepError{Cause: program + " is listening on 80, wanted by " + hostcheck.WhatLetsEncrypt + ".",
				Fix: "Let's Encrypt needs port 80 for the certificate: to keep your program on it, leave the certificate module off; Basalith goes on serving your own certificate (--cert, --key)."}
		}
		if cur.Modules.On(modules.Firewall) {
			p.Actions = append(p.Actions, "Port 80 is opened, then Let's Encrypt is tested: if it cannot reach this server, everything is put back as before.")
		}
		p.Actions = append(p.Actions, "The Let's Encrypt certificate replaces yours; PgBouncer reloads it without cutting connections.")
	case name == modules.Firewall && enable:
		_, found, err := hostcheck.FindSSHPorts(ctx, i.Runner, i.Files)
		if err != nil {
			return p, err
		}
		if !found {
			return p, &StepError{Cause: "The SSH ports of this server cannot be found: the Basalith firewall could cut SSH.",
				Fix: "Check that sshd is running (sudo systemctl status ssh) and that sudo sshd -T gives its port, then run again."}
		}
		ufw, err := i.ufwActive(ctx)
		if err != nil {
			return p, err
		}
		if ufw {
			p.Actions = append(p.Actions, UFWNotice)
			break
		}
		keep, reserved, err := i.scanPorts(ctx, next)
		if err != nil {
			return p, err
		}
		p.Keep, p.Reserved = keep, reserved
	case name == modules.Firewall && !enable:
		p.StrongConfirm = true
		if err := i.ufwKeepsOpen(ctx, cur, "sudo basalith module disable firewall"); err != nil {
			return p, err
		}
	case name == modules.Cache && enable:
		port := strconv.Itoa(next.CachePort)
		program, busy, err := i.Host.Holder(ctx, next.CachePort)
		if err != nil {
			return p, &StepError{Cause: "Cannot list the listening ports (ss): " + shortErr(err) + ".",
				Fix: "Install iproute2 (sudo apt-get install iproute2), then run again."}
		}
		if busy && program != cacheProgram {
			return p, &StepError{Cause: program + " is listening on " + port + ": the cache needs this port.",
				Fix: "To keep it, choose another port for the cache (" + config.KeyCachePort + " in " + config.DefaultFile + ") and apply it with sudo basalith install, then run sudo basalith module enable cache again."}
		}
		p.Actions = append(p.Actions, "Valkey starts on port "+port+", over TLS with the pooler's certificate.")
		if cur.Modules.On(modules.Firewall) {
			ufw, err := i.ufwActive(ctx)
			if err != nil {
				return p, err
			}
			if ufw {
				p.Actions = append(p.Actions, "Port "+port+" is opened in UFW: "+UFWCacheNotice(next.CachePort)+".")
			} else {
				p.Actions = append(p.Actions, "Port "+port+" is opened, with at most 30 new connections per second per IP address (burst of 60).")
			}
		}
		if cur.Modules.On(modules.Protection) {
			p.Actions = append(p.Actions, "fail2ban watches port "+port+": 5 logins refused in 10 minutes ban the IP address from the cache for an hour, longer each time.")
		}
		p.Expect = append(p.Expect, "Open "+port+"/tcp in your hosting provider's firewall, then check it from your computer: nc -vz "+next.PublicHost+" "+port+".")
	case name == modules.Cache && !enable:
		p.StrongConfirm, p.ConfirmPhrase = true, CacheRemovePhrase
		p.Actions = append(p.Actions, "The Valkey container is removed and every cache user is deleted ("+cachesetup.ACLDir+"): the applications lose their cache and their REDIS_URL stops working.")
		if cur.Modules.On(modules.Firewall) {
			p.Actions = append(p.Actions, "Port "+strconv.Itoa(cur.CachePort)+" is closed.")
		}
	case name == modules.Alerts && enable:
		if len(i.alertChannels()) == 0 {
			return p, &StepError{Cause: "No alert channel is configured.",
				Fix: "Run sudo basalith alerts configure telegram (or discord), then run again."}
		}
	}
	return p, nil
}

// ufwKeepsOpen refuses to disable the firewall with UFW active as long as a
// user rule does not open every port Basalith opens there (the
// pooler, 80 with the certificate module, the ports list): without the
// "basalith" rules, UFW would close them right away and cut the apps.
// again is the command to run again once the rules are in place. The same
// check serves "module disable firewall" and install or upgrade when
// the module goes from on to off (offFirewallCheck).
func (i *Installer) ufwKeepsOpen(ctx context.Context, s config.Settings, again string) error {
	ufw, err := i.ufwActive(ctx)
	if err != nil || !ufw {
		return err
	}
	ssh, err := hostcheck.SSHPorts(ctx, i.Runner, i.Files)
	if err != nil {
		return err
	}
	spec := firewall.Spec{SSHPorts: ssh, PoolerPort: s.PoolerPort, ExtraPorts: s.ExtraPorts, ExtraUDPPorts: s.ExtraUDPPorts,
		CloseHTTP: closesHTTP(s), CachePort: cachePort(s)}
	ports, err := firewall.UFWUncovered(ctx, i.Runner, i.Files, spec)
	if err != nil || len(ports) == 0 {
		return err
	}
	var names, cmds []string
	for _, n := range ports {
		names = append(names, strconv.Itoa(n))
		cmds = append(cmds, "sudo ufw allow "+strconv.Itoa(n)+"/tcp")
	}
	what, them := "port "+names[0], "it"
	if len(ports) > 1 {
		what, them = "ports "+strings.Join(names, ", "), "them"
	}
	return &StepError{
		Cause: "UFW is active and none of your UFW rules opens " + what + ": without the firewall module, Basalith removes its rules and UFW would close " + them + " right away.",
		Fix:   "First run " + strings.Join(cmds, " and ") + ", then run " + again + " again.",
	}
}

// ApplyModule makes the PlanModule change: under the lock, it redoes the
// basalith.conf check, writes the module into it, rewrites modules.json, then replays
// only the module's steps. PgBouncer is never restarted (the
// certificate is reloaded by RELOAD). It returns the detail lines.
func (i *Installer) ApplyModule(ctx context.Context, p ModulePlan) ([]string, error) {
	if p.Noop {
		return nil, nil
	}
	if i.Lock != nil {
		unlock, err := i.Lock()
		if err != nil {
			return nil, err
		}
		defer unlock()
	}
	b, cur, err := i.moduleBase()
	if err != nil {
		return nil, err
	}
	if _, err := moduleSettings(b, cur, p); err != nil {
		return nil, err
	}
	if p.Module == modules.Cache && !p.Enable && p.Confirmation != CacheRemovePhrase {
		return nil, &StepError{Cause: "Disabling the cache deletes Valkey and every cache user: it must be confirmed.",
			Fix: "Run sudo basalith module disable cache again and type \"" + CacheRemovePhrase + "\" when asked."}
	}
	if p.Module == modules.Firewall && !p.Enable {
		// Redone under the lock: a UFW rule may have been removed since the plan.
		if err := i.ufwKeepsOpen(ctx, cur, "sudo basalith module disable firewall"); err != nil {
			return nil, err
		}
	}
	old := onOff(cur.Modules.On(p.Module))
	r := &run{i: i, h: i.hooks.withDefaults(), ctx: ctx, reapply: true, moduleChange: true,
		moduleFirewall: p.Module == modules.Firewall || p.Module == modules.Certificate || p.Module == modules.Cache,
		in: Inputs{UseTailscale: cur.Tailscale, ACMEDirectory: p.acme.ACMEDirectory, ACMECACert: p.acme.ACMECACert,
			ClosePorts: p.ClosePorts},
		edit: func(conf map[string]string) { p.edit(conf) }}
	// prepare writes basalith.conf with the change; modules.json is
	// written only once the change succeeded.
	st, err := r.prepare()
	if err != nil {
		return nil, toStepError(err, r.redact)
	}
	r.st = &st
	what := "disabling"
	if p.Enable {
		what = "enabling"
	}
	i.logf("== %s · module %s: %s", i.now().UTC().Format(time.RFC3339), p.Module, what)
	// Like drive: until the end, the steps are no longer applied with a
	// single set of settings; if interrupted, the next installation redoes them.
	st.SettingsDigest = ""
	if err := st.Save(); err != nil {
		return nil, toStepError(err, r.redact)
	}
	if err := r.applyModule(p, old); err != nil {
		if cerr := ctx.Err(); cerr != nil {
			return r.lines, cerr
		}
		return r.lines, toStepError(err, r.redact)
	}
	if err := modules.WriteView(i.Files, r.settings.View(i.alertChannels())); err != nil {
		return r.lines, toStepError(err, r.redact)
	}
	st.SettingsDigest = r.settings.Digest()
	if err := st.Save(); err != nil {
		return r.lines, toStepError(err, r.redact)
	}
	return r.lines, nil
}

// applyModule replays the module's steps, with the settings already written.
func (r *run) applyModule(p ModulePlan, old string) error {
	firewallOn := r.settings.Modules.On(modules.Firewall)
	switch p.Module {
	case modules.Certificate:
		// Port 80 follows the certificate module.
		if firewallOn {
			if err := r.replay(2); err != nil {
				return err
			}
		}
		if p.Enable && !closesHTTP(r.settings) {
			// The real test, once 80 is open: without it, Let's Encrypt
			// would fail at step 3 with the port open for nothing.
			if res := r.i.port80(r.ctx, r.h, r.in, firewallOn); res.Status != hostcheck.OK {
				if r.ctx.Err() != nil {
					return r.ctx.Err()
				}
				return r.certRefused(p, old, firewallOn, false,
					"Let's Encrypt cannot reach this server on port 80: "+strings.TrimSuffix(res.Detail, ".")+".", res.Fix)
			}
		}
		if err := r.replay(3); err != nil {
			if !p.Enable || r.ctx.Err() != nil {
				return err
			}
			// Let's Encrypt limit, CAA, authority outage, failed RELOAD:
			// put back as before, the provided certificate included.
			se := toStepError(err, r.redact)
			return r.certRefused(p, old, firewallOn, true, se.Cause, se.Fix)
		}
		if !p.Enable {
			r.lines = append(r.lines, ProvidedCertLines()...)
		}
	case modules.Firewall:
		return r.replay(2)
	case modules.Protection:
		return r.replay(6)
	case modules.Backups:
		if err := r.replay(7); err != nil {
			return err
		}
		// The console reads the backup status at its start.
		if r.settings.Modules.On(modules.Console) {
			if err := units.Restart(r.ctx, r.i.Runner, units.ConsoleService); err != nil {
				return err
			}
			r.lines = append(r.lines, "console restarted: it shows the new backup status")
		}
	case modules.Console:
		if err := r.replay(8); err != nil {
			return err
		}
		if p.Enable && r.noAdmin {
			r.lines = append(r.lines, CreateAdminLine(r.in.AdminEmail))
		}
	case modules.Alerts, modules.Updates:
		return r.replay(7)
	case modules.Cache:
		if !p.Enable {
			if err := r.removeCache(); err != nil {
				if r.ctx.Err() != nil {
					return r.ctx.Err()
				}
				// The module goes back on, nothing pending: the disable can
				// simply be run again (Remove and RemoveAll accept what is
				// already gone).
				se := toStepError(err, r.redact)
				if rerr := r.restoreModule(p.Module, old, false, false); rerr != nil {
					re := toStepError(rerr, r.redact)
					return &StepError{Cause: se.Cause + " The old setting could not be put back in place: " + re.Cause,
						Fix: "Run sudo basalith install again to bring the machine back in line with " + config.DefaultFile + "."}
				}
				return &StepError{Cause: se.Cause + " The cache module stays enabled.", Fix: se.Fix}
			}
		}
		// The cache port follows the module.
		if firewallOn {
			if err := r.replay(2); err != nil {
				return err
			}
		}
		if p.Enable {
			if err := r.replay(cacheStep); err != nil {
				return err
			}
		}
		if err := r.restartForCache(); err != nil {
			return err
		}
		// So does its fail2ban jail. Last: a fail2ban that fails leaves a cache
		// that works.
		if r.settings.Modules.On(modules.Protection) {
			return r.replay(6)
		}
	}
	return nil
}

// restartForCache restarts the processes that read the cache module at their
// start: the collector (its watchdog and samples) and the console (its
// cache handle), when the console module is on.
func (r *run) restartForCache() error {
	if err := units.Restart(r.ctx, r.i.Runner, units.CollectorService); err != nil {
		return err
	}
	console := r.settings.Modules.On(modules.Console)
	if console {
		if err := units.Restart(r.ctx, r.i.Runner, units.ConsoleService); err != nil {
			return err
		}
	}
	on := r.settings.Modules.On(modules.Cache)
	switch {
	case console && on:
		r.lines = append(r.lines, "console and collector restarted: they use the cache")
	case console:
		r.lines = append(r.lines, "console and collector restarted: they no longer use the cache")
	case on:
		r.lines = append(r.lines, "collector restarted: it watches the cache")
	default:
		r.lines = append(r.lines, "collector restarted: it no longer watches the cache")
	}
	return nil
}

// cacheStep is the step of the cache.
const cacheStep = 9

// cacheProgram is the name ss gives to Valkey.
const cacheProgram = "valkey-server"

// removeCache deletes the Valkey container, then its ACL folder: the cache
// users go with it, and with them the cache settings of the databases. Then
// what is left of Valkey: valkey.conf, the socket and the admin password of
// basalith.conf.
func (r *run) removeCache() error {
	if err := r.h.removeCache(r.ctx, r.i.Runner); err != nil {
		if r.ctx.Err() != nil {
			return r.ctx.Err()
		}
		return &StepError{Cause: system.Redact("The Valkey container could not be removed: "+shortErr(err)+".", r.redact),
			Fix: "Check Docker (sudo systemctl status docker), then run sudo basalith module disable cache again."}
	}
	if err := r.i.Files.RemoveAll(cachesetup.ACLDir); err != nil {
		return &StepError{Cause: "Valkey is removed, but its users could not be deleted (" + cachesetup.ACLDir + "): " + shortErr(err) + ".",
			Fix: "Check the disk and the permissions of " + cachesetup.ACLDir + ", then run sudo basalith module disable cache again."}
	}
	// What is left of Valkey: its configuration (nothing else lives in
	// ConfDir), its socket (the folder is the tmpfiles rule's) and its admin
	// password, which a later enable generates again.
	again := ", then run sudo basalith module disable cache again."
	if err := r.i.Files.RemoveAll(cachesetup.ConfDir); err != nil {
		return &StepError{Cause: "Valkey is removed, but its configuration could not be deleted (" + cachesetup.ConfDir + "): " + shortErr(err) + ".",
			Fix: "Check the disk and the permissions of " + cachesetup.ConfDir + again}
	}
	if err := r.i.Files.Remove(cachesetup.Socket); err != nil {
		return &StepError{Cause: "Valkey is removed, but its socket could not be deleted (" + cachesetup.Socket + "): " + shortErr(err) + ".",
			Fix: "Check the permissions of " + cachesetup.SocketDir + again}
	}
	if _, ok := r.conf[keyValkeyPw]; ok {
		delete(r.conf, keyValkeyPw)
		if err := r.writeConf(); err != nil {
			return &StepError{Cause: system.Redact("Valkey is removed, but its admin password could not be deleted from "+config.DefaultFile+": "+shortErr(err)+".", r.redact),
				Fix: "Check the disk space (df -h /etc)" + again}
		}
	}
	line := "Cache: Valkey removed, its users deleted"
	r.i.logf("   %s", line)
	r.lines = append(r.lines, line)
	return nil
}

// certRefused puts the certificate module back as before (restoreModule, with
// step 3 if it may have touched the served certificate) and returns the refusal:
// cause, then the action, rewritten for this command.
func (r *run) certRefused(p ModulePlan, old string, firewallOn, redoCert bool, cause, fix string) error {
	const again = "run sudo basalith module enable certificate again"
	fix = retargetFix(fix, again)
	if err := r.restoreModule(p.Module, old, firewallOn, redoCert); err != nil {
		se := toStepError(err, r.redact)
		return &StepError{Cause: cause + " The old setting could not be put back in place: " + se.Cause,
			Fix: "Run sudo basalith install again to bring the machine back in line with " + config.DefaultFile + "."}
	}
	return &StepError{Cause: cause + " The certificate module stays disabled: nothing changed.", Fix: fix}
}

// replay redoes step n (already done) with the current settings and adds
// its detail to the lines.
func (r *run) replay(n int) error {
	s := steps[n-1]
	r.step, r.title = n, s.title
	r.unchanged, r.redoing = false, true
	r.i.logf("== Step %d/%d: %s", n, len(steps), s.title)
	r.i.emit(r.ctx, Event{Kind: StepStarted, Step: n, Title: s.title})
	t0 := r.i.now()
	detail, err := s.run(r.ctx, r)
	elapsed := r.i.now().Sub(t0)
	if err == nil {
		err = r.ctx.Err()
	}
	if err != nil {
		if r.ctx.Err() != nil {
			r.i.logf("   canceled")
			return r.ctx.Err()
		}
		se := toStepError(err, r.redact)
		r.i.logf("   failed: %s", system.Redact(err.Error(), r.redact))
		r.i.logf("   cause: %s", se.Cause)
		r.i.logf("   action: %s", se.Fix)
		r.i.emit(r.ctx, Event{Kind: StepFailed, Step: n, Title: s.title, Err: se, Elapsed: elapsed})
		return se
	}
	if r.unchanged {
		detail = "unchanged"
	}
	detail = system.Redact(detail, r.redact)
	r.lines = append(r.lines, s.title+": "+detail)
	r.i.logf("   done: %s", detail)
	r.i.emit(r.ctx, Event{Kind: StepDone, Step: n, Title: s.title, Detail: detail, Elapsed: elapsed})
	return nil
}

// restoreModule puts the old value of the module back in basalith.conf and
// modules.json, replays step 2 with it if the firewall is active (and
// step 3 with redoCert), then puts the digest back: nothing is pending.
func (r *run) restoreModule(n modules.Name, old string, firewallOn, redoCert bool) error {
	r.i.logf("   %s put back to %s", n.Key(), old)
	r.conf[n.Key()] = old
	// The choices carry the module's new state (withSettings): without it,
	// the file's old value wins.
	in := r.in
	in.With = slices.DeleteFunc(slices.Clone(in.With), func(m modules.Name) bool { return m == n })
	in.Without = slices.DeleteFunc(slices.Clone(in.Without), func(m modules.Name) bool { return m == n })
	settings, err := mergeSettings(r.conf, *r.st, in, true)
	if err != nil {
		return err
	}
	r.settings = settings
	r.in = r.in.withSettings(settings)
	r.settings.Put(r.conf)
	if err := r.writeConf(); err != nil {
		return err
	}
	if err := modules.WriteView(r.i.Files, settings.View(r.i.alertChannels())); err != nil {
		return err
	}
	if firewallOn {
		if err := r.replay(2); err != nil {
			return err
		}
	}
	if redoCert {
		if err := r.replay(3); err != nil {
			return err
		}
	}
	r.st.SettingsDigest = settings.Digest()
	return r.st.Save()
}

// retargetFix rewrites the action of a refused step so that it names the
// command being run instead of the installer interface.
func retargetFix(fix, again string) string {
	for _, phrase := range []string{"press Enter", "run sudo basalith install again", "run the command again"} {
		fix = strings.Replace(fix, phrase, again, 1)
	}
	return fix
}
