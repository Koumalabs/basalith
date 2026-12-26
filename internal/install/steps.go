package install

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/basalith/basalith/internal/acme"
	"github.com/basalith/basalith/internal/cachesetup"
	"github.com/basalith/basalith/internal/certfile"
	"github.com/basalith/basalith/internal/certself"
	"github.com/basalith/basalith/internal/config"
	"github.com/basalith/basalith/internal/engine"
	"github.com/basalith/basalith/internal/firewall"
	"github.com/basalith/basalith/internal/guard"
	"github.com/basalith/basalith/internal/hostcheck"
	"github.com/basalith/basalith/internal/modules"
	"github.com/basalith/basalith/internal/pgsetup"
	"github.com/basalith/basalith/internal/poolersetup"
	"github.com/basalith/basalith/internal/store"
	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/units"
)

// Installation paths.
const (
	LogDir  = "/var/log/basalith/"
	LogPath = LogDir + "install.log"
	// ACMEDir keeps the ACME account key (one subfolder per authority).
	ACMEDir = "/etc/basalith/acme"
)

// EventKind is the kind of an event sent to the interface.
type EventKind int

const (
	// CheckUpdated: a check has just finished. Step is its
	// position (from 1) in the list returned by Checks; Err is
	// set if it failed.
	CheckUpdated EventKind = iota + 1
	// StepStarted: step Step begins.
	StepStarted
	// StepDetail: a detail line about the current step.
	StepDetail
	// StepDone: the step is done (Detail is DetailAlreadyDone for a step
	// skipped on resume).
	StepDone
	// StepFailed: the step failed; Err says why and what to do.
	StepFailed
	// Finished: all the steps are done.
	Finished
)

// DetailAlreadyDone is the Detail of a StepDone event for a step skipped on
// resume. It is a fixed value, compared by the CLI and the TUI, which each
// print their own text for it.
const DetailAlreadyDone = "already done"

// Event is sent on Installer.Events as the installation goes.
type Event struct {
	Kind    EventKind
	Step    int
	Title   string
	Detail  string
	Err     *StepError
	Elapsed time.Duration
}

// StepError explains a failure: the cause, the action to take and the log
// complete. No secret appears in it.
type StepError struct {
	Cause, Fix, Log string
}

func (e *StepError) Error() string { return e.Cause }

// step is one of the 9 steps. run returns the detail shown once the step
// is done.
type step struct {
	title string
	run   func(ctx context.Context, r *run) (string, error)
}

// steps are the 9 steps, in order. A new step goes last: install-state.json
// keeps the done steps by number (State.Steps).
var steps = []step{
	{"Docker", stepDocker},
	{"Firewall", stepFirewall},
	{"TLS certificate", stepCert},
	{"Postgres", stepPostgres},
	{"Pooler and its log copy", stepPooler},
	{"Protection against password guessing", stepGuard},
	{"Backups and monitoring", stepBackups},
	{"Console and administrator account", stepConsole},
	{"Cache", stepCache},
}

// RelaunchLine is the last line after a failure: done steps are
// finished and will not be redone.
func RelaunchLine(done int) string {
	switch done {
	case 0:
		return "Run sudo basalith install again once the problem is fixed."
	case 1:
		return "Run sudo basalith install again: the finished step will not be redone."
	default:
		return fmt.Sprintf("Run sudo basalith install again: the %d finished steps will not be redone.", done)
	}
}

// StepTitles returns the titles of the 9 steps, in order.
func StepTitles() []string {
	out := make([]string, len(steps))
	for i, s := range steps {
		out[i] = s.title
	}
	return out
}

// Step 1: Docker, then the system accounts and the folders (decision 6),
// which the next steps need.
func stepDocker(ctx context.Context, r *run) (string, error) {
	rel := parseOSRelease(r.i.Files)
	rep, err := units.EnsureDocker(ctx, r.i.Runner, r.i.Files, rel["ID"], rel["VERSION_CODENAME"])
	for _, n := range rep.Notes {
		r.i.logf("   %s", n)
	}
	// Recorded even when the step fails: Docker installed, then not
	// starting, is still Basalith's on the rerun.
	if rerr := r.recordDocker(rep, err != nil); rerr != nil && err == nil {
		return "", rerr
	} else if rerr != nil {
		r.i.logf("   cannot record what Basalith installed: %s", shortErr(rerr))
	}
	if err != nil {
		return "", err
	}
	detail := rep.Status
	r.detail("system accounts and folders")
	if _, _, _, _, _, err := units.EnsureUsers(ctx, r.i.Runner); err != nil {
		return "", err
	}
	if err := units.EnsureLayout(ctx, r.i.Files); err != nil {
		return "", err
	}
	if err := removeCachePendingDir(r.i.Files); err != nil {
		// A leftover that nothing reads any more: noted, never fatal.
		r.i.logf("   cannot remove %s: %s", units.ObsoleteCachePendingDir, shortErr(err))
	}
	// The folder of the console requests (tmpfs): before the .path unit
	// (step 7) and the console (step 8), which would not start without it.
	if err := units.EnsureSpool(ctx, r.i.Runner, r.i.Files); err != nil {
		return "", err
	}
	// The basalith group exists now: the console can read its configuration.
	if err := r.writeConf(); err != nil {
		return "", err
	}
	return detail, nil
}

// recordDocker keeps in the state what EnsureDocker installed or wrote,
// before anything else can fail: a rerun finds Docker there and must still
// know it is Basalith's. A record is only ever added to. The first run of
// step 1 also records "nothing" when Docker was already there; a step redone
// (update, settings changed) does not, because Docker may have been
// installed by an earlier version, which kept no record (nil: unknown).
//
// failed: the step failed; only what the report says Basalith installed or
// left is recorded, never "nothing".
func (r *run) recordDocker(rep units.DockerReport, failed bool) error {
	if r.st == nil {
		return nil
	}
	in := r.st.Installed
	changed := false
	if in == nil {
		if (r.redoing || failed || rep.PackagesUnknown) && len(rep.Packages) == 0 && !rep.WroteSource && !rep.WroteKey {
			return nil
		}
		in = &Installed{}
		changed = true
	}
	// DockerChecked: DockerPackages is the whole answer (the first run
	// that succeeded, or packages Basalith did install). A redone or
	// failed step with no package leaves it unknown.
	// dpkg could not tell what was there (PackagesUnknown): unknown.
	if !in.DockerChecked && !rep.PackagesUnknown && (len(rep.Packages) > 0 || (!r.redoing && !failed)) {
		in.DockerChecked, changed = true, true
	}
	for _, p := range rep.Packages {
		if !slices.Contains(in.DockerPackages, p) {
			in.DockerPackages = append(in.DockerPackages, p)
			changed = true
		}
	}
	if rep.WroteSource && !in.DockerSource {
		in.DockerSource, changed = true, true
	}
	if rep.WroteKey && !in.DockerKey {
		in.DockerKey, changed = true, true
	}
	if !changed {
		return nil
	}
	r.st.Installed = in
	return r.st.Save()
}

// removeCachePendingDir removes the folder of the pending cache deletes, which
// the database caches used (units.ObsoleteCachePendingDir), markers included;
// absent, nothing to do.
func removeCachePendingDir(f system.Files) error {
	return f.RemoveAll(units.ObsoleteCachePendingDir)
}

// installBinary writes the binary, atomically, as 0755 root:root.
func installBinary(f system.Files, bin []byte) error {
	if err := f.Write(firewall.BinaryPath, bin, 0o755, "root", "root"); err != nil {
		return &StepError{
			Cause: "Cannot install " + firewall.BinaryPath + ": " + err.Error(),
			Fix:   "Check the disk space (df -h /usr/local), then run sudo basalith install again.",
		}
	}
	return nil
}

// refreshBinary replaces the installed binary when the running one
// is different (SHA-256 of the content): a fixed binary, rerun
// after a failure, does not leave the old one to the systemd units.
func (r *run) refreshBinary() error {
	bin, err := r.h.selfBinary()
	if err != nil {
		return fmt.Errorf("reading the basalith binary: %w", err)
	}
	if cur, err := r.i.Files.Read(firewall.BinaryPath); err == nil && sha256.Sum256(cur) == sha256.Sum256(bin) {
		return nil
	}
	if err := installBinary(r.i.Files, bin); err != nil {
		return err
	}
	r.i.logf("   %s: binary updated", firewall.BinaryPath)
	return nil
}

// Step 2: the binary in place (the firewall unit calls it at
// startup), then the firewall. Without the firewall module, the Basalith
// rules are removed (SSH never depends on them) and the user opens
// the ports themselves.
func stepFirewall(ctx context.Context, r *run) (string, error) {
	bin, err := r.h.selfBinary()
	if err != nil {
		return "", fmt.Errorf("reading the basalith binary: %w", err)
	}
	if err := installBinary(r.i.Files, bin); err != nil {
		return "", err
	}
	// found false: 22 is only a guess. nftables opens it anyway
	// (opening cuts nothing); with UFW, no rule is deleted.
	ports, found, err := hostcheck.FindSSHPorts(ctx, r.i.Runner, r.i.Files)
	if err != nil {
		return "", err
	}
	if !r.settings.Modules.On(modules.Firewall) {
		var known []int
		if found {
			known = ports
		}
		got, err := firewall.Remove(ctx, r.i.Runner, r.i.Files, known)
		if err = withoutSSHRefusal(err); err != nil {
			return "", fmt.Errorf("removing the Basalith firewall rules: %w", err)
		}
		if err := units.RemoveUnits(ctx, r.i.Runner, r.i.Files, firewall.UnitNames()...); err != nil {
			return "", fmt.Errorf("removing the firewall units: %w", err)
		}
		detail := "disabled: " + r.settings.Expect(modules.Firewall, known)
		if got.UFWSkipped {
			detail += " · SSH ports not found: no Basalith UFW rule was removed, so as not to risk cutting SSH; " +
				"remove the # basalith rules yourself (sudo ufw status numbered)"
		}
		return detail, nil
	}
	_, _, tsPresent := hostcheck.Tailscale(ctx, r.i.Runner)
	// No SSH port is removed automatically: those of the last rules stay
	// next to those found now (sshd moved to another port keeps the old one
	// until "basalith firewall close"). The probe uses a port found now.
	probePort := ports[0]
	ports = r.withSavedSSH(ports)
	spec := firewall.Spec{SSHPorts: ports, SSHGuessed: !found, PoolerPort: r.in.PoolerPort, Tailscale: tsPresent,
		PostgresPort: r.in.PostgresPort, ConsolePort: r.in.ConsolePort,
		ExtraPorts: r.settings.ExtraPorts, ExtraUDPPorts: r.settings.ExtraUDPPorts,
		CloseHTTP: closesHTTP(r.settings),
		CachePort: cachePort(r.settings), ProbePort: probePort}
	rep, err := firewall.ApplyReport(ctx, r.i.Runner, r.i.Files, spec, r.h.sshProbe(probePort))
	if err != nil {
		return "", err
	}
	if rep.Mode == "ufw" {
		// A previous installation in nftables mode may have left the units
		// that reload the table (boot, nftables restart) and watch SSH.
		if err := units.RemoveUnits(ctx, r.i.Runner, r.i.Files, firewall.UnitNames()...); err != nil {
			return "", fmt.Errorf("removing the firewall units: %w", err)
		}
	}
	console := "console on localhost only"
	if r.in.UseTailscale {
		console = "console on localhost and on Tailscale"
	}
	detail := firewallDetail(rep, ports) + " · " + console
	if rep.Mode == "ufw" && spec.CachePort != 0 {
		detail += " · " + UFWCacheNotice(spec.CachePort)
	}
	return detail, nil
}

// withSavedSSH adds to ports the SSH ports of the saved rules
// (firewall.json), sorted and without duplicates. A saved port that is now
// the Postgres or console port is dropped (never opened to the Internet). A
// missing file adds nothing; an unreadable one is logged and adds nothing.
func (r *run) withSavedSSH(ports []int) []int {
	saved, err := savedSSH(r.i.Files, r.in.PostgresPort, r.in.ConsolePort)
	if err != nil {
		r.i.logf("   %s is unreadable, its SSH ports are not added: %v", firewall.SpecPath, err)
	}
	all := append(slices.Clone(ports), saved...)
	slices.Sort(all)
	return slices.Compact(all)
}

// savedSSH returns the SSH ports of the saved rules (firewall.json), except
// a port that is now the Postgres or console port (never opened to the
// Internet). A missing file gives none, without an error.
func savedSSH(f system.Files, postgres, console int) ([]int, error) {
	data, err := f.Read(firewall.SpecPath)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	var saved firewall.Spec
	if err == nil {
		err = json.Unmarshal(data, &saved)
	}
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(saved.SSHPorts, func(p int) bool { return p == postgres || p == console }), nil
}

// UFWCacheNotice: with UFW, the cache port is only opened; the limit of new
// connections per address exists only with the Basalith nftables rules.
func UFWCacheNotice(port int) string {
	return "cache port " + strconv.Itoa(port) + ": no limit of new connections per IP address with UFW (only with the Basalith nftables rules)"
}

// cachePort is the port the firewall opens for the cache: zero without the
// cache module.
func cachePort(s config.Settings) int {
	if !s.Modules.On(modules.Cache) {
		return 0
	}
	return s.CachePort
}

// firewallDetail says what is open. With UFW, Basalith does not touch
// SSH: its rule stays the user's.
func firewallDetail(rep firewall.Report, ssh []int) string {
	var parts []string
	if rep.Mode == "ufw" {
		open := "no open port"
		if len(rep.Ports)+len(rep.UDPPorts) > 0 {
			open = "open ports: " + joinWithUDP(rep.Ports, rep.UDPPorts)
		}
		parts = append(parts, "UFW, "+open+"; SSH stays with your UFW rules")
	} else {
		parts = append(parts, "open ports: "+firewall.JoinPorts(ssh)+" (SSH), "+joinWithUDP(rep.Ports, rep.UDPPorts))
	}
	for _, u := range rep.UserRules {
		line := u.String()
		// 80 is wanted only with the certificate module: the HTTP-01 challenge comes
		// from anywhere.
		if u.Port == 80 {
			line += "; warning: the Let's Encrypt renewal needs port 80 open to everyone"
		}
		parts = append(parts, line)
	}
	for _, p := range rep.Denied {
		parts = append(parts, strconv.Itoa(p)+": refused by your UFW rule (DENY or REJECT), placed before Basalith's: this port stays closed")
	}
	for _, p := range rep.DeniedUDP {
		parts = append(parts, strconv.Itoa(p)+"/udp: refused by your UFW rule (DENY or REJECT), placed before Basalith's: this port stays closed")
	}
	if rep.StaleKept {
		parts = append(parts, "SSH ports not found: the old Basalith UFW rules are kept, so as not to risk cutting SSH")
	}
	return strings.Join(parts, " · ")
}

// joinWithUDP writes TCP ports bare, then UDP ports with "/udp" ("80, 6432, 51820/udp").
func joinWithUDP(tcp, udp []int) string {
	out := firewall.JoinPorts(tcp)
	for _, p := range udp {
		if out != "" {
			out += ", "
		}
		out += strconv.Itoa(p) + "/udp"
	}
	return out
}

// withoutSSHRefusal removes from err the refusal of Remove for lack of known
// SSH ports: the step detail says it, it is not a failure.
func withoutSSHRefusal(err error) error {
	if err == nil || err == error(firewall.ErrSSHPortsUnknown) {
		return nil
	}
	j, ok := err.(interface{ Unwrap() []error })
	if !ok {
		return err
	}
	var rest []error
	for _, e := range j.Unwrap() {
		if e != error(firewall.ErrSSHPortsUnknown) {
			rest = append(rest, e)
		}
	}
	return errors.Join(rest...)
}

// Step 3: the certificate. With the certificate module, Let's Encrypt and its
// renewal timer; without it, the provided certificate, checked then
// copied, and never Let's Encrypt.
func stepCert(ctx context.Context, r *run) (string, error) {
	// Whether or not the certificate module is on: the copy must not stay
	// under its former name.
	logCertCopyMove(r.i)
	if !r.settings.Modules.On(modules.Certificate) {
		return stepProvidedCert(ctx, r)
	}
	obtain := obtainCert
	if IPMode(r.settings) {
		obtain = selfSignedCert
	}
	detail, err := obtain(ctx, r)
	if err != nil {
		return "", err
	}
	if err := writeCertRenewUnits(r.i.Files); err != nil {
		return "", err
	}
	if err := units.EnableNow(ctx, r.i.Runner, units.CertRenewTimer); err != nil {
		return "", err
	}
	return detail, nil
}

// selfSignedCert makes the certificate for the IP address (no domain). A
// self-signed certificate already in place that covers the address with more
// than 30 days left is kept, so that the fingerprint, and the files that
// applications pinned, stay valid across a resume or an update.
func selfSignedCert(ctx context.Context, r *run) (string, error) {
	ip := net.ParseIP(r.in.Domain)
	if ip == nil {
		return "", &StepError{Cause: "The server address " + r.in.Domain + " is not an IP address.",
			Fix: "Run sudo basalith install again with --ip <address> or --domain <domain>."}
	}
	now := r.i.now()
	src := servedSource(r.i.Files)
	if src == SourceSelfSigned || src == SourceSelfSignedPending {
		if data, err := r.i.Files.Read(poolersetup.CertFile); err == nil && ownKey(r.i.Files, data) && certself.Covers(data, ip, now) {
			r.unchanged = true
			if src == SourceSelfSignedPending {
				r.unchanged = false
				if err := r.reloadSelfSigned(ctx); err != nil {
					return "", err
				}
			}
			return selfSignedDetail(data, ip), nil
		}
	}
	r.detail("making a self-signed certificate")
	certPEM, keyPEM, err := certself.Generate(ip, now)
	if err != nil {
		return "", &StepError{Cause: "The self-signed certificate could not be made: " + shortErr(err) + ".",
			Fix: "Run sudo basalith install again. If it fails again, see " + LogDir + "."}
	}
	// PgBouncer or Valkey running: the marker says "not reloaded" before the
	// files change, so an interruption leaves a reload to redo.
	running, err := r.tlsServed(ctx)
	if err != nil {
		return "", err
	}
	if running {
		if err := writeSource(r.i.Files, SourceSelfSignedPending); err != nil {
			return "", certWriteError()
		}
	}
	if err := acme.Install(r.i.Files, poolersetup.TLSDir, certPEM, keyPEM); err != nil {
		return "", certWriteError()
	}
	if err := r.reloadSelfSigned(ctx); err != nil {
		return "", err
	}
	return selfSignedDetail(certPEM, ip), nil
}

// ownKey says whether the installed key matches certPEM.
func ownKey(f system.Files, certPEM []byte) bool {
	key, err := f.Read(poolersetup.KeyFile)
	if err != nil {
		return false
	}
	_, err = tls.X509KeyPair(certPEM, key)
	return err == nil
}

func selfSignedDetail(certPEM []byte, ip net.IP) string {
	_, notAfter, err := acme.NeedsRenewal(certPEM, time.Time{})
	if err != nil {
		return "self-signed for " + ip.String()
	}
	return fmt.Sprintf("self-signed for %s (valid until %s)", ip, FormatDate(notAfter))
}

// reloadSelfSigned makes PgBouncer and Valkey, those running, read the
// installed self-signed certificate. SourceSelfSignedPending stays as long as
// a reload has not succeeded: the next run redoes it.
func (r *run) reloadSelfSigned(ctx context.Context) error {
	return r.reloadServed(ctx, "The self-signed certificate is in place", SourceSelfSignedPending, SourceSelfSigned)
}

// certFingerprint is the fingerprint of the served self-signed certificate
// (IP mode), empty otherwise or if it cannot be read.
func (r *run) certFingerprint() string {
	if !IPMode(r.settings) {
		return ""
	}
	data, err := r.i.Files.Read(poolersetup.CertFile)
	if err != nil {
		return ""
	}
	fp, _ := certself.Fingerprint(data)
	return fp
}

// obtainCert asks Let's Encrypt for the certificate. A certificate already
// obtained that way for this domain and valid more than 30 days is kept
// (resume).
func obtainCert(ctx context.Context, r *run) (string, error) {
	if notAfter, ok := currentCert(r.i.Files, r.in.Domain, r.i.now()); ok {
		r.unchanged = true
		// The RELOAD of a previous run failed: PgBouncer still serves
		// the old certificate.
		if servedSource(r.i.Files) == SourceACMEPending {
			r.unchanged = false
			if err := r.reloadACME(ctx); err != nil {
				return "", err
			}
		}
		return fmt.Sprintf("for %s (valid until %s)", r.in.Domain, englishDate(notAfter)), nil
	}
	// A certificate obtained earlier but set aside (certificate module
	// re-enabled after a failed RELOAD): reused, with no new request.
	if certPEM, keyPEM, notAfter, ok := lastObtained(r.i.Files, r.in.Domain, r.i.now()); ok {
		r.detail("Let's Encrypt certificate already obtained, reused")
		return r.installACME(ctx, certPEM, keyPEM, notAfter)
	}
	r.detail("request to Let's Encrypt (port 80)")
	o := acme.Options{
		Directory:  r.in.ACMEDirectory,
		CACertPEM:  r.in.ACMECACert,
		Email:      r.in.Email,
		AccountDir: ACMEDir,
		Files:      r.i.Files,
	}
	certPEM, keyPEM, notAfter, err := r.h.obtain(ctx, o, r.in.Domain)
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		// Explain never renders the raw text: it goes to the log, masked.
		r.i.logf("   ACME error: %s", system.Redact(err.Error(), r.redact))
		cause, fix := acme.Explain(err)
		return "", &StepError{Cause: "The certificate was not obtained: " + cause + ".", Fix: fix}
	}
	keepObtained(r.i, certPEM, keyPEM)
	return r.installACME(ctx, certPEM, keyPEM, notAfter)
}

// installACME installs a Let's Encrypt certificate for PgBouncer and
// makes it reload if the step is redone.
func (r *run) installACME(ctx context.Context, certPEM, keyPEM []byte, notAfter time.Time) (string, error) {
	if err := acme.Install(r.i.Files, poolersetup.TLSDir, certPEM, keyPEM); err != nil {
		return "", certWriteError()
	}
	// Step redone (update, certificate module enabled): PgBouncer is already
	// running on the old certificate and step 5 may not restart it. It
	// reads it again without cutting connections.
	if r.redoing {
		if err := r.reloadACME(ctx); err != nil {
			return "", err
		}
	} else if err := writeSource(r.i.Files, SourceACME); err != nil {
		return "", certWriteError()
	}
	return fmt.Sprintf("for %s (valid until %s)", r.in.Domain, englishDate(notAfter)), nil
}

// reloadACME makes PgBouncer and Valkey, those running, read the installed
// Let's Encrypt certificate again. The SourceACMEPending marker stays as long
// as a reload has not succeeded: the next run redoes it.
func (r *run) reloadACME(ctx context.Context) error {
	return r.reloadServed(ctx, "The Let's Encrypt certificate is in place", SourceACMEPending, SourceACME)
}

// reloadServed makes PgBouncer (RELOAD) and Valkey (CONFIG SET), those
// running, read the served certificate again, without cutting connections.
// The pending marker is written first and replaced by done only once both
// reloaded: a failure leaves it, and the next run (or cert renew) redoes
// both. Neither running: done right away, each reads the files at its start.
// what starts the cause of a failure ("The … certificate is in place").
func (r *run) reloadServed(ctx context.Context, what, pending, done string) error {
	pooler, err := poolerRunning(ctx, r.i.Runner)
	if err != nil {
		return err
	}
	valkey, err := r.cacheRunning(ctx)
	if err != nil {
		return err
	}
	if !pooler && !valkey {
		if err := writeSource(r.i.Files, done); err != nil {
			return certWriteError()
		}
		return nil
	}
	if err := writeSource(r.i.Files, pending); err != nil {
		return certWriteError()
	}
	if pooler {
		r.detail("PgBouncer is reloading the new certificate")
		if err := r.reloadPooler(ctx); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return &StepError{
				Cause: system.Redact(what+", but PgBouncer did not reload it: "+shortErr(err)+".", r.redact),
				Fix:   "Check that PgBouncer is running (sudo docker logs " + poolersetup.Container + "), then run the command again: the certificate will be reloaded.",
			}
		}
	}
	if valkey {
		if err := r.reloadValkey(ctx); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return &StepError{
				Cause: system.Redact(what+", but "+MsgCacheNotReloaded+": "+shortErr(err)+".", r.redact),
				Fix:   "Check that Valkey is running (sudo docker logs " + cachesetup.Container + "), then run the command again: the certificate will be reloaded.",
			}
		}
	}
	if err := writeSource(r.i.Files, done); err != nil {
		return certWriteError()
	}
	return nil
}

// MsgCacheNotReloaded ends the cause of a failed Valkey reload.
const MsgCacheNotReloaded = "the cache (Valkey) did not reload it"

// tlsServed says whether PgBouncer or Valkey (cache module) is running: one
// of them serves the certificate and must reload it.
func (r *run) tlsServed(ctx context.Context) (bool, error) {
	pooler, err := poolerRunning(ctx, r.i.Runner)
	if err != nil || pooler {
		return pooler, err
	}
	return r.cacheRunning(ctx)
}

// cacheRunning says whether Valkey runs with the cache module on. Without
// the module, nothing is asked of Docker.
func (r *run) cacheRunning(ctx context.Context) (bool, error) {
	if !r.settings.Modules.On(modules.Cache) {
		return false, nil
	}
	return containerRunning(ctx, r.i.Runner, cachesetup.Container)
}

// reloadValkey makes Valkey read the served certificate (cachesetup.Reload).
func (r *run) reloadValkey(ctx context.Context) error {
	r.detail("Valkey is reloading the new certificate")
	return r.h.reloadCache(ctx, r.cfg.ValkeySocket, r.cfg.ValkeyAdminPassword, cachesetup.CertFile, cachesetup.KeyFile)
}

func certWriteError() *StepError {
	return &StepError{
		Cause: "The certificate could not be written to " + poolersetup.TLSDir + ".",
		Fix:   "Check the disk space (df -h /etc), then run sudo basalith install again.",
	}
}

// writeCertRenewUnits writes the renewal units (0644 root:root).
func writeCertRenewUnits(f system.Files) error {
	service, timer := units.CertRenewUnits()
	for _, u := range []struct {
		name string
		data []byte
	}{{units.CertRenewService, service}, {units.CertRenewTimer, timer}} {
		if err := f.Write(units.UnitDir+"/"+u.name, u.data, 0o644, "root", "root"); err != nil {
			return &units.Error{
				Cause: fmt.Sprintf("Cannot write %s/%s: %v", units.UnitDir, u.name, err),
				Fix:   "Check the disk space (df -h /etc) and the permissions on " + units.UnitDir + ", then run sudo basalith install again.",
			}
		}
	}
	return nil
}

// stepProvidedCert checks the provided certificate (certfile.Check), copies it
// where PgBouncer reads it if the copy differs, makes PgBouncer reload it
// if it is already running, and removes the renewal timer. A refused
// certificate changes nothing: the old copy stays.
func stepProvidedCert(ctx context.Context, r *run) (string, error) {
	path := r.settings.TLSCertFile
	info, err := certfile.Check(r.i.Files, path, r.settings.TLSKeyFile, r.in.Domain, r.i.now())
	if err != nil {
		return "", err
	}
	changed, err := copyProvided(r.i.Files, info)
	if err != nil {
		return "", &StepError{Cause: copyFailure(err),
			Fix: "Check the disk space (df -h /etc), then run sudo basalith install again."}
	}
	r.unchanged = !changed
	running, err := poolerRunning(ctx, r.i.Runner)
	if err != nil {
		return "", err
	}
	valkey, err := r.cacheRunning(ctx)
	if err != nil {
		return "", err
	}
	// Reloaded even without a change: a run interrupted after the copy
	// would otherwise leave PgBouncer on the old certificate.
	if running {
		r.detail("PgBouncer is reloading the provided certificate")
		if err := r.reloadPooler(ctx); err != nil {
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			return "", &StepError{
				Cause: system.Redact("The provided certificate is copied, but PgBouncer did not reload it: "+shortErr(err)+".", r.redact),
				Fix:   "Run sudo basalith install again, or run sudo docker restart " + poolersetup.Container + ".",
			}
		}
	}
	if valkey {
		if err := r.reloadValkey(ctx); err != nil {
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			return "", &StepError{
				Cause: system.Redact("The provided certificate is copied, but "+MsgCacheNotReloaded+": "+shortErr(err)+".", r.redact),
				Fix:   "Check that Valkey is running (sudo docker logs " + cachesetup.Container + "), then run sudo basalith install again.",
			}
		}
	}
	// Reloaded, or PgBouncer not started yet (it will read the copy at step 5).
	if changed {
		if err := writeSource(r.i.Files, SourceProvided); err != nil {
			return "", certWriteError()
		}
	}
	if err := units.RemoveUnits(ctx, r.i.Runner, r.i.Files, units.CertRenewService, units.CertRenewTimer); err != nil {
		return "", fmt.Errorf("removing the renewal timer: %w", err)
	}
	return fmt.Sprintf("provided certificate (%s), valid until %s", path, englishDate(info.NotAfter)), nil
}

// poolerRunning says whether the PgBouncer container is running. Absent: false.
func poolerRunning(ctx context.Context, r system.Runner) (bool, error) {
	return containerRunning(ctx, r, poolersetup.Container)
}

// containerRunning says whether the container is running. Absent: false.
func containerRunning(ctx context.Context, r system.Runner, name string) (bool, error) {
	res, err := r.Run(ctx, system.Cmd{Name: "docker", Args: []string{"inspect", "-f", "{{.State.Status}}", name}})
	if err != nil {
		var ee *system.ExitError
		if errors.As(err, &ee) {
			m := strings.ToLower(ee.Stderr)
			if strings.Contains(m, "no such object") || strings.Contains(m, "no such container") {
				return false, nil
			}
		}
		return false, fmt.Errorf("Docker is not responding: %w", err)
	}
	return strings.TrimSpace(string(res.Stdout)) == "running", nil
}

// The last certificate obtained from Let's Encrypt, kept (0600 root) to
// be reused when the certificate module is re-enabled after a failure,
// with no new request (Let's Encrypt limits duplicates to 5 per week).
const (
	lastCertFile = ACMEDir + "/last/fullchain.pem"
	lastCertKey  = ACMEDir + "/last/privkey.pem"
)

// oldCertCopyDir is the former (French) name of the folder that holds the
// copy above, under ACMEDir.
const oldCertCopyDir = "dernier"

// moveCertCopy moves the copy of the last obtained certificate from its
// former folder to last/, once, at install. Only the old folder: renamed when
// last/ is absent (same owner, same modes), removed when last/ already exists
// (the new one wins), nothing when it is absent. The copy is only a saving,
// so the caller logs an error and goes on.
//
// This code stays after step 4: it is the only code that moves this folder.
func moveCertCopy(f system.Files) error {
	oldDir := ACMEDir + "/" + oldCertCopyDir
	newDir := filepath.Dir(lastCertFile)
	if _, err := f.Lstat(oldDir); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	if _, err := f.Lstat(newDir); err == nil {
		return f.RemoveAll(oldDir)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return f.Rename(oldDir, newDir)
}

// logCertCopyMove runs moveCertCopy; a failure is only logged.
func logCertCopyMove(i *Installer) {
	if err := moveCertCopy(i.Files); err != nil {
		i.logf("   cannot move the certificate copy: %s", shortErr(err))
	}
}

// keepObtained keeps a copy of the obtained certificate; a failure is only
// logged (the copy is only a saving).
func keepObtained(i *Installer, certPEM, keyPEM []byte) {
	err := i.Files.MkdirAll(filepath.Dir(lastCertFile), 0o700, "root", "root")
	if err == nil {
		err = i.Files.Write(lastCertKey, keyPEM, 0o600, "root", "root")
	}
	if err == nil {
		err = i.Files.Write(lastCertFile, certPEM, 0o600, "root", "root")
	}
	if err != nil {
		i.logf("   cannot copy the obtained certificate: %s", shortErr(err))
	}
}

// lastObtained returns the certificate kept by keepObtained if it matches its
// key, covers domain and is not due for renewal (more than 30 days).
func lastObtained(f system.Files, domain string, now time.Time) (certPEM, keyPEM []byte, notAfter time.Time, ok bool) {
	certPEM, err := f.Read(lastCertFile)
	if err != nil {
		return nil, nil, time.Time{}, false
	}
	keyPEM, err = f.Read(lastCertKey)
	if err != nil {
		return nil, nil, time.Time{}, false
	}
	pair, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil || len(pair.Certificate) == 0 {
		return nil, nil, time.Time{}, false
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil || leaf.VerifyHostname(domain) != nil {
		return nil, nil, time.Time{}, false
	}
	renew, notAfter, err := acme.NeedsRenewal(certPEM, now)
	if err != nil || renew {
		return nil, nil, time.Time{}, false
	}
	return certPEM, keyPEM, notAfter, true
}

// currentCert says whether the installed certificate comes from Let's Encrypt (marker
// CertSourcePath, absent included), covers domain and is not due for renewal.
// A copy of a provided certificate is always replaced.
func currentCert(f system.Files, domain string, now time.Time) (time.Time, bool) {
	if src := servedSource(f); src != SourceACME && src != SourceACMEPending {
		return time.Time{}, false
	}
	data, err := f.Read(poolersetup.CertFile)
	if err != nil {
		return time.Time{}, false
	}
	if _, err := f.Read(poolersetup.KeyFile); err != nil {
		return time.Time{}, false
	}
	renew, notAfter, err := acme.NeedsRenewal(data, now)
	if err != nil || renew {
		return time.Time{}, false
	}
	block, _ := pem.Decode(data)
	if block == nil {
		return time.Time{}, false
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil || cert.VerifyHostname(domain) != nil {
		return time.Time{}, false
	}
	return notAfter, true
}

// reloadPooler makes PgBouncer read its files again, before the step that gives
// it its settings (stepPooler).
func (r *run) reloadPooler(ctx context.Context) error {
	return poolersetup.ReloadAs(ctx, r.i.Runner, r.i.Files, poolersetup.RunningAdminDSN(ctx, r.i.Runner, r.cfg.PoolerAdminDSN), r.h.reload)
}

// Step 4: Postgres tuned from the memory base (memoryBase).
func stepPostgres(ctx context.Context, r *run) (string, error) {
	if err := r.recordMemoryBase(); err != nil {
		return "", err
	}
	ram, err := r.memoryBase()
	if err != nil {
		return "", fmt.Errorf("measuring the RAM: %w", err)
	}
	t := pgsetup.Tune(ram, r.settings.Pool.MaxConnections)
	t.Port = r.in.PostgresPort
	// The account already exists (step 1); resolved again for a run that
	// resumes here. Not 999: the container runs as this uid (--user).
	if t.UID, t.GID, err = units.PostgresAccountUID(ctx, r.i.Runner); err != nil {
		return "", err
	}
	r.detail(t.Summary())
	res, err := pgsetup.Ensure(ctx, r.i.Runner, r.i.Files, t, r.secrets.postgres, r.cfg.ICULocale, r.h.pauser(r.i.Runner, r.i.Files))
	if err != nil {
		return "", err
	}
	r.pg = res
	r.unchanged = len(res.Changed) == 0 && !res.Restarted && !res.Recreated
	// Postgres refuses the password of basalith.conf: "passwords rotate" was
	// killed between the two. Any other error is left to the steps that follow.
	if err := r.h.login(ctx, r.cfg.AdminDSN); isRefusal(err) {
		r.detail("Postgres takes the password of basalith.conf")
		if err := tellPostgres(ctx, r.i.Runner, r.secrets.postgres, r.redact); err != nil {
			return "", err
		}
		r.unchanged = false
	}
	if err := purgeStatements(ctx, r); err != nil {
		return "", err
	}
	return fmt.Sprintf("Postgres 18 tuned for %s GB of memory · %s", formatGo(ram), t.Summary()), nil
}

// recordMemoryBase measures the base at the first install (Postgres not
// sized yet, no base recorded) and records it in the state before Postgres
// uses it, so that it never changes afterwards (pool, updates). Measured even
// when BASALITH_POSTGRES_MEMORY is set: removing the setting goes back to
// this measure. A base equal to the total RAM (almost empty server) is not
// recorded: such a server follows its RAM, as before.
func (r *run) recordMemoryBase() error {
	if r.st == nil || r.st.IsDone(postgresStep) || (r.st.Installed != nil && r.st.Installed.MemoryBase > 0) {
		return nil
	}
	base, total, err := r.i.measureBase()
	if err != nil {
		if r.settings.PostgresMemory > 0 {
			return nil
		}
		return fmt.Errorf("measuring the RAM: %w", err)
	}
	if base == total {
		return nil
	}
	r.i.logf("   other programs use part of the %s GB of RAM: Postgres and the cache are sized from %s GB", formatGo(total), formatGo(base))
	if r.st.Installed == nil {
		r.st.Installed = &Installed{}
	}
	r.st.Installed.MemoryBase = base
	return r.st.Save()
}

// memoryBase is Installer.memoryBase for this run's state and settings.
func (r *run) memoryBase() (uint64, error) {
	st := State{}
	if r.st != nil {
		st = *r.st
	}
	return r.i.memoryBase(st, r.settings)
}

// purgeStatements clears pg_stat_statements once, when the marker of the
// state is false: the role statements that a version recording
// track_utility (at on) left there contain hashed passwords, which
// otherwise survive the restart. The marker is only set after a
// successful reset, so a run interrupted (restart with no answer,
// process killed) is resumed at the next one, even with no configuration drift.
//
// Only Reconcile runs it: a new installation has nothing to clear and the console
// database does not exist before step 8. Run never sets the marker
// (an existing data folder, deleted state, may still hold leftovers);
// the first Reconcile then does a harmless reset.
func purgeStatements(ctx context.Context, r *run) error {
	if !r.reconcile || r.st == nil || r.st.StatementsPurged {
		return nil
	}
	r.detail("query statistics reset")
	// In the console database. A v2 one does not have the extension (the schema
	// only creates it when the console opens it, step 8): we create it
	// first, as the schema does (idempotent).
	_, err := r.i.Runner.Run(ctx, system.Cmd{Name: "docker", Args: []string{
		"exec", pgsetup.Container, "psql", "-U", "postgres", "-d", store.DBName, "-v", "ON_ERROR_STOP=1",
		"-c", "CREATE EXTENSION IF NOT EXISTS pg_stat_statements",
		"-c", "SELECT pg_stat_statements_reset()",
	}})
	if err != nil {
		return fmt.Errorf("resetting pg_stat_statements: %w", err)
	}
	r.reset = true
	r.st.StatementsPurged = true
	return r.st.Save()
}

// Step 5: the pgbouncer_auth role in Postgres, then PgBouncer with TLS, then
// the copy of its log (a core unit: the console, when off, lets it
// run).
func stepPooler(ctx context.Context, r *run) (string, error) {
	r.detail("pgbouncer_auth role and explorer roles")
	if err := r.h.bootstrap(ctx, r.cfg.AdminDSN, engine.Secrets{AuthPassword: r.secrets.auth, ExplorerPassword: r.secrets.explorer}); err != nil {
		return "", err
	}
	_, uid, gid, _, _, err := units.EnsureUsers(ctx, r.i.Runner)
	if err != nil {
		return "", err
	}
	r.detail("PgBouncer image and container")
	c := poolersetup.DefaultConfig(r.in.PoolerPort)
	c.BackendPort = r.in.PostgresPort
	pool := r.settings.Pool
	c.Mode, c.MaxClientConn, c.DefaultPoolSize, c.ReservePoolSize = pool.Mode, pool.MaxClients, pool.PoolSize, pool.Reserve
	res, err := r.h.pooler(ctx, r.i.Runner, r.i.Files, c, r.secrets.auth, r.secrets.admin, uid, gid)
	if err != nil {
		return "", err
	}
	r.pooler = res
	if res.Restarted {
		r.detail(fmt.Sprintf("PgBouncer restarted to listen on port %d", r.in.PoolerPort))
	}
	// The migration aliases of the projects point to Postgres by its port: a
	// changed port would leave them on the old one.
	n, err := r.h.repoint(ctx, r.cfg)
	if err != nil {
		return "", &StepError{
			Cause: "The migration aliases could not follow the Postgres port (" + strconv.Itoa(r.in.PostgresPort) + "): " + system.Redact(err.Error(), r.redact) + ".",
			Fix:   "Check that PgBouncer is running (sudo docker logs " + poolersetup.Container + "), then run sudo basalith install again.",
		}
	}
	if n > 0 {
		r.detail(fmt.Sprintf("%d migration aliases repointed to port %d", n, r.in.PostgresPort))
	}
	if err := r.writeUnits(ctx); err != nil {
		return "", err
	}
	if err := units.EnableNow(ctx, r.i.Runner, units.PoolerLogService); err != nil {
		return "", err
	}
	if err := r.restartIfRedoing(ctx, units.PoolerLogService); err != nil {
		return "", err
	}
	return fmt.Sprintf("TLS on port %d, mode %s + migrations access", r.in.PoolerPort, pool.Mode), nil
}

// Step 6: fail2ban on the pooler port, and on the cache port with the cache
// module. Without the protection module, the
// Basalith filter and jail are removed; the fail2ban package stays.
func stepGuard(ctx context.Context, r *run) (string, error) {
	if !r.settings.Modules.On(modules.Protection) {
		if err := guard.Remove(ctx, r.i.Runner, r.i.Files); err != nil {
			return "", &StepError{
				Cause: system.Redact("The Basalith fail2ban jail could not be removed: "+shortErr(err)+".", r.redact),
				Fix:   "Look at sudo fail2ban-client status, then run sudo basalith install again.",
			}
		}
		return "disabled", nil
	}
	ports := guard.Ports{Pooler: r.in.PoolerPort}
	if r.settings.Modules.On(modules.Cache) {
		ports.Cache = r.settings.CachePort
	}
	installed, err := guard.Ensure(ctx, r.i.Runner, r.i.Files, ports)
	// Recorded even when the step fails: the packages are there all the same.
	if rerr := r.recordPackages(installed, err != nil); rerr != nil && err == nil {
		return "", rerr
	} else if rerr != nil {
		r.i.logf("   cannot record what Basalith installed: %s", shortErr(rerr))
	}
	if err != nil {
		return "", err
	}
	if ports.Cache != 0 {
		return fmt.Sprintf("fail2ban watches ports %d and %d", ports.Pooler, ports.Cache), nil
	}
	return fmt.Sprintf("fail2ban watches port %d", ports.Pooler), nil
}

// recordPackages adds to the state the packages guard.Ensure installed. The
// record is only ever added to. PackagesChecked (what was not installed was
// already there) is set only when this version knew the server from its
// first install: a first run of the step, or a step redone on a server whose
// step 1 recorded Docker (DockerChecked). Otherwise an earlier version may
// have installed them: unknown.
func (r *run) recordPackages(pkgs []string, failed bool) error {
	if r.st == nil {
		return nil
	}
	in := r.st.Installed
	checked := !failed && (!r.redoing || (in != nil && in.DockerChecked))
	if len(pkgs) == 0 && (!checked || (in != nil && in.PackagesChecked)) {
		return nil
	}
	if in == nil {
		in = &Installed{}
	}
	for _, p := range pkgs {
		if !slices.Contains(in.Packages, p) {
			in.Packages = append(in.Packages, p)
		}
	}
	if checked {
		in.PackagesChecked = true
	}
	r.st.Installed = in
	return r.st.Save()
}

// Step 7: the systemd units, then the metrics collector and the
// timers for the Postgres log cap and the server inventory
// (core units), for the backups, the alerts and the automatic security
// updates. Without the backups module, its timer is
// removed; the backups already made are never touched. Without the
// alerts or updates module, its timer is removed (nothing is called
// if it does not exist).
func stepBackups(ctx context.Context, r *run) (string, error) {
	if err := r.writeUnits(ctx); err != nil {
		return "", err
	}
	backups := r.settings.Modules.On(modules.Backups)
	if backups {
		if err := units.EnableNow(ctx, r.i.Runner, units.BackupTimer); err != nil {
			return "", err
		}
	} else if err := units.RemoveUnits(ctx, r.i.Runner, r.i.Files, units.BackupService, units.BackupTimer); err != nil {
		return "", removeUnitsError("the backup timer", units.BackupTimer, err, r.redact)
	}
	alerts := r.settings.Modules.On(modules.Alerts)
	if alerts {
		if err := units.EnableNow(ctx, r.i.Runner, units.AlertsTimer); err != nil {
			return "", err
		}
	} else if err := units.RemoveUnits(ctx, r.i.Runner, r.i.Files, units.AlertsService, units.AlertsTimer); err != nil {
		return "", removeUnitsError("the alert timer", units.AlertsTimer, err, r.redact)
	}
	auto := r.settings.Modules.On(modules.Updates)
	if auto {
		if err := units.EnableNow(ctx, r.i.Runner, units.UpdatesAutoTimer); err != nil {
			return "", err
		}
		// A changed slot only counts once the timer is restarted; an
		// unchanged file restarts nothing.
		if r.updatesTimerChanged {
			if err := r.restartIfRedoing(ctx, units.UpdatesAutoTimer); err != nil {
				return "", err
			}
			r.updatesTimerChanged = false
		}
	} else if err := units.RemoveUnits(ctx, r.i.Runner, r.i.Files, units.UpdatesAutoService, units.UpdatesAutoTimer); err != nil {
		return "", removeUnitsError("the automatic security update timer", units.UpdatesAutoTimer, err, r.redact)
	}
	// The requests .path unit is core: it is how the console
	// enables the alerts module. Replayed by a request (module
	// change), this step finds it already active: nothing changes.
	if err := units.EnableNow(ctx, r.i.Runner, units.CollectorService, units.LogTrimTimer, units.InventoryTimer, units.UpdatesCheckTimer, units.AlertsRequestPath); err != nil {
		return "", err
	}
	// Likewise for the pool one, apart: a failure names its unit alone.
	if err := units.EnableNow(ctx, r.i.Runner, units.PoolRequestPath); err != nil {
		return "", err
	}
	// And for the domain one (the Domain page of a server without a domain).
	if err := units.EnableNow(ctx, r.i.Runner, units.DomainRequestPath); err != nil {
		return "", err
	}
	// And for the updates one (the install button of the Updates page).
	if err := units.EnableNow(ctx, r.i.Runner, units.UpdatesRequestPath); err != nil {
		return "", err
	}
	if err := r.restartIfRedoing(ctx, units.CollectorService); err != nil {
		return "", err
	}
	// An installation (not a reconcile) shows the module in
	// its summary: the first update no longer has to announce it.
	if !r.reconcile {
		if err := MarkUpdatesNoticed(r.i.Files); err != nil {
			return "", err
		}
	}
	detail := "every night around 3:00, kept " + FormatDays(r.cfg.BackupRetentionDays)
	if !backups {
		detail = "backups disabled (those already made stay in /var/lib/basalith/backups) · metrics collected"
	}
	if alerts {
		detail += " · alerts checked every 5 minutes"
	}
	if auto {
		detail += " · security updates every night at " + r.settings.UpdatesHour
	}
	return detail, nil
}

// Step 8: the console, then the administrator account (the certificate
// renewal is enabled at step 3). An existing account keeps its password.
// Without the console module, its unit is removed and no account is created.
func stepConsole(ctx context.Context, r *run) (string, error) {
	console := fmt.Sprintf("console on 127.0.0.1:%d", r.in.ConsolePort)
	if err := r.writeUnits(ctx); err != nil {
		return "", err
	}
	if !r.settings.Modules.On(modules.Console) {
		if err := units.RemoveUnits(ctx, r.i.Runner, r.i.Files, units.ConsoleService); err != nil {
			return "", removeUnitsError(units.ConsoleService, units.ConsoleService, err, r.redact)
		}
		// WriteUnits has just rewritten the other units: systemd reads them again
		// (RemoveUnits only does it if it removed a file).
		if err := units.DaemonReload(ctx, r.i.Runner); err != nil {
			return "", err
		}
		return "disabled: everything goes through the command line", nil
	}
	if err := units.EnableNow(ctx, r.i.Runner, units.ConsoleService); err != nil {
		return "", err
	}
	if r.redoing {
		if err := r.restartIfRedoing(ctx, units.ConsoleService); err != nil {
			return "", err
		}
		// The console may have been installed without an account (module disabled),
		// then enabled: no password is asked, the step being done.
		ok, err := r.h.hasAdmin(ctx, r.cfg.AdminDSN)
		if err != nil {
			return "", &StepError{
				Cause: system.Redact("The administrator accounts could not be read: "+shortErr(err)+".", r.redact),
				Fix:   "Check that Postgres is running (sudo docker logs " + pgsetup.Container + "), then run sudo basalith install again.",
			}
		}
		if !ok {
			r.noAdmin = true
			// "module enable console" gives the command separately, once.
			if r.moduleChange {
				return console + " · no administrator account", nil
			}
			return console + " · " + NoAdminLine(r.in.AdminEmail), nil
		}
		return console + " · administrator account unchanged", nil
	}
	r.detail("administrator account")
	err := r.h.createAdmin(ctx, r.cfg.AdminDSN, r.in.AdminEmail, r.in.AdminPassword)
	switch {
	case err == nil:
		return console + " · account " + r.in.AdminEmail, nil
	case errors.Is(err, errAdminExists):
		r.adminExisted = true
		return console + " · account " + r.in.AdminEmail + " already exists, password unchanged", nil
	default:
		return "", err
	}
}

// ConsoleOffLine is the closing line of the installation when the console module
// is disabled.
const ConsoleOffLine = "Console: disabled (sudo basalith module enable console to enable it)"

// NoAdminLine says how to create the missing administrator account.
func NoAdminLine(email string) string {
	return "no administrator account: create one with " + adminCreateCommand(email)
}

// CreateAdminLine is the line of "module enable console" when the console
// has no administrator account.
func CreateAdminLine(email string) string {
	return "Create the account: " + adminCreateCommand(email)
}

// adminCreateCommand is the command that creates the account; without a known email,
// the address is to be replaced.
func adminCreateCommand(email string) string {
	if email == "" {
		email = "<your-email>"
	}
	return "sudo basalith admin create " + email
}

// removeUnitsError explains a failed removal of units (module disabled).
func removeUnitsError(what, unit string, err error, redact []string) *StepError {
	return &StepError{
		Cause: system.Redact("systemd could not remove "+what+": "+shortErr(err)+".", redact),
		Fix:   "Run sudo systemctl disable --now " + unit + " to see the error, check the permissions on " + units.UnitDir + ", then run sudo basalith install again.",
	}
}

// writeUnits writes the units (units.WriteUnits) and notes whether the
// automatic updates timer in place changed: a file that did not exist is
// not a change (enable --now starts it with the right slot).
func (r *run) writeUnits(ctx context.Context) error {
	p := units.UnitDir + "/" + units.UpdatesAutoTimer
	before, berr := r.i.Files.Read(p)
	if err := units.WriteUnits(r.i.Files, r.settings.Modules, r.settings.UpdatesHour); err != nil {
		return err
	}
	if after, err := r.i.Files.Read(p); berr == nil && err == nil && !bytes.Equal(before, after) {
		r.updatesTimerChanged = true
	}
	return nil
}

// restartIfRedoing restarts the units when the step is redone: "enable
// --now" does not restart a unit that is already active, which would stay on the old
// binary or the old settings. The restarted units are noted for the
// summary.
func (r *run) restartIfRedoing(ctx context.Context, names ...string) error {
	if !r.redoing {
		return nil
	}
	if err := units.Restart(ctx, r.i.Runner, names...); err != nil {
		return err
	}
	r.restarted = append(r.restarted, names...)
	return nil
}

// toStepError turns a step error into cause and action. The errors of the
// packages already carry theirs; the others are returned masked.
func toStepError(err error, secrets []string) *StepError {
	se := &StepError{Log: LogPath}
	var (
		own   *StepError
		start *pgsetup.StartError
		fw    *firewall.Error
		gd    *guard.Error
		un    *units.Error
		cf    *certfile.Error
		apt   *system.AptError
	)
	switch {
	case errors.As(err, &own):
		se.Cause, se.Fix = own.Cause, own.Fix
	case errors.As(err, &start):
		se.Cause, se.Fix = start.Cause, start.Fix
	case errors.As(err, &fw):
		se.Cause, se.Fix = fw.Cause, fw.Fix
	case errors.As(err, &gd):
		se.Cause, se.Fix = gd.Cause, gd.Fix
	case errors.As(err, &un):
		se.Cause, se.Fix = un.Cause, un.Fix
	case errors.As(err, &cf):
		se.Cause, se.Fix = cf.Cause, cf.Fix
	case errors.As(err, &apt):
		se.Cause = capitalize(apt.Error()) + "."
		se.Fix = "Wait a few minutes, then run sudo basalith install again."
		if !apt.Busy {
			se.Fix = "Run sudo apt-get update to see the error, then run sudo basalith install again."
		}
	default:
		se.Cause = capitalize(err.Error())
		if !strings.HasSuffix(se.Cause, ".") {
			se.Cause += "."
		}
		se.Fix = "See the log (" + LogPath + "), then run sudo basalith install again."
	}
	se.Cause = system.Redact(se.Cause, secrets)
	se.Fix = system.Redact(se.Fix, secrets)
	return se
}

func capitalize(s string) string {
	if s == "" {
		return s
	}
	r := []rune(s)
	return strings.ToUpper(string(r[0])) + string(r[1:])
}

var englishMonths = [...]string{"Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"}

// englishDate writes "Feb 8", like the mockup. The dates shown by
// Basalith are certificate expiry dates: they are written in UTC,
// as certfile, openssl and certbot write them, whatever the zone of the
// server or of the value received.
func englishDate(t time.Time) string {
	t = t.UTC()
	return englishMonths[t.Month()-1] + " " + strconv.Itoa(t.Day())
}

// Step 9: the shared Valkey cache (cache module, off by default). Without the
// module, nothing is asked of Docker: "module disable cache" removes Valkey.
// Its memory is BASALITH_CACHE_MAXMEMORY, or a tenth of the memory base
// (memoryBase).
func stepCache(ctx context.Context, r *run) (string, error) {
	if !r.settings.Modules.On(modules.Cache) {
		return "skipped: module off", nil
	}
	mem := r.settings.CacheMaxMemory
	if mem == 0 {
		ram, err := r.memoryBase()
		if err != nil {
			return "", &StepError{Cause: "The RAM could not be measured to size the cache: " + shortErr(err) + ".",
				Fix: "Write a size in bytes in " + config.KeyCacheMaxMemory + " in " + config.DefaultFile + " (for example 268435456 for 256 MiB), then run sudo basalith install again. The log: " + LogPath + "."}
		}
		mem = config.CacheMaxMemoryFor(int64(ram))
	}
	c := cachesetup.Config{Port: r.settings.CachePort, MaxMemory: mem, MaxClients: r.settings.CacheMaxClients,
		CertFile: cachesetup.CertFile, KeyFile: cachesetup.KeyFile}
	res, err := r.h.cache(ctx, r.i.Runner, r.i.Files, c, r.cfg.ValkeyAdminPassword)
	if err != nil {
		return "", err
	}
	r.valkey = res
	r.unchanged = !res.Changed && !res.Tuned
	detail := fmt.Sprintf("Valkey on port %d (TLS) · %d MiB of memory · %d clients at most", c.Port, c.MaxMemory>>20, c.MaxClients)
	switch res.Keys {
	case cachesetup.KeysKept:
		detail += " · restarted, keys kept"
	case cachesetup.KeysEmptied:
		detail += " · restarted and emptied: " + res.Why
	}
	return detail, nil
}
