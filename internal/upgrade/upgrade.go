// Package upgrade replaces the Basalith binary with a new version and
// goes back to the old one if the new one does not settle in (basalith upgrade).
//
// The binary in place is kept in PreviousPath, the new one is written in its
// place, then the new one reapplies the configuration (basalith
// upgrade apply). On failure, the old one comes back and reapplies its own.
// The update state (StatePath) makes it possible to cancel, at the next
// command, an update cut off in the middle.
package upgrade

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/basalith/basalith/internal/cachesetup"
	"github.com/basalith/basalith/internal/config"
	"github.com/basalith/basalith/internal/firewall"
	"github.com/basalith/basalith/internal/hostcheck"
	"github.com/basalith/basalith/internal/install"
	"github.com/basalith/basalith/internal/modules"
	"github.com/basalith/basalith/internal/release"
	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/units"
)

// Update paths.
const (
	// BinaryPath is the installed binary, the one of the systemd units.
	BinaryPath = firewall.BinaryPath
	// PreviousPath keeps the binary replaced by the last update.
	PreviousPath = "/usr/local/bin/basalith.previous"
	// StatePath is the state of the current or last update.
	StatePath = "/var/lib/basalith/upgrade-state.json"
	// LogPath receives the course of the update and the output of apply.
	LogPath = install.LogDir + "upgrade.log"
	// LockPath prevents two updates at the same time.
	LockPath = "/var/lib/basalith/upgrade.lock"
	// ReportEnv names the file where "upgrade apply" writes its Report.
	ReportEnv = "BASALITH_UPGRADE_REPORT"
)

// Delays of "upgrade apply": the health check is redone every
// HealthInterval, for HealthTimeout at most.
// It needs readings without regression and identical services
// (hostcheck.Result.Instances: same InvocationID, same NRestarts) over
// StableWindow at least: a service in a restart loop sometimes gives
// a clean reading.
const (
	HealthTimeout  = 90 * time.Second
	HealthInterval = 3 * time.Second
	StableWindow   = 10 * time.Second
)

// Phrases to type: unsigned binary, old version without rollback.
const (
	unsignedPhrase   = "unsigned"
	noRollbackPhrase = "no rollback"
)

// rollbackUnits are restarted when the old binary does not know how to
// reapply its configuration: they run the installed binary.
var rollbackUnits = []string{units.ConsoleService, units.PoolerLogService}

// ForgottenUnits are the units that only a binary that knows the modules
// can run: they are removed (Deps.ForgetUnits) before moving
// to a binary that does not know them, otherwise they would restart in a loop
// on an unknown command.
var ForgottenUnits = []string{units.CollectorService, units.AlertsService, units.AlertsTimer, units.InventoryService, units.InventoryTimer, units.UpdatesCheckService, units.UpdatesCheckTimer, units.UpdatesAutoService, units.UpdatesAutoTimer, units.AlertsRequestPath, units.AlertsRequestService, units.PoolRequestPath, units.PoolRequestService, units.DomainRequestPath, units.DomainRequestService, units.UpdatesRequestPath, units.UpdatesRequestService}

// StoppedOnRollback are disabled and stopped at each rollback,
// before the apply of the old binary: if it does not know "basalith
// inventory", "basalith updates check", "basalith updates apply",
// "basalith alerts request", "basalith pool request", "basalith domain
// request", "basalith updates request" or "basalith firewall refresh", the timer (or the .path unit, at
// each console drop or change of the sshd configuration) would make its
// service fail; if it knows it, its apply enables it again (like the next
// installation or update). A unit that is not installed (the firewall's
// with UFW or the module off) is left out by Deps.DisableUnits.
var StoppedOnRollback = []string{units.InventoryTimer, units.UpdatesCheckTimer, units.UpdatesAutoTimer, units.AlertsRequestPath, units.PoolRequestPath, units.DomainRequestPath, units.UpdatesRequestPath,
	firewall.SSHPathName, firewall.SSHServiceName}

// ErrBusy: the common lock is held. All the commands that change the
// machine take it (install, upgrade, uninstall, module enable|disable,
// cert renew|reload, alerts configure|remove): the message cannot
// say which one.
var ErrBusy = errors.New("Another Basalith command (installation, update, uninstall, module, certificate or alerts) is already running (lock " + LockPath + "): wait for it to finish, then run again.")

// ErrNothingChanged is wrapped by each refusal of Run from before any
// change to the machine (versions, lock, state, installation,
// download and signature, reading, comparison, modules, Preflight,
// doctor checks, confirmation, backup, copy of PreviousPath,
// writing of the Staged state); never by an exit from after. The automatic
// update (updates apply) uses it to retry the following night. The
// text shown does not change. Never when this run first canceled an
// interrupted update (rollback: the machine changed).
var ErrNothingChanged = errors.New("nothing was changed")

// unchangedError is a refusal from before any change: same text as err,
// errors.Is(…, ErrNothingChanged) is true.
type unchangedError struct{ err error }

func (e *unchangedError) Error() string   { return e.err.Error() }
func (e *unchangedError) Unwrap() []error { return []error{e.err, ErrNothingChanged} }

// unchanged marks err as a refusal from before any change; nil stays nil.
func unchanged(err error) error {
	if err == nil {
		return nil
	}
	return &unchangedError{err: err}
}

// ErrInconsistent is wrapped by an error of Run after which neither version is
// fully in place: the update failed, and so did the return to the previous one.
var ErrInconsistent = errors.New("the previous version could not be put back")

// inconsistentError: same text as err, errors.Is(…, ErrInconsistent) is true.
type inconsistentError struct{ err error }

func (e *inconsistentError) Error() string   { return e.err.Error() }
func (e *inconsistentError) Unwrap() []error { return []error{e.err, ErrInconsistent} }

// Phase is the step the update is at.
type Phase string

const (
	// Staged: the old binary is kept, the new one is going to be (or is) in place.
	Staged Phase = "staged"
	// Applied: the new binary reapplied the configuration.
	Applied Phase = "applied"
	// RolledBack: the old binary came back.
	RolledBack Phase = "rolled-back"
)

// State is the content of StatePath.
type State struct {
	From  string    `json:"from"`
	To    string    `json:"to"`
	Phase Phase     `json:"phase"`
	At    time.Time `json:"at"`
}

// Report is what "upgrade apply" restarted, so that "upgrade" says it.
type Report struct {
	PostgresRestarted bool `json:"postgresRestarted"`
	PostgresRecreated bool `json:"postgresRecreated"`
	PoolerRecreated   bool `json:"poolerRecreated"`
	// PostgresPaused: PgBouncer held its clients during the Postgres
	// restart; absent from the report of an older candidate.
	PostgresPaused bool `json:"postgresPaused,omitempty"`
	// Downtime: measured cut of Postgres and the pooler during the
	// reconcile (install.Summary.Downtime); zero without a restart or
	// for a binary that does not measure it.
	Downtime time.Duration `json:"downtime,omitempty"`
	// CacheKeys, CacheWhy, CacheDowntime: what became of the keys of a Valkey
	// that was restarted (cachesetup.Result); absent from the report of an
	// older candidate.
	CacheKeys     string        `json:"cacheKeys,omitempty"`
	CacheWhy      string        `json:"cacheWhy,omitempty"`
	CacheDowntime time.Duration `json:"cacheDowntime,omitempty"`
}

// Steps of an update (Deps.OnStep), in order. StepRollback only comes after a
// failure.
const (
	StepPrepare  = "prepare" // download, signature, checks
	StepBackup   = "backup"
	StepInstall  = "install"
	StepVerify   = "verify"
	StepRollback = "rollback"
)

const (
	// CheckingLine is printed by "upgrade apply" when it starts to verify the
	// installation. "upgrade" runs the apply of another version: it reads the
	// line there. A version that writes it otherwise only loses StepVerify.
	CheckingLine = "Checking the installation…"
	// cacheEmptiedLine starts the line "upgrade apply" prints when the keys of
	// the cache were lost, with the reason and a final period.
	cacheEmptiedLine = "The cache was emptied: "
)

// FS reads and writes the files (system.Files satisfies it). Write is atomic.
type FS interface {
	Read(path string) ([]byte, error)
	Write(path string, data []byte, perm fs.FileMode, owner, group string) error
}

// Options are the options of "basalith upgrade".
type Options struct {
	// Version targets a specific version ("vX.Y.Z"); empty: the latest.
	Version string
	// File installs a local, unsigned binary (development, test VM).
	File string
	// AllowDowngrade allows going back to an older version.
	AllowDowngrade bool
	// Yes skips the confirmation of an unsigned binary.
	Yes bool
	// AllowUnhealthy continues despite checks already failing.
	AllowUnhealthy bool
}

// Deps groups what Run needs outside the machine and the disk.
type Deps struct {
	Files FS
	// Out is the screen; Log, the log (LogPath); nil: no log.
	Out, Log io.Writer
	// In provides the confirmation of an unsigned binary.
	In  io.Reader
	Now func() time.Time
	// Installed returns an error if the installation is not finished.
	Installed func() error
	// Fetch downloads and verifies a version (empty: the latest).
	Fetch func(ctx context.Context, version string) (release.Release, error)
	// ReadFile reads the --file binary.
	ReadFile func(path string) ([]byte, error)
	// Version runs "<path> version" and returns the number.
	Version func(ctx context.Context, path string) (string, error)
	// Apply runs "<path> upgrade apply", output copied into out;
	// known are the items already failing before the update (failureKeys).
	Apply func(ctx context.Context, path string, known []string, out io.Writer) (Report, error)
	// Health runs the basalith doctor checks; nil: none.
	Health func(ctx context.Context) []hostcheck.Result
	// HoldSignals makes the process ignore the terminal hangup;
	// onHangup is called if the terminal hangs up afterwards. nil: nothing.
	HoldSignals func(onHangup func())
	// Backup backs up all the databases and returns the files written.
	Backup func(ctx context.Context) ([]string, error)
	// Lock takes the LockPath lock without waiting (FileLock); ErrBusy
	// if it is held. The returned function releases it.
	Lock func() (func(), error)
	// SupportsApply says whether the binary at path knows "upgrade apply"
	// (ExecSupportsApply), without running anything else.
	SupportsApply func(ctx context.Context, path string) bool
	// Restart restarts systemd units: rollback to a binary
	// that does not know how to reapply its configuration.
	Restart func(ctx context.Context, units ...string) error
	// SupportsModules says whether the binary at path knows the modules
	// (ExecSupportsModules); an error: it could not be run. nil: yes.
	SupportsModules func(ctx context.Context, path string) (bool, error)
	// ModulesOff lists the disabled modules (basalith.conf); an error:
	// the state of the modules is unreadable. nil: none.
	ModulesOff func() ([]modules.Name, error)
	// ProbeDir hosts the private copies of the candidate run before it is
	// put in place (version, modules probe): a folder owned by root, on a
	// file system where programs can be run (not /tmp, sometimes noexec).
	// Empty: the system temporary folder.
	ProbeDir string
	// Preflight refuses, before any change, a reconcile
	// that the current installation would refuse (install.Installer.
	// FirewallOffCheck): a refusal during "upgrade apply" would make it go back to
	// the old binary, which would apply it without a check. nil: nothing.
	Preflight func(ctx context.Context) error
	// IPMode says whether the server runs without a domain (install.IPMode on
	// basalith.conf). An error: unknown, nothing is refused. nil: not IP mode.
	IPMode func() (bool, error)
	// PostgresUID returns the uid of basalith-postgres (units.PostgresAccount),
	// the user Postgres runs as. An error: unknown, nothing is refused. nil:
	// 999.
	PostgresUID func() (int, error)
	// ForgetUnits removes ForgottenUnits (units.RemoveUnits); nil: nothing.
	ForgetUnits func(ctx context.Context) error
	// DisableUnits disables and stops units (systemctl disable --now),
	// leaving out those that are not installed:
	// StoppedOnRollback, at each rollback. nil: nothing.
	DisableUnits func(ctx context.Context, units ...string) error
	// Secrets are masked in everything upgrade writes (apply output included).
	Secrets []string
	// OnReport receives the Report of the successful apply of the new binary (what
	// restarted, measured cut); never on failure or
	// rollback. nil: nothing.
	OnReport func(Report)
	// OnStep is told each step as it starts. nil: nothing.
	OnStep func(step string)
}

// candidate is the binary that will replace the one in place.
type candidate struct {
	version string
	bin     []byte
	signed  bool
}

type upgrader struct {
	d       Deps
	in      *bufio.Reader // a single buffered reader for all the questions
	backups []string      // backups from step 2, cited if everything fails
	known   []string      // items already failing before (--allow-unhealthy, failureKeys)
	screen  *Screen       // screen that never blocks
	resumed *State        // interrupted update canceled in this run
	emptied string        // line of an apply that emptied the cache
}

func (u *upgrader) step(s string) {
	if u.d.OnStep != nil {
		u.d.OnStep(s)
	}
}

// Run updates Basalith. The returned error is the full message for
// the user (cause, state left, what to do), secrets masked.
func Run(ctx context.Context, d Deps, o Options) error {
	u := &upgrader{d: d}
	// The screen must never block the update (sudo pty that no longer reads
	// after an SSH cut): Out goes through a Screen.
	if scr, ok := d.Out.(*Screen); ok {
		u.screen = scr
	} else {
		out := d.Out
		if out == nil {
			out = io.Discard
		}
		u.screen = NewScreen(out)
		defer u.screen.Close()
	}
	if d.In != nil {
		u.in = bufio.NewReader(d.In)
	}
	err := u.run(ctx, o)
	if err != nil {
		red := errors.New(u.redact(err.Error()))
		u.logf("failed: %s", red)
		// An interrupted update canceled in this run changed the
		// machine: the refusal that follows is no longer "nothing was changed".
		if errors.Is(err, ErrNothingChanged) && u.resumed == nil {
			return unchanged(red)
		}
		if errors.Is(err, ErrInconsistent) {
			return &inconsistentError{err: red}
		}
		return red
	}
	return nil
}

func (u *upgrader) run(ctx context.Context, o Options) error {
	if o.File != "" && o.Version != "" {
		return unchanged(errors.New("Choose --version or --file, not both."))
	}
	// The lock covers everything, resume included: a "staged" seen under the
	// lock is necessarily a cut update, never one in progress.
	unlock, err := u.d.Lock()
	if err != nil {
		if errors.Is(err, ErrBusy) {
			return unchanged(ErrBusy)
		}
		return unchanged(fmt.Errorf("Error: %s", err))
	}
	defer unlock()
	u.logf("== %s · basalith upgrade", u.d.Now().UTC().Format(time.RFC3339))

	// An update cut during step 4 is canceled before anything else.
	st, err := ReadState(u.d.Files)
	if err != nil {
		return unchanged(fmt.Errorf("Error: %s", err))
	}
	if st.Phase == Staged {
		u.say("An update to Basalith %s did not complete: going back to Basalith %s.\n", st.To, st.From)
		restarted, err := u.rollback(ctx, st)
		if err != nil {
			return u.incoherent(st.From, err)
		}
		u.say("Basalith %s put back in place: an interrupted update was canceled.\n", st.From)
		u.resumed = &st
		if restarted {
			u.say("%s\n", mayRemain(st.To))
		}
		u.say("\n")
	}

	u.step(StepPrepare)
	// Up to replace, no exit changed anything more (unchanged).
	if err := u.d.Installed(); err != nil {
		return unchanged(fmt.Errorf("Error: %s", err))
	}
	cand, err := u.candidate(ctx, o)
	if err != nil {
		return unchanged(err)
	}
	cur, err := u.d.Files.Read(BinaryPath)
	if err != nil {
		return unchanged(fmt.Errorf("Error: cannot read %s: %s", BinaryPath, err))
	}
	from, err := u.d.Version(ctx, BinaryPath)
	if err != nil {
		return unchanged(fmt.Errorf("Error: version of %s unreadable: %s\nNothing was changed.", BinaryPath, err))
	}
	if sha256.Sum256(cur) == sha256.Sum256(cand.bin) {
		u.say("Basalith %s is already up to date\n", from)
		return nil
	}
	c, cerr := release.CompareVersions(cand.version, from)
	switch {
	case cerr != nil:
		// A development version ("dev") cannot be compared.
		u.say("Versions cannot be compared (%s → %s): no check of going back to an older version.\n", from, cand.version)
	case c == 0 && cand.signed:
		u.say("Basalith %s is already up to date\n", from)
		return nil
	case c < 0 && !o.AllowDowngrade:
		return unchanged(fmt.Errorf("Basalith %s is older than the installed version (%s): nothing was changed.\nTo go back to that version, run again with --allow-downgrade.", cand.version, from))
	}
	if err := u.checkIPMode(cand); err != nil {
		return unchanged(err)
	}
	if err := u.checkPostgresUID(cand); err != nil {
		return unchanged(err)
	}
	if err := u.checkModules(ctx, cand); err != nil {
		return unchanged(err)
	}
	if u.d.Preflight != nil {
		if err := u.d.Preflight(ctx); err != nil {
			return unchanged(preflightError(err))
		}
	}
	if err := u.checkHealth(ctx, o); err != nil {
		return unchanged(err)
	}
	// The old binary must know how to reapply its configuration for the
	// rollback; we ask before touching anything.
	if !u.d.SupportsApply(ctx, BinaryPath) {
		u.say("Warning: the old version cannot roll back automatically: if it fails, you will have to run sudo basalith install again with the old binary.\n")
		if !o.Yes && !u.confirm(noRollbackPhrase) {
			return unchanged(errors.New("Canceled: nothing was changed."))
		}
	}
	return u.replace(ctx, from, cand, cur)
}

// preflightError returns the refusal of Preflight: the cause, the action if there is
// one (install.StepError), then "Nothing was changed.".
func preflightError(err error) error {
	var se *install.StepError
	if errors.As(err, &se) {
		msg := se.Cause
		if se.Fix != "" {
			msg += "\n→ " + se.Fix
		}
		return errors.New(msg + "\nNothing was changed.")
	}
	return fmt.Errorf("%s\nNothing was changed.", err)
}

// MinVersionCustomPostgresUID is the first release that runs Postgres as
// basalith-postgres when its uid is not 999 (docker run --user). It MUST
// equal that release: change it with the release if the number differs.
const MinVersionCustomPostgresUID = "0.3.0"

// checkPostgresUID refuses, before any change, a binary older than
// MinVersionCustomPostgresUID on a server whose Postgres does not run as
// uid 999: that binary would recreate the container without --user, as 999,
// which does not own the data. Such a server could not be installed by
// those versions anyway. A version that cannot be read or compared
// (development build) is let through, as for the downgrade check.
func (u *upgrader) checkPostgresUID(cand candidate) error {
	if u.d.PostgresUID == nil {
		return nil
	}
	c, err := release.CompareVersions(cand.version, "v"+MinVersionCustomPostgresUID)
	if err != nil || c >= 0 {
		return nil
	}
	if uid, err := u.d.PostgresUID(); err != nil || uid == units.PostgresUID {
		return nil
	}
	return errors.New("This server's Postgres runs with a user id other than 999, which versions before " +
		MinVersionCustomPostgresUID + " cannot start. Stay on this version.\nNothing was changed.")
}

// checkIPMode refuses, before any change, a binary older than the first
// release that knows IP mode on a server without a domain. A version that
// cannot be read or compared (development build) is let through, as for the
// downgrade check. The automatic rollback goes back to a binary that already
// ran this server and does not pass here.
func (u *upgrader) checkIPMode(cand candidate) error {
	if u.d.IPMode == nil {
		return nil
	}
	c, err := release.CompareVersions(cand.version, release.FirstIPModeVersion)
	if err != nil || c >= 0 {
		return nil
	}
	if ip, err := u.d.IPMode(); err != nil || !ip {
		return nil
	}
	return fmt.Errorf("This server has no domain: Basalith %s cannot run it. Add a domain first (console, Server > Domain).\nNothing was changed.", cand.version)
}

// checkModules refuses, before any change, to move to a binary that
// does not know the modules when one of them is disabled: that binary
// would turn everything back on. The alerts, the automatic updates and the
// cache do not count: such a binary does not have them.
// Only a disabled module makes the candidate be queried before it is put in
// place, on a private copy ("module list --help", no effect); otherwise,
// replace only queries it once it is in place.
// State of the modules unreadable: we fail closed, the candidate is queried.
func (u *upgrader) checkModules(ctx context.Context, cand candidate) error {
	var off []string
	var offErr error
	if u.d.ModulesOff != nil {
		var names []modules.Name
		names, offErr = u.d.ModulesOff()
		for _, n := range names {
			if n != modules.Alerts && n != modules.Updates && n != modules.Cache {
				off = append(off, string(n))
			}
		}
	}
	if len(off) == 0 && offErr == nil {
		return nil
	}
	knows, err := withCopy(u.d.ProbeDir, cand.bin, func(p string) (bool, error) { return u.knowsModules(ctx, p) })
	if err != nil {
		return fmt.Errorf("Error: Basalith %s could not be run to find out whether it knows the modules: %s\nNothing was changed. Check that %s allows running a program (noexec option), then run again.", cand.version, err, u.probeDir())
	}
	if knows {
		return nil
	}
	if offErr != nil {
		return fmt.Errorf("Basalith %s does not know the modules, and the state of the modules could not be read (%s): it might turn back on what you disabled (port 80, firewall…). Nothing was changed. First fix this problem (sudo basalith doctor), or stay on this version.", cand.version, offErr)
	}
	what := englishList(off) + " is disabled"
	if len(off) > 1 {
		what = "the " + englishList(off) + " modules are disabled"
	}
	cmds := make([]string, len(off))
	for i, n := range off {
		cmds[i] = "sudo basalith module enable " + n
	}
	return fmt.Errorf("Basalith %s does not know the modules, and %s: it would turn back on everything you disabled (port 80, firewall…). Nothing was changed. First enable these modules again (%s), or stay on this version.",
		cand.version, what, strings.Join(cmds, ", then "))
}

func (u *upgrader) probeDir() string {
	if u.d.ProbeDir != "" {
		return u.d.ProbeDir
	}
	return os.TempDir()
}

// englishList: "a", "a and b", "a, b and c".
func englishList(xs []string) string {
	if len(xs) < 2 {
		return strings.Join(xs, "")
	}
	return strings.Join(xs[:len(xs)-1], ", ") + " and " + xs[len(xs)-1]
}

// knowsModules says whether the binary at path knows the modules; an error:
// it could not be run.
func (u *upgrader) knowsModules(ctx context.Context, path string) (bool, error) {
	if u.d.SupportsModules == nil {
		return true, nil
	}
	return u.d.SupportsModules(ctx, path)
}

// forgetUnits removes ForgottenUnits before moving to a binary that does not
// know the modules; who names it ("Basalith vX.Y.Z", "the old
// version").
func (u *upgrader) forgetUnits(ctx context.Context, who string) error {
	if u.d.ForgetUnits == nil {
		return nil
	}
	names := englishList(ForgottenUnits)
	u.say("%s does not know the modules: removing %s, which this version cannot run.\n", upperFirst(who), names)
	if err := u.d.ForgetUnits(ctx); err != nil {
		return fmt.Errorf("cannot remove %s: %w", names, err)
	}
	return nil
}

// checkHealth runs the doctor checks before any change:
// a failure already there would make apply fail after HealthTimeout, after the
// backup, the reconcile and the rollback. With
// AllowUnhealthy, these checks are held in u.known: apply no longer
// counts them, only a regression makes it roll back.
func (u *upgrader) checkHealth(ctx context.Context, o Options) error {
	if u.d.Health == nil {
		return nil
	}
	u.say("Checking the installation before the update…\n")
	rs := u.d.Health(ctx)
	if ctx.Err() != nil {
		return errors.New("Interrupted during the installation check: " + u.nothingElse() + ".")
	}
	pre := installedFailures(rs)
	if len(pre) == 0 {
		return nil
	}
	if !o.AllowUnhealthy {
		return fmt.Errorf("%s: first fix %s (details: sudo basalith doctor), then run sudo basalith upgrade again.\nIf the fix for this problem is precisely in the new version, run again with --allow-unhealthy.", upperFirst(u.nothingElse()), blocking(pre))
	}
	u.known = append(u.known, KnownFailures(rs)...)
	u.say("Warning: checks already failing: %s.\nThe update continues (--allow-unhealthy): these items no longer count; any other item failing after the update will make it roll back.\n", blocking(pre))
	return nil
}

// nothingElse says what this run changed before a stop: nothing, or
// only the cancellation of an interrupted update.
func (u *upgrader) nothingElse() string {
	if u.resumed == nil {
		return "nothing was changed"
	}
	return fmt.Sprintf("the interrupted update to Basalith %s was canceled: Basalith %s is back in place. Nothing else was changed", u.resumed.To, u.resumed.From)
}

func upperFirst(s string) string {
	if s == "" {
		return s
	}
	r := []rune(s)
	return strings.ToUpper(string(r[0])) + string(r[1:])
}

// holdSignals: once the replacement has started, the update goes to the end
// or rolls back, even if the terminal disappears.
func (u *upgrader) holdSignals() {
	if u.d.HoldSignals != nil {
		u.d.HoldSignals(u.screen.Stop)
	}
}

// confirm asks to type phrase.
func (u *upgrader) confirm(phrase string) bool {
	u.say("Type \"%s\" to continue: ", phrase)
	if u.in == nil {
		return false
	}
	line, _ := u.in.ReadString('\n')
	return strings.TrimSpace(line) == phrase
}

// mayRemain: rollback without the apply of the old binary.
func mayRemain(to string) string {
	return fmt.Sprintf("The configuration of Basalith %s may have remained: the old version cannot reapply it. The services were restarted on the old binary.\nRun sudo basalith doctor; if needed, run sudo basalith install again with the old binary.", to)
}

// candidate gets the binary to install and its version, without changing anything.
// A signed binary is never run before it is in place (except
// checkModules, when a module is disabled): its version comes from
// version.txt, covered by the signature.
func (u *upgrader) candidate(ctx context.Context, o Options) (candidate, error) {
	if o.File == "" {
		u.say("Downloading and verifying Basalith %s…\n", orLatest(o.Version))
		rel, err := u.d.Fetch(ctx, o.Version)
		if err != nil {
			return candidate{}, fmt.Errorf("Error: %s\nNothing was changed.", err)
		}
		return candidate{version: rel.Version, bin: rel.Binary, signed: true}, nil
	}

	u.say("⚠ Unsigned binary: nothing proves where %s comes from. It will replace %s and run as root.\n", o.File, BinaryPath)
	if !o.Yes && !u.confirm(unsignedPhrase) {
		return candidate{}, errors.New("Canceled: nothing was changed.")
	}
	// Read only once: the version is asked of a private copy of these
	// bytes, and these are what will be installed, even if the file changes.
	bin, err := u.d.ReadFile(o.File)
	if err != nil {
		return candidate{}, fmt.Errorf("Error: cannot read %s: %s\nNothing was changed.", o.File, err)
	}
	v, err := u.versionOf(ctx, bin)
	if err != nil {
		return candidate{}, fmt.Errorf("Error: %s does not give its version (%s version): %s\nNothing was changed.", o.File, o.File, err)
	}
	return candidate{version: v, bin: bin}, nil
}

// versionOf writes bin to a private temporary folder (0700), asks it
// for its version, then deletes the copy.
func (u *upgrader) versionOf(ctx context.Context, bin []byte) (string, error) {
	return withCopy(u.d.ProbeDir, bin, func(p string) (string, error) { return u.d.Version(ctx, p) })
}

// withCopy writes bin to a new private folder (0700, random name) under
// parent (empty: the system temporary folder), calls f with the path
// of the copy, then deletes it.
func withCopy[T any](parent string, bin []byte, f func(path string) (T, error)) (T, error) {
	var zero T
	dir, err := os.MkdirTemp(parent, "basalith-candidate-")
	if err != nil {
		return zero, fmt.Errorf("temporary folder: %w", err)
	}
	defer os.RemoveAll(dir)
	p := filepath.Join(dir, "basalith")
	if err := os.WriteFile(p, bin, 0o700); err != nil {
		return zero, fmt.Errorf("binary copy: %w", err)
	}
	return f(p)
}

// replace does steps 2 to 6: backup, copy of the old binary,
// writing of the new one, apply, then rollback if apply fails.
func (u *upgrader) replace(ctx context.Context, from string, cand candidate, cur []byte) error {
	u.step(StepBackup)
	u.say("Backing up all the databases before the update…\n")
	paths, err := u.d.Backup(ctx)
	if err != nil {
		return unchanged(fmt.Errorf("Error: the backup before the update failed (S3 upload included): nothing was changed.\nCause: %s\nCheck the disk space (df -h) and, if it is configured, the S3 access, then run sudo basalith upgrade again.", err))
	}
	u.backups = paths
	if err := ctx.Err(); err != nil {
		return unchanged(err)
	}
	u.holdSignals()

	if err := u.d.Files.Write(PreviousPath, cur, 0o755, "root", "root"); err != nil {
		return unchanged(fmt.Errorf("Cannot copy the old binary to %s: %s\nNothing was changed. Check the disk space (df -h /usr/local), then run sudo basalith upgrade again.", PreviousPath, err))
	}
	// PreviousPath is only a copy: as long as Staged is not written,
	// nothing changed for the server.
	st := State{From: from, To: cand.version, Phase: Staged}
	if err := u.writeState(&st); err != nil {
		return unchanged(fmt.Errorf("%s\nNothing was changed. Check the disk space (df -h /var/lib), then run sudo basalith upgrade again.", err))
	}

	if err := u.d.Files.Write(BinaryPath, cand.bin, 0o755, "root", "root"); err != nil {
		// Atomic write: the old one normally stayed; we put it back
		// anyway, in case only the final fsync failed.
		_ = u.d.Files.Write(BinaryPath, cur, 0o755, "root", "root")
		st.Phase = RolledBack
		_ = u.writeState(&st)
		return fmt.Errorf("Cannot write %s: %s\nBasalith %s stayed in place. Check the disk space (df -h /usr/local), then run sudo basalith upgrade again.", BinaryPath, err, from)
	}

	u.step(StepInstall)
	u.say("Putting Basalith %s in place…\n", cand.version)
	rep, err := u.applyCandidate(ctx, cand)
	if err != nil {
		u.step(StepRollback)
		u.say("\nThe update failed: going back to Basalith %s.\n", from)
		restarted, rerr := u.rollback(ctx, st)
		if rerr != nil {
			return u.incoherent(from, rerr)
		}
		if restarted {
			return fmt.Errorf("The update to Basalith %s failed: %s\nBasalith %s was put back in place.\n%s\n%sFull log: %s", cand.version, err, from, mayRemain(cand.version), u.emptied, LogPath)
		}
		return fmt.Errorf("The update to Basalith %s failed: %s\nBasalith %s was put back in place and its configuration reapplied.\n%sFull log: %s", cand.version, err, from, u.emptied, LogPath)
	}
	st.Phase = Applied
	if err := u.writeState(&st); err != nil {
		u.say("Warning: %s\n", err)
	}
	if u.d.OnReport != nil {
		u.d.OnReport(rep)
	}
	u.say("\nBasalith %s → %s: up to date\n", from, cand.version)
	for _, l := range rep.Restarts() {
		u.say("%s\n", l)
	}
	return nil
}

// Restarts says, one line each, what was restarted and what it cost.
func (rep Report) Restarts() []string {
	var lines []string
	say := func(format string, a ...any) { lines = append(lines, fmt.Sprintf(format, a...)) }
	held := ""
	// A recreated pooler cut its clients anyway: no "no connection was refused".
	if rep.PostgresPaused && !rep.PoolerRecreated {
		held = "requests through PgBouncer waited " + waited(rep.Downtime) + ", no connection was refused."
	}
	switch {
	case rep.PostgresRecreated && held != "":
		say("Postgres was recreated on its new image (data kept): %s", held)
	case rep.PostgresRecreated:
		say("Postgres was recreated on its new image (data kept): a few seconds of downtime.")
	case rep.PostgresRestarted && held != "":
		say("Postgres was restarted: %s", held)
	case rep.PostgresRestarted:
		say("Postgres was restarted: a few seconds of downtime.")
	}
	if rep.PoolerRecreated {
		say("the pooler was restarted: a few seconds of refused connections")
	}
	switch rep.CacheKeys {
	case cachesetup.KeysKept:
		say("The cache was restarted: its keys were kept, %s of downtime.", waited(rep.CacheDowntime))
	case cachesetup.KeysEmptied:
		say("The cache was restarted and emptied: %s.", rep.CacheWhy)
	}
	return lines
}

// waited writes how long the requests were held, to the second.
func waited(d time.Duration) string {
	if d < time.Second {
		return "less than a second"
	}
	return d.Round(time.Second).String()
}

// applyCandidate makes the candidate in place reapply the configuration.
// A candidate without modules (all active, otherwise checkModules refused) must
// not find the units it does not know: they are removed first.
func (u *upgrader) applyCandidate(ctx context.Context, cand candidate) (Report, error) {
	knows, err := u.knowsModules(ctx, BinaryPath)
	if err != nil {
		return Report{}, fmt.Errorf("Basalith %s could not be run: %w", cand.version, err)
	}
	if !knows {
		if err := u.forgetUnits(ctx, "Basalith "+cand.version); err != nil {
			return Report{}, err
		}
	}
	return u.apply(ctx, func(line string) {
		if line == CheckingLine {
			u.step(StepVerify)
		}
	})
}

// rollback puts PreviousPath back in place and makes it reapply its
// configuration; an old binary that does not know "upgrade apply" sees
// only its services restarted (restarted is then true). It goes to the
// end even after Ctrl-C. The state only becomes RolledBack once this is
// done: a cut during the rollback will make it redo it.
func (u *upgrader) rollback(ctx context.Context, st State) (restarted bool, err error) {
	ctx = context.WithoutCancel(ctx)
	u.holdSignals()
	prev, err := u.d.Files.Read(PreviousPath)
	if err != nil {
		return false, fmt.Errorf("cannot read %s: %w", PreviousPath, err)
	}
	if err := u.d.Files.Write(BinaryPath, prev, 0o755, "root", "root"); err != nil {
		return false, fmt.Errorf("cannot put %s back on %s: %w", PreviousPath, BinaryPath, err)
	}
	// An old binary without modules must not find the units it does not
	// know; we reapply its configuration anyway if the removal
	// fails, and the failure is reported.
	// Probe failed: we remove anyway, to be safe; an old
	// binary that knows the modules puts them back at its apply.
	var ferr error
	knows, perr := u.knowsModules(ctx, PreviousPath)
	if perr != nil {
		u.logf("cannot probe the modules of %s: %s", PreviousPath, perr)
	}
	if !knows {
		ferr = u.forgetUnits(ctx, "the old version")
	}
	u.stopOnRollback(ctx)
	var aerr error
	if u.d.SupportsApply(ctx, BinaryPath) {
		_, aerr = u.apply(ctx, nil)
		if aerr != nil {
			aerr = fmt.Errorf("the configuration of Basalith %s could not be reapplied: %w", st.From, aerr)
		}
	} else {
		restarted = true
		u.say("The old version cannot reapply its configuration: restarting %s.\n", strings.Join(rollbackUnits, " and "))
		if err := u.d.Restart(ctx, rollbackUnits...); err != nil {
			aerr = fmt.Errorf("cannot restart %s: %w", strings.Join(rollbackUnits, ", "), err)
		}
	}
	switch {
	case ferr != nil && aerr != nil:
		aerr = fmt.Errorf("%w; %w", ferr, aerr)
	case ferr != nil:
		aerr = ferr
	}
	st.Phase = RolledBack
	if err := u.writeState(&st); err != nil && aerr == nil {
		// The rollback succeeded: only the state is not up to date.
		u.say("Warning: %s; the update state was not updated (you may have to delete %s by hand if the next update reports it).\n", err, StatePath)
	}
	return restarted, aerr
}

// stopOnRollback disables StoppedOnRollback. A failure does not make
// the rollback fail (the timer touches nothing): it is reported, with the
// command to run.
func (u *upgrader) stopOnRollback(ctx context.Context) {
	if u.d.DisableUnits == nil {
		return
	}
	if err := u.d.DisableUnits(ctx, StoppedOnRollback...); err != nil {
		u.logf("cannot stop %s: %s", strings.Join(StoppedOnRollback, ", "), err)
		verb := "could not be stopped"
		u.say("Warning: %s %s; run sudo systemctl disable --now %s.\n",
			englishList(StoppedOnRollback), verb, strings.Join(StoppedOnRollback, " "))
	}
}

// apply runs "upgrade apply" of the installed binary; its output goes through
// the masking of secrets, line by line, before the screen and the log. onLine,
// if given, is told each line.
func (u *upgrader) apply(ctx context.Context, onLine func(line string)) (Report, error) {
	w := &lineRedactor{w: u.tee(), secrets: u.d.Secrets, onLine: func(line string) {
		if strings.HasPrefix(line, cacheEmptiedLine) {
			u.emptied = line + "\n"
		}
		if onLine != nil {
			onLine(line)
		}
	}}
	rep, err := u.d.Apply(ctx, BinaryPath, u.known, w)
	w.Flush()
	return rep, err
}

// incoherent is the message when even the rollback failed.
func (u *upgrader) incoherent(from string, err error) error {
	var b strings.Builder
	fmt.Fprintf(&b, "The configuration is inconsistent: going back to Basalith %s failed (%s).\n", from, err)
	if len(u.backups) > 0 {
		fmt.Fprintf(&b, "Backups made before the update: %s\n", strings.Join(u.backups, ", "))
	} else {
		b.WriteString("The backups made before the update are listed by sudo basalith backup list.\n")
	}
	fmt.Fprintf(&b, "Run sudo basalith doctor to see what to fix. Full log: %s", LogPath)
	return &inconsistentError{err: errors.New(b.String())}
}

// ReadState reads StatePath; absent: empty state. doctor and status use it
// to report an interrupted update.
func ReadState(f FS) (State, error) {
	var st State
	raw, err := f.Read(StatePath)
	if errors.Is(err, fs.ErrNotExist) {
		return st, nil
	}
	if err != nil {
		return st, fmt.Errorf("cannot read %s: %s", StatePath, err)
	}
	if err := json.Unmarshal(raw, &st); err != nil {
		return st, fmt.Errorf("%s is unreadable. Check that %s is the right binary (%s version), then delete this file and run again.", StatePath, BinaryPath, BinaryPath)
	}
	return st, nil
}

func (u *upgrader) writeState(st *State) error {
	st.At = u.d.Now().UTC()
	raw, err := json.Marshal(st)
	if err != nil {
		return err
	}
	if err := u.d.Files.Write(StatePath, append(raw, '\n'), 0o600, "root", "root"); err != nil {
		return fmt.Errorf("cannot write %s: %s", StatePath, err)
	}
	u.logf("state: %s (%s → %s)", st.Phase, st.From, st.To)
	return nil
}

// say writes to the screen and to the log, secrets masked.
func (u *upgrader) say(format string, a ...any) {
	io.WriteString(u.tee(), u.redact(fmt.Sprintf(format, a...)))
}

func (u *upgrader) logf(format string, a ...any) {
	if u.d.Log != nil {
		io.WriteString(u.d.Log, u.redact(fmt.Sprintf(format, a...))+"\n")
	}
}

func (u *upgrader) redact(s string) string { return system.Redact(s, u.d.Secrets) }

// lineRedactor masks secrets line by line: a secret split across
// two writes (output of a process) is still masked. Flush writes
// the last line, without a line ending.
type lineRedactor struct {
	w       io.Writer
	secrets []string
	onLine  func(line string) // told each whole line, masked; nil: nobody
	buf     []byte
}

func (r *lineRedactor) Write(p []byte) (int, error) {
	r.buf = append(r.buf, p...)
	if i := bytes.LastIndexByte(r.buf, '\n'); i >= 0 {
		line := system.Redact(string(r.buf[:i+1]), r.secrets)
		r.buf = append(r.buf[:0], r.buf[i+1:]...)
		if r.onLine != nil {
			for l := range strings.Lines(line) {
				r.onLine(strings.TrimRight(l, "\r\n"))
			}
		}
		if _, err := io.WriteString(r.w, line); err != nil {
			return len(p), err
		}
	}
	return len(p), nil
}

func (r *lineRedactor) Flush() {
	if len(r.buf) > 0 {
		_, _ = io.WriteString(r.w, system.Redact(string(r.buf), r.secrets))
		r.buf = r.buf[:0]
	}
}

// tee writes to the log first, then to the screen without ever blocking
// (Screen): after an SSH cut, the terminal returns EIO or no longer reads, and
// the log must still receive everything.
func (u *upgrader) tee() io.Writer { return NewTee(u.d.Log, u.screen) }

func orLatest(v string) string {
	if v == "" {
		return "(latest version)"
	}
	return v
}

// ApplyDeps groups what Apply needs. "basalith passwords rotate" uses Apply too.
type ApplyDeps struct {
	Out io.Writer
	// Reconcile reapplies the 8 steps (Installer.Reconcile).
	Reconcile func(ctx context.Context) (install.Summary, error)
	// Health runs the basalith doctor checks.
	Health func(ctx context.Context) []hostcheck.Result
	// Known are the items already failing before the update (failureKeys).
	Known []string
	Now   func() time.Time
	// Sleep waits d, or returns the context error.
	Sleep func(ctx context.Context, d time.Duration) error
	// WriteReport passes the Report to "upgrade"; nil: nothing.
	WriteReport func(Report) error
	// Notice is written once the installation is verified (UpdatesNotice); empty:
	// nothing. Noticed is called right after writing it (install.
	// MarkUpdatesNoticed): never before, so that a failure followed by a
	// rollback does not lose it. nil: nothing.
	Notice  string
	Noticed func() error
}

// UpdatesNotice returns the announcement of the updates module at the first update
// to a version that knows it: its key is absent from basalith.conf
// (on by default, never set), the module is active and the announcement has not
// been made yet (noticed: install.UpdatesNoticePath exists). Empty otherwise.
func UpdatesNotice(conf map[string]string, s config.Settings, noticed bool) string {
	if _, set := conf[modules.Updates.Key()]; set || noticed || !s.Modules.On(modules.Updates) {
		return ""
	}
	return "Automatic security updates are on, every night at " + s.UpdatesHour +
		"; to turn them off, run sudo basalith module disable " + string(modules.Updates) + "."
}

// Apply is "basalith upgrade apply", run by the new binary (or by
// the old one, at rollback): it reapplies the configuration, then waits
// until the checks have no more blocking failure, HealthTimeout at most.
func Apply(ctx context.Context, d ApplyDeps) error {
	sum, err := d.Reconcile(ctx)
	if err != nil {
		return fmt.Errorf("The reconcile failed: %w", err)
	}
	if sum.CacheKeys == cachesetup.KeysEmptied {
		fmt.Fprintf(d.Out, "%s%s.\n", cacheEmptiedLine, sum.CacheWhy)
	}
	fmt.Fprintln(d.Out, CheckingLine)
	deadline := d.Now().Add(HealthTimeout)
	var rs []hostcheck.Result
	var cleanSince time.Time // start of the run of clean, identical readings
	var inst, restarted []string
	for {
		rs = d.Health(ctx)
		if len(regressions(rs, d.Known)) == 0 {
			cur := instances(rs)
			switch {
			case cleanSince.IsZero():
				cleanSince, inst = d.Now(), cur
			case !slices.Equal(cur, inst):
				restarted = changedUnits(inst, cur)
				cleanSince, inst = d.Now(), cur
			}
			if !d.Now().Before(cleanSince.Add(StableWindow)) {
				break
			}
		} else {
			cleanSince = time.Time{}
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if !d.Now().Before(deadline) {
			if reg := regressions(rs, d.Known); len(reg) > 0 {
				return fmt.Errorf("Checks are still failing after %d s: %s", int(HealthTimeout/time.Second), blocking(reg))
			}
			if len(restarted) == 0 {
				return fmt.Errorf("Not stable after %d s: the checks have only been passing for less than %d s", int(HealthTimeout/time.Second), int(StableWindow/time.Second))
			}
			return fmt.Errorf("Not stable after %d s: %s restarted during the check (InvocationID or NRestarts changed)", int(HealthTimeout/time.Second), strings.Join(restarted, ", "))
		}
		if err := d.Sleep(ctx, HealthInterval); err != nil {
			return err
		}
	}
	fmt.Fprintln(d.Out, "Installation verified.")
	if still := stillKnown(rs, d.Known); still != "" {
		fmt.Fprintf(d.Out, "Still failing, as before: %s\n", still)
	}
	for _, line := range newCheckRemarks(rs) {
		fmt.Fprintln(d.Out, line)
	}
	if d.Notice != "" {
		fmt.Fprintln(d.Out, d.Notice)
		if d.Noticed != nil {
			if err := d.Noticed(); err != nil {
				// The update succeeded: the announcement will come back at the next one.
				fmt.Fprintf(d.Out, "Warning: %s\n", err)
			}
		}
	}
	if d.WriteReport != nil {
		rep := Report{PostgresRestarted: sum.PostgresRestarted, PostgresRecreated: sum.PostgresRecreated, PoolerRecreated: sum.PoolerRecreated, PostgresPaused: sum.PostgresPaused, Downtime: sum.Downtime,
			CacheKeys: sum.CacheKeys, CacheWhy: sum.CacheWhy, CacheDowntime: sum.CacheDowntime}
		if err := d.WriteReport(rep); err != nil {
			// The update succeeded: only the summary of the restarts will be missing.
			fmt.Fprintf(d.Out, "Warning: restart summary not passed on: %s\n", err)
		}
	}
	return nil
}

// instances: the identity of the stable services of all the results.
func instances(rs []hostcheck.Result) []string {
	var out []string
	for _, r := range rs {
		out = append(out, r.Instances...)
	}
	return out
}

// changedUnits: the units whose instance differs between a and b.
func changedUnits(a, b []string) []string {
	var out []string
	for _, x := range append(slices.Clone(a), b...) {
		unit, _, _ := strings.Cut(x, "=")
		if (!slices.Contains(a, x) || !slices.Contains(b, x)) && !slices.Contains(out, unit) {
			out = append(out, unit)
		}
	}
	return out
}

func failedBlocking(r hostcheck.Result) bool { return r.Status == hostcheck.Failed && r.Blocking }

// failureKeys names the failing items of a result: "ID/item"
// when the check names them (Failures), otherwise "ID|exact message".
// skipAbsent discards the items not installed yet.
func failureKeys(r hostcheck.Result, skipAbsent bool) []string {
	if len(r.Failures) == 0 {
		return []string{r.ID + "|" + r.Detail}
	}
	var keys []string
	for _, f := range r.Failures {
		if skipAbsent && slices.Contains(r.Absent, f) {
			continue
		}
		keys = append(keys, r.ID+"/"+f)
	}
	return keys
}

// installedFailures: the blocking failures of the preliminary check, without those
// whose items are all only absent (a unit that the new
// version installs). The check after apply, for its part, requires them.
// Their message only cites the items really failing: we cannot
// fix before the update a unit that only it installs.
func installedFailures(rs []hostcheck.Result) []hostcheck.Result {
	var out []hostcheck.Result
	for _, r := range rs {
		if !failedBlocking(r) || len(failureKeys(r, true)) == 0 {
			continue
		}
		if len(r.Absent) > 0 && len(r.FailureDetails) == len(r.Failures) {
			var parts []string
			for i, f := range r.Failures {
				if !slices.Contains(r.Absent, f) {
					parts = append(parts, r.FailureDetails[i])
				}
			}
			r.Detail = strings.Join(parts, "; ")
		}
		out = append(out, r)
	}
	return out
}

// KnownFailures names what already fails in rs, for ApplyDeps.Known.
func KnownFailures(rs []hostcheck.Result) []string {
	var known []string
	for _, r := range installedFailures(rs) {
		known = append(known, failureKeys(r, true)...)
	}
	return known
}

// isUnit says whether the item is a systemd unit: its name is the same whatever
// check files it.
func isUnit(elem string) bool {
	return strings.HasSuffix(elem, ".service") || strings.HasSuffix(elem, ".timer")
}

// isKnown says whether the item elem of check id is in known. The keys of a
// binary from before the modules also count: a unit then filed under
// "console" (timers, log copy) is now filed elsewhere, and
// a known message without an item ("cert|…") is the same message named
// ("cert/…"). A match always requires the same item: it
// cannot hide a regression.
func isKnown(id, elem string, known []string) bool {
	if slices.Contains(known, id+"/"+elem) || slices.Contains(known, id+"|"+elem) {
		return true
	}
	if !isUnit(elem) {
		return false
	}
	for _, k := range known {
		// Only the "ID/item" keys: an "ID|message" key may
		// contain "/".
		if i := strings.IndexAny(k, "/|"); i >= 0 && k[i] == '/' && k[i+1:] == elem {
			return true
		}
	}
	return false
}

// counted: the items of a blocking failure that count for the
// update, without the new checks (NewChecks), which are only
// remarks. Without a named item, the exact message.
func counted(r hostcheck.Result) []string {
	if len(r.Failures) == 0 {
		return []string{r.Detail}
	}
	var out []string
	for _, f := range r.Failures {
		if !slices.Contains(r.NewChecks, f) {
			out = append(out, f)
		}
	}
	return out
}

// regressions: the blocking failures that have at least one item outside known.
func regressions(rs []hostcheck.Result, known []string) []hostcheck.Result {
	var out []hostcheck.Result
	for _, r := range rs {
		if !failedBlocking(r) {
			continue
		}
		if len(r.Failures) == 0 {
			if !slices.Contains(known, r.ID+"|"+r.Detail) {
				out = append(out, r)
			}
			continue
		}
		for _, f := range counted(r) {
			if !isKnown(r.ID, f, known) {
				out = append(out, r)
				break
			}
		}
	}
	return out
}

// newCheckRemarks: the new checks that fail, with their action.
func newCheckRemarks(rs []hostcheck.Result) []string {
	var out []string
	for _, r := range rs {
		if !failedBlocking(r) {
			continue
		}
		for i, c := range r.NewChecks {
			line := "Note: " + c
			if i < len(r.NewCheckFixes) && r.NewCheckFixes[i] != "" {
				line += "\n  → " + r.NewCheckFixes[i]
			}
			out = append(out, line)
		}
	}
	return out
}

// stillKnown summarizes the items of known that are still failing.
func stillKnown(rs []hostcheck.Result, known []string) string {
	var parts []string
	for _, r := range rs {
		if !failedBlocking(r) {
			continue
		}
		if len(r.Failures) == 0 {
			if slices.Contains(known, r.ID+"|"+r.Detail) {
				parts = append(parts, r.Title+": "+r.Detail)
			}
			continue
		}
		var items []string
		for _, f := range counted(r) {
			if isKnown(r.ID, f, known) {
				items = append(items, f)
			}
		}
		if len(items) > 0 {
			parts = append(parts, r.Title+": "+strings.Join(items, ", "))
		}
	}
	return strings.Join(parts, "; ")
}

// blocking summarizes the blocking failures.
func blocking(rs []hostcheck.Result) string {
	var b bytes.Buffer
	for _, r := range rs {
		if failedBlocking(r) {
			if b.Len() > 0 {
				b.WriteString("; ")
			}
			b.WriteString(r.Title)
			if r.Detail != "" {
				b.WriteString(": " + r.Detail)
			}
		}
	}
	return b.String()
}

// versionTimeout bounds "<binary> version".
const versionTimeout = 10 * time.Second

// ExecVersion runs "<path> version" ("basalith vX.Y.Z") and returns the number.
func ExecVersion(ctx context.Context, path string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, versionTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, path, "version").Output()
	if err != nil {
		return "", execError(path+" version", err)
	}
	f := strings.Fields(string(out))
	if len(f) != 2 || f[0] != "basalith" {
		return "", fmt.Errorf("unexpected answer: %q", strings.TrimSpace(string(out)))
	}
	return f[1], nil
}

// ExecApply runs "<path> upgrade apply", output and errors copied into
// out. The Report is read from a file in a private temporary folder, named
// by ReportEnv; a binary that does not write one returns an empty Report. known
// goes through KnownFailuresEnv. The child has its own process group: the
// terminal hangup, sent to the foreground group, does not kill it;
// Ctrl-C still stops it, through the context.
func ExecApply(ctx context.Context, path string, known []string, out io.Writer) (Report, error) {
	var rep Report
	dir, err := os.MkdirTemp("", "basalith-upgrade-")
	if err != nil {
		return rep, fmt.Errorf("temporary folder: %w", err)
	}
	defer os.RemoveAll(dir)
	file := filepath.Join(dir, "report.json")

	cmd := exec.CommandContext(ctx, path, "upgrade", "apply")
	cmd.Env = append(os.Environ(), ReportEnv+"="+file, KnownFailuresEnv+"="+encodeKnown(known))
	cmd.Stdout, cmd.Stderr = out, out
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	// Interruption (Ctrl-C, SIGTERM): its own group no longer receives the
	// terminal signal. We stop all of it, commands launched by
	// the child included (docker, systemctl): SIGTERM, then SIGKILL after
	// applyKillDelay. WaitDelay bounds the wait for the pipes that a grandchild
	// would keep open.
	var killTimer *time.Timer
	cmd.Cancel = func() error {
		pgid := cmd.Process.Pid
		_ = syscall.Kill(-pgid, syscall.SIGTERM)
		killTimer = time.AfterFunc(applyKillDelay, func() { _ = syscall.Kill(-pgid, syscall.SIGKILL) })
		return nil
	}
	cmd.WaitDelay = applyKillDelay + time.Second
	err = cmd.Run()
	if ctx.Err() != nil && cmd.Process != nil {
		// Nothing from the group must still run when the rollback begins.
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if killTimer != nil {
			killTimer.Stop() // the group no longer exists: no late SIGKILL
		}
	}
	if err != nil {
		return rep, execError(path+" upgrade apply", err)
	}
	if raw, err := os.ReadFile(file); err == nil {
		_ = json.Unmarshal(raw, &rep)
	}
	return rep, nil
}

// WriteReportFromEnv writes rep to the file named by ReportEnv; without
// this variable (apply run by hand), does nothing.
func WriteReportFromEnv(rep Report) error {
	path := os.Getenv(ReportEnv)
	if path == "" {
		return nil
	}
	raw, err := json.Marshal(rep)
	if err != nil {
		return err
	}
	return system.Files{}.Write(path, raw, 0o600, "", "")
}

func execError(line string, err error) error {
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		if ws, ok := ee.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			return fmt.Errorf("%s was killed by signal %s (%s)", line, signalName(ws.Signal()), ws.Signal())
		}
		return fmt.Errorf("%s failed (code %d)", line, ee.ExitCode())
	}
	return fmt.Errorf("%s failed: %w", line, err)
}

// ApplyLockPath: held by "updates apply" (every night) and "updates request"
// (the console) from the reading of the settings to the writing of the history,
// so that they never decide at the same time.
const ApplyLockPath = "/var/lib/basalith/updates-apply.lock"

// ApplyLock is FileLock on ApplyLockPath.
func ApplyLock(f system.Files) func() (func(), error) { return lockFile(f, ApplyLockPath) }

// FileLock returns the Lock function of Deps: exclusive flock, without waiting, on
// LockPath (regular file, owned by root outside tests). ErrBusy if it is held.
// It is the common lock of the commands that change the machine; "upgrade
// apply", child of "upgrade", runs under the lock of its parent.
func FileLock(f system.Files) func() (func(), error) { return lockFile(f, LockPath) }

func lockFile(f system.Files, path string) func() (func(), error) {
	return func() (func(), error) {
		file, err := f.OpenLock(path, 0o600)
		if err != nil {
			return nil, fmt.Errorf("lock %s: %w", path, err)
		}
		st, err := file.Stat()
		if err == nil && !st.Mode().IsRegular() {
			err = errors.New("it is not a regular file")
		}
		if err == nil && f.Root == "" {
			if sys, ok := st.Sys().(*syscall.Stat_t); !ok || sys.Uid != 0 {
				err = errors.New("it does not belong to root")
			}
		}
		if err != nil {
			_ = file.Close()
			return nil, fmt.Errorf("lock %s refused: %w", path, err)
		}
		if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
			_ = file.Close()
			if errors.Is(err, syscall.EWOULDBLOCK) {
				return nil, ErrBusy
			}
			return nil, fmt.Errorf("lock %s: %w", path, err)
		}
		return func() { _ = file.Close() }, nil // closing releases the lock
	}
}

// lockRetry is the interval between two tries of WaitLock.
const lockRetry = 250 * time.Millisecond

// WaitForever: WaitLock waits as long as the lock is held, until a stop
// signal (context canceled).
const WaitForever time.Duration = -1

// WaitLock is FileLock with a bounded wait: as long as the lock is
// held, it retries for wait at most, then returns ErrBusy. wait zero: a
// single try, like FileLock; WaitForever: no limit.
func WaitLock(ctx context.Context, f system.Files, wait time.Duration) (func(), error) {
	lock := FileLock(f)
	deadline := time.Now().Add(wait)
	for {
		unlock, err := lock()
		if !errors.Is(err, ErrBusy) || (wait != WaitForever && !time.Now().Before(deadline)) {
			return unlock, err
		}
		pause := lockRetry
		if wait != WaitForever {
			pause = min(lockRetry, time.Until(deadline))
		}
		// A stop signal (context canceled) stops the wait.
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(pause):
		}
	}
}

// Running says whether an update holds the lock at this moment (try without
// waiting, released right away).
// doctor and status use it to avoid taking a running update for an interrupted update.
func Running(f system.Files) bool {
	unlock, err := FileLock(f)()
	if err != nil {
		return errors.Is(err, ErrBusy)
	}
	unlock()
	return false
}

// ExecSupportsApply says whether the binary at path knows "upgrade apply":
// "<path> upgrade apply --help" only prints the help (no effect) and
// returns 0; a binary that does not know the command returns an error.
func ExecSupportsApply(ctx context.Context, path string) bool {
	ctx, cancel := context.WithTimeout(ctx, versionTimeout)
	defer cancel()
	return exec.CommandContext(ctx, path, "upgrade", "apply", "--help").Run() == nil
}

// ExecSupportsModules says whether the binary at path knows the modules:
// "<path> module list --help" only prints the help (no effect) and returns
// 0; a binary from before the modules returns an error.
// An error says it could not be run (non executable file,
// noexec file system, signal, timeout): we know nothing.
func ExecSupportsModules(ctx context.Context, path string) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, versionTimeout)
	defer cancel()
	err := exec.CommandContext(ctx, path, "module", "list", "--help").Run()
	if err == nil {
		return true, nil
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) && ctx.Err() == nil {
		if ws, ok := ee.Sys().(syscall.WaitStatus); ok && ws.Exited() {
			return false, nil
		}
	}
	return false, execError(path+" module list --help", err)
}

// KnownFailuresEnv passes to "upgrade apply" the items already failing
// before the update (failureKeys, JSON array).
const KnownFailuresEnv = "BASALITH_UPGRADE_KNOWN_FAILURES"

// KnownFailuresFromEnv reads KnownFailuresEnv; empty: none. The keys are
// used as they are: the parent writes them with the English names. An older
// parent joined the problems of a detail ("ID|Detail" keys) with " ; " where
// this version writes "; ": such a key is also accepted with "; ", so a check
// already failing with several problems stays known.
func KnownFailuresFromEnv() []string {
	v := os.Getenv(KnownFailuresEnv)
	if v == "" {
		return nil
	}
	var known []string
	_ = json.Unmarshal([]byte(v), &known) // unreadable: no known failure, so everything counts
	for _, k := range known {
		if strings.Contains(k, "|") && strings.Contains(k, " ; ") {
			known = append(known, strings.ReplaceAll(k, " ; ", "; "))
		}
	}
	return known
}

// encodeKnown writes known in JSON (the messages may contain commas)
func encodeKnown(known []string) string {
	if len(known) == 0 {
		return ""
	}
	raw, _ := json.Marshal(known)
	return string(raw)
}

// signalName gives the short name of a common stop signal.
func signalName(s syscall.Signal) string {
	switch s {
	case syscall.SIGHUP:
		return "SIGHUP"
	case syscall.SIGINT:
		return "SIGINT"
	case syscall.SIGKILL:
		return "SIGKILL"
	case syscall.SIGTERM:
		return "SIGTERM"
	case syscall.SIGPIPE:
		return "SIGPIPE"
	}
	return fmt.Sprintf("n° %d", int(s))
}

// applyKillDelay separates the SIGTERM from the SIGKILL sent to the group of "upgrade
// apply" when the update is interrupted (variable for the tests).
var applyKillDelay = 10 * time.Second
