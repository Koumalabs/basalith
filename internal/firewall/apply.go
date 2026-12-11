package firewall

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os/exec"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/basalith/basalith/internal/system"
)

const (
	NftPath = "/etc/basalith/firewall.nft"
	// SpecPath keeps the applied Spec, so that Boot reloads it at startup.
	SpecPath = "/etc/basalith/firewall.json"
	UnitPath = "/etc/systemd/system/basalith-firewall.service"

	confDir     = "/etc/basalith"
	nftBin      = "/usr/sbin/nft"
	revertUnit  = "basalith-firewall-revert"
	revertTimer = revertUnit + ".timer"
	revertAfter = "120"
)

// cLocale forces the ufw messages to English (otherwise they follow the system language).
var cLocale = []string{"LC_ALL=C", "LANG=C", "LANGUAGE=C"}

// Mode returns "ufw" if UFW is active, otherwise "nftables". UFW missing (or
// never installed) gives "nftables". Any other "ufw status" error
// is returned: we do not guess the firewall of a machine.
func Mode(ctx context.Context, r system.Runner) (string, error) {
	// ufw translates its messages: we force the C locale.
	res, err := r.Run(ctx, system.Cmd{Name: "ufw", Args: []string{"status"}, Env: cLocale})
	if err != nil {
		if notFound(err) {
			return "nftables", nil
		}
		return "", fail("Could not read the UFW state.",
			"Check the UFW state with \"sudo ufw status\", then run sudo basalith install again.")
	}
	// "Status: active" is written as is by ufw, in lowercase.
	if strings.Contains(string(res.Stdout), "Status: active") {
		return "ufw", nil
	}
	return "nftables", nil
}

// notFound recognizes a command missing from the PATH.
func notFound(err error) bool {
	return errors.Is(err, exec.ErrNotFound) || errors.Is(err, fs.ErrNotExist)
}

func fail(cause, fix string) *Error { return &Error{Cause: cause, Fix: fix} }

const sshFix = "Check the SSH port (sudo ss -tlnp | grep sshd), then run sudo basalith install again."

// Apply opens the necessary ports. With UFW active, we bring back in line
// only the rules commented "basalith" (applyUFW). Otherwise we
// load our nftables table behind an automatic rollback of
// two minutes, canceled only when probe confirms that SSH still answers.
// Running Apply again redoes the whole sequence.
func Apply(ctx context.Context, r system.Runner, f system.Files, s Spec, probe func(ctx context.Context) error) error {
	_, err := ApplyReport(ctx, r, f, s, probe)
	return err
}

// ApplyReport is Apply, with the report of what is open.
func ApplyReport(ctx context.Context, r system.Runner, f system.Files, s Spec, probe func(ctx context.Context) error) (Report, error) {
	if err := s.Validate(); err != nil {
		return Report{}, err
	}
	mode, err := Mode(ctx, r)
	if err != nil {
		return Report{}, err
	}
	if mode == "ufw" {
		return applyUFW(ctx, r, f, s)
	}
	// Boot and refresh load firewall.nft and firewall.json without a probe:
	// rules that were not confirmed must not stay in them.
	saved := snapshot(f, NftPath, SpecPath)
	confirmed, err := applyNft(ctx, r, f, s, probe)
	if err != nil && !confirmed {
		if rerr := saved.restore(f); rerr != nil {
			msg := " The previous rules could not be put back in " + NftPath + " and " + SpecPath +
				": they would be loaded at the next boot without a check. Run sudo basalith install again before any reboot."
			var fe *Error
			if errors.As(err, &fe) {
				err = errors.Join(&Error{Cause: fe.Cause + msg, Fix: fe.Fix}, rerr)
			} else {
				err = errors.Join(err, fmt.Errorf("putting back the saved rules: %w", rerr))
			}
		}
	}
	return Report{Mode: mode, Ports: s.OpenPorts(), UDPPorts: s.UDPPorts(), Loaded: confirmed}, err
}

// savedFiles is the content of files before a load; nil: the file did not
// exist. A file that could not be read is left out: it is not touched.
type savedFiles map[string][]byte

func snapshot(f system.Files, paths ...string) savedFiles {
	s := savedFiles{}
	for _, p := range paths {
		data, err := f.Read(p)
		switch {
		case err == nil:
			s[p] = data
		case errors.Is(err, fs.ErrNotExist):
			s[p] = nil
		}
	}
	return s
}

// restore puts the files back as they were, or removes those that did not
// exist; a file already as it was is not touched. It returns every failure.
func (s savedFiles) restore(f system.Files) error {
	var errs []error
	for p, data := range s {
		cur, err := f.Read(p)
		if data == nil {
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err := f.Remove(p); err != nil {
				errs = append(errs, fmt.Errorf("removing %s: %w", p, err))
			}
			continue
		}
		if err == nil && bytes.Equal(cur, data) {
			continue
		}
		if err := f.Write(p, data, 0o644, "root", "root"); err != nil {
			errs = append(errs, fmt.Errorf("writing %s back: %w", p, err))
		}
	}
	return errors.Join(errs...)
}

// removeNft removes the "inet basalith" table if it exists, then
// firewall.nft and firewall.json (missing: not an error).
func removeNft(ctx context.Context, r system.Runner, f system.Files) error {
	var errs []error
	if err := deleteTable(ctx, r); err != nil && !tableAbsent(err) {
		errs = append(errs, fmt.Errorf("removing the nftables table: %w", err))
	}
	for _, p := range []string{NftPath, SpecPath} {
		if err := f.Remove(p); err != nil {
			errs = append(errs, fmt.Errorf("removing %s: %w", p, err))
		}
	}
	return errors.Join(errs...)
}

const diskFix = "Check the disk space (df -h /etc) and look at /var/log/basalith/install.log."

func fileErr(what string, err error) error {
	if err == nil {
		return nil
	}
	return fail("Could not write "+what+".", diskFix)
}

// ensureNft installs nftables if it is missing (blank VPS, minimal Debian).
// A first install failure triggers an "apt-get update" then a
// second attempt.
func ensureNft(ctx context.Context, r system.Runner) error {
	_, err := r.Run(ctx, system.Cmd{Name: "nft", Args: []string{"--version"}})
	if err == nil {
		return nil
	}
	if !notFound(err) {
		return fail("The command \"nft --version\" failed.", diskFix)
	}
	if err := system.AptInstall(ctx, r, "nftables"); err != nil {
		return aptError(err)
	}
	return nil
}

// aptError summarizes an apt-get failure without copying its output.
func aptError(err error) error {
	var ae *system.AptError
	if errors.As(err, &ae) && ae.Busy {
		return fail("nftables is not installed: the package manager is busy (automatic updates).",
			"Wait a few minutes, then run sudo basalith install again.")
	}
	return fail("nftables is not installed and its installation failed.",
		"Run \"sudo apt-get update && sudo apt-get install nftables\", then run sudo basalith install again.")
}

func deleteTable(ctx context.Context, r system.Runner) error {
	_, err := r.Run(ctx, system.Cmd{Name: "nft", Args: []string{"delete", "table", "inet", "basalith"}})
	return err
}

// applyNft loads the rules behind the rollback timer. confirmed: the probe
// passed and the rollback was cancelled, the new rules stay loaded (a later
// error is about the boot unit only).
func applyNft(ctx context.Context, r system.Runner, f system.Files, s Spec, probe func(ctx context.Context) error) (confirmed bool, err error) {
	rules, err := s.Nft()
	if err != nil {
		return false, err
	}
	if err := ensureNft(ctx, r); err != nil {
		return false, err
	}
	specJSON, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return false, err
	}
	if err := f.MkdirAll(confDir, 0o755, "root", "root"); err != nil {
		return false, fileErr(confDir, err)
	}
	if err := f.Write(NftPath, rules, 0o644, "root", "root"); err != nil {
		return false, fileErr(NftPath, err)
	}
	if err := f.Write(SpecPath, append(specJSON, '\n'), 0o644, "root", "root"); err != nil {
		return false, fileErr(SpecPath, err)
	}

	// A timer left over from an interrupted run would make systemd-run fail;
	// these two commands may fail with no consequence.
	_, _ = r.Run(ctx, system.Cmd{Name: "systemctl", Args: []string{"stop", revertTimer}})
	_, _ = r.Run(ctx, system.Cmd{Name: "systemctl", Args: []string{"reset-failed", revertUnit + ".service", revertTimer}})

	// Safeguard: if we do not confirm SSH, systemd removes the table by itself.
	if _, err := r.Run(ctx, system.Cmd{Name: "systemd-run", Args: []string{
		"--unit=" + revertUnit, "--on-active=" + revertAfter, "--timer-property=AccuracySec=1s",
		nftBin, "delete", "table", "inet", "basalith",
	}}); err != nil {
		// An unconfirmed table from a killed run has no rollback
		// left: we remove it (missing, the error does not matter).
		_ = deleteTable(ctx, r)
		return false, fail("The automatic firewall rollback could not be scheduled: the Basalith rules were removed and the server is not filtered until sudo basalith install has succeeded.",
			"Check that systemd works (systemctl status), then run sudo basalith install again.")
	}

	if _, err := r.Run(ctx, system.Cmd{Name: "nft", Args: []string{"-f", NftPath}}); err != nil {
		// nft -f is atomic: nothing is loaded. We disarm.
		_, _ = r.Run(ctx, system.Cmd{Name: "systemctl", Args: []string{"stop", revertTimer}})
		return false, fail("nftables refused the firewall rules: nothing was applied.",
			"Look at the log for the nft message (/var/log/basalith/install.log), then run sudo basalith install again.")
	}

	port := s.SSHPorts[0]
	if s.ProbePort != 0 {
		port = s.ProbePort
	}
	if probe != nil {
		err = probe(ctx)
	}
	if err != nil {
		cause := fmt.Sprintf("After the firewall was enabled, SSH no longer answered on port %d: the rules were removed.", port)
		if deleteTable(ctx, r) != nil {
			cause = fmt.Sprintf("After the firewall was enabled, SSH no longer answered on port %d, and the automatic removal failed: it will happen in 2 minutes.", port)
		}
		return false, fail(cause, sshFix)
	}

	if _, err := r.Run(ctx, system.Cmd{Name: "systemctl", Args: []string{"stop", revertTimer}}); err != nil {
		// Active rules under a rollback that is still scheduled
		// would disappear in 2 minutes without the state knowing: we
		// remove them right away.
		if deleteTable(ctx, r) != nil {
			return false, fail("The firewall rollback could not be canceled, and removing the rules failed: they will be removed automatically in 2 minutes.",
				"Run sudo basalith install again once the removal has gone through (sudo nft list tables).")
		}
		return false, fail("The firewall rollback could not be canceled: the rules were removed as a precaution.",
			"Run sudo basalith install again.")
	}

	return true, enableUnits(ctx, r, f)
}

// What is lost when a firewall unit is missing, for the error messages.
const (
	lostReboot   = "The firewall is active, but will not be reloaded at reboot"
	lostSSH      = "The firewall is active, but a new SSH port will not be added to it automatically"
	lostNftables = "The firewall is active, but a restart of nftables would remove it"
)

// enableUnits writes the firewall units and enables them. The rules are
// already loaded: the boot unit is enabled without --now. The path unit
// starts now (it watches the sshd configuration). The nftables unit starts
// only if nftables.service is active: started while nftables is not, it
// would stay active, and "systemctl start nftables" (which flushes the
// ruleset) would not run it again; inactive, that start pulls it in.
func enableUnits(ctx context.Context, r system.Runner, f system.Files) error {
	dir := path.Dir(UnitPath) + "/"
	for _, u := range []struct {
		name, lost string
		data       []byte
	}{
		{path.Base(UnitPath), lostReboot, Unit()},
		{NftablesUnitName, lostNftables, NftablesUnit()},
		{SSHPathName, lostSSH, SSHPathUnit()},
		{SSHServiceName, lostSSH, SSHServiceUnit()},
	} {
		if err := f.Write(dir+u.name, u.data, 0o644, "root", "root"); err != nil {
			return fail(u.lost+": writing "+dir+u.name+" failed.", diskFix)
		}
	}
	systemctl := func(args ...string) error {
		_, err := r.Run(ctx, system.Cmd{Name: "systemctl", Args: args})
		return err
	}
	if systemctl("daemon-reload") != nil {
		return fail(lostReboot+": reloading systemd failed.",
			"Run \"sudo systemctl daemon-reload\", then run sudo basalith install again.")
	}
	if systemctl("enable", path.Base(UnitPath)) != nil {
		return fail(lostReboot+": enabling basalith-firewall.service failed.",
			"Run \"sudo systemctl enable basalith-firewall.service\", then run sudo basalith install again.")
	}
	// The fixes are whole literals: the console table (fix-commands.json)
	// is checked against them.
	if systemctl("enable", "--now", SSHPathName) != nil {
		return fail(lostSSH+": enabling "+SSHPathName+" failed.",
			"Run \"sudo systemctl enable --now basalith-firewall-ssh.path\", then run sudo basalith install again.")
	}
	if systemctl("enable", NftablesUnitName) != nil {
		return fail(lostNftables+": enabling "+NftablesUnitName+" failed.",
			"Run \"sudo systemctl enable basalith-firewall-nftables.service\", then run sudo basalith install again.")
	}
	// is-active fails (exit 3) when nftables.service is inactive or absent.
	if systemctl("is-active", "--quiet", "nftables.service") == nil && systemctl("start", NftablesUnitName) != nil {
		return fail("The firewall is active, but a reload of nftables would remove it: starting "+NftablesUnitName+" failed.",
			"Look at \"sudo journalctl -u basalith-firewall-nftables.service -n 50\", then run sudo basalith install again.")
	}
	return nil
}

// Boot reloads the firewall at startup ("basalith firewall boot"). It reads
// firewall.json, adds the SSH ports that discover finds now (sshd may
// have changed port since the install), regenerates firewall.nft and
// loads it. No probe or rollback: nobody is connected.
//
// At startup, sshd may not be listening yet; SSHPorts also reads the
// configuration (ssh.socket, "sshd -T"), which does not depend on listening.
// If discover fails, we keep the saved ports. If firewall.json is missing
// or unreadable, we load firewall.nft as is.
func Boot(ctx context.Context, r system.Runner, f system.Files, discover func(ctx context.Context) ([]int, error)) error {
	load := func() error {
		if _, err := r.Run(ctx, system.Cmd{Name: "nft", Args: []string{"-f", NftPath}}); err != nil {
			return fmt.Errorf("loading %s: %w", NftPath, err)
		}
		return nil
	}
	var s Spec
	data, err := f.Read(SpecPath)
	if err == nil {
		err = json.Unmarshal(data, &s)
	}
	if err != nil {
		return load()
	}
	if discover != nil {
		// Bounded: nft -f must always run quickly at startup.
		dctx, cancel := context.WithTimeout(ctx, discoverTimeout)
		found, derr := discover(dctx)
		cancel()
		if derr == nil {
			s.SSHPorts = append(s.SSHPorts, found...)
		}
	}
	s.SSHPorts = s.sshPorts()
	rules, err := s.Nft()
	if err != nil {
		// Better the old rule set than no firewall.
		if lerr := load(); lerr != nil {
			return lerr
		}
		return err
	}
	if err := f.Write(NftPath, rules, 0o644, "root", "root"); err != nil {
		// Files.Write is atomic: the old file is intact.
		if lerr := load(); lerr != nil {
			return lerr
		}
		return err
	}
	return load()
}

// DefaultProbe opens a TCP connection to 127.0.0.1:port (5 s timeout).
//
// Beware: it goes through the lo interface, so through "iif lo accept". It
// proves that sshd still listens and that nft accepted the rule set; it
// does not prove that the outside can reach the port. We do not try
// the public IP either: on NAT 1:1 clouds the "hairpin" return
// often fails, and the step would stay blocked. What really protects
// against lockout is the "established,related" rule (the
// current SSH session survives) and the automatic rollback.
func DefaultProbe(port int) func(ctx context.Context) error {
	return func(ctx context.Context) error {
		addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
		d := net.Dialer{Timeout: 5 * time.Second}
		c, err := d.DialContext(ctx, "tcp", addr)
		if err != nil {
			return fmt.Errorf("connecting to %s: %w", addr, err)
		}
		return c.Close()
	}
}

// discoverTimeout bounds the discovery of SSH ports at startup (variable
// so that the tests shorten it).
var discoverTimeout = 15 * time.Second

// Removed says what Remove removed: the firewall mode and, with UFW, the
// deleted rules. UFWSkipped: no UFW rule was touched, for lack of
// known SSH ports.
type Removed struct {
	Mode       string
	UFWRules   []string
	UFWSkipped bool
}

// ErrSSHPortsUnknown: Remove received no SSH port and therefore does not touch
// any UFW rule, to never risk closing SSH.
var ErrSSHPortsUnknown = &Error{
	Cause: "The SSH ports are unknown: no UFW rule was removed, so as not to risk cutting SSH.",
	Fix:   "Remove the rules commented \"# basalith\" yourself: \"sudo ufw status numbered\", then \"sudo ufw delete <number>\", from the highest number to the lowest.",
}

// Remove undoes Apply. With UFW active, it deletes only the Basalith
// rules (commented "basalith", of the form that Apply writes), except
// those of a port of sshPorts, rereading the list before each one and trying
// them all even if one fails. Without sshPorts, it deletes
// none (ErrSSHPortsUnknown). In both modes, it disarms the
// rollback, deletes the nftables table "inet basalith" if it exists then
// the files firewall.nft and firewall.json. The systemd unit is removed
// with the others (units.Remove, units.RemoveUnits). What is already missing
// is not an error.
func Remove(ctx context.Context, r system.Runner, f system.Files, sshPorts []int) (Removed, error) {
	mode, err := Mode(ctx, r)
	if err != nil {
		return Removed{}, err
	}
	got := Removed{Mode: mode}
	var errs []error
	if mode == "ufw" {
		if len(sshPorts) == 0 {
			got.UFWSkipped = true
			errs = append(errs, ErrSSHPortsUnknown)
		} else if err := removeUFW(ctx, r, sshPorts, &got); err != nil {
			errs = append(errs, err)
		}
	}
	// A rollback that is still scheduled does no harm, but we might as well disarm it.
	_, _ = r.Run(ctx, system.Cmd{Name: "systemctl", Args: []string{"stop", revertTimer}})
	if err := removeNft(ctx, r, f); err != nil {
		errs = append(errs, err)
	}
	return got, errors.Join(errs...)
}

func removeUFW(ctx context.Context, r system.Runner, sshPorts []int, got *Removed) error {
	rules, err := readUFW(ctx, r)
	if err != nil {
		return err
	}
	keys := staleKeys(rules, func(u ufwRule) bool { return u.onPort(sshPorts) })
	var errs []error
	failed := map[string]bool{}
	for _, k := range keys {
		if err := deleteOurs(ctx, r, k); err != nil {
			errs = append(errs, err)
			failed[k.to] = true
		}
	}
	// In the order of the list, once per rule (IPv4 and IPv6).
	for i := len(keys) - 1; i >= 0; i-- {
		if to := keys[i].to; !failed[to] && !slices.Contains(got.UFWRules, to) {
			got.UFWRules = append(got.UFWRules, to)
		}
	}
	return errors.Join(errs...)
}

// tableAbsent recognizes "the table does not exist" (or nft missing from the machine).
func tableAbsent(err error) bool {
	if notFound(err) {
		return true
	}
	var ee *system.ExitError
	return errors.As(err, &ee) && strings.Contains(strings.ToLower(ee.Stderr), "no such file or directory")
}
