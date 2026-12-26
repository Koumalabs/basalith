package updates

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/basalith/basalith/internal/release"
	"github.com/basalith/basalith/internal/system"
)

// Safeguards of the automatic application (spec § 7.3).
const (
	// SlotLength: the application only acts within [slot, slot + 1 h[.
	SlotLength = time.Hour
	// CheckMaxAge: beyond it, the check is run again first.
	CheckMaxAge = 24 * time.Hour
	// BackupMaxAge: beyond it (backups module on), a backup is
	// made first.
	BackupMaxAge = 24 * time.Hour
	// MinUptime: never restart a server that has been up for less than this.
	MinUptime = time.Hour
	// loopReason starts the reason of a restart refused because the
	// previous one did not help; versionsReason, because the package
	// versions could not be read. Each is written only once since
	// the last automatic restart.
	loopReason     = "the restart did not help: "
	versionsReason = "package versions unreadable: "
	// refusedReason: the restart failed (Reboot).
	refusedReason = "restart failed: "
	// heldReason: the restart waits because the Basalith step did not
	// complete (blocked, failed) or an update is in progress or
	// interrupted. Written once since the last automatic restart.
	heldReason = "postponed: "
	// settingsReason: basalith.conf unreadable at launch (RecordSettingsUnreadable).
	settingsReason = "settings unreadable: "
	// corruptReason: the attempts file was damaged.
	corruptReason = "attempt history unreadable"
	// rebootDowntimeMax: beyond it, the kernel boot is not the one of the
	// restart requested (the duration is not recorded).
	rebootDowntimeMax = time.Hour
)

// hasReason says whether reason starts with one of prefixes.
func hasReason(reason string, prefixes ...string) bool {
	for _, p := range prefixes {
		if strings.HasPrefix(reason, p) {
			return true
		}
	}
	return false
}

// ErrRefused: the update was refused before any change to the
// machine (upgrade.ErrNothingChanged, translated by the caller). The version
// is not consumed: it is retried the next night.
var ErrRefused = errors.New("refused before any change")

// refusedError keeps the text of err and satisfies errors.Is(…, ErrRefused).
type refusedError struct{ err error }

func (e *refusedError) Error() string   { return e.err.Error() }
func (e *refusedError) Unwrap() []error { return []error{e.err, ErrRefused} }

// Refused marks err as a refusal before any change (ErrRefused), without
// changing its text; nil stays nil.
func Refused(err error) error {
	if err == nil {
		return nil
	}
	return &refusedError{err: err}
}

// Outcome is what an installed update did to the applications.
type Outcome struct {
	// Downtime: measured cut of Postgres and the pooler.
	Downtime time.Duration
	// Held: PgBouncer held the requests during the Postgres restart and was
	// not restarted itself: they waited, none was refused.
	Held bool
	// Cache: what became of the keys of a Valkey that was restarted,
	// CacheKept or CacheEmptied, and why they were lost; empty otherwise.
	Cache, CacheWhy string
	// CacheDowntime: how long Valkey did not answer.
	CacheDowntime time.Duration
}

// ApplyDeps is what Apply needs; everything that touches the machine is
// injected.
type ApplyDeps struct {
	Files FS
	// Runner runs dpkg-query (package versions before a restart).
	Runner system.Runner
	// Out receives the run-through (service log), in English, without secrets.
	Out io.Writer
	Now func() time.Time
	// Hour is the slot (BASALITH_UPDATES_TIME, "HH:MM", local time of Now).
	Hour string
	// ModuleOn: updates module on; Network: BASALITH_UPDATES_NETWORK
	// is not "off". Otherwise Apply does nothing.
	ModuleOn, Network bool
	// Installed is the version of the binary in place (buildinfo.Version).
	Installed string
	// Uptime returns how long the server has been up (/proc/uptime).
	Uptime func() (time.Duration, error)
	// Check runs the check again and writes the state file (updates
	// check); it is its only writer.
	Check func(ctx context.Context) (State, error)
	// Upgrade installs the signed version version (basalith upgrade --version)
	// and returns what it did to the applications; an error that satisfies ErrRefused: nothing
	// was modified.
	Upgrade func(ctx context.Context, version string) (Outcome, error)
	// SupportsApply says whether the binary in place knows how to roll back
	// (upgrade apply) before installing version; false: the version asks
	// for a typed confirmation, it is never installed on its own.
	SupportsApply func(ctx context.Context, version string) (bool, error)
	// BackupsOn: backups module on. LastBackup returns the last
	// successful backup; Backup makes one.
	BackupsOn  bool
	LastBackup func() (time.Time, error)
	Backup     func(ctx context.Context) error
	// Reboot restarts the server (systemctl reboot, common lock taken).
	Reboot func(ctx context.Context) error
	// UpgradeRunning: an update is in progress or interrupted.
	UpgradeRunning func() bool
	// Settings re-reads the updates module and the network in basalith.conf,
	// just before the update and just before the restart: turned off (or
	// unreadable) in the meantime, Apply stops without doing or consuming anything.
	// nil: never re-read.
	Settings func() (moduleOn, network bool, err error)
	// AutoReboot reads BASALITH_UPDATES_REBOOT, just before the restart.
	// nil, false or an error: the server is never restarted.
	AutoReboot func() (bool, error)
}

// InSlot says whether now (in its time zone) is within [hour, hour + SlotLength[,
// the previous day's slot included (23:30 covers 00:10). An invalid hour
// is never in the slot.
func InSlot(now time.Time, hour string) bool {
	h, m, ok := parseHour(hour)
	if !ok {
		return false
	}
	for _, day := range []int{0, -1} {
		start := time.Date(now.Year(), now.Month(), now.Day()+day, h, m, 0, 0, now.Location())
		if !now.Before(start) && now.Before(start.Add(SlotLength)) {
			return true
		}
	}
	return false
}

func parseHour(s string) (h, m int, ok bool) {
	a, b, found := strings.Cut(s, ":")
	if !found || len(a) != 2 || len(b) != 2 {
		return 0, 0, false
	}
	h, err1 := strconv.Atoi(a)
	m, err2 := strconv.Atoi(b)
	if err1 != nil || err2 != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return 0, 0, false
	}
	return h, m, true
}

// applier carries one pass of Apply.
type applier struct {
	d     ApplyDeps
	now   time.Time
	hist  []Attempt // history, attempts of this pass included
	added []Attempt // attempts of this pass
	dirty bool      // hist to rewrite
	// stopped: the settings read again turned the module or the network off.
	stopped bool
}

// Apply applies, within the slot, the Basalith security update
// then the restart requested by Ubuntu, with the safeguards of the spec
// (§ 7.2-7.3). It returns the attempts of this pass. The error: the attempts
// file could not be read or written (nothing more is then attempted).
// The attempts are written before the restart.
func Apply(ctx context.Context, d ApplyDeps) ([]Attempt, error) {
	if d.Out == nil {
		d.Out = io.Discard
	}
	a := &applier{d: d, now: d.Now()}
	switch {
	case !InSlot(a.now, d.Hour):
		a.say("Outside the slot (%s, for 1 h): nothing to do.", d.Hour)
		return nil, nil
	case !d.ModuleOn:
		a.say("Automatic updates turned off (updates module): nothing to do.")
		return nil, nil
	case !d.Network:
		a.say("Network check turned off (BASALITH_UPDATES_NETWORK=off): nothing to do.")
		return nil, nil
	case d.UpgradeRunning != nil && d.UpgradeRunning():
		a.say("An update is in progress or was interrupted: nothing to do tonight (sudo basalith status).")
		return a.holdForUpgrade()
	}

	hist, err := ReadAttempts(d.Files)
	corrupt := errors.Is(err, errBadAttempts)
	if corrupt {
		// Fail closed: we no longer know which version was consumed. Nothing
		// is installed tonight; a copy is kept for a human.
		a.say("Attempt history unreadable (%s): copy kept in %s, no update installed tonight.", err, AttemptsPath+CorruptSuffix)
		a.keepCorrupt()
		hist, a.dirty = nil, true
	} else if err != nil {
		a.say("Attempt history unreadable: %s; nothing is attempted.", err)
		return nil, err
	}
	a.hist = hist
	a.noteRebootDowntime()

	st, err := a.state(ctx)
	if err != nil {
		a.record(Attempt{Result: ResultBlocked, Reason: "update check failed: " + err.Error()})
		a.say("Update check failed: %s. Nothing else is attempted.", err)
		return a.added, a.write()
	}

	ok := true
	if corrupt {
		a.record(Attempt{Result: ResultBlocked, Reason: corruptReason + ": copy in " + AttemptsPath + CorruptSuffix + "; no automatic update tonight"})
		if err := a.write(); err != nil {
			return a.added, err
		}
	} else if ok, err = a.basalith(ctx, st.Basalith.WithInstalled(d.Installed)); err != nil {
		return a.added, err
	}
	switch {
	case a.stopped:
	case ok:
		if err := a.reboot(ctx, st.Reboot); err != nil {
			return a.added, err
		}
	case st.Reboot.Required:
		a.say("No restart: the Basalith update did not complete tonight.")
		if rb := checkReboot(a.d.Files, RebootCheck{}); rb.Required {
			a.recordOnce(Attempt{Result: ResultBlocked, Packages: rb.Packages,
				Reason: heldReason + "the Basalith update did not complete tonight (sudo basalith status); restart by hand after you have looked (sudo reboot)"}, rb.Since)
		}
	}
	return a.added, a.write()
}

// holdForUpgrade: an update is in progress or interrupted, nothing is
// attempted; a requested restart (read again from disk) waits, and this is written
// once, for the alert. An unreadable history is not touched.
func (a *applier) holdForUpgrade() ([]Attempt, error) {
	rb := checkReboot(a.d.Files, RebootCheck{})
	if !rb.Required {
		return nil, nil
	}
	hist, err := ReadAttempts(a.d.Files)
	if err != nil {
		return nil, nil
	}
	a.hist = hist
	a.recordOnce(Attempt{Result: ResultBlocked, Packages: rb.Packages,
		Reason: heldReason + "a Basalith update is in progress or interrupted (sudo basalith status); restart by hand once it is finished (sudo reboot)"}, rb.Since)
	return a.added, a.write()
}

// stillOn reads the settings again (ApplyDeps.Settings) before acting; false: the
// module or the network was turned off in the meantime (or the settings became
// unreadable), Apply stops.
func (a *applier) stillOn(before string) bool {
	if a.d.Settings == nil {
		return true
	}
	on, network, err := a.d.Settings()
	switch {
	case err != nil:
		a.say("Settings unreadable before %s (%s): nothing is done.", before, err)
	case !on:
		a.say("Updates module turned off in the meantime: nothing is done before %s.", before)
	case !network:
		a.say("Network check turned off in the meantime (BASALITH_UPDATES_NETWORK=off): nothing is done before %s.", before)
	default:
		return true
	}
	a.stopped = true
	return false
}

// RecordSettingsUnreadable writes, when basalith.conf cannot be read at
// launch of "updates apply", a "blocked" entry (without a version) for
// the updates:blocked alert. Only one per night: already written less than
// 20 h ago, nothing is rewritten; rewritten the next night, the alert stays
// fresh (updatesBlockedFresh in internal/alerts). An unreadable history is not touched.
func RecordSettingsUnreadable(f FS, now time.Time, cause error) error {
	hist, err := ReadAttempts(f)
	if err != nil {
		return nil
	}
	for _, h := range hist {
		if h.Result == ResultBlocked && h.Version == "" && hasReason(h.Reason, settingsReason) &&
			now.Sub(h.At) >= 0 && now.Sub(h.At) < 20*time.Hour {
			return nil
		}
	}
	a := &applier{d: ApplyDeps{Files: f}, now: now, hist: hist}
	a.record(Attempt{Result: ResultBlocked, Reason: settingsReason + cause.Error()})
	return a.write()
}

// CorruptSuffix: copy of a damaged attempts file, next to it.
const CorruptSuffix = ".corrupt"

// maxCorruptCopy bounds the copy of a damaged file.
const maxCorruptCopy = 16 << 20

// keepCorrupt copies the damaged attempts file (regular file,
// 16 MiB at most), 0640 root:basalith; a failure is only reported.
func (a *applier) keepCorrupt() {
	raw, err := readCapped(a.d.Files, AttemptsPath, maxCorruptCopy)
	if err == nil {
		err = a.d.Files.Write(AttemptsPath+CorruptSuffix, raw, 0o640, "root", "basalith")
	}
	if err != nil {
		a.say("Warning: could not copy %s: %s", AttemptsPath, err)
	}
}

func (a *applier) say(format string, args ...any) {
	fmt.Fprintf(a.d.Out, format+"\n", args...)
}

// record adds an attempt of this pass.
func (a *applier) record(t Attempt) {
	t.At = a.now.UTC()
	t.Reason = cleanText(t.Reason, maxReasonRunes)
	a.hist = append(a.hist, t)
	a.added = append(a.added, t)
	a.dirty = true
}

// replaceLast replaces the last attempt of this pass.
func (a *applier) replaceLast(t Attempt) {
	t.At = a.now.UTC()
	t.Reason = cleanText(t.Reason, maxReasonRunes)
	a.hist[len(a.hist)-1] = t
	a.added[len(a.added)-1] = t
	a.dirty = true
}

func (a *applier) write() error {
	if !a.dirty {
		return nil
	}
	if err := WriteAttempts(a.d.Files, a.hist); err != nil {
		a.say("Warning: %s", err)
		return err
	}
	a.dirty = false
	return nil
}

// state returns the state file if it is younger than CheckMaxAge, otherwise runs the
// check again (which writes it).
func (a *applier) state(ctx context.Context) (State, error) {
	s, err := ReadState(a.d.Files)
	if err == nil {
		if age := a.now.Sub(s.CheckedAt); !s.CheckedAt.IsZero() && age >= 0 && age < CheckMaxAge {
			return s, nil
		}
		a.say("Last check too old: new check first.")
	} else {
		a.say("Update state file missing or unreadable: new check first.")
	}
	if a.d.Check == nil {
		return State{}, errors.New("check unavailable")
	}
	return a.d.Check(ctx)
}

// basalith does step 1; ok is false if it failed or was blocked tonight
// (the restart then waits). The error: writing the attempts.
func (a *applier) basalith(ctx context.Context, b BasalithCheck) (ok bool, err error) {
	if !b.Security {
		if b.Available() {
			a.say("Basalith %s is available, without a security fix for this server: announced only.", b.Latest)
		}
		return true, nil
	}
	v := b.Latest
	if !release.Published(v) {
		a.say("Security version unreadable (%q): nothing is installed.", v)
		return true, nil
	}
	if prev, ok := a.consumed(v); ok {
		a.say("Basalith %s already attempted on %s (%s): no new automatic attempt (run sudo basalith upgrade).",
			v, prev.At.In(a.now.Location()).Format("Jan 2, 2006"), ResultLabels[prev.Result])
		return true, nil
	}
	supports, err := a.d.SupportsApply(ctx, v)
	if err != nil {
		a.record(Attempt{Version: v, Result: ResultBlocked, Reason: "binary in place unreadable: " + err.Error()})
		return false, a.write()
	}
	if !supports {
		if !a.announced(v) {
			a.record(Attempt{Version: v, Result: ResultAnnounced,
				Reason: "the version in place cannot roll back automatically (\"no rollback\" confirmation): run sudo basalith upgrade yourself"})
		}
		a.say("Basalith %s asks for a \"no rollback\" confirmation: never installed on its own, announced only.", v)
		return true, a.write()
	}
	if a.d.BackupsOn {
		last, lerr := a.d.LastBackup()
		if lerr != nil || last.IsZero() || a.now.Sub(last) >= BackupMaxAge {
			a.say("No successful backup for 24 h: backup first.")
			if err := a.d.Backup(ctx); err != nil {
				a.record(Attempt{Version: v, Result: ResultBlocked, Reason: "backup failed: " + err.Error()})
				a.say("Backup failed: Basalith %s is not installed tonight.", v)
				return false, a.write()
			}
		}
	}

	if !a.stillOn("the Basalith update " + v) {
		return false, nil
	}
	// Written as consumed before starting: a cut in the middle
	// (process killed, server turned off) does not make it retry on its own.
	a.record(Attempt{Version: v, Result: ResultFailed, Consumed: true,
		Reason: "interrupted during the update (log /var/log/basalith/upgrade.log)"})
	if err := a.write(); err != nil {
		return false, err
	}
	a.say("Security update: installing Basalith %s…", v)
	out, uerr := a.d.Upgrade(ctx, v)
	switch {
	case uerr == nil:
		secs := int((out.Downtime + time.Second - 1) / time.Second)
		a.replaceLast(Attempt{Version: v, Result: ResultInstalled, Consumed: true, DowntimeSeconds: secs, Held: out.Held && secs > 0, Cache: out.Cache})
		if out.Held && secs > 0 {
			a.say("Basalith %s installed (requests waited %d s, none refused).", v, secs)
		} else {
			a.say("Basalith %s installed (measured downtime: %d s).", v, secs)
		}
		if out.Cache == CacheEmptied {
			a.say("The cache was emptied: %s.", out.CacheWhy)
		}
		ok = true
	case errors.Is(uerr, ErrRefused):
		a.replaceLast(Attempt{Version: v, Result: ResultBlocked, Reason: uerr.Error()})
		a.say("Update of Basalith %s blocked before any change: new attempt tomorrow night.", v)
	default:
		a.replaceLast(Attempt{Version: v, Result: ResultFailed, Consumed: true, Reason: uerr.Error()})
		a.say("Update of Basalith %s failed: no new automatic attempt for this version.", v)
	}
	return ok, a.write()
}

// consumed returns the attempt that consumed v, if there is one: a single
// attempt per version, successful or not.
func (a *applier) consumed(v string) (Attempt, bool) {
	for i := len(a.hist) - 1; i >= 0; i-- {
		if t := a.hist[i]; t.Version == v && t.Consumed {
			return t, true
		}
	}
	return Attempt{}, false
}

func (a *applier) announced(v string) bool {
	return slices.ContainsFunc(a.hist, func(t Attempt) bool { return t.Version == v && t.Result == ResultAnnounced })
}

// lastReboot returns the last automatic restart.
func (a *applier) lastReboot() (int, bool) {
	for i := len(a.hist) - 1; i >= 0; i-- {
		if a.hist[i].Result == ResultRebooted {
			return i, true
		}
	}
	return 0, false
}

// reboot does step 2, if Ubuntu still asks for it (read again from disk).
func (a *applier) reboot(ctx context.Context, fromState RebootCheck) error {
	if !fromState.Required {
		return nil
	}
	rb := checkReboot(a.d.Files, RebootCheck{})
	if !rb.Required {
		a.say("Restart requested at the check, but not anymore: nothing to do.")
		return nil
	}
	if !a.autoRebootOn(rb.Packages) {
		return nil
	}
	up, err := a.d.Uptime()
	if err != nil {
		a.say("Uptime unreadable (%s): no restart.", err)
		return nil
	}
	if up < MinUptime {
		a.say("The server has been up for less than an hour: no restart.")
		return nil
	}
	versions, verr := packageVersions(ctx, a.d.Runner, rb.Packages)
	if verr != nil {
		a.say("Package versions unreadable (%s): no restart.", verr)
		a.recordOnce(Attempt{Result: ResultBlocked, Packages: rb.Packages,
			Reason: versionsReason + verr.Error() + "; restart by hand after you have looked (sudo reboot)"}, rb.Since)
		return nil
	}
	if i, ok := a.lastReboot(); ok {
		last := a.hist[i]
		lt := last.At.In(a.now.Location())
		startOfDay := time.Date(a.now.Year(), a.now.Month(), a.now.Day(), 0, 0, 0, 0, a.now.Location())
		if !last.At.Before(startOfDay) {
			a.say("Already an automatic restart today (or dated in the future): no other.")
			return nil
		}
		// Same packages and same installed versions as at the last
		// automatic restart: it did not help (reboot-required is
		// recreated at boot, its date proves nothing). No loop; the
		// refusal is written once, for the alert. A changed version
		// (a new update of the same package) allows the restart.
		if sameSet(last.Packages, rb.Packages) && maps.Equal(last.Versions, versions) {
			a.say("Restart requested for the same packages, at the same versions, as before the automatic restart of %s: it did not help, no new restart (sudo basalith status).",
				lt.Format("Jan 2, 2006"))
			a.recordOnce(Attempt{Result: ResultBlocked, Packages: rb.Packages,
				Reason: loopReason + "Ubuntu still asks for a restart for " + pkgList(rb.Packages) + "; restart by hand after you have looked (sudo reboot)"}, rb.Since)
			return nil
		}
	}
	if !a.stillOn("the restart") || !a.autoRebootOn(rb.Packages) {
		return nil
	}
	a.record(Attempt{Result: ResultRebooted, Packages: rb.Packages, Versions: versions})
	if err := a.write(); err != nil {
		return err
	}
	if len(rb.Packages) > 0 {
		a.say("Server restart requested by Ubuntu (%s)…", strings.Join(rb.Packages, ", "))
	} else {
		a.say("Server restart requested by Ubuntu…")
	}
	if err := a.d.Reboot(ctx); err != nil {
		a.replaceLast(Attempt{Result: ResultBlocked, Packages: rb.Packages, Versions: versions, Reason: refusedReason + err.Error()})
		a.say("Restart failed: %s.", err)
		return a.write()
	}
	return nil
}

// autoRebootOn reads BASALITH_UPDATES_REBOOT (ApplyDeps.AutoReboot); false
// (off, not wired or unreadable): the server is not restarted, nothing is
// recorded. The updates:reboot alert (internal/alerts) tells the user after
// 24 h, because it also fires when the automatic restart is off.
func (a *applier) autoRebootOn(pkgs []string) bool {
	var on bool
	var err error
	if a.d.AutoReboot != nil {
		on, err = a.d.AutoReboot()
	}
	if on && err == nil {
		return true
	}
	what := "Restart requested by Ubuntu"
	if len(pkgs) > 0 {
		what += " (" + strings.Join(pkgs, ", ") + ")"
	}
	if err != nil {
		a.say("%s: settings unreadable (%s), so no automatic restart. Restart when you can: sudo reboot.", what, err)
	} else {
		a.say("%s: automatic restart is off. Restart when you can: sudo reboot.", what)
	}
	return false
}

// noteRebootDowntime records the downtime of the last automatic restart:
// from the order to the kernel boot (now minus the
// uptime), when that boot follows it by less than an hour.
func (a *applier) noteRebootDowntime() {
	i, ok := a.lastReboot()
	if !ok || a.hist[i].DowntimeSeconds != 0 || a.d.Uptime == nil {
		return
	}
	up, err := a.d.Uptime()
	if err != nil {
		return
	}
	boot := a.now.Add(-up)
	gap := boot.Sub(a.hist[i].At)
	if gap <= 0 || gap > rebootDowntimeMax {
		return
	}
	a.hist[i].DowntimeSeconds = int((gap + time.Second - 1) / time.Second)
	a.dirty = true
}

// recordOnce writes t (a restart refusal, empty Version) if there is not
// already, since the last automatic restart and since the current request
// (since, date of reboot-required), a refusal with the same cause (same start
// of reason): the alert is given once per request, not every night. A
// restart done by hand leaves no "restarted" entry: without
// since, an older refusal would silence the next request.
func (a *applier) recordOnce(t Attempt, since time.Time) {
	prefix := loopReason
	for _, p := range []string{versionsReason, heldReason} {
		if hasReason(t.Reason, p) {
			prefix = p
		}
	}
	from := 0
	if i, ok := a.lastReboot(); ok {
		from = i + 1
	}
	for _, h := range a.hist[from:] {
		if h.Result == ResultBlocked && h.Version == "" && hasReason(h.Reason, prefix) && !h.At.Before(since) {
			return
		}
	}
	a.record(t)
}

func pkgList(pkgs []string) string {
	if len(pkgs) == 0 {
		return "unnamed packages"
	}
	return strings.Join(pkgs, ", ")
}

// sameSet says whether a and b have the same packages, in any order.
func sameSet(a, b []string) bool {
	x, y := slices.Clone(a), slices.Clone(b)
	slices.Sort(x)
	slices.Sort(y)
	return slices.Equal(slices.Compact(x), slices.Compact(y))
}

// ReadUptime reads the uptime from /proc/uptime.
func ReadUptime(f Reader) (time.Duration, error) {
	raw, err := f.Read("/proc/uptime")
	if err != nil {
		return 0, err
	}
	fields := strings.Fields(string(raw))
	if len(fields) == 0 {
		return 0, errors.New("/proc/uptime empty")
	}
	sec, frac, _ := strings.Cut(fields[0], ".")
	s, err := strconv.ParseInt(sec, 10, 64)
	if err != nil || s < 0 {
		return 0, fmt.Errorf("/proc/uptime unreadable: %q", fields[0])
	}
	d := time.Duration(s) * time.Second
	if frac != "" {
		frac = (frac + "000")[:3]
		ms, err := strconv.Atoi(frac)
		if err != nil {
			return 0, fmt.Errorf("/proc/uptime unreadable: %q", fields[0])
		}
		d += time.Duration(ms) * time.Millisecond
	}
	return d, nil
}
