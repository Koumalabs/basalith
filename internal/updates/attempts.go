package updates

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"time"

	"github.com/basalith/basalith/internal/release"
)

// AttemptsPath holds the history of the attempts, 0640 root:basalith: the
// console, doctor and the alerts read it. Only "updates apply" (the night) and
// "updates request" (the console) write it, one at a time.
const AttemptsPath = "/var/lib/basalith/updates-attempts.json"

// MaxAttempts bounds the history: the most recent are kept, plus the
// last entry that consumes each version and the last automatic
// restart (prune).
const MaxAttempts = 100

// maxReasonRunes bounds an attempt's reason.
const maxReasonRunes = 300

// Results of an attempt.
const (
	// ResultInstalled: the security version is installed.
	ResultInstalled = "installed"
	// ResultFailed: upgrade started changing the machine then failed
	// (rollback), or was interrupted. Consumes the version.
	ResultFailed = "failed"
	// ResultBlocked: refusal before any change (doctor, lock, network,
	// signature, backup...), restart refused or check
	// failed. Retried the next night.
	ResultBlocked = "blocked"
	// ResultRebooted: server restart started.
	ResultRebooted = "restarted"
	// ResultAnnounced: security version that will not be installed on its own
	// (a "no rollback" confirmation is required); written once.
	ResultAnnounced = "announced"
)

// ResultLabels: the result of an attempt as it is shown.
var ResultLabels = map[string]string{
	ResultInstalled: "installed",
	ResultFailed:    "failed",
	ResultBlocked:   "blocked",
	ResultRebooted:  "restart started",
	ResultAnnounced: "announced",
}

// SourceConsole marks an attempt started from the console (Attempt.Source).
const SourceConsole = "console"

// What an update did to the keys of the cache (Attempt.Cache).
const (
	CacheKept    = "kept"
	CacheEmptied = "emptied"
)

// Attempt is an attempt: Basalith update, automatic or started from the
// console, or automatic restart.
type Attempt struct {
	At time.Time `json:"at"`
	// Version targeted; empty for a restart or a failed check.
	Version string `json:"version,omitempty"`
	Result  string `json:"result"`
	// Reason: why (blocked, failed, announced), cleaned text, no secret.
	Reason string `json:"reason,omitempty"`
	// DowntimeSeconds: measured downtime (Postgres and pooler for an
	// update; from the restart order to the kernel boot, measured on the
	// next pass, for a restart). Zero: none or not measured.
	DowntimeSeconds int `json:"downtimeSeconds,omitempty"`
	// Held: during DowntimeSeconds, PgBouncer held the requests (they
	// waited, none was refused).
	Held bool `json:"held,omitempty"`
	// Consumed: the version will not be retried on its own.
	Consumed bool `json:"consumed,omitempty"`
	// Source: SourceConsole, or empty for the automatic attempts. Those of
	// the console never consume their version: the night has its own.
	Source string `json:"source,omitempty"`
	// Cache: what became of the keys of the cache, if Valkey was restarted
	// while it held some; empty otherwise.
	Cache string `json:"cache,omitempty"`
	// Packages: packages that asked for the restart (restarted).
	Packages []string `json:"packages,omitempty"`
	// Versions: installed version of each package of Packages at the time of the
	// restart (dpkg-query), name without architecture → version (several
	// architectures: sorted versions, joined by ","). Same packages and
	// same versions at the next restart: it did not help.
	Versions map[string]string `json:"versions,omitempty"`
}

type attemptsFile struct {
	Attempts []Attempt `json:"attempts"`
}

// errBadAttempts: the file exists but its content is unusable; it
// counts as empty and will be rewritten.
var errBadAttempts = errors.New("attempts unreadable")

// ReadAttempts reads the history, from the oldest to the most recent. Missing:
// none. Each entry is reviewed: an invalid version drops it; an
// unknown result of an entry that consumes its version becomes "failed"
// (a consumed version is never retried), otherwise the entry is
// dropped; reason and packages are cleaned. A file that is too big, not
// a regular file or not the expected JSON returns an error that satisfies
// errors.Is(err, errBadAttempts) on the package side: Apply counts it as empty.
func ReadAttempts(f Reader) ([]Attempt, error) {
	data, err := readCapped(f, AttemptsPath, maxStateSize)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		var pe *fs.PathError
		if errors.As(err, &pe) {
			return nil, err // real read error
		}
		return nil, fmt.Errorf("%w: %s", errBadAttempts, err)
	}
	var af attemptsFile
	if err := json.Unmarshal(data, &af); err != nil {
		return nil, fmt.Errorf("%w: %s unreadable", errBadAttempts, AttemptsPath)
	}
	var out []Attempt
	for _, a := range af.Attempts {
		if a, ok := cleanAttempt(a); ok {
			out = append(out, a)
		}
	}
	return prune(out), nil
}

// prune keeps the last MaxAttempts entries, plus, older ones, the
// last one that consumes each version and the last automatic
// restart: pruning must never make a version be retried nor
// forget a restart (loop). At most MaxAttempts protected versions
// (the most recent): the file stays bounded. The order is kept.
func prune(as []Attempt) []Attempt {
	if len(as) <= MaxAttempts {
		return as
	}
	keep := make([]bool, len(as))
	seen := map[string]bool{}
	reboot := false
	for i := len(as) - 1; i >= 0; i-- {
		a := as[i]
		switch {
		case i >= len(as)-MaxAttempts:
			keep[i] = true
		case a.Consumed && a.Version != "" && !seen[a.Version] && len(seen) < MaxAttempts:
			keep[i] = true
		case a.Result == ResultRebooted && !reboot:
			keep[i] = true
		}
		if a.Consumed && a.Version != "" {
			seen[a.Version] = true
		}
		if a.Result == ResultRebooted {
			reboot = true
		}
	}
	var out []Attempt
	for i, a := range as {
		if keep[i] {
			out = append(out, a)
		}
	}
	return out
}

// WriteAttempts writes the history (the last MaxAttempts), atomically
// and synced, 0640 root:basalith.
func WriteAttempts(f FS, as []Attempt) error {
	var clean []Attempt
	for _, a := range as {
		if a, ok := cleanAttempt(a); ok {
			clean = append(clean, a)
		}
	}
	clean = prune(clean)
	if clean == nil {
		clean = []Attempt{}
	}
	data, err := json.MarshalIndent(attemptsFile{Attempts: clean}, "", "  ")
	if err != nil {
		return err
	}
	if err := f.Write(AttemptsPath, append(data, '\n'), 0o640, "root", "basalith"); err != nil {
		return fmt.Errorf("writing %s failed: %w", AttemptsPath, err)
	}
	return nil
}

// AddAttempt adds a to the end of the history. An unreadable history is left as
// it is, with an error: Apply keeps a copy of it before starting a new one.
func AddAttempt(f FS, a Attempt) error {
	as, err := ReadAttempts(f)
	if err != nil {
		return err
	}
	return WriteAttempts(f, append(as, a))
}

// InterruptedReason is the reason of the attempt written before an update
// starts. It stays in the history when nobody could replace it: the server lost
// power, or the command was killed.
const InterruptedReason = "interrupted during the update (log /var/log/basalith/upgrade.log)"

// ReplaceAttempt puts a in place of started, written by AddAttempt before the
// update; if it is no longer the last one of the history, a is added.
func ReplaceAttempt(f FS, started, a Attempt) error {
	as, err := ReadAttempts(f)
	if err != nil {
		return err
	}
	if n := len(as); n > 0 && as[n-1].At.Equal(started.At) && as[n-1].Version == started.Version &&
		as[n-1].Source == started.Source && as[n-1].Reason == started.Reason {
		as = as[:n-1]
	}
	return WriteAttempts(f, append(as, a))
}

// cleanAttempt reviews an entry (see ReadAttempts).
func cleanAttempt(a Attempt) (Attempt, bool) {
	if a.Version != "" && !release.Published(a.Version) {
		return a, false
	}
	switch a.Result {
	case ResultInstalled, ResultFailed, ResultBlocked, ResultRebooted, ResultAnnounced:
	default:
		if !a.Consumed || a.Version == "" {
			return a, false
		}
		a.Result = ResultFailed
	}
	a.At = a.At.UTC()
	a.Reason = cleanText(a.Reason, maxReasonRunes)
	if a.DowntimeSeconds < 0 || a.DowntimeSeconds > 86400 {
		a.DowntimeSeconds = 0
	}
	if a.Source != SourceConsole {
		a.Source = ""
	}
	if a.Cache != CacheKept && a.Cache != CacheEmptied {
		a.Cache = ""
	}
	var pkgs []string
	for _, p := range a.Packages {
		if pkgNameRe.MatchString(p) && len(pkgs) < maxRebootPkgs {
			pkgs = append(pkgs, p)
		}
	}
	a.Packages = pkgs
	a.Versions = cleanVersions(a.Versions)
	return a, true
}

// cleanVersions keeps the valid name → version pairs, 50 at most.
func cleanVersions(vs map[string]string) map[string]string {
	var out map[string]string
	for name, v := range vs {
		if !debNameRe.MatchString(name) || !validVersions(v) || len(out) >= maxRebootPkgs {
			continue
		}
		if out == nil {
			out = map[string]string{}
		}
		out[name] = v
	}
	return out
}

// validVersions: one or more Debian versions joined by ",".
func validVersions(v string) bool {
	parts := strings.Split(v, ",")
	if len(parts) > 8 {
		return false
	}
	for _, p := range parts {
		if !debVersionRe.MatchString(p) {
			return false
		}
	}
	return true
}

// RebootRefused says whether the entry is a refused automatic restart (the
// previous one did not help, package versions unreadable, restart order
// failed, postponed because the Basalith step did not complete or an
// update is in progress): a "blocked" entry without a version, written
// once.
func (a Attempt) RebootRefused() bool {
	if a.Result != ResultBlocked || a.Version != "" {
		return false
	}
	return hasReason(a.Reason, loopReason, versionsReason, refusedReason, heldReason)
}
