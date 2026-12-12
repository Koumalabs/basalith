package units

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/basalith/basalith/internal/system"
)

const (
	minDockerMajor = 24
	// dockerKeyFPR is the fingerprint published in the Docker installation documentation.
	dockerKeyFPR = "9DC858229FC7DD38854AE2D88D81803C0EBFCD88"
	keyPath      = "/etc/apt/keyrings/docker.asc"
	sourcesDir   = "/etc/apt/sources.list.d"
	sourcesPath  = sourcesDir + "/docker.sources"
	manualFix    = "Install Docker by hand (https://docs.docker.com/engine/install/), then run sudo basalith install again."
)

// DockerSourcePath and DockerKeyPath are the apt source and key Basalith
// writes for Docker when the server has none.
const (
	DockerSourcePath = sourcesPath
	DockerKeyPath    = keyPath
)

var (
	codenameRE = regexp.MustCompile(`^[a-z]+$`)
	archRE     = regexp.MustCompile(`^[a-z0-9]+$`)
	aptEnv     = []string{"DEBIAN_FRONTEND=noninteractive"}
)

// DockerReport says what EnsureDocker did. Status is the detail shown for
// the step. Packages are the Docker packages Basalith installed (none when
// Docker was already there); WroteSource and WroteKey say whether the apt
// source and the key Basalith wrote are still in place. Uninstall reads them
// (through the install state) to name only what Basalith put there. Notes
// are lines for the install log. On an error, the report still says what
// Basalith installed or left, so that it is recorded.
type DockerReport struct {
	Status   string
	Packages []string
	// PackagesUnknown: dpkg could not tell what was there before the
	// install; Packages is then empty and claims nothing.
	PackagesUnknown bool
	WroteSource     bool
	WroteKey        bool
	Notes           []string
}

// EnsureDocker is step 1. Docker 24 or later already present: nothing is
// changed. Docker missing: installed from Docker's repository (the one the
// server already lists, or one Basalith adds), or from the distribution's
// docker.io package if the repository does not publish this codename yet.
// Docker present but stopped: it is started, never reinstalled. Docker
// present but too old: the step fails, because hostcheck already treats it
// as blocking and the installer does not replace an existing Docker. The
// distribution's docker.io, containerd or runc there while docker does not
// work: the step fails, nothing is installed over them nor removed.
func EnsureDocker(ctx context.Context, r system.Runner, f system.Files, osID, codename string) (DockerReport, error) {
	if osID != "ubuntu" && osID != "debian" {
		return DockerReport{}, &Error{
			Cause: fmt.Sprintf("Docker is not installed automatically on %q: only Ubuntu and Debian are supported.", osID),
			Fix:   manualFix,
		}
	}
	if !codenameRE.MatchString(codename) {
		return DockerReport{}, &Error{
			Cause: fmt.Sprintf("The version name %q of this system is unexpected.", codename),
			Fix:   "Check /etc/os-release (VERSION_CODENAME), then run sudo basalith install again.",
		}
	}

	ver, err := dockerServerVersion(ctx, r)
	if err != nil && ctx.Err() != nil {
		return DockerReport{}, ctx.Err()
	}
	if err != nil && !dockerMissing(err) {
		// The binary is there but the server does not answer ("Cannot connect",
		// "failed to connect to the docker API"...): we start it, we never
		// reinstall.
		err = startDocker(ctx, r)
		if err == nil {
			ver, err = dockerServerVersion(ctx, r)
		}
		if err != nil {
			if ctx.Err() != nil {
				return DockerReport{}, ctx.Err()
			}
			return DockerReport{}, notRunning(ctx, r)
		}
	}
	if err == nil {
		if major(ver) < minDockerMajor {
			return DockerReport{}, &Error{
				Cause: fmt.Sprintf("Docker %s is installed; Basalith needs version %d or later.", ver, minDockerMajor),
				Fix:   "Install Docker 24 or later from Docker's repository (https://docs.docker.com/engine/install/), then run sudo basalith install again.",
			}
		}
		return DockerReport{Status: "Docker " + ver + " already installed"}, nil
	}

	// docker-ce and containerd.io conflict with these packages: installing
	// over them would remove them.
	if distro, err := distroDocker(ctx, r); err != nil {
		return DockerReport{}, err
	} else if slices.Contains(distro, "docker.io") {
		return DockerReport{}, distroNotRunning()
	} else if len(distro) > 0 {
		return DockerReport{}, distroWithoutDocker(distro)
	}
	rep, err := installDocker(ctx, r, f, osID, codename)
	if err != nil {
		return rep, err
	}
	if err := startDocker(ctx, r); err != nil {
		return rep, err
	}
	ver, err = dockerServerVersion(ctx, r)
	if err != nil {
		if ctx.Err() != nil {
			return rep, ctx.Err()
		}
		return rep, dockerStopped()
	}
	if major(ver) < minDockerMajor {
		return rep, &Error{
			Cause: fmt.Sprintf("Docker %s is installed, but Basalith needs Docker %d or later.", ver, minDockerMajor),
			Fix:   manualFix,
		}
	}
	rep.Status = "Docker " + ver + " installed"
	return rep, nil
}

func distroNotRunning() *Error {
	return &Error{
		Cause: "Docker from your distribution is installed but not running.",
		Fix:   "Start it (sudo systemctl start docker) or fix it, then run sudo basalith install again.",
	}
}

// distroWithoutDocker: the distribution's containerd or runc without a
// docker binary. Nothing to start; Docker's packages would replace them.
func distroWithoutDocker(pkgs []string) *Error {
	what, it := "The package "+pkgs[0]+" from your distribution is", "it"
	if len(pkgs) > 1 {
		what = "The packages " + strings.Join(pkgs[:len(pkgs)-1], ", ") + " and " + pkgs[len(pkgs)-1] + " from your distribution are"
		it = "them"
	}
	return &Error{
		Cause: what + " installed, without Docker: Basalith does not install Docker over " + it + ", Docker's packages would replace " + it + ".",
		Fix:   "Install Docker 24 or later yourself, then run sudo basalith install again.",
	}
}

// notRunning is the error of a Docker that is there but does not answer: the
// distribution's one gets its own text.
func notRunning(ctx context.Context, r system.Runner) error {
	distro, err := distroDocker(ctx, r)
	if err != nil {
		return err
	}
	if len(distro) > 0 {
		return distroNotRunning()
	}
	return dockerStopped()
}

// distroPackages are the distribution's Docker packages, which docker-ce and
// containerd.io conflict with.
var distroPackages = []string{"docker.io", "containerd", "runc"}

// distroDocker returns those of distroPackages that are installed (fully or
// halfway), in the order of distroPackages. dpkg-query exits 1 when one of
// them is unknown, and prints the others: its output is read whatever the
// exit code.
func distroDocker(ctx context.Context, r system.Runner) ([]string, error) {
	res, err := r.Run(ctx, system.Cmd{Name: "dpkg-query", Args: append([]string{"-W", "-f=${Package} ${db:Status-Abbrev}\n"}, distroPackages...)})
	if err != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}
	found := map[string]bool{}
	for _, l := range strings.Split(string(res.Stdout), "\n") {
		fields := strings.Fields(l)
		if len(fields) < 2 || len(fields[1]) < 2 {
			continue
		}
		// Second letter: the package state. n: not installed, c: only its
		// configuration files are left.
		if st := fields[1][1]; st != 'n' && st != 'c' {
			found[fields[0]] = true
		}
	}
	var out []string
	for _, p := range distroPackages {
		if found[p] {
			out = append(out, p)
		}
	}
	return out, nil
}

func dockerStopped() *Error {
	return &Error{
		Cause: "Docker is installed but does not answer.",
		Fix:   "Run \"sudo systemctl status docker\" and \"sudo journalctl -u docker -n 50\", then run sudo basalith install again.",
	}
}

// dockerMissing says that the docker binary does not exist: not found at
// launch, or shell code 127.
func dockerMissing(err error) bool {
	var ee *system.ExitError
	return errors.Is(err, exec.ErrNotFound) || (errors.As(err, &ee) && ee.Code == 127)
}

func startDocker(ctx context.Context, r system.Runner) error {
	if _, err := r.Run(ctx, system.Cmd{Name: "systemctl", Args: []string{"enable", "--now", "docker"}}); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return dockerStopped()
	}
	return nil
}

// dockerServerVersion reads the server version; the Runner's error is returned
// as is so that the caller can classify it.
func dockerServerVersion(ctx context.Context, r system.Runner) (string, error) {
	res, err := r.Run(ctx, system.Cmd{Name: "docker", Args: []string{"version", "--format", "{{.Server.Version}}"}})
	if err != nil {
		return "", err
	}
	v := strings.TrimSpace(string(res.Stdout))
	if v == "" {
		return "", errors.New("empty Docker version")
	}
	return v, nil
}

// major returns the major number of a version such as "27.3.1", "1:26.1.3-0ubuntu1"
// (with epoch) or "26.1.5+dfsg1"; 0 if it is unreadable.
func major(v string) int {
	if i := strings.Index(v, ":"); i >= 0 {
		v = v[i+1:]
	}
	end := 0
	for end < len(v) && v[end] >= '0' && v[end] <= '9' {
		end++
	}
	n, _ := strconv.Atoi(v[:end])
	return n
}

func aptCmd(args ...string) system.Cmd {
	return system.Cmd{Name: "apt-get", Env: aptEnv, Args: append([]string{"-o", "DPkg::Lock::Timeout=120"}, args...)}
}

func aptBusy() *Error {
	return &Error{
		Cause: "The package manager is busy: automatic updates are running.",
		Fix:   "Wait a few minutes (sudo systemctl status unattended-upgrades), then run sudo basalith install again.",
	}
}

func aptError(err error) *Error {
	var ae *system.AptError
	if errors.As(err, &ae) && ae.Busy {
		return aptBusy()
	}
	return &Error{
		Cause: "The Docker installation failed.",
		Fix:   "Look at the log (/var/log/basalith/install.log) and run \"sudo apt-get update\" to see the error, then run sudo basalith install again.",
	}
}

// existingSource returns the apt source file that already lists Docker's
// binary repository, or "". Only the files apt reads count: sources.list and
// the .list and .sources files of sources.list.d. Comments, deb-src entries
// and deb822 stanzas with "Enabled: no" do not count.
func existingSource(f system.Files) string {
	files := []string{"/etc/apt/sources.list"}
	if names, err := f.ReadDir(sourcesDir); err == nil {
		for _, n := range names {
			if strings.HasSuffix(n, ".list") || strings.HasSuffix(n, ".sources") {
				files = append(files, sourcesDir+"/"+n)
			}
		}
	}
	for _, p := range files {
		raw, err := f.Read(p)
		if err != nil {
			continue
		}
		if strings.HasSuffix(p, ".sources") {
			if deb822Docker(string(raw)) {
				return p
			}
			continue
		}
		for _, l := range strings.Split(string(raw), "\n") {
			fields := strings.Fields(l)
			if len(fields) > 0 && fields[0] == "deb" && strings.Contains(l, "download.docker.com") {
				return p
			}
		}
	}
	return ""
}

// deb822Docker says whether a .sources file has an enabled "deb" stanza for
// download.docker.com.
func deb822Docker(content string) bool {
	for _, stanza := range strings.Split(strings.ReplaceAll(content, "\r", ""), "\n\n") {
		fields := map[string]string{}
		for _, l := range strings.Split(stanza, "\n") {
			if strings.HasPrefix(strings.TrimSpace(l), "#") {
				continue
			}
			if k, v, ok := strings.Cut(l, ":"); ok && !strings.HasPrefix(l, " ") && !strings.HasPrefix(l, "\t") {
				fields[strings.ToLower(strings.TrimSpace(k))] = strings.TrimSpace(v)
			}
		}
		if !strings.Contains(fields["uris"], "download.docker.com") ||
			!slices.Contains(strings.Fields(fields["types"]), "deb") ||
			strings.EqualFold(fields["enabled"], "no") {
			continue
		}
		return true
	}
	return false
}

// ownSource builds the source Basalith writes.
func ownSource(osID, codename, arch string) string {
	return "Types: deb\nURIs: https://download.docker.com/linux/" + osID + "\nSuites: " + codename +
		"\nComponents: stable\nArchitectures: " + arch + "\nSigned-By: " + keyPath + "\n"
}

// leftoverOwnSource says whether sourcesPath holds exactly what Basalith
// writes, for some architecture: a run stopped before it could finish (or
// remove it) left it, it is Basalith's.
func leftoverOwnSource(f system.Files, osID, codename string) bool {
	raw, err := f.Read(sourcesPath)
	if err != nil {
		return false
	}
	pre, post, _ := strings.Cut(ownSource(osID, codename, "\x00"), "\x00")
	c := string(raw)
	if !strings.HasPrefix(c, pre) || !strings.HasSuffix(c, post) || len(c) < len(pre)+len(post) {
		return false
	}
	return archRE.MatchString(c[len(pre) : len(c)-len(post)])
}

// updateMentionsDocker says whether an error line of "apt-get update" names
// Docker's repository or Basalith's source. apt prints a "Hit:" or "Get:"
// line for every repository, Docker's included: only error lines count.
func updateMentionsDocker(out string) bool {
	for _, l := range aptErrorLines(out) {
		if strings.Contains(l, "download.docker.com") || strings.Contains(l, "docker.sources") {
			return true
		}
	}
	return false
}

// aptErrorLines returns the error lines of an "apt-get update" output (lower
// case): "err:" lines with their indented continuation lines, "e:" lines,
// and the "w: failed to fetch" and "w: gpg error" warnings.
func aptErrorLines(out string) []string {
	var lines []string
	inErr := false
	for _, raw := range strings.Split(out, "\n") {
		l := strings.TrimSpace(raw)
		switch {
		case strings.HasPrefix(l, "err:"):
			inErr = true
		case inErr && l != "" && (strings.HasPrefix(raw, " ") || strings.HasPrefix(raw, "\t")):
			// The detail of the "err:" line above.
		case strings.HasPrefix(l, "e:"), strings.HasPrefix(l, "w: failed to fetch"), strings.HasPrefix(l, "w: gpg error"):
			inErr = false
		default:
			inErr = false
			continue
		}
		lines = append(lines, l)
	}
	return lines
}

// newPackages returns those of pkgs that dpkg lists as absent
// (system.Packages.Absent): only those are Basalith's once installed. known
// is false when dpkg could not tell: nothing is then claimed.
func newPackages(ctx context.Context, r system.Runner, pkgs []string) (fresh []string, known bool, err error) {
	before, err := system.QueryPackages(ctx, r, pkgs)
	if err != nil {
		return nil, false, err
	}
	for _, p := range pkgs {
		if before.Absent(p) {
			fresh = append(fresh, p)
		}
	}
	return fresh, before.Known, nil
}

// installPackages installs Docker's packages and returns those Basalith
// installed (not there before).
func installPackages(ctx context.Context, r system.Runner, pkgs []string) ([]string, bool, error) {
	fresh, known, err := newPackages(ctx, r, pkgs)
	if err != nil {
		return nil, false, err
	}
	if err := system.AptInstall(ctx, r, pkgs...); err != nil {
		return nil, false, aptError(err)
	}
	return fresh, known, nil
}

// installDocker installs Docker from its repository. A source that the server
// already lists is used as it is: a second one with another key would make
// apt fail ("Conflicting values set for option Signed-By"). Otherwise
// Basalith writes its own source, and its key unless the key is already
// there. After the write, "apt-get update" must work as well as before:
// otherwise, and whenever the installation stops, what Basalith wrote is
// removed. The report is returned on an error too: what it still says was
// written could not be removed.
func installDocker(ctx context.Context, r system.Runner, f system.Files, osID, codename string) (out DockerReport, err error) {
	rep := DockerReport{}
	if leftoverOwnSource(f, osID, codename) {
		// Basalith's own, from a stopped run: removed, then written again
		// below like a new one (and recorded).
		if err := f.Remove(sourcesPath); err != nil {
			return rep, &Error{
				Cause: sourcesPath + ", which Basalith wrote, could not be removed: " + err.Error() + ".",
				Fix:   "Remove that file by hand: Basalith wrote it and nothing else uses it. Then run sudo basalith install again.",
			}
		}
		rep.Notes = append(rep.Notes, sourcesPath+" was left by an earlier run of Basalith: written again.")
	}
	if src := existingSource(f); src != "" {
		if _, err := aptUpdate(ctx, r); err != nil {
			if ctx.Err() != nil {
				return rep, ctx.Err()
			}
			if busy(err) {
				return rep, aptBusy()
			}
			if updateMentionsDocker(updateOutput(err)) {
				return rep, &Error{
					Cause: "apt-get update fails, with the Docker source already in " + src + ".",
					Fix:   "Run sudo apt-get update to see the error and fix it, then run sudo basalith install again.",
				}
			}
			rep.Notes = append(rep.Notes, "apt-get update fails, but not on Docker's repository ("+src+"): Basalith goes on.")
		}
		pkgs, known, err := installPackages(ctx, r, dockerPackages)
		if err != nil {
			return rep, err
		}
		rep.Packages, rep.PackagesUnknown = pkgs, !known
		return rep, nil
	}

	if err := system.AptInstall(ctx, r, "ca-certificates", "curl", "gnupg"); err != nil {
		return rep, aptError(err)
	}
	// Whatever stops the installation from here removes what Basalith wrote;
	// a file that cannot be removed stays in the report and is named.
	// rolledBack: the rollback already ran (abandoned source); left: the
	// files it could not remove. It runs once.
	rolledBack, left := false, ""
	defer func() {
		if err == nil {
			return
		}
		if !rolledBack {
			if left = rollback(f, &rep); left != "" {
				rep.Notes = append(rep.Notes, left)
			}
		}
		if left != "" {
			var ue *Error
			if errors.As(err, &ue) {
				err = &Error{Cause: ue.Cause + " " + left, Fix: ue.Fix}
			}
		}
		out = rep
	}()
	_, kerr := f.Lstat(keyPath)
	if kerr != nil && !errors.Is(kerr, fs.ErrNotExist) {
		return rep, &Error{
			Cause: "Could not read " + keyPath + ": " + kerr.Error(),
			Fix:   "Check that file, then run sudo basalith install again.",
		}
	}
	if kerr == nil {
		// Never rewritten nor removed: the user's, or another tool's.
		if !rightKey(ctx, r) {
			if ctx.Err() != nil {
				return rep, ctx.Err()
			}
			return rep, &Error{
				Cause: keyPath + " exists and is not Docker's signing key.",
				Fix:   "Check that file, then run sudo basalith install again.",
			}
		}
	} else {
		fetch := &Error{
			Cause: "Could not fetch the Docker repository key.",
			Fix:   "Check that download.docker.com answers (curl -I https://download.docker.com/linux/" + osID + "/gpg), then run sudo basalith install again.",
		}
		if _, err := r.Run(ctx, system.Cmd{Name: "install", Args: []string{"-m", "0755", "-d", "/etc/apt/keyrings"}}); err != nil {
			return rep, fetch
		}
		rep.WroteKey = true
		for _, c := range []system.Cmd{
			{Name: "curl", Args: []string{"-fsSL", "--max-time", "30", "-o", keyPath, "https://download.docker.com/linux/" + osID + "/gpg"}},
			{Name: "chmod", Args: []string{"a+r", keyPath}},
		} {
			if _, err := r.Run(ctx, c); err != nil {
				return rep, fetch
			}
		}
		if !rightKey(ctx, r) {
			if ctx.Err() != nil {
				return rep, ctx.Err()
			}
			return rep, &Error{
				Cause: "The Docker repository key does not match the published fingerprint",
				Fix:   "Check the fingerprint at https://docs.docker.com/engine/install/; if Docker changed its key, update Basalith.",
			}
		}
	}
	res, aerr := r.Run(ctx, system.Cmd{Name: "dpkg", Args: []string{"--print-architecture"}})
	arch := strings.TrimSpace(string(res.Stdout))
	if aerr != nil || !archRE.MatchString(arch) {
		return rep, &Error{
			Cause: "Could not read the system architecture (dpkg --print-architecture).",
			Fix:   "Run \"dpkg --print-architecture\" to see the error, then run sudo basalith install again.",
		}
	}

	// How apt-get update does before Basalith adds anything: a failure
	// after the write is Basalith's only if apt worked before, or if it
	// names Docker's repository.
	_, berr := aptUpdate(ctx, r)
	if ctx.Err() != nil {
		return rep, ctx.Err()
	}
	if err := f.MkdirAll(sourcesDir, 0o755, "root", "root"); err != nil {
		return rep, &Error{Cause: "Could not prepare " + sourcesDir + ": " + err.Error(), Fix: "Check the disk space (df -h /etc), then run sudo basalith install again."}
	}
	rep.WroteSource = true
	if err := f.Write(sourcesPath, []byte(ownSource(osID, codename, arch)), 0o644, "root", "root"); err != nil {
		return rep, &Error{Cause: "Could not write " + sourcesPath + ": " + err.Error(), Fix: "Check the disk space (df -h /etc), then run sudo basalith install again."}
	}

	// The repository does not always publish a recent codename: that is
	// learned here too, before installing.
	missing, uerr := aptUpdate(ctx, r)
	switch {
	case ctx.Err() != nil:
		return rep, ctx.Err()
	case missing:
		// The source is abandoned: removed at once, with the key fetched for
		// it, and only once (not again on a later error).
		rolledBack = true
		if left = rollback(f, &rep); left != "" {
			rep.Notes = append(rep.Notes, left)
		}
		fresh, known, err := newPackages(ctx, r, []string{"docker.io"})
		if err != nil {
			return rep, err
		}
		if err := installDistroDocker(ctx, r, osID, codename); err != nil {
			return rep, err
		}
		rep.Packages, rep.PackagesUnknown = fresh, !known
		return rep, nil
	case uerr != nil && (berr == nil || updateMentionsDocker(updateOutput(uerr))):
		if busy(uerr) {
			return rep, aptBusy()
		}
		return rep, &Error{
			Cause: "apt-get update failed with the Docker source Basalith added: Basalith removed it, apt is as before.",
			Fix:   "Look at the log (/var/log/basalith/install.log) to see the error, then run sudo basalith install again.",
		}
	case uerr != nil:
		rep.Notes = append(rep.Notes, "apt-get update already failed before Basalith added the Docker source: Basalith goes on, apt is no more broken than before.")
	}
	pkgs, known, err := installPackages(ctx, r, dockerPackages)
	if err != nil {
		return rep, err
	}
	rep.Packages, rep.PackagesUnknown = pkgs, !known
	return rep, nil
}

// dockerPackages are the packages of Docker's repository that Basalith installs.
var dockerPackages = []string{"docker-ce", "docker-ce-cli", "containerd.io", "docker-buildx-plugin"}

// rollback removes the source and the key Basalith wrote (rep says which),
// and marks them removed. A file that cannot be removed stays marked, and the
// returned sentence names it ("" when all are removed).
func rollback(f system.Files, rep *DockerReport) string {
	var left []string
	for _, w := range []struct {
		wrote *bool
		path  string
	}{{&rep.WroteSource, sourcesPath}, {&rep.WroteKey, keyPath}} {
		if !*w.wrote {
			continue
		}
		if err := f.Remove(w.path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			left = append(left, w.path+", which Basalith wrote, could not be removed ("+err.Error()+"): remove it by hand.")
			continue
		}
		*w.wrote = false
	}
	return strings.Join(left, " ")
}

func busy(err error) bool {
	var ee *system.ExitError
	return errors.As(err, &ee) && strings.Contains(strings.ToLower(ee.Stderr), "lock")
}

// updateError is the error of a failed "apt-get update", with its output.
type updateError struct {
	err error
	out string // lower case
}

func (e *updateError) Error() string { return e.err.Error() }
func (e *updateError) Unwrap() error { return e.err }

// updateOutput is the output of a failed "apt-get update" (lower case).
func updateOutput(err error) string {
	var ue *updateError
	if errors.As(err, &ue) {
		return ue.out
	}
	return ""
}

// aptUpdate runs "apt-get update" and says whether download.docker.com has
// no Release file; err is the update's own error, with its output.
func aptUpdate(ctx context.Context, r system.Runner) (missing bool, err error) {
	res, err := r.Run(ctx, aptCmd("update"))
	out := string(res.Stdout) + "\n" + string(res.Stderr)
	var ee *system.ExitError
	if errors.As(err, &ee) {
		out += "\n" + ee.Stderr
	}
	out = strings.ToLower(out)
	// One error line names both: another repository without a Release file
	// is not Docker's.
	for _, l := range aptErrorLines(out) {
		if strings.Contains(l, "download.docker.com") && strings.Contains(l, "does not have a release file") {
			missing = true
		}
	}
	if err != nil {
		return missing, &updateError{err: err, out: out}
	}
	return missing, nil
}

// installDistroDocker installs the distribution's docker.io, once the
// abandoned Docker source is removed.
func installDistroDocker(ctx context.Context, r system.Runner, osID, codename string) error {
	unavailable := &Error{
		Cause: fmt.Sprintf("Docker %d or later is not available for %s %s", minDockerMajor, osID, codename),
		Fix:   manualFix,
	}
	_, _ = r.Run(ctx, aptCmd("update"))
	res, err := r.Run(ctx, system.Cmd{Name: "apt-cache", Args: []string{"policy", "docker.io"}})
	if err != nil || major(candidate(string(res.Stdout))) < minDockerMajor {
		return unavailable
	}
	if err := system.AptInstall(ctx, r, "docker.io"); err != nil {
		return aptError(err)
	}
	return nil
}

// candidate reads the "Candidate:" line of "apt-cache policy".
func candidate(policy string) string {
	for _, l := range strings.Split(policy, "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(l), "Candidate:"); ok {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// rightKey says whether keyPath holds Docker's signing key, alone: apt
// trusts all the keys in the file (Signed-By), so a key added after the
// right one would otherwise be accepted. A gpg error counts as a wrong key.
func rightKey(ctx context.Context, r system.Runner) bool {
	res, err := r.Run(ctx, system.Cmd{Name: "gpg", Args: []string{"--batch", "--no-tty", "--show-keys", "--with-colons", keyPath}})
	if err != nil {
		return false
	}
	fpr, pubs, prev := "", 0, ""
	for _, l := range strings.Split(string(res.Stdout), "\n") {
		l = strings.TrimSpace(l)
		if strings.HasPrefix(l, "pub:") {
			pubs++
		}
		if strings.HasPrefix(l, "fpr:") && strings.HasPrefix(prev, "pub:") && fpr == "" {
			if fields := strings.Split(l, ":"); len(fields) >= 10 {
				fpr = fields[9]
			}
		}
		prev = l
	}
	return pubs == 1 && strings.EqualFold(fpr, dockerKeyFPR)
}
