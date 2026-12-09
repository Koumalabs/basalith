package install

import (
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"time"

	"github.com/basalith/basalith/internal/hostcheck"
	"github.com/basalith/basalith/internal/modules"
	"github.com/basalith/basalith/internal/pgsetup"
	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/units"
	"github.com/basalith/basalith/internal/updates"
)

const updatesID, updatesTitle = "updates", "Updates"

// UpdatesStale: an older check says its timer is no longer running
// (it runs every day, with up to 6 h of delay: at most two runs
// missed in a row).
const UpdatesStale = 54 * time.Hour

// UpdatesAuto: the settings of the updates module that decide what will
// happen tonight (basalith.conf).
type UpdatesAuto struct {
	ModuleOn, Network bool
	Reboot            bool   // BASALITH_UPDATES_REBOOT: restarting at night is allowed
	Hour              string // HH:MM, empty: modules.DefaultUpdatesHour
}

// installs says whether the module installs a security release by itself.
func (a UpdatesAuto) installs() bool { return a.ModuleOn && a.Network }

func (a UpdatesAuto) hour() string {
	if a.Hour == "" {
		return modules.DefaultUpdatesHour
	}
	return a.Hour
}

// updatesFix is the action for a check to redo.
const updatesFix = "Run sudo basalith updates check."

// updatesRebootPackages bounds the packages cited for the reboot.
const updatesRebootPackages = 5

// UpdatesResult returns the "Updates" line of doctor and status from the
// state file (zero: not written yet). Findings are remarks
// (Failed, never Blocking: doctor must not block upgrade), each
// with its action; with no finding, OK, with what there is to know (no
// version source, network off, normal version available) and the age of
// the check. Without a Basalith version source (development binary,
// address with OWNER), a Postgres that is behind is only
// information: nothing can be done about it.
//
// auto says what the updates module will do: active, with the network, a
// security release installs itself at its time, and doctor does not
// ask for "upgrade".
func UpdatesResult(s updates.State, auto UpdatesAuto, now time.Time) hostcheck.Result {
	r := hostcheck.Result{ID: updatesID, Title: updatesTitle, Status: hostcheck.Failed}
	if s.CheckedAt.IsZero() {
		r.Detail, r.Fix = "not checked yet", updatesFix
		return r
	}
	var warns, fixes, infos []string
	warn := func(detail, fix string) {
		warns = append(warns, detail)
		if fix != "" {
			fixes = append(fixes, fix)
		}
	}

	b := s.Basalith
	configured := b.Status != updates.StatusNotConfigured
	switch {
	case b.Security && auto.installs():
		warn("security: "+b.Latest+" available, installed tonight at "+auto.hour()+" (server time)",
			"Nothing to do: it installs itself (run sudo basalith upgrade to install it right now).")
	case b.Security:
		warn("security: "+b.Latest+" available", "Run sudo basalith upgrade.")
	case b.Available():
		infos = append(infos, b.Latest+" available (sudo basalith upgrade)")
	}
	switch b.Status {
	case updates.StatusError:
		e := b.Error
		if e == "" {
			e = "cannot check"
		}
		warn("Basalith: "+e, "Check that the server can reach the Basalith versions address, then run sudo basalith updates check again.")
	case updates.StatusNotConfigured:
		infos = append(infos, "no version source configured")
	case updates.StatusOff:
		infos = append(infos, "network check turned off")
	}

	p := s.Postgres
	switch {
	case p.Status == updates.StatusAttention && p.Detail != "":
		d := strings.TrimSuffix(p.Detail, ".")
		if configured {
			fix := "Nothing to do for now: wait for the next Basalith version."
			// Same rule as the detail (updates.PostgresCheck): the latest
			// version embeds it.
			if b.Carries(p.Upstream) {
				fix = "Run sudo basalith upgrade."
			}
			warn(d, fix)
		} else {
			infos = append(infos, d)
		}
	case p.Status == updates.StatusError && configured:
		d := p.Detail
		if d == "" {
			d = "versions unreadable"
		}
		warn("Postgres: "+d, "Check that the server can reach www.postgresql.org, then run sudo basalith updates check again.")
	}

	if rb := s.Reboot; rb.Required {
		d := "restart pending"
		if !rb.Since.IsZero() {
			d += " since " + updatesDate(rb.Since, now)
		}
		// sudo reboot comes first: the console copies the commands in order.
		fix := "Restart the server when you can: sudo reboot."
		if len(rb.Packages) > 0 {
			pk := rb.Packages
			more := ""
			if len(pk) > updatesRebootPackages {
				pk, more = pk[:updatesRebootPackages], "…"
			}
			fix = "Restart the server when you can (requested by " + strings.Join(pk, ", ") + more + "): sudo reboot."
		}
		if !auto.Reboot {
			fix += " Automatic restart is off; to allow it: sudo basalith updates auto-reboot on."
		}
		warn(d, fix)
	}

	u := s.Ubuntu
	switch d, f, ok := UpdatesUbuntuBlocked(u, now); {
	case ok:
		warn(d, f)
	case u.Status == updates.StatusError:
		warn("Ubuntu security fixes cannot be counted", "Run sudo apt-get -s upgrade to see the error, and look at sudo journalctl -u "+units.UpdatesCheckService+" -n 50.")
	}

	age := now.Sub(s.CheckedAt)
	if age > UpdatesStale {
		warn("last check "+FormatAge(age)+" ago",
			"Look at sudo systemctl status "+units.UpdatesCheckTimer+" "+units.UpdatesCheckService+", then run sudo basalith updates check again.")
	}

	if len(warns) > 0 {
		r.Detail, r.Fix = strings.Join(warns, "; "), strings.Join(dedup(fixes), " ")
		return r
	}
	d := "up to date"
	if len(infos) > 0 {
		d = strings.Join(infos, "; ")
	}
	return good(updatesID, updatesTitle, d+" (checked "+FormatAge(age)+" ago)")
}

func plural(n int) string {
	if n != 1 {
		return "es"
	}
	return ""
}

// UpdatesUbuntuBlocked says what blocks the Ubuntu fixes (automatic
// updates disabled, or security fixes pending for too
// long) with its action; ok false: nothing blocks them. Shared by
// doctor and the alerts.
func UpdatesUbuntuBlocked(u updates.UbuntuCheck, now time.Time) (detail, fix string, ok bool) {
	switch {
	case !u.Unattended && u.Status != "":
		return "Ubuntu automatic updates disabled",
			"Turn them back on: sudo systemctl enable --now unattended-upgrades apt-daily-upgrade.timer, then sudo dpkg-reconfigure -plow unattended-upgrades.", true
	case u.Status == updates.StatusAttention:
		d := fmt.Sprintf("%d Ubuntu security fix%s pending", u.SecurityPending, plural(u.SecurityPending))
		if !u.PendingSince.IsZero() {
			d += " since " + updatesDate(u.PendingSince, now)
		}
		return d, "unattended-upgrades does not install them: look at sudo tail -n 50 /var/log/unattended-upgrades/unattended-upgrades.log.", true
	}
	return "", "", false
}

// updatesDate writes "Nov 14", with the year if it is not the year of now.
func updatesDate(t, now time.Time) string {
	if t.UTC().Year() != now.UTC().Year() {
		return FormatDate(t)
	}
	return englishDate(t)
}

// checkUpdates reads the updates state file, revised for the binary in
// place (Version, embedded Postgres): right after an update, it still
// carries the old one.
func (d HealthDeps) checkUpdates() hostcheck.Result {
	s, err := updates.ReadState(d.Files)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		s = updates.State{}
	case err != nil:
		return hostcheck.Result{ID: updatesID, Title: updatesTitle, Status: hostcheck.Failed,
			Detail: "state file unreadable (" + updates.StatePath + "): " + err.Error(),
			Fix:    "Run sudo basalith updates check: it rewrites it."}
	}
	s = s.ForBinary(d.Version, pgsetup.Version())
	auto := UpdatesAuto{ModuleOn: d.modules().On(modules.Updates), Network: d.Config.UpdatesNetwork, Reboot: d.Config.UpdatesReboot, Hour: d.Config.UpdatesHour}
	return UpdatesResult(s, auto, d.now())
}

// UpdatesNoticePath marks the updates module announcement as done: written
// by an installation, or by "upgrade apply" once the announcement is shown
// (never before: an update that rolled back would have lost it).
const UpdatesNoticePath = "/var/lib/basalith/updates-notice"

// MarkUpdatesNoticed writes UpdatesNoticePath (0644 root:root). The directory already exists
// (units.Layout, step 1): it is neither created nor changed here.
func MarkUpdatesNoticed(f system.Files) error {
	if err := f.Write(UpdatesNoticePath, []byte("announced\n"), 0o644, "root", "root"); err != nil {
		return fmt.Errorf("cannot write %s: %w", UpdatesNoticePath, err)
	}
	return nil
}

// UpdatesNoticed says whether UpdatesNoticePath exists.
func UpdatesNoticed(f system.Files) bool {
	_, err := f.Lstat(UpdatesNoticePath)
	return err == nil
}
