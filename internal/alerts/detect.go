package alerts

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/basalith/basalith/internal/hostcheck"
	"github.com/basalith/basalith/internal/install"
	"github.com/basalith/basalith/internal/modules"
	"github.com/basalith/basalith/internal/poolersetup"
	"github.com/basalith/basalith/internal/store"
	"github.com/basalith/basalith/internal/updates"
	"github.com/basalith/basalith/internal/upgrade"
)

// Thresholds specific to alerts (besides install.AlertThresholds).
const (
	// MemThreshold: share of memory used above which it counts as full.
	MemThreshold = 90.0
	// MemWindow: memory must stay full over this whole duration.
	MemWindow = 10 * time.Minute
	// memMinPoints: readings (one per minute) needed over MemWindow; fewer,
	// and nothing says memory stayed full all that time.
	memMinPoints = 10
	certSoon     = 14 * 24 * time.Hour
	certVerySoon = 3 * 24 * time.Hour
)

// DetectDeps is what Detect reads. Health is install.HealthWith with
// install.AlertThresholds, databases being the projects (HealthDeps.Databases);
// Projects, Store.ProjectNames; Memory, Store.MemSince; Upgrade,
// upgrade.ReadState.
type DetectDeps struct {
	Health   func(ctx context.Context, databases []string) []hostcheck.Result
	Projects func(ctx context.Context) ([]string, error)
	Overview func(ctx context.Context) install.Overview
	Memory   func(ctx context.Context, since time.Time) ([]store.MemPoint, error)
	Upgrade  func() (upgrade.State, error)
	// Updates reads the state of the checks and the history of
	// automatic attempts, the state already reviewed for the binary in place
	// (State.ForBinary). Missing: zero state. Unreadable: only a stale
	// check alerts, the rest is kept as is. Unreadable history
	// alone: ErrUpdatesAttempts, with the state (updatesProblems).
	Updates func() (updates.State, []updates.Attempt, error)
	// Cache reads the cache samples since a time (Store.CacheSince); only
	// with the cache module on.
	Cache   func(ctx context.Context, since time.Time) ([]store.CacheSample, error)
	Modules modules.Set
	// AutoReboot: BASALITH_UPDATES_REBOOT is on. Off (or unreadable, the
	// zero value): a pending restart alerts after 24 h, nothing else will
	// restart the server.
	AutoReboot bool
	Now        func() time.Time
}

// Detect returns the problems that deserve an alert, with doctor's texts:
// certificate (stages 14 days, 3 days, expired, unreadable),
// backups (if the module is on), disk, containers and console (if
// it is on), update rolled back, memory full for
// MemWindow, updates and restart (updatesProblems), and with the cache
// module the cache alerts (cacheProblems). What cannot
// be read (store, update state) does not alert: doctor says so.
func Detect(ctx context.Context, d DetectDeps) []Problem {
	now := d.Now()
	// The engine's projects: without them, the backups folder of a deleted
	// project would alert endlessly, and a project never backed up never would.
	// Unreadable list: nil, the folders present stay expected.
	var projects []string
	if d.Projects != nil {
		if p, err := d.Projects(ctx); err == nil {
			projects = p
		}
	}
	results := d.Health(ctx, projects)
	byID := map[string]hostcheck.Result{}
	for _, r := range results {
		byID[r.ID] = r
	}
	failed := func(id string) (hostcheck.Result, bool) {
		r, ok := byID[id]
		return r, ok && r.Status == hostcheck.Failed
	}

	var out []Problem
	// The date of the certificate PgBouncer really serves (doctor's TLS handshake)
	// wins when it is closer: after a failed RELOAD,
	// the copy on disk is new but the old certificate is still served.
	until := d.Overview(ctx).CertUntil
	if served := byID["tls"].CertNotAfter; !served.IsZero() && (until.IsZero() || served.Before(until)) {
		until = served
	}
	if p, ok := certProblemFrom(d, byID["cert"], now, until); ok {
		out = append(out, p)
	}
	if r, ok := failed("backups"); ok && r.Blocking && d.Modules.On(modules.Backups) {
		out = append(out, Problem{Key: "backups", Title: r.Title, Detail: r.Detail, Fix: r.Fix, Repeat: RemindEvery})
	}
	if r, ok := failed("disk"); ok {
		// 90 % used (blocking): reminded every day; 80 % (a note): said once.
		p := Problem{Key: "disk", Title: r.Title, Detail: r.Detail, Fix: r.Fix, Stage: StageDiskFilling}
		if r.Blocking {
			p.Stage, p.Repeat = StageDiskFull, RemindEvery
		}
		out = append(out, p)
	}
	ids := []string{"containers"}
	if d.Modules.On(modules.Console) {
		ids = append(ids, "console")
	}
	for _, id := range ids {
		if r, ok := failed(id); ok {
			out = append(out, serviceProblems(r)...)
		}
	}
	if st, err := d.Upgrade(); err == nil && st.Phase == upgrade.RolledBack {
		out = append(out, Problem{
			Key:    "upgrade:" + st.At.UTC().Format(time.RFC3339),
			Title:  "Update",
			Detail: fmt.Sprintf("rolled back: Basalith %s could not be put in place, Basalith %s is running again", st.To, st.From),
			Fix:    "Run sudo basalith doctor to see what to fix. Full log: " + upgrade.LogPath,
			Event:  true,
		})
	}
	out = append(out, updatesProblems(d, now)...)
	if pts, err := d.Memory(ctx, now.Add(-MemWindow-30*time.Second)); err == nil && memoryFull(pts) {
		out = append(out, memoryProblem(*pts[len(pts)-1].Percent))
	}
	if d.Modules.On(modules.Cache) && d.Cache != nil {
		out = append(out, cacheProblems(ctx, d, now)...)
	}
	return out
}

// certProblemFrom returns the certificate alert from the end of validity of the
// certificate served by PgBouncer (until: the closer of the copy on
// disk and the certificate presented; zero: unreadable). The texts are
// those of doctor's "cert" result when it fails (its action says
// "cert reload" for a provided certificate not yet reloaded).
func certProblemFrom(d DetectDeps, r hostcheck.Result, now, until time.Time) (Problem, bool) {
	p := Problem{Key: "cert", Title: "Certificate", Repeat: RemindEvery}
	left := until.Sub(now)
	switch {
	case until.IsZero():
		p.Stage, p.Detail = StageUnreadable, "certificate unreadable in "+poolersetup.CertFile
	case left <= 0:
		p.Stage, p.Detail = StageExpired, "the served certificate expired on "+install.FormatDate(until)
	case left <= certVerySoon:
		p.Stage, p.Repeat = Stage3Days, 0
	case left <= certSoon:
		p.Stage, p.Repeat = Stage14Days, 0
	default:
		return Problem{}, false
	}
	if p.Detail == "" {
		p.Detail = fmt.Sprintf("the served certificate expires on %s (in %s)", install.FormatDate(until), install.FormatDays(int(left/(24*time.Hour))))
	}
	p.Fix = install.CertRenewFix
	if !d.Modules.On(modules.Certificate) {
		p.Fix = install.ProvidedCertRenewFix
	}
	if r.Status == hostcheck.Failed && r.Detail != "" {
		p.Title, p.Detail, p.Fix = r.Title, r.Detail, r.Fix
	}
	return p, true
}

// serviceProblems returns one alert per failing element of result r
// (container or unit), named "service:<name>".
func serviceProblems(r hostcheck.Result) []Problem {
	details := r.FailureDetails
	if len(details) != len(r.Failures) {
		// Containers only have Detail: "name: message; name: message".
		details = strings.Split(r.Detail, "; ")
	}
	var out []Problem
	for i, name := range r.Failures {
		detail := r.Detail
		if len(details) == len(r.Failures) {
			detail = details[i]
		}
		out = append(out, Problem{Key: "service:" + name, Title: r.Title + " (" + name + ")",
			Detail: detail, Fix: r.Fix, Repeat: RemindEvery})
	}
	return out
}

// memoryFull: at least memMinPoints readings, all measured and full.
func memoryFull(pts []store.MemPoint) bool {
	if len(pts) < memMinPoints {
		return false
	}
	for _, p := range pts {
		if p.Percent == nil || *p.Percent < MemThreshold {
			return false
		}
	}
	return true
}

func memoryProblem(last float64) Problem {
	return Problem{
		Key:    "memory",
		Title:  "Memory",
		Detail: fmt.Sprintf("more than %.0f%% of memory used for %d minutes (last reading: %.0f%%)", MemThreshold, int(MemWindow/time.Minute), last),
		Fix:    "Look at what uses it (sudo docker stats --no-stream, top), then reduce the load or add memory at your hosting provider.",
		Repeat: RemindEvery,
	}
}
