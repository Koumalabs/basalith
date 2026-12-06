package install

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"sync"

	"github.com/basalith/basalith/internal/acme"
	"github.com/basalith/basalith/internal/certfile"
	"github.com/basalith/basalith/internal/config"
	"github.com/basalith/basalith/internal/firewall"
	"github.com/basalith/basalith/internal/hostcheck"
	"github.com/basalith/basalith/internal/modules"
	"github.com/basalith/basalith/internal/poolersetup"
	"github.com/basalith/basalith/internal/system"
)

// Checks runs all the preliminary checks, in the order of the
// mockup: system, ports and Postgres, Docker and DNS in parallel, then the
// port 80 (only if the DNS is good) or the provided certificate, then the
// pooler port (non blocking). The ports and modules are those of the merged
// settings (basalith.conf and the choices). Nothing is modified on the machine.
// A CheckUpdated event is sent at the end of each check.
//
// On a resumed installation (at least one step done), the ports held
// by Basalith services are not conflicts.
func (i *Installer) Checks(ctx context.Context, in Inputs) []hostcheck.Result {
	return i.checks(ctx, in, nil)
}

// Recheck reruns only the checks of prev that did not succeed
// (Enter key): the successful ones are kept without rerunning anything, and port
// 80 is asked of Let's Encrypt again only if it did not already succeed. The
// pooler port is returned as by Checks. prev that does not come from Checks (nil, or
// of another length): everything is rerun.
func (i *Installer) Recheck(ctx context.Context, in Inputs, prev []hostcheck.Result) []hostcheck.Result {
	if len(prev) != checkCount {
		prev = nil
	}
	return i.checks(ctx, in, prev)
}

// MsgNoPublicIP is the message when there is no domain and no IP address,
// public or private, to install with.
const MsgNoPublicIP = "No IP address found on this server: give it with --ip <address>, or give a domain with --domain"

// checkCount is the number of results of Checks.
const checkCount = 6

// checkSettings returns the merged settings. basalith.conf unreadable or
// invalid: the given choices on top of the defaults (Run will refuse with the cause).
func (i *Installer) checkSettings(in Inputs) config.Settings {
	if s, err := i.settings(in); err == nil {
		return s
	}
	in = normalize(in)
	s := config.DefaultSettings()
	s.PublicHost, s.ACMEEmail = in.Domain, in.Email
	s.PostgresPort, s.PoolerPort, s.ConsolePort = in.PostgresPort, in.PoolerPort, in.ConsolePort
	for _, n := range in.With {
		s.Modules[n] = true
	}
	for _, n := range in.Without {
		s.Modules[n] = false
	}
	s.TLSCertFile, s.TLSKeyFile = in.CertFile, in.KeyFile
	return s.WithDefaultPorts()
}

// wantedPorts are the ports Basalith will listen on: Postgres and the pooler
// always, the console, port 80 and the cache depending on their modules.
func wantedPorts(s config.Settings) []hostcheck.PortUse {
	ports := []hostcheck.PortUse{
		{Port: s.PostgresPort, What: hostcheck.WhatPostgres, Owner: "postgres"},
		{Port: s.PoolerPort, What: hostcheck.WhatPooler, Owner: "pgbouncer"},
	}
	if s.Modules.On(modules.Console) {
		ports = append(ports, hostcheck.PortUse{Port: s.ConsolePort, What: hostcheck.WhatConsole, Owner: "basalith"})
	}
	if s.Modules.On(modules.Certificate) {
		ports = append(ports, hostcheck.PortUse{Port: 80, What: hostcheck.WhatLetsEncrypt})
	}
	if s.Modules.On(modules.Cache) {
		ports = append(ports, hostcheck.PortUse{Port: s.CachePort, What: hostcheck.WhatCache, Owner: cacheProgram})
	}
	return ports
}

func (i *Installer) checks(ctx context.Context, in Inputs, prev []hostcheck.Result) []hostcheck.Result {
	s := i.checkSettings(in)
	in = normalize(in)
	in.Domain, in.Email = s.PublicHost, s.ACMEEmail
	if in.Domain == "" {
		// No domain, no IP given, none saved: the IP detected here, so
		// that the Address check sees a real address and not nothing.
		in.Domain = i.DetectedIP()
		s.PublicHost = in.Domain
	}
	noAddress, ipHost := in.Domain == "", IsIPHost(in.Domain)
	keep := func(n int) bool { return prev != nil && prev[n].Status == hostcheck.OK }
	h := i.hooks.withDefaults()
	resumed, certDone := false, false
	if st, err := Load(i.Files, StatePath); err == nil && st.DoneCount() > 0 {
		resumed, certDone = true, st.IsDone(3)
	}

	res := make([]hostcheck.Result, checkCount)
	var mu sync.Mutex
	done := func(n int, r hostcheck.Result) {
		mu.Lock()
		res[n] = r
		mu.Unlock()
		i.logf("Check %s: %s: %s", r.Title, r.Status, r.Detail)
		ev := Event{Kind: CheckUpdated, Step: n + 1, Title: r.Title, Detail: r.Detail}
		if r.Status == hostcheck.Failed {
			ev.Err = &StepError{Cause: r.Detail, Fix: r.Fix, Log: LogPath}
		}
		i.emit(ctx, ev)
	}

	ports := wantedPorts(s)
	var wg sync.WaitGroup
	for n, check := range []func() hostcheck.Result{
		func() hostcheck.Result { return i.Host.System(ctx) },
		func() hostcheck.Result { return i.Host.Conflicts(ctx, ports, resumed) },
		func() hostcheck.Result { return i.Host.Docker(ctx) },
		func() hostcheck.Result {
			switch {
			case noAddress:
				return hostcheck.Result{ID: "address", Title: "Address", Status: hostcheck.Failed, Blocking: true,
					Detail: MsgNoPublicIP}
			case ipHost:
				return i.Host.Address(ctx, net.ParseIP(in.Domain))
			}
			return i.Host.DNS(ctx, in.Domain)
		},
	} {
		if keep(n) {
			res[n] = prev[n]
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			done(n, check())
		}()
	}
	wg.Wait()

	// No. 5 keeps its successful result if it checks the same thing: the
	// provided certificate or port 80, depending on the certificate module.
	id4 := "port80"
	if !s.Modules.On(modules.Certificate) {
		id4 = "provided-cert"
	}
	switch {
	case keep(4) && prev[4].ID == id4:
		res[4] = prev[4]
	case !s.Modules.On(modules.Certificate):
		done(4, i.providedCert(s))
	case ipHost:
		// IP mode: no Let's Encrypt, Basalith makes the certificate itself.
		done(4, hostcheck.Result{ID: "port80", Title: "Port 80", Status: hostcheck.Skipped,
			Detail: "no domain: not needed"})
	case certDone && i.keepsCert(in.Domain):
		// Setting applied on an installation whose Let's
		// Encrypt certificate covers this domain for more than 30 days: step 3 keeps
		// it, a real ACME test would be useless (and a Let's Encrypt outage
		// would prevent applying an unrelated setting).
		notAfter, _ := currentCert(i.Files, in.Domain, i.now())
		done(4, hostcheck.Result{ID: "port80", Title: "Port 80", Status: hostcheck.OK,
			Detail: "skipped: certificate valid until " + FormatDate(notAfter)})
	case res[3].Status == hostcheck.OK:
		done(4, i.port80(ctx, h, in, s.Modules.On(modules.Firewall)))
	default:
		res[4] = hostcheck.Result{ID: "port80", Title: "Port 80", Status: hostcheck.Pending, Blocking: true,
			Detail: "checked once the DNS is correct"}
		if noAddress {
			res[4].Detail = "checked once the address is correct"
		}
	}
	res[5] = hostcheck.Result{ID: "pooler", Title: "Pooler port", Status: hostcheck.Pending,
		Detail: fmt.Sprintf("from your computer, run: nc -vz %s %d", in.Domain, s.PoolerPort),
		Fix:    "Open " + strconv.Itoa(s.PoolerPort) + "/tcp in your hosting provider's firewall (non blocking check)."}
	if s.Modules.On(modules.Cache) {
		res[5].Detail += CacheProbeLine(in.Domain, s.CachePort)
		res[5].Fix = "Open " + strconv.Itoa(s.PoolerPort) + "/tcp and " + strconv.Itoa(s.CachePort) + "/tcp in your hosting provider's firewall (non blocking check)."
	}
	return res
}

// CacheProbeLine is added to the pooler port check when the cache module is
// on: the cache port is checked the same way, from the user's computer.
func CacheProbeLine(host string, port int) string {
	return fmt.Sprintf("; for the cache: nc -vz %s %d", host, port)
}

// Exposed lists, without changing anything, the ports listening publicly that the
// Basalith firewall would close and that can be offered for the list
// of open ports: not SSH, not the pooler, not 80 (certificate module), not the
// list of the merged settings. The Postgres port and the console port are
// never returned here (the list refuses them): see Reserved.
func (i *Installer) Exposed(ctx context.Context, in Inputs) ([]hostcheck.Exposed, error) {
	offered, _, err := i.exposed(ctx, in)
	return offered, err
}

// WhatDockerPublished: a port published by a Docker container
// (docker-proxy). Its traffic goes through the forward chain (DNAT): the Basalith
// input table does not close it, there is nothing to offer.
const WhatDockerPublished = "docker"

// Reserved is a program listening publicly about which no question
// is asked: a foreign program on the Postgres port or the
// console port (the firewall will close it), or a port published by Docker (the
// firewall does not close it). What is hostcheck.WhatPostgres,
// hostcheck.WhatConsole or WhatDockerPublished.
type Reserved struct {
	hostcheck.Exposed
	What string
}

// Reserved lists, without changing anything, the programs listening publicly on the
// Postgres port or the console port, to report them (ReservedNotice).
func (i *Installer) Reserved(ctx context.Context, in Inputs) ([]Reserved, error) {
	_, reserved, err := i.exposed(ctx, in)
	return reserved, err
}

func (i *Installer) exposed(ctx context.Context, in Inputs) ([]hostcheck.Exposed, []Reserved, error) {
	s, err := i.settings(in)
	if err != nil {
		return nil, nil, err
	}
	// With UFW active, Basalith adds only its own openings and does not
	// close anything: a listening port stays as the user's UFW rules
	// say. Offering it "to stay open" would open it to the
	// Internet while UFW was closing it.
	if ufw, err := i.ufwActive(ctx); err != nil || ufw {
		return nil, nil, err
	}
	known, err := hostcheck.SSHPorts(ctx, i.Runner, i.Files)
	if err != nil {
		return nil, nil, err
	}
	known = append(known, s.PoolerPort)
	// After a port change, PgBouncer still listens on the old one
	// until step 5: it is not a program to keep open. The port
	// comes from ss (container PID), not from pgbouncer.ini, which step 5
	// writes before restarting PgBouncer. It only extends known.
	known = append(known, poolersetup.RunningPorts(ctx, i.Runner)...)
	// Docker silent (RunningPorts empty): the port applied by the last
	// installation stays PgBouncer's until step 5.
	if b, err := i.base(); err == nil {
		applied, _ := appliedPorts(b.conf, s)
		known = append(known, applied)
	}
	if s.Modules.On(modules.Certificate) {
		known = append(known, 80)
	}
	// Valkey: the cache module opens its port itself (0 when off).
	if p := cachePort(s); p != 0 {
		known = append(known, p)
	}
	known = append(known, s.ExtraPorts...)
	all, err := i.Host.Exposed(ctx, known)
	if err != nil {
		return nil, nil, err
	}
	var offered []hostcheck.Exposed
	var reserved []Reserved
	for _, e := range all {
		switch e.Port {
		case s.PostgresPort:
			reserved = append(reserved, Reserved{Exposed: e, What: hostcheck.WhatPostgres})
		case s.ConsolePort:
			reserved = append(reserved, Reserved{Exposed: e, What: hostcheck.WhatConsole})
		default:
			if e.Program == "docker-proxy" {
				reserved = append(reserved, Reserved{Exposed: e, What: WhatDockerPublished})
				continue
			}
			offered = append(offered, e)
		}
	}
	return offered, reserved, nil
}

// ufwActive says whether UFW is active (mode of the Basalith firewall).
func (i *Installer) ufwActive(ctx context.Context) (bool, error) {
	mode, err := firewall.Mode(ctx, i.Runner)
	if err != nil {
		return false, err
	}
	return mode == "ufw", nil
}

// ReservedNotice is the information line for a port with no question:
// reserved (the port will be closed) or published by Docker (it is not).
func ReservedNotice(r Reserved) string {
	if r.What == WhatDockerPublished {
		return fmt.Sprintf("%s is listening on %d: port published by a Docker container, which the Basalith firewall does not close: nothing to add.", programOf(r.Exposed), r.Port)
	}
	owner := "the Basalith console"
	if r.What == hostcheck.WhatPostgres {
		owner = "the Basalith Postgres"
	}
	return fmt.Sprintf("%s is listening on %d: this port will be closed (port reserved for %s).", programOf(r.Exposed), r.Port, owner)
}

// programOf names the program of an exposed port, or "a program" when it is unknown.
func programOf(e hostcheck.Exposed) string {
	if e.Program == "" {
		return "a program"
	}
	return e.Program
}

// UFWNotice is the information line when UFW is active: Basalith adds
// only its own openings there and closes nothing, so no question about
// the other listening ports.
const UFWNotice = "UFW is active: your other ports stay managed by your UFW rules."

// ExposedQuestion is the question asked for an exposed port; the caller
// adds only "[Y/n]" or "(Y/n)".
func ExposedQuestion(e hostcheck.Exposed) string {
	return fmt.Sprintf("%s is listening on %d: this port will be closed. Add it to the list?", programOf(e), e.Port)
}

// keepsCert says whether step 3 would keep the certificate in place: obtained from
// Let's Encrypt (certificate module already active), for domain, valid more than
// 30 days (currentCert). The port 80 test is still done at the first
// installation, at a domain change and when the module is enabled.
func (i *Installer) keepsCert(domain string) bool {
	_, ok := currentCert(i.Files, domain, i.now())
	return ok
}

// port80 does the real test: Let's Encrypt (test environment) reaches the
// server on port 80 and issues a certificate, thrown away right away. The test
// account key goes in a temporary folder deleted afterwards: nothing is
// written to /etc. Before that, if UFW closes port 80 on this server, the test
// is not done: it would fail, and the failure would blame the host.
// firewallOn: the firewall module, with which Basalith opens 80 in UFW at
// the Firewall step, after this test.
func (i *Installer) port80(ctx context.Context, h hooks, in Inputs, firewallOn bool) hostcheck.Result {
	const id, title = "port80", "Port 80"
	if r, closed := i.ufwClosesPort80(ctx, firewallOn); closed {
		r.ID, r.Title, r.Status, r.Blocking = id, title, hostcheck.Failed, true
		return r
	}
	dir, err := os.MkdirTemp("", "basalith-acme-check-*")
	if err != nil {
		return hostcheck.Result{ID: id, Title: title, Status: hostcheck.Failed, Blocking: true,
			Detail: "temporary folder cannot be created: " + err.Error(),
			Fix:    "Check the disk space (df -h /tmp), then press Enter."}
	}
	defer os.RemoveAll(dir)
	o := acme.Options{Directory: in.ACMEDirectory, CACertPEM: in.ACMECACert, Email: in.Email, AccountDir: dir, Files: system.Files{}}
	if err := h.reachable(ctx, o, in.Domain); err != nil {
		// Explain never renders the raw text: it goes to the log, masked.
		i.logf("== %s: failed: %s", title, system.Redact(err.Error(), []string{in.AdminPassword}))
		detail, fix := acme.Explain(err)
		return hostcheck.Result{ID: id, Title: title, Status: hostcheck.Failed, Blocking: true, Detail: detail, Fix: fix}
	}
	return hostcheck.Result{ID: id, Title: title, Status: hostcheck.OK,
		Detail: "reachable from the Internet (real test with Let's Encrypt)"}
}

// ufwClosesPort80 returns the cause and the action when UFW is active and closes
// port 80 in IPv4. UFW unreadable: nothing, the real test will say what is wrong.
func (i *Installer) ufwClosesPort80(ctx context.Context, firewallOn bool) (hostcheck.Result, bool) {
	b, err := firewall.UFWPortClosed(ctx, i.Runner, i.Files, httpPort)
	if err != nil || !b.Closed {
		return hostcheck.Result{}, false
	}
	const open = "run sudo ufw allow 80/tcp, then press Enter."
	switch {
	case b.DeniedFirst:
		// "ufw allow" adds the rule after the deny: it would be useless.
		return hostcheck.Result{
			Detail: "a DENY rule on port 80 comes first in UFW",
			Fix:    "Delete it (sudo ufw status numbered, then sudo ufw delete <number>), or add the rule at the top with sudo ufw insert 1 allow 80/tcp, then press Enter.",
		}, true
	case b.Limited != nil:
		return hostcheck.Result{
			Detail: "UFW opens port 80 only in part (your rule: " + b.Limited.Limits() + ")",
			Fix:    "Let's Encrypt comes from any address and Basalith keeps your rule: " + open,
		}, true
	case firewallOn:
		return hostcheck.Result{
			Detail: "UFW, active on this server, closes port 80",
			Fix: "Basalith opens it itself at the Firewall step, but this test happens before: " +
				"run sudo ufw allow 80/tcp comment " + firewall.UFWComment + " (the rule Basalith would add), then press Enter.",
		}, true
	default:
		return hostcheck.Result{
			Detail: "UFW, active on this server, closes port 80",
			Fix:    "The firewall module is disabled: Basalith does not touch UFW. Run sudo ufw allow 80/tcp, then press Enter.",
		}, true
	}
}

// TitleProvidedCert is the title of check no. 5 without the certificate
// module (the one with it is "Port 80").
const TitleProvidedCert = "Provided certificate"

// providedCert checks the provided certificate (certificate module disabled),
// as step 3 will: a refusal blocks before any change.
func (i *Installer) providedCert(s config.Settings) hostcheck.Result {
	const id, title = "provided-cert", TitleProvidedCert
	if s.TLSCertFile == "" || s.TLSKeyFile == "" {
		return hostcheck.Result{ID: id, Title: title, Status: hostcheck.Failed, Blocking: true,
			Detail: "The certificate module is disabled, but no certificate is given.",
			Fix:    "Give the full certificate and its key (--cert and --key), then run again."}
	}
	info, err := certfile.Check(i.Files, s.TLSCertFile, s.TLSKeyFile, s.PublicHost, i.now())
	if err != nil {
		r := hostcheck.Result{ID: id, Title: title, Status: hostcheck.Failed, Blocking: true, Detail: err.Error()}
		var ce *certfile.Error
		if errors.As(err, &ce) {
			r.Fix = ce.Fix
		}
		return r
	}
	return hostcheck.Result{ID: id, Title: title, Status: hostcheck.OK,
		Detail: "covers " + s.PublicHost + ", valid until " + FormatDate(info.NotAfter)}
}

// PoolerProbe listens on the pooler port until ctx.Done() and returns
// the address of the first connection accepted by accept. accept nil: an
// address that is neither local, nor private, nor CGNAT/Tailscale. The other connections are
// closed right away. Nothing is passed to a third party.
func PoolerProbe(ctx context.Context, port int, accept func(net.IP) bool) (net.IP, error) {
	var lc net.ListenConfig
	ln, err := lc.Listen(ctx, "tcp", net.JoinHostPort("", strconv.Itoa(port)))
	if err != nil {
		return nil, fmt.Errorf("cannot listen on port %d: %w", port, err)
	}
	return probe(ctx, ln, accept)
}

func probe(ctx context.Context, ln net.Listener, accept func(net.IP) bool) (net.IP, error) {
	if accept == nil {
		accept = publicSource
	}
	stop := context.AfterFunc(ctx, func() { _ = ln.Close() })
	defer stop()
	defer ln.Close()
	for {
		c, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				continue
			}
			return nil, err
		}
		var ip net.IP
		if a, ok := c.RemoteAddr().(*net.TCPAddr); ok {
			ip = a.IP
		}
		_ = c.Close()
		if ip != nil && accept(ip) {
			return ip, nil
		}
	}
}

// publicSource says whether a connection comes from the Internet.
func publicSource(ip net.IP) bool {
	return len(hostcheck.PublicIPs([]net.Addr{&net.IPAddr{IP: ip}})) == 1
}
