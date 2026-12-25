// Package guard protects the pooler and the cache against password guessing:
// fail2ban reads the PgBouncer container log, and the lines the collector
// writes for the logins Valkey refuses, and bans the address that fails too
// often from the port it failed on.
package guard

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"time"

	"github.com/basalith/basalith/internal/system"
)

const (
	// FilterPath and JailPath are the files that Basalith writes.
	FilterPath = "/etc/fail2ban/filter.d/basalith-pgbouncer.conf"
	JailPath   = "/etc/fail2ban/jail.d/basalith.conf"
	// CacheFilterPath is there only with the cache. Its jail is in JailPath
	// with the pooler's: an older Basalith that takes over rewrites that file,
	// and the cache jail goes with it.
	CacheFilterPath = "/etc/fail2ban/filter.d/basalith-valkey.conf"

	// PoolerJail and CacheJail are the names of the jails.
	PoolerJail = "basalith-pgbouncer"
	CacheJail  = "basalith-valkey"

	container = "basalith-pgbouncer"
	collector = "basalith-collector.service" // units.CollectorService
	header    = "# Managed by Basalith. Do not edit: the file is rewritten at every install.\n"
)

// FailRegex are the failregex expressions. PgBouncer writes a line
//
//	<date> UTC [pid] WARNING C-0x…: <database>/<user>@<IP>:<port> pooler error: <reason>
//
// for each refused password (wrong password, unknown or
// superuser role, internal role). A connection without TLS rejected by hba.conf
// ("no authentication method is found") is not counted: it is
// refused before any password check, so it guesses nothing, and
// libpq retries it once with sslmode=prefer.
//
// The database and the user are chosen by the client and may contain "@",
// ":", spaces, even a fake message. Three safeguards:
//   - the start of the line is anchored on the prefix that fail2ban adds to a
//     log entry ("host identifier[pid]:") then on the timestamp and
//     "WARNING C-0x..." of PgBouncer. A fake "WARNING C-0x..." slipped into a
//     database name at the end of a "LOG ... login failed: db=..." line does
//     not match;
//   - the database and the user must be safe tokens, glued to the connection
//     number: [a-z0-9_]{1,64} (the form of the engine names, including
//     pgbouncer_auth and pgbouncer_admin) or "(nodb)" / "(nouser)", which
//     PgBouncer writes for an unknown database or role. A token contains
//     neither "@", nor "/", nor a space: neither the prefix nor the suffix of a line
//     can therefore place a second address. This is essential: any
//     WARNING message that copies client text after "pooler error: "
//     ("unsupported startup parameter: <name>") would otherwise let someone end the
//     line with a fake "…/u@6.6.6.6:1 pooler error: no such user", and a
//     "first boundary" pattern would reopen the injection through the prefix.
//     No fix based on the text works as long as both sides come from the
//     client. The patterns must also be exactly the ones listed, up to "$";
//     the end of the line is therefore always written by PgBouncer;
//   - the jail sets usedns = no: <HOST> then accepts only IP addresses,
//     never a host name.
//
// Line break in a name: PgBouncer 1.24 does not escape it, it writes each
// continuation as a separate log line, preceded by a TAB.
// fail2ban receives "host id[pid]: " + MESSAGE without trimming it
// (filtersystemd.formatJournalEntry), so "host id[pid]: \t2026-...". The
// year digit anchored right after the optional prefix refuses the tab:
// the fake line does not match. If PgBouncer, Docker or fail2ban changes
// that, TestPgBouncer_NewlineInjection fails.
//
// Accepted cost: a client whose database is not a safe token (the wildcard "*"
// accepts any name, authentication checks the real role) is
// not counted. Basalith passwords are random and high-entropy, and
// fail2ban is only a defense in depth: wrongly banning the owner's address
// or the outgoing addresses of a hosting provider would be worse.
//
// fail2ban replaces the line breaks of the message with "\n" before
// searching: a name containing a line break does not make a second line.
// IPv6 addresses are written in brackets by PgBouncer, outside <HOST>.
var FailRegex = []string{
	`^(?:\S+ \S+: )?\d{4}-\d\d-\d\d \d\d:\d\d:\d\d\.\d+ \S+ \[\d+\] WARNING C-0x[0-9a-f]+: ` +
		`(?:[a-z0-9_]{1,64}|\(nodb\))/(?:[a-z0-9_]{1,64}|\(nouser\))@\[?<HOST>\]?:\d+ pooler error: ` +
		`(?:SASL authentication failed|password authentication failed|no such user|login rejected)$`,
}

// Filter returns the fail2ban filter. The log is read with backend = systemd:
// fail2ban dates the line from the journal entry, without datepattern.
func Filter() []byte {
	var b bytes.Buffer
	b.WriteString(header)
	b.WriteString("[Definition]\n")
	for i, fr := range FailRegex {
		if i == 0 {
			b.WriteString("failregex = " + fr + "\n")
		} else {
			b.WriteString("            " + fr + "\n")
		}
	}
	b.WriteString("journalmatch = CONTAINER_NAME=" + container + "\n")
	return b.Bytes()
}

// CacheFailRegex matches CacheRefusalLine, after the "host identifier[pid]:"
// fail2ban puts in front. Every other line of the collector starts with
// "time=" (slog), which quotes what it cites and escapes its line breaks.
const CacheFailRegex = `^(?:\S+ \S+: )?cache login refused: client=<HOST>$`

// CacheFilter returns the fail2ban filter of the cache. It reads the journal
// of the collector's unit only: _SYSTEMD_UNIT is set by journald, no other
// program can write under that name.
func CacheFilter() []byte {
	return []byte(header + "[Definition]\n" +
		"failregex = " + CacheFailRegex + "\n" +
		"journalmatch = _SYSTEMD_UNIT=" + collector + "\n")
}

// Ports are the ports to protect.
type Ports struct {
	Pooler int
	Cache  int // 0: no cache
}

// Jail returns the fail2ban jails: the pooler's, then the cache's when there
// is one. Each bans from its own port only.
func Jail(p Ports) []byte {
	out := header + jail(PoolerJail, p.Pooler)
	if p.Cache != 0 {
		out += "\n" + jail(CacheJail, p.Cache)
	}
	return []byte(out)
}

// jail returns the section of a jail, which has the name of its filter.
func jail(name string, port int) string {
	return "[" + name + "]\n" +
		"enabled = true\n" +
		"backend = systemd\n" +
		"filter = " + name + "\n" +
		"port = " + strconv.Itoa(port) + "\n" +
		"maxretry = 5\n" +
		"findtime = 10m\n" +
		"bantime = 1h\n" +
		"bantime.increment = true\n" +
		"bantime.maxtime = 1w\n" +
		"banaction = nftables-multiport\n" +
		"usedns = no\n" +
		"ignoreself = true\n"
}

// CacheRefusalLine is the line the collector writes to its journal for each
// login refused by the cache that counts. A fixed text and an address: the
// name tried is chosen by the client and never goes into it. No date either,
// journald has its own.
func CacheRefusalLine(ip netip.Addr) string {
	return "cache login refused: client=" + ip.String() + "\n"
}

// Error carries an explanation ready to display: Cause says what
// happened, Fix says what the administrator must do.
type Error struct {
	Cause string
	Fix   string
}

func (e *Error) Error() string { return e.Cause }

func fail(cause, fix string) *Error { return &Error{Cause: cause, Fix: fix} }

const retry = "then run sudo basalith install again."

// The jail starts in the background after a reload: we poll it until
// it answers (variables so that the tests shorten the delays).
var (
	pollInterval = 500 * time.Millisecond
	pollTimeout  = 15 * time.Second
)

// Ensure installs fail2ban, writes the filters and the jails, loads the
// configuration and waits for the jails to answer. Without a cache port, the
// cache jail and its filter are removed. Running Ensure again redoes the whole
// sequence without duplicating anything. It returns the packages it
// installed (those dpkg did not list as installed before), also when a later
// part fails: they are on the server all the same.
func Ensure(ctx context.Context, r system.Runner, f system.Files, p Ports) ([]string, error) {
	if p.Pooler < 1 || p.Pooler > 65535 {
		return nil, fail(fmt.Sprintf("The pooler port (%d) is not valid: it must be between 1 and 65535.", p.Pooler),
			"Run sudo basalith install again with a valid port.")
	}
	if p.Cache < 0 || p.Cache > 65535 {
		return nil, fail(fmt.Sprintf("The cache port (%d) is not valid: it must be between 1 and 65535.", p.Cache),
			"Run sudo basalith install again with a valid port.")
	}
	installed, err := installPackages(ctx, r)
	if err != nil {
		if cerr := ctx.Err(); cerr != nil {
			return nil, cerr
		}
		var ae *system.AptError
		if errors.As(err, &ae) && ae.Busy {
			return nil, fail("fail2ban is not installed: the package manager is busy (automatic updates).",
				"Wait a few minutes, "+retry)
		}
		return nil, fail("fail2ban is not installed and its installation failed.",
			"Run \"sudo apt-get update && sudo apt-get install fail2ban python3-systemd nftables\", "+retry)
	}

	for _, d := range []string{"/etc/fail2ban/filter.d", "/etc/fail2ban/jail.d"} {
		if err := f.MkdirAll(d, 0o755, "root", "root"); err != nil {
			return installed, writeErr(d)
		}
	}
	if err := f.Write(FilterPath, Filter(), 0o644, "root", "root"); err != nil {
		return installed, writeErr(FilterPath)
	}
	// fail2ban refuses a jail without its filter: the cache filter is written
	// before the jail, and removed once fail2ban has let the jail go.
	if p.Cache != 0 {
		if err := f.Write(CacheFilterPath, CacheFilter(), 0o644, "root", "root"); err != nil {
			return installed, writeErr(CacheFilterPath)
		}
	}
	previous, err := f.Read(JailPath)
	if err != nil {
		previous = nil // no jail yet, or none that can be read: nothing to compare
	}
	if err := f.Write(JailPath, Jail(p), 0o644, "root", "root"); err != nil {
		return installed, writeErr(JailPath)
	}

	changed := moved(previous, p)
	if err := load(ctx, r, changed); err != nil {
		if len(changed) > 0 {
			// The next run must still see that a port changed.
			_ = f.Write(JailPath, previous, 0o644, "root", "root")
		}
		return installed, err
	}
	if p.Cache == 0 {
		if err := f.Remove(CacheFilterPath); err != nil {
			return installed, writeErr(CacheFilterPath)
		}
	}
	if err := waitJail(ctx, r, PoolerJail, "fail2ban is not watching the pooler."); err != nil {
		return installed, err
	}
	if p.Cache != 0 {
		return installed, waitJail(ctx, r, CacheJail, "fail2ban is not watching the cache.")
	}
	return installed, nil
}

// packages: fail2ban, its link with journald, and nftables (fail2ban only
// recommends it, and it is missing when UFW is active).
var packages = []string{"fail2ban", "python3-systemd", "nftables"}

// Packages lists what Ensure installs, in order.
func Packages() []string { return slices.Clone(packages) }

// installPackages skips apt-get when everything is already installed, and
// returns the packages it installed: those dpkg listed as absent before
// (system.Packages.Absent). When dpkg cannot tell, it installs as before but
// claims nothing.
func installPackages(ctx context.Context, r system.Runner) ([]string, error) {
	before, err := system.QueryPackages(ctx, r, packages)
	if err != nil {
		return nil, err
	}
	var fresh []string
	all := true
	for _, p := range packages {
		all = all && before.Installed(p)
		if before.Absent(p) {
			fresh = append(fresh, p)
		}
	}
	if all {
		return nil, nil
	}
	if err := system.AptInstall(ctx, r, packages...); err != nil {
		return nil, err
	}
	return fresh, nil
}

func writeErr(path string) error {
	return fail("Could not write "+path+".",
		"Check the disk space (df -h /etc) and look at /var/log/basalith/install.log, "+retry)
}

var jailPort = regexp.MustCompile(`(?m)^\[([a-z-]+)\]\n(?:[^\[\n].*\n)*?port = (\d+)$`)

// moved lists the jails of the previous file whose port changes.
func moved(previous []byte, p Ports) []string {
	next := map[string]string{PoolerJail: strconv.Itoa(p.Pooler)}
	if p.Cache != 0 {
		next[CacheJail] = strconv.Itoa(p.Cache)
	}
	var out []string
	for _, m := range jailPort.FindAllSubmatch(previous, -1) {
		if port, ok := next[string(m[1])]; ok && port != string(m[2]) {
			out = append(out, string(m[1]))
		}
	}
	return out
}

// load reloads fail2ban if it runs, otherwise enables and starts it. A jail
// that already banned keeps its firewall rule on the port it was created
// with, through a reload: the jails that moved are restarted, which puts
// their bans back on the new port.
func load(ctx context.Context, r system.Runner, moved []string) error {
	_, err := r.Run(ctx, system.Cmd{Name: "systemctl", Args: []string{"is-active", "fail2ban"}})
	var ee *system.ExitError
	switch {
	case err == nil:
		if _, err := r.Run(ctx, system.Cmd{Name: "fail2ban-client", Args: []string{"reload"}}); err != nil {
			return fail("fail2ban refused the new configuration.",
				"Run \"sudo fail2ban-client -t\" to see the error, "+retry)
		}
		for _, jail := range moved {
			if _, err := r.Run(ctx, system.Cmd{Name: "fail2ban-client", Args: []string{"reload", "--restart", jail}}); err != nil {
				return fail("fail2ban did not move the "+jail+" jail to its new port.",
					"Run \"sudo systemctl restart fail2ban\", "+retry)
			}
		}
		return nil
	case errors.As(err, &ee):
		// "inactive" or "failed": non-zero exit code.
		if _, err := r.Run(ctx, system.Cmd{Name: "systemctl", Args: []string{"enable", "--now", "fail2ban"}}); err != nil {
			return fail("fail2ban could not start.",
				"Run \"sudo systemctl status fail2ban\" and \"sudo journalctl -u fail2ban -n 50\", "+retry)
		}
		return nil
	default:
		return fail("Could not query systemd about the state of fail2ban.",
			"Check that systemd works (systemctl status), "+retry)
	}
}

// logJournal writes the last 20 lines of the fail2ban log to the install log,
// to diagnose an exceeded timeout. The Runner only
// logs the error output of a failing command: so we redirect
// the output there and end in error. None of this goes into Error.
//
// Not verified here: starting the jail with backend = systemd on
// fail2ban 1.0.2 (Debian 12, Ubuntu 24.04), where it may exceed 15 s; the
// verification on the virtual machine of task 16 covers it.
func logJournal(r system.Runner) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, _ = r.Run(ctx, system.Cmd{Name: "sh", Args: []string{"-c", "journalctl -u fail2ban -n 20 --no-pager >&2; exit 1"}})
}

// waitJail waits for a jail to answer; cause is what to say when it does not.
func waitJail(ctx context.Context, r system.Runner, name, cause string) error {
	deadline := time.NewTimer(pollTimeout)
	defer deadline.Stop()
	tick := time.NewTimer(0)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			logJournal(r)
			return fail(cause,
				"Run \"sudo fail2ban-client status "+name+"\" and \"sudo journalctl -u fail2ban -n 50\", "+retry)
		case <-tick.C:
			if _, err := r.Run(ctx, system.Cmd{Name: "fail2ban-client", Args: []string{"status", name}}); err == nil {
				return nil
			}
			tick.Reset(pollInterval)
		}
	}
}

// Remove removes the filters and the jails, then reloads fail2ban if it runs
// so that it forgets them. The fail2ban package stays installed. What is already
// missing is not an error; with no file to remove, nothing is reloaded.
func Remove(ctx context.Context, r system.Runner, f system.Files) error {
	removed := false
	for _, p := range []string{JailPath, FilterPath, CacheFilterPath} {
		if _, err := f.Lstat(p); err == nil {
			removed = true
		}
		if err := f.Remove(p); err != nil {
			return fmt.Errorf("removing %s: %w", p, err)
		}
	}
	if !removed {
		return nil
	}
	if _, err := r.Run(ctx, system.Cmd{Name: "systemctl", Args: []string{"is-active", "fail2ban"}}); err != nil {
		var ee *system.ExitError
		if errors.As(err, &ee) {
			return nil // stopped: it will reread its files at the next start
		}
		return fmt.Errorf("fail2ban state: %w", err)
	}
	if _, err := r.Run(ctx, system.Cmd{Name: "fail2ban-client", Args: []string{"reload"}}); err != nil {
		return fmt.Errorf("reloading fail2ban: %w", err)
	}
	return nil
}
