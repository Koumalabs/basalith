package alerts

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/basalith/basalith/internal/install"
	"github.com/basalith/basalith/internal/modules"
	"github.com/basalith/basalith/internal/release"
	"github.com/basalith/basalith/internal/updates"
	"github.com/basalith/basalith/internal/upgrade"
)

const (
	// updatesPostgresBehind: a Postgres minor newer upstream
	// for longer than this alerts (time to publish Basalith).
	updatesPostgresBehind = 7 * 24 * time.Hour
	// updatesRebootAfter: a restart requested for longer than this
	// alerts, if nothing will do it on its own.
	updatesRebootAfter = 24 * time.Hour
	// updatesVerifyAfter: a check failing for longer than
	// this alerts.
	updatesVerifyAfter = 3 * 24 * time.Hour
	// updatesBlockedFresh: a blocked night is rewritten every night; with no
	// new entry since this delay, it no longer blocks.
	updatesBlockedFresh = 48 * time.Hour
	// updatesInstalledFor: an installed update is reported for this
	// delay (once: the event does not repeat); after that, it is no
	// longer emitted, and does not come back.
	updatesInstalledFor = 3 * 24 * time.Hour
	// clipRunes bounds a history text quoted in an alert.
	clipRunes = 200
)

// ErrUpdatesAttempts: the attempt history is unreadable while the
// state reads fine (DetectDeps.Updates returns the state with this error). The alerts
// that depend on it are neither emitted nor resolved in the meantime.
var ErrUpdatesAttempts = errors.New("attempt history unreadable")

// updatesAttemptKeys: the keys that depend on the attempt history.
var updatesAttemptKeys = []string{"updates:installed:", "updates:failed:", "updates:blocked", "updates:security", "updates:reboot"}

// updatesProblems returns the update alerts (spec § 8.1) from the state
// of the checks and the attempt history. What cannot be
// read does not alert (doctor says so), except a stale check. Without a
// source of Basalith versions (not-configured), neither security nor Postgres
// alert (§ 5.2); the restart and the Ubuntu fixes do not depend
// on that source.
//
// The attempts started from the console count for little here: someone was
// looking at the page, which said how it ended. Only a success there matters,
// to updatesBlocked.
func updatesProblems(d DetectDeps, now time.Time) []Problem {
	if d.Updates == nil {
		return nil
	}
	s, attempts, err := d.Updates()
	var out []Problem
	if p, ok := updatesVerification(s, now); ok {
		out = append(out, p)
	}
	switch {
	case errors.Is(err, ErrUpdatesAttempts):
		// The state reads fine: we use it, but without a history nothing that
		// depends on it is emitted or resolved.
		attempts = nil
		for _, k := range updatesAttemptKeys {
			out = append(out, Problem{Key: k, Keep: true})
		}
	case err != nil:
		// Nothing is read: everything known stays as it is.
		return append(out, Problem{Key: "updates:", Keep: true})
	}
	all := attempts
	attempts = slices.DeleteFunc(slices.Clone(all), func(a updates.Attempt) bool { return a.Source == updates.SourceConsole })
	moduleOn := d.Modules.On(modules.Updates)
	b := s.Basalith
	configured := b.Status != updates.StatusNotConfigured

	lastFor := func(version string) (updates.Attempt, bool) {
		for i := len(attempts) - 1; i >= 0; i-- {
			if attempts[i].Version == version {
				return attempts[i], true
			}
		}
		return updates.Attempt{}, false
	}

	if configured && b.Security {
		last, has := lastFor(b.Latest)
		var why string
		switch {
		case !moduleOn:
			why = "the updates module is turned off"
		case b.Status == updates.StatusOff:
			why = "the network check is turned off"
		case has && last.Result == updates.ResultFailed:
			why = "the automatic attempt failed"
		case has && last.Result == updates.ResultAnnounced:
			why = "this version cannot be installed automatically"
		}
		if why != "" {
			detail := "Basalith " + b.Latest
			if b.Postgres != "" {
				detail += " (Postgres " + b.Postgres + ")"
			}
			out = append(out, Problem{Key: "updates:security", Title: "Security update available",
				Detail: detail + " fixes a security flaw and will not be installed on its own: " + why,
				Fix:    "Run sudo basalith upgrade.", Repeat: RemindEvery})
		}
	}

	// A failed attempt stays reported as long as the binary in place is
	// older than its version, even if a newer one came out.
	failed := map[string]updates.Attempt{}
	for _, a := range attempts {
		if a.Version != "" {
			failed[a.Version] = a
		}
	}
	for _, a := range attempts {
		last := failed[a.Version]
		if a.Version == "" || last.Result != updates.ResultFailed ||
			!release.Published(a.Version) || !updates.Newer(a.Version, b.Installed) {
			continue
		}
		delete(failed, a.Version)
		detail := "Basalith " + a.Version + " could not be installed automatically"
		if r := Clip(last.Reason); r != "" {
			detail += ": " + r
		}
		out = append(out, Problem{Key: "updates:failed:" + a.Version, Title: "Automatic update failed",
			Detail: detail, Fix: "Run sudo basalith upgrade --version " + a.Version + ".", Repeat: RemindEvery})
	}

	if p, ok := updatesBlocked(s, all, now); ok {
		out = append(out, p)
	}

	if configured {
		if p := s.Postgres; !p.BehindSince.IsZero() && now.Sub(p.BehindSince) > updatesPostgresBehind {
			fix := "Nothing to do for now: wait for the next Basalith version."
			if b.Carries(p.Upstream) {
				fix = "Run sudo basalith upgrade."
			}
			out = append(out, Problem{Key: "updates:postgres", Title: "Postgres behind",
				Detail: fmt.Sprintf("Postgres %s has been out since %s, Basalith ships %s", p.Upstream, install.FormatDate(p.BehindSince), p.Embedded),
				Fix:    fix, Repeat: RemindEvery})
		}
	}

	if rb := s.Reboot; rb.Required && !rb.Since.IsZero() && now.Sub(rb.Since) > updatesRebootAfter {
		var refused bool
		for _, a := range attempts {
			if a.RebootRefused() && !a.At.Before(rb.Since) {
				refused = true
			}
		}
		if !moduleOn || !d.AutoReboot || b.Status == updates.StatusOff || refused {
			detail := "restart pending since " + install.FormatDate(rb.Since)
			if len(rb.Packages) > 0 {
				detail += ", requested by " + Clip(strings.Join(rb.Packages[:min(len(rb.Packages), 5)], ", "))
			}
			if !d.AutoReboot {
				detail += "; automatic restart is off"
			}
			out = append(out, Problem{Key: "updates:reboot", Title: "Restart pending", Detail: detail,
				Fix: "Restart the server when you can (sudo reboot).", Repeat: RemindEvery})
		}
	}

	if s.Ubuntu.Status == updates.StatusAttention {
		if detail, fix, ok := install.UpdatesUbuntuBlocked(s.Ubuntu, now); ok {
			out = append(out, Problem{Key: "updates:ubuntu", Title: "Ubuntu fixes blocked", Detail: detail, Fix: fix, Repeat: RemindEvery})
		}
	}

	seen := map[string]bool{}
	for i := len(attempts) - 1; i >= 0; i-- {
		a := attempts[i]
		if a.Result != updates.ResultInstalled || !release.Published(a.Version) || seen[a.Version] ||
			a.At.After(now) || now.Sub(a.At) > updatesInstalledFor {
			continue
		}
		seen[a.Version] = true
		cut := "downtime not measured"
		if a.DowntimeSeconds > 0 {
			cut = fmt.Sprintf("downtime %d s", a.DowntimeSeconds)
		}
		out = append(out, Problem{Key: "updates:installed:" + a.Version, Title: "Security update installed",
			Detail: fmt.Sprintf("Basalith %s was installed automatically on %s (%s)", a.Version, install.FormatDate(a.At), cut),
			Fix:    "Nothing to do. Log: " + upgrade.LogPath, Event: true})
	}
	return out
}

// updatesVerification: the check is stale (its timer is no longer
// running: s read or, file unreadable, the date s carries), or
// failing for more than 3 days.
func updatesVerification(s updates.State, now time.Time) (Problem, bool) {
	p := Problem{Key: "updates:check", Title: "Update check failed", Repeat: RemindEvery}
	if !s.CheckedAt.IsZero() && now.Sub(s.CheckedAt) > install.UpdatesStale {
		p.Detail = "last check " + install.FormatAge(now.Sub(s.CheckedAt)) + " ago: the timer is no longer running"
		p.Fix = "Run sudo basalith updates check, then sudo basalith doctor."
		return p, true
	}
	if b := s.Basalith; b.Status == updates.StatusError && !b.FailingSince.IsZero() && now.Sub(b.FailingSince) > updatesVerifyAfter {
		p.Detail = "the check has been failing for " + install.FormatAge(now.Sub(b.FailingSince))
		if !b.LastSuccess.IsZero() {
			p.Detail += " (last success " + install.FormatAge(now.Sub(b.LastSuccess)) + " ago)"
		}
		if e := Clip(b.Error); e != "" {
			p.Detail += ": " + e
		}
		p.Fix = "Check that the server can reach the Basalith versions address, then run sudo basalith updates check."
		return p, true
	}
	return Problem{}, false
}

// updatesBlocked: the last blocked night (except a refused restart, which
// updates:reboot carries), as long as it is renewed, no attempt
// after it has lifted it and the update it targets is still to be done.
func updatesBlocked(s updates.State, attempts []updates.Attempt, now time.Time) (Problem, bool) {
	for i := len(attempts) - 1; i >= 0; i-- {
		a := attempts[i]
		if a.Result != updates.ResultBlocked || a.RebootRefused() || a.Source == updates.SourceConsole {
			continue
		}
		if now.Sub(a.At) > updatesBlockedFresh {
			return Problem{}, false
		}
		for _, later := range attempts[i+1:] {
			if later.Source == updates.SourceConsole && later.Result != updates.ResultInstalled {
				continue
			}
			if later.Result != updates.ResultBlocked && (a.Version == "" || later.Version == a.Version) {
				return Problem{}, false
			}
		}
		if a.Version != "" && !(s.Basalith.Security && s.Basalith.Latest == a.Version) {
			return Problem{}, false
		}
		detail := Clip(a.Reason)
		if a.Version != "" {
			detail = a.Version + ": " + detail
		}
		return Problem{Key: "updates:blocked", Title: "Automatic update blocked", Detail: detail,
			Fix:    "Run sudo basalith doctor to see what blocks it, then sudo basalith upgrade.",
			Repeat: RemindEvery}, true
	}
	return Problem{}, false
}

// Clip cleans a text coming from the state files (no control or
// invisible character) and bounds it.
func Clip(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case unicode.IsControl(r) || unicode.Is(unicode.Cf, r):
			b.WriteByte(' ')
		default:
			b.WriteRune(r)
		}
	}
	out := strings.Join(strings.Fields(b.String()), " ")
	if r := []rune(out); len(r) > clipRunes {
		out = string(r[:clipRunes-1]) + "…"
	}
	return out
}
