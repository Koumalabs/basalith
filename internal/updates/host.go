package updates

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/basalith/basalith/internal/system"
)

const (
	rebootPath     = "/var/run/reboot-required"
	rebootPkgsPath = "/var/run/reboot-required.pkgs"
	aptCheckPath   = "/usr/lib/update-notifier/apt-check"
	aptConfDir     = "/etc/apt/apt.conf.d"

	// pendingWarning: security fixes waiting for longer than this
	// mean unattended-upgrades is not doing its job.
	pendingWarning = 48 * time.Hour

	maxLocalFile    = 64 << 10
	maxRebootPkgs   = 50
	aptCheckTimeout = 5 * time.Minute
)

var (
	// Debian package name (Policy § 5.6.1), optional architecture.
	pkgNameRe  = regexp.MustCompile(`^[a-z0-9][a-z0-9+.-]{0,99}(:[a-z0-9-]{1,20})?$`)
	aptCheckRe = regexp.MustCompile(`^(\d{1,6});(\d{1,6})$`)
	// File names that apt reads in apt.conf.d (apt.conf(5)).
	aptConfNameRe    = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)
	aptConfigShellRe = regexp.MustCompile(`^UU='([0-9A-Za-z]{0,10})'$`)
	unattendedRe     = regexp.MustCompile(`(?i)^\s*APT::Periodic::Unattended-Upgrade\s+"([^"]*)"\s*;`)
)

// checkReboot reads /var/run/reboot-required. Since is the file's date, or
// the previous state's if it is older (the request lasts).
func checkReboot(f Reader, prev RebootCheck) RebootCheck {
	fi, err := f.Lstat(rebootPath)
	if errors.Is(err, fs.ErrNotExist) {
		return RebootCheck{}
	}
	if err != nil {
		return prev // unreadable: we conclude nothing new
	}
	r := RebootCheck{Required: true, Since: fi.ModTime().UTC()}
	if prev.Required && !prev.Since.IsZero() && prev.Since.Before(r.Since) {
		r.Since = prev.Since
	}
	if data, err := readCapped(f, rebootPkgsPath, maxLocalFile); err == nil {
		r.Packages = parsePackages(data)
	}
	return r
}

// parsePackages keeps the valid package names, without duplicates, in order.
func parsePackages(data []byte) []string {
	var out []string
	seen := map[string]bool{}
	for _, l := range strings.Split(string(data), "\n") {
		l = strings.TrimSpace(l)
		if !pkgNameRe.MatchString(l) || seen[l] {
			continue
		}
		seen[l] = true
		out = append(out, l)
		if len(out) == maxRebootPkgs {
			break
		}
	}
	return out
}

func checkUbuntu(ctx context.Context, f system.Files, r system.Runner, prev UbuntuCheck, now time.Time) UbuntuCheck {
	u := UbuntuCheck{Unattended: unattendedEnabled(ctx, f, r)}
	n, err := securityPending(ctx, f, r)
	if err != nil {
		u.SecurityPending, u.PendingSince = prev.SecurityPending, prev.PendingSince
		u.Status = StatusError
		if !u.Unattended {
			u.Status = StatusAttention
		}
		return u
	}
	u.SecurityPending = n
	if n > 0 {
		u.PendingSince = now
		if prev.SecurityPending > 0 && !prev.PendingSince.IsZero() {
			u.PendingSince = prev.PendingSince
		}
	}
	u.Status = StatusOK
	if !u.Unattended || (n > 0 && now.Sub(u.PendingSince) > pendingWarning) {
		u.Status = StatusAttention
	}
	return u
}

// unattendedEnabled: the unattended-upgrades service and the
// apt-daily-upgrade.timer are enabled, and APT::Periodic::Unattended-Upgrade
// is not "0" (missing, apt takes it as 0).
func unattendedEnabled(ctx context.Context, f system.Files, r system.Runner) bool {
	for _, unit := range []string{"unattended-upgrades", "apt-daily-upgrade.timer"} {
		res, err := r.Run(ctx, system.Cmd{Name: "systemctl", Args: []string{"is-enabled", unit}})
		if err != nil || strings.TrimSpace(string(res.Stdout)) != "enabled" {
			return false
		}
	}
	value, err := periodicFromAptConfig(ctx, r)
	if errors.Is(err, exec.ErrNotFound) {
		value, err = periodicFromFiles(f)
	}
	return err == nil && value != "0" && value != ""
}

// periodicFromAptConfig asks apt itself for the value, which applies all
// its reading rules: "UU='1'", nothing if the setting is missing.
func periodicFromAptConfig(ctx context.Context, r system.Runner) (string, error) {
	res, err := r.Run(ctx, system.Cmd{
		Name: "apt-config",
		Args: []string{"shell", "UU", "APT::Periodic::Unattended-Upgrade"},
		Env:  []string{"LC_ALL=C"},
	})
	if err != nil {
		return "", err
	}
	out := strings.TrimSpace(string(res.Stdout))
	if out == "" {
		return "0", nil
	}
	m := aptConfigShellRe.FindStringSubmatch(out)
	if m == nil {
		return "", errors.New("apt-config output unreadable")
	}
	return m[1], nil
}

// periodicFromFiles, when apt-config is missing: only the one-line form
// is read, the last one wins, in the order apt reads the files.
func periodicFromFiles(f system.Files) (string, error) {
	names, err := f.ReadDir(aptConfDir)
	if err != nil {
		return "", err
	}
	sort.Strings(names)
	value := "0"
	for _, name := range names {
		if !aptConfNameRe.MatchString(name) {
			continue
		}
		if ext := filepath.Ext(name); ext != "" && ext != ".conf" {
			continue
		}
		data, err := readCapped(f, aptConfDir+"/"+name, maxLocalFile)
		if err != nil {
			continue
		}
		sc := bufio.NewScanner(bytes.NewReader(data))
		for sc.Scan() {
			if m := unattendedRe.FindStringSubmatch(sc.Text()); m != nil {
				value = strings.TrimSpace(m[1])
			}
		}
	}
	return value, nil
}

// securityPending counts the pending security fixes:
// apt-check from update-notifier if it is there ("N;M" output on stderr, M for
// security), otherwise an apt-get simulation limited to the
// "-security" origins. Nothing is installed.
func securityPending(ctx context.Context, f system.Files, r system.Runner) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, aptCheckTimeout)
	defer cancel()
	if fi, err := f.Lstat(aptCheckPath); err == nil && !fi.IsDir() {
		res, err := r.Run(ctx, system.Cmd{Name: aptCheckPath, Env: []string{"LC_ALL=C"}})
		if err != nil {
			return 0, err
		}
		m := aptCheckRe.FindStringSubmatch(strings.TrimSpace(string(res.Stderr)))
		if m == nil {
			return 0, errors.New("apt-check output unreadable")
		}
		return strconv.Atoi(m[2])
	}
	res, err := r.Run(ctx, system.Cmd{
		Name: "apt-get",
		Args: []string{"-s", "-o", "Debug::NoLocking=1", "upgrade"},
		Env:  []string{"LC_ALL=C", "DEBIAN_FRONTEND=noninteractive"},
	})
	if err != nil {
		return 0, err
	}
	n := 0
	for _, l := range strings.Split(string(res.Stdout), "\n") {
		if strings.HasPrefix(l, "Inst ") && strings.Contains(l, "-security") {
			n++
		}
	}
	return n, nil
}

var (
	// Package name without architecture, and Debian version (epoch:upstream-revision).
	debNameRe    = regexp.MustCompile(`^[a-z0-9][a-z0-9+.-]{0,99}$`)
	debVersionRe = regexp.MustCompile(`^[0-9][A-Za-z0-9.+~:-]{0,99}$`)
)

const (
	maxDpkgOutput = 64 << 10
	dpkgTimeout   = time.Minute
)

// packageVersions reads the installed version of each package (dpkg-query).
// Returns name without architecture → version (several architectures: sorted
// versions joined by ","). Any unexpected output (package missing or
// extra, invalid line or version, output too big) is an error.
func packageVersions(ctx context.Context, r system.Runner, pkgs []string) (map[string]string, error) {
	if len(pkgs) == 0 {
		return nil, nil
	}
	want := map[string]bool{}
	for _, p := range pkgs {
		name, _, _ := strings.Cut(p, ":")
		want[name] = true
	}
	ctx, cancel := context.WithTimeout(ctx, dpkgTimeout)
	defer cancel()
	res, err := r.Run(ctx, system.Cmd{Name: "dpkg-query",
		Args: append([]string{"-W", "-f=${Package} ${Version}\n"}, pkgs...), Env: []string{"LC_ALL=C"}})
	if err != nil {
		return nil, fmt.Errorf("dpkg-query: %w", err)
	}
	if len(res.Stdout) > maxDpkgOutput {
		return nil, errors.New("dpkg-query output too big")
	}
	found := map[string][]string{}
	for _, l := range strings.Split(string(res.Stdout), "\n") {
		if l == "" {
			continue
		}
		f := strings.Split(l, " ")
		if len(f) != 2 || !want[f[0]] || !debVersionRe.MatchString(f[1]) {
			return nil, errors.New("unexpected dpkg-query output")
		}
		if !slices.Contains(found[f[0]], f[1]) {
			found[f[0]] = append(found[f[0]], f[1])
		}
	}
	out := map[string]string{}
	for name := range want {
		vs := found[name]
		if len(vs) == 0 || len(vs) > 8 {
			return nil, fmt.Errorf("version of %s not found", name)
		}
		slices.Sort(vs)
		out[name] = strings.Join(vs, ",")
	}
	return out, nil
}
