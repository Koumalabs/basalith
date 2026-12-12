package install

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/basalith/basalith/internal/acme"
	"github.com/basalith/basalith/internal/config"
	"github.com/basalith/basalith/internal/firewall"
	"github.com/basalith/basalith/internal/hostcheck"
	"github.com/basalith/basalith/internal/modules"
	"github.com/basalith/basalith/internal/poolersetup"
	"github.com/basalith/basalith/internal/ports"
	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/units"
)

// DomainOptions are the options of AddDomain: the ACME authority (tests,
// Pebble; empty: Let's Encrypt).
type DomainOptions struct {
	ACMEDirectory string
	ACMECACert    []byte
	// Progress receives each detail line as it happens (the lines are also
	// returned); nil: none.
	Progress func(line string)
}

// MsgPinnedAppsStop warns, before the change, that the applications pinned
// to the self-signed certificate (sslrootcert=basalith-server.pem, offered by
// the Connect page in IP mode) stop connecting once PgBouncer serves the Let's
// Encrypt certificate. The console shows it before the owner confirms.
const MsgPinnedAppsStop = "Applications that verify the server with basalith-server.pem will stop connecting when the certificate changes."

// MsgConsoleNotRestarted is the cause AddDomain returns when everything
// succeeded except the console restart: the domain is set.
const MsgConsoleNotRestarted = "The domain is set, but the console did not restart: it still shows the IP address."

// ErrReloadPending comes with the MsgConsoleNotRestarted error when
// PgBouncer did not reload the new certificate either.
var ErrReloadPending = errors.New("PgBouncer did not reload the new certificate")

// ErrNothingChanged comes with the cancellation (context.Canceled) when AddDomain
// is interrupted before it wrote anything.
var ErrNothingChanged = errors.New("nothing was changed")

// keySSLMode is the sslmode that applications use, written by the installer.
const keySSLMode = "BASALITH_SSLMODE"

// domainAgain replaces "press Enter" and the installer's "run ... again" in
// the fixes that AddDomain takes from the checks and from acme.Explain.
const domainAgain = "try again"

// CheckDomainDNS checks that domain points to ip, the address stored in
// basalith.conf (BASALITH_PUBLIC_HOST of a server without a domain): the A
// record (AAAA for an IPv6 address) is compared with ip, not with the
// addresses of the interfaces, since behind a NAT the public address is on
// none of them. A record of the other family must be an address of this
// server. Cloudflare's proxy is refused. Read only, no root needed.
func CheckDomainDNS(ctx context.Context, h hostcheck.Host, domain, ip string) hostcheck.Result {
	want := net.ParseIP(ip)
	if want == nil {
		return hostcheck.Result{ID: "dns", Title: "DNS", Status: hostcheck.Failed, Blocking: true,
			Detail: "the server address " + ip + " is not an IP address"}
	}
	return h.DomainDNS(ctx, domain, want)
}

// AddDomain gives a domain to a server installed without one (IP mode): it
// checks the DNS record, does the real port 80 test (Let's Encrypt test
// environment), obtains the certificate, installs it and makes PgBouncer
// reload it (RELOAD, no downtime), then writes BASALITH_PUBLIC_HOST and
// BASALITH_SSLMODE=verify-full to basalith.conf, updates the settings digest
// and the state, and restarts the console. The common lock (upgrade.LockPath)
// is held by the caller. It returns the detail lines.
//
// Everything is checked and the certificate obtained before anything is
// written: a failure up to there leaves the server exactly as it was. Once
// the certificate is installed, the same command finishes the change without
// a new request (crash, failed RELOAD). Changing a domain already in place is
// refused.
func (i *Installer) AddDomain(ctx context.Context, domain string, o DomainOptions) ([]string, error) {
	domain = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(domain), "."))
	if !validDomain(domain) {
		return nil, &StepError{Cause: fmt.Sprintf("%q is not a valid domain name.", domain),
			Fix: "Give the full domain name, for example sudo basalith domain set db.example.com."}
	}
	b, err := i.base()
	if err != nil {
		return nil, err
	}
	cur, err := parseSettings(withLegacy(b.conf, b.st))
	if err != nil {
		return nil, errPendingEdit
	}
	if se := DomainRefusal(cur.Modules.On(modules.Certificate), cur.PublicHost, domain); se != nil {
		return nil, se
	}
	b, cur, err = i.moduleBase()
	if err != nil {
		return nil, err
	}
	cfg, err := config.Load(filepath.Join(i.Files.Root, config.DefaultFile))
	if err != nil {
		return nil, &StepError{Cause: capitalize(err.Error()) + ".", Fix: invalidConfFix}
	}
	r := &run{i: i, h: i.hooks.withDefaults(), ctx: ctx, cfg: cfg, settings: cur, title: "Domain", progress: o.Progress,
		redact: []string{cfg.PostgresPassword, cfg.AuthPassword, cfg.PoolerAdminPassword, cfg.ExplorerPassword, cfg.ValkeyAdminPassword}}
	i.logf("== %s · domain %s", i.now().UTC().Format(time.RFC3339), domain)

	// Already done (command run again): only what may be left over.
	if cur.PublicHost == domain {
		r.detail("The server already uses " + domain + ".")
		if servedSource(i.Files) == SourceACMEPending {
			if err := r.reloadACME(ctx); err != nil {
				return r.lines, reloadPending(err, r)
			}
		}
		return r.lines, r.restartConsole(ctx)
	}

	// basalith.conf as it will be, checked before anything changes.
	conf := maps.Clone(b.conf)
	conf[config.KeyPublicHost] = domain
	next, err := parseSettings(withLegacy(conf, b.st))
	if err != nil {
		return nil, &StepError{Cause: "This change would make basalith.conf invalid: " + err.Error() + ".",
			Fix: "Fix the setting in question in " + config.DefaultFile + ", apply it with sudo basalith install, then run this command again."}
	}
	conf[keySSLMode] = sslMode(next)

	const kept = keptIP
	r.detail(MsgPinnedAppsStop)
	dns := CheckDomainDNS(ctx, i.Host, domain, cur.PublicHost)
	if ctx.Err() != nil {
		return r.lines, untouched(ctx)
	}
	if dns.Status != hostcheck.OK {
		return r.lines, &StepError{Cause: "The DNS record of " + domain + " is not ready: " + strings.TrimSuffix(dns.Detail, ".") + "." + kept, Fix: dns.Fix}
	}
	r.detail("DNS: " + dns.Detail)

	// IP mode leaves 80 closed: Let's Encrypt needs it from now on.
	reopened, err := i.reopenHTTP(ctx, cur, next)
	if err != nil {
		return r.lines, err
	}
	if err := r.domainCert(ctx, domain, o, kept); err != nil {
		if reopened {
			// Back to the rules of IP mode: 80 closed again.
			if rerr := i.applyRulesOf(context.WithoutCancel(ctx), cur); rerr != nil {
				i.logf("   the rules of IP mode could not be loaded again: %v", rerr)
				return r.lines, notFiltered(err, rerr)
			}
		}
		return r.lines, err
	}
	// From here the certificate for the domain is in place. A failed RELOAD
	// does not stop the switch: the marker stays acme-reload and "cert
	// renew" (or this command) redoes it once basalith.conf has the domain.
	var reloadErr error
	if servedSource(i.Files) == SourceACMEPending {
		if err := r.reloadACME(ctx); err != nil {
			if ctx.Err() != nil {
				return r.lines, ctx.Err()
			}
			reloadErr = reloadPending(err, r)
		}
	}

	data, err := config.FormatFile(conf)
	if err == nil {
		err = i.Files.Write(config.DefaultFile, data, 0o640, "root", "basalith")
	}
	if err != nil {
		return r.lines, &StepError{
			Cause: "The certificate for " + domain + " is in place, but basalith.conf could not be written: " + shortErr(err) + ".",
			Fix:   "Check the disk space (df -h /etc), then run sudo basalith domain set " + domain + " again: it finishes the change without a new certificate request.",
		}
	}
	r.detail("basalith.conf: " + config.KeyPublicHost + "=" + domain + ", " + keySSLMode + "=" + conf[keySSLMode])
	b.st.SettingsDigest = next.Digest()
	b.st.Inputs = &StateInputs{Domain: next.PublicHost, Email: next.ACMEEmail, AdminEmail: next.AdminEmail,
		PoolerPort: next.PoolerPort, UseTailscale: next.Tailscale}
	b.st.SettingsInConf = true
	if err := b.st.Save(); err != nil {
		return r.lines, &StepError{
			Cause: "The domain " + domain + " is written to basalith.conf, but the install state could not be saved: " + shortErr(err) + ".",
			Fix:   "Run sudo basalith install: it applies the new address. Until then, sudo basalith pool set and sudo basalith module refuse.",
		}
	}
	r.settings = next
	if err := r.restartConsole(ctx); err != nil {
		if reloadErr != nil {
			// Both: the restart error is the one shown; the pending RELOAD
			// is carried with it.
			return r.lines, errors.Join(err, ErrReloadPending)
		}
		return r.lines, err
	}
	if reloadErr != nil {
		return r.lines, reloadErr
	}
	return r.lines, nil
}

// DomainRefusal says why Basalith cannot add domain to a server whose
// certificate module is certModuleOn and whose address is publicHost; nil: it
// can (IP mode, or domain already in place: AddDomain finishes it). The
// console gives an empty domain.
func DomainRefusal(certModuleOn bool, publicHost, domain string) *StepError {
	if !certModuleOn {
		return &StepError{Cause: "The certificate module is off: your certificate is managed outside Basalith.",
			Fix: "Adding a domain from Basalith needs the certificate module: sudo basalith module enable certificate."}
	}
	if !IsIPHost(publicHost) && publicHost != domain {
		return &StepError{Cause: "This server already has a domain (" + publicHost + "). Changing it is not supported.",
			Fix: "Keep " + publicHost + ", or install Basalith again on a blank server with the new domain."}
	}
	return nil
}

// validDomain: a domain name as --domain accepts it, never an IP address.
// d is normalized (lowercase, no final dot): labels of lowercase letters,
// digits and hyphens (punycode xn-- included), joined by dots, as DNS allows
// them (63 characters a label, 253 in all, a TLD that is not all digits). The
// domain ends up in commands to copy: nothing else gets through.
func validDomain(d string) bool {
	if len(d) > 253 || IsIPHost(d) {
		return false
	}
	labels := strings.Split(d, ".")
	if len(labels) < 2 {
		return false
	}
	for _, l := range labels {
		if !ldhLabel.MatchString(l) {
			return false
		}
	}
	return !allDigits.MatchString(labels[len(labels)-1])
}

var (
	ldhLabel  = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	allDigits = regexp.MustCompile(`^[0-9]+$`)
)

// domainCert puts the Let's Encrypt certificate for domain in place, with the
// marker acme (PgBouncer not running) or acme-reload (RELOAD to do). A
// certificate already in place for domain (command run again) or kept from an
// earlier request is reused without a request. Nothing is written before the
// certificate is obtained; a failed write puts the self-signed files back.
func (r *run) domainCert(ctx context.Context, domain string, o DomainOptions, kept string) error {
	i := r.i
	now := i.now()
	if notAfter, ok := currentCert(i.Files, domain, now); ok {
		r.detail(fmt.Sprintf("Certificate: already in place for %s (valid until %s)", domain, englishDate(notAfter)))
		return nil
	}
	certPEM, keyPEM, notAfter, ok := lastObtained(i.Files, domain, now)
	if ok {
		r.detail("Certificate: Let's Encrypt certificate already obtained, reused")
	} else {
		in := Inputs{Domain: domain, Email: r.settings.ACMEEmail, ACMEDirectory: o.ACMEDirectory, ACMECACert: o.ACMECACert}
		res := i.port80(ctx, r.h, in, r.settings.Modules.On(modules.Firewall))
		if ctx.Err() != nil {
			return untouched(ctx)
		}
		if res.Status != hostcheck.OK {
			return &StepError{Cause: "Let's Encrypt cannot reach this server on port 80: " + strings.TrimSuffix(res.Detail, ".") + "." + kept,
				Fix: retargetFix(res.Fix, domainAgain)}
		}
		r.detail("Port 80: " + res.Detail)
		r.detail("Certificate: request to Let's Encrypt")
		ao := acme.Options{Directory: o.ACMEDirectory, CACertPEM: o.ACMECACert, Email: r.settings.ACMEEmail, AccountDir: ACMEDir, Files: i.Files}
		var err error
		certPEM, keyPEM, notAfter, err = r.h.obtain(ctx, ao, domain)
		if err != nil {
			if ctx.Err() != nil {
				return untouched(ctx)
			}
			i.logf("   ACME error: %s", system.Redact(err.Error(), r.redact))
			cause, fix := acme.Explain(err)
			return &StepError{Cause: "The certificate was not obtained: " + strings.TrimSuffix(cause, ".") + "." + kept,
				Fix: retargetFix(fix, domainAgain)}
		}
		keepObtained(i, certPEM, keyPEM)
	}

	running, err := r.tlsServed(ctx)
	if ctx.Err() != nil {
		return untouched(ctx)
	}
	if err != nil {
		return &StepError{Cause: capitalize(shortErr(err)) + "." + kept, Fix: "Check Docker (sudo systemctl status docker), then " + domainAgain + "."}
	}
	saved := saveServed(i.Files)
	marker := SourceACME
	if running {
		// The marker says "not reloaded" before the files change: an
		// interruption leaves a RELOAD to redo.
		marker = SourceACMEPending
		if err := writeSource(i.Files, marker); err != nil {
			saved.restore(i)
			return certWriteFailure(kept)
		}
	}
	if err := acme.Install(i.Files, poolersetup.TLSDir, certPEM, keyPEM); err != nil {
		saved.restore(i)
		return certWriteFailure(kept)
	}
	if !running {
		if err := writeSource(i.Files, marker); err != nil {
			saved.restore(i)
			return certWriteFailure(kept)
		}
	}
	r.detail(fmt.Sprintf("Certificate: installed for %s (valid until %s)", domain, englishDate(notAfter)))
	return nil
}

// untouched: the cancellation, marked as having changed nothing.
func untouched(ctx context.Context) error {
	return errors.Join(ErrNothingChanged, ctx.Err())
}

func certWriteFailure(kept string) *StepError {
	return &StepError{Cause: "The certificate could not be written to " + poolersetup.TLSDir + "." + kept,
		Fix: "Check the disk space (df -h /etc), then " + domainAgain + "."}
}

// reloadPending: PgBouncer did not reload the new certificate; the marker
// stays acme-reload and "cert renew" redoes the RELOAD.
func reloadPending(err error, r *run) error {
	se := toStepError(err, r.redact)
	return &StepError{Cause: strings.Replace(se.Cause, "The Let's Encrypt certificate is in place", "The domain is set and its certificate is in place", 1),
		Fix: ReloadRenewedFix}
}

// restartConsole restarts the console, if its module is on, so that it reads
// the new address.
func (r *run) restartConsole(ctx context.Context) error {
	if !r.settings.Modules.On(modules.Console) {
		return nil
	}
	if err := units.Restart(ctx, r.i.Runner, units.ConsoleService); err != nil {
		return &StepError{Cause: MsgConsoleNotRestarted,
			Fix: "Run sudo systemctl restart " + units.ConsoleService + "."}
	}
	r.detail("console restarted: it shows the new address")
	return nil
}

// servedFiles: the served certificate, its key and the marker, as they were
// (nil: absent).
type servedFiles struct{ cert, key, marker []byte }

func saveServed(f system.Files) servedFiles {
	read := func(p string) []byte {
		b, err := f.Read(p)
		if err != nil {
			return nil
		}
		return b
	}
	return servedFiles{cert: read(poolersetup.CertFile), key: read(poolersetup.KeyFile), marker: read(CertSourcePath)}
}

// restore puts the files back as they were; a failure is only logged (the
// caller already reports a write failure).
func (s servedFiles) restore(i *Installer) {
	put := func(p string, data []byte, perm fs.FileMode, group string) {
		var err error
		if data == nil {
			if err = i.Files.Remove(p); errors.Is(err, os.ErrNotExist) {
				err = nil
			}
		} else {
			err = i.Files.Write(p, data, perm, "root", group)
		}
		if err != nil {
			i.logf("   cannot put back %s: %s", p, shortErr(err))
		}
	}
	put(poolersetup.KeyFile, s.key, 0o640, "basalith-pgbouncer")
	put(poolersetup.CertFile, s.cert, 0o644, "root")
	put(CertSourcePath, s.marker, 0o644, "root")
}

// keptIP ends the cause of a failed "domain set" that changed nothing.
const keptIP = " The server keeps its IP address: nothing changed."

// reopenHTTP loads the rules of next (a domain: 80 open for Let's Encrypt)
// when those of cur (IP mode) leave 80 closed and Basalith filters: firewall
// module on, and the nftables table loaded or saved, or UFW active. Rules
// that open 80 already (a version before, or 80 kept) are left as they are.
// It says whether the rules were reloaded. A failed load puts the previous
// rules back; if they cannot be loaded again, the error says the server is
// not filtered.
func (i *Installer) reopenHTTP(ctx context.Context, cur, next config.Settings) (bool, error) {
	if !cur.Modules.On(modules.Firewall) || !closesHTTP(cur) || closesHTTP(next) || slices.Contains(cur.ExtraPorts, httpPort) {
		return false, nil
	}
	unread := func(err error) error {
		return &StepError{Cause: "Cannot read the state of the firewall: " + shortErr(err) + "." + keptIP,
			Fix: "Check that nft and ufw work (sudo nft list tables, sudo ufw status), then try again."}
	}
	mode, err := firewall.Mode(ctx, i.Runner)
	if err != nil {
		return false, unread(err)
	}
	if mode != "ufw" {
		filtering, err := firewall.Filtering(ctx, i.Runner)
		if err != nil {
			return false, unread(err)
		}
		if !filtering && !firewall.Saved(i.Files) {
			// Not filtering: 80 is not closed by Basalith.
			return false, nil
		}
	}
	open, err := i.rulesOpenHTTP(ctx)
	if err != nil {
		return false, unread(err)
	}
	if open {
		// A rollback to cur would close 80 under the program on it.
		return false, nil
	}
	// Load and confirm, or put back, without being cut halfway.
	bg := context.WithoutCancel(ctx)
	if err := i.applyRulesOf(bg, next); err != nil {
		if rerr := i.applyRulesOf(bg, cur); rerr != nil {
			i.logf("   the previous firewall rules could not be loaded again: %v", rerr)
			return false, notFiltered(err, rerr)
		}
		se := toStepError(err, nil)
		se.Cause = "Port 80 could not be opened for Let's Encrypt: " + strings.TrimSuffix(se.Cause, ".") + "." + keptIP
		return false, se
	}
	i.logf("   port 80 opened for Let's Encrypt")
	return true, nil
}

// notFiltered is the error of a failed "domain set" (err) whose previous
// firewall rules could not be loaded again (rerr): the server keeps its IP
// address but may not be filtered, so "nothing changed" is not said.
func notFiltered(err, rerr error) *StepError {
	cause := strings.TrimSuffix(strings.TrimSuffix(toStepError(err, nil).Cause, keptIP), ".")
	return &StepError{
		Cause: cause + ". The server keeps its IP address, but the previous firewall rules could not be loaded again (" +
			strings.TrimSuffix(toStepError(rerr, nil).Cause, ".") + "): the server is not filtered until sudo basalith install has succeeded.",
		Fix: "Run sudo basalith install now: it loads the firewall rules again.",
		Log: LogPath,
	}
}

// applyRulesOf loads the rules basalith.conf set gives (ports.SpecOf), with
// the SSH ports sshd uses now and the saved ones, behind the usual safety
// net (rollback timer and SSH probe).
func (i *Installer) applyRulesOf(ctx context.Context, set config.Settings) error {
	sshNow, found, err := hostcheck.FindSSHPorts(ctx, i.Runner, i.Files)
	if err != nil {
		return err
	}
	d := set.WithDefaultPorts()
	saved, err := savedSSH(i.Files, d.PostgresPort, d.ConsolePort)
	if err != nil {
		return err
	}
	ssh := append(slices.Clone(sshNow), saved...)
	slices.Sort(ssh)
	spec := ports.SpecOf(set, slices.Compact(ssh))
	spec.SSHGuessed = !found
	spec.ProbePort = sshNow[0]
	_, _, spec.Tailscale = hostcheck.Tailscale(ctx, i.Runner)
	rep, err := firewall.ApplyReport(ctx, i.Runner, i.Files, spec, i.hooks.withDefaults().sshProbe(sshNow[0]))
	if err != nil && rep.Loaded {
		// The rules are confirmed and loaded: only a unit failed, which
		// the next sudo basalith install redoes.
		i.logf("   rules loaded, but: %s", toStepError(err, nil).Cause)
		return nil
	}
	return err
}
