package units

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strconv"
	"strings"

	"github.com/basalith/basalith/internal/system"
)

const (
	minDockerMajor = 24
	// dockerKeyFPR is the fingerprint published in the Docker installation documentation.
	dockerKeyFPR = "9DC858229FC7DD38854AE2D88D81803C0EBFCD88"
	keyPath      = "/etc/apt/keyrings/docker.asc"
	sourcesPath  = "/etc/apt/sources.list.d/docker.sources"
	manualFix    = "Install Docker by hand (https://docs.docker.com/engine/install/), then run sudo basalith install again."
)

var (
	codenameRE = regexp.MustCompile(`^[a-z]+$`)
	archRE     = regexp.MustCompile(`^[a-z0-9]+$`)
	aptEnv     = []string{"DEBIAN_FRONTEND=noninteractive"}
)

// EnsureDocker is step 1. Docker 24 or later already present: nothing is
// changed. Docker missing: installed from the official repository, or from the
// distribution's docker.io package if the repository does not publish this
// codename yet. Docker present but stopped: it is started, never reinstalled.
// Docker present but too old: the step fails, because hostcheck already treats it
// as blocking and the installer does not replace an existing Docker.
func EnsureDocker(ctx context.Context, r system.Runner, f system.Files, osID, codename string) (string, error) {
	if osID != "ubuntu" && osID != "debian" {
		return "", &Error{
			Cause: fmt.Sprintf("Docker is not installed automatically on %q: only Ubuntu and Debian are supported.", osID),
			Fix:   manualFix,
		}
	}
	if !codenameRE.MatchString(codename) {
		return "", &Error{
			Cause: fmt.Sprintf("The version name %q of this system is unexpected.", codename),
			Fix:   "Check /etc/os-release (VERSION_CODENAME), then run sudo basalith install again.",
		}
	}

	ver, err := dockerServerVersion(ctx, r)
	if err != nil && ctx.Err() != nil {
		return "", ctx.Err()
	}
	if err != nil && !dockerMissing(err) {
		// The binary is there but the server does not answer ("Cannot connect",
		// "failed to connect to the docker API"...): we start it, we never
		// reinstall.
		if err := startDocker(ctx, r); err != nil {
			return "", err
		}
		ver, err = dockerServerVersion(ctx, r)
		if err != nil {
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			return "", dockerStopped()
		}
	}
	if err == nil {
		if major(ver) < minDockerMajor {
			return "", &Error{
				Cause: fmt.Sprintf("Docker %s is installed, but Basalith needs Docker %d or later.", ver, minDockerMajor),
				Fix:   "Remove the old Docker (sudo apt-get remove docker.io docker-doc docker-compose podman-docker containerd runc), then run sudo basalith install again.",
			}
		}
		return "Docker " + ver + " already installed", nil
	}

	if err := installDocker(ctx, r, f, osID, codename); err != nil {
		return "", err
	}
	if err := startDocker(ctx, r); err != nil {
		return "", err
	}
	ver, err = dockerServerVersion(ctx, r)
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", dockerStopped()
	}
	if major(ver) < minDockerMajor {
		return "", &Error{
			Cause: fmt.Sprintf("Docker %s is installed, but Basalith needs Docker %d or later.", ver, minDockerMajor),
			Fix:   manualFix,
		}
	}
	return "Docker " + ver + " installed", nil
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

func aptError(err error) *Error {
	var ae *system.AptError
	if errors.As(err, &ae) && ae.Busy {
		return &Error{
			Cause: "The package manager is busy: automatic updates are running.",
			Fix:   "Wait a few minutes (sudo systemctl status unattended-upgrades), then run sudo basalith install again.",
		}
	}
	return &Error{
		Cause: "The Docker installation failed.",
		Fix:   "Look at the log (/var/log/basalith/install.log) and run \"sudo apt-get update\" to see the error, then run sudo basalith install again.",
	}
}

func installDocker(ctx context.Context, r system.Runner, f system.Files, osID, codename string) error {
	if err := system.AptInstall(ctx, r, "ca-certificates", "curl", "gnupg"); err != nil {
		return aptError(err)
	}
	fetch := &Error{
		Cause: "Could not fetch the Docker repository key.",
		Fix:   "Check that download.docker.com answers (curl -I https://download.docker.com/linux/" + osID + "/gpg), then run sudo basalith install again.",
	}
	for _, c := range []system.Cmd{
		{Name: "install", Args: []string{"-m", "0755", "-d", "/etc/apt/keyrings"}},
		{Name: "curl", Args: []string{"-fsSL", "--max-time", "30", "-o", keyPath, "https://download.docker.com/linux/" + osID + "/gpg"}},
		{Name: "chmod", Args: []string{"a+r", keyPath}},
	} {
		if _, err := r.Run(ctx, c); err != nil {
			return fetch
		}
	}
	if err := checkKey(ctx, r, f); err != nil {
		return err
	}
	res, err := r.Run(ctx, system.Cmd{Name: "dpkg", Args: []string{"--print-architecture"}})
	arch := strings.TrimSpace(string(res.Stdout))
	if err != nil || !archRE.MatchString(arch) {
		return &Error{
			Cause: "Could not read the system architecture (dpkg --print-architecture).",
			Fix:   "Run \"dpkg --print-architecture\" to see the error, then run sudo basalith install again.",
		}
	}
	source := "Types: deb\nURIs: https://download.docker.com/linux/" + osID + "\nSuites: " + codename +
		"\nComponents: stable\nArchitectures: " + arch + "\nSigned-By: " + keyPath + "\n"
	if err := f.MkdirAll("/etc/apt/sources.list.d", 0o755, "root", "root"); err != nil {
		return &Error{Cause: "Could not prepare /etc/apt/sources.list.d: " + err.Error(), Fix: "Check the disk space (df -h /etc), then run sudo basalith install again."}
	}
	if err := f.Write(sourcesPath, []byte(source), 0o644, "root", "root"); err != nil {
		return &Error{Cause: "Could not write " + sourcesPath + ": " + err.Error(), Fix: "Check the disk space (df -h /etc), then run sudo basalith install again."}
	}

	// The repository does not always publish a recent codename: we learn it from
	// "update", before installing.
	if missingRelease(ctx, r) {
		return installDistroDocker(ctx, r, f, osID, codename)
	}
	if err := system.AptInstall(ctx, r, "docker-ce", "docker-ce-cli", "containerd.io", "docker-buildx-plugin"); err != nil {
		return aptError(err)
	}
	return nil
}

// missingRelease runs "apt-get update" and says whether download.docker.com has
// no Release file. Another update failure is not handled here:
// AptInstall retries it.
func missingRelease(ctx context.Context, r system.Runner) bool {
	res, err := r.Run(ctx, aptCmd("update"))
	out := string(res.Stdout) + "\n" + string(res.Stderr)
	var ee *system.ExitError
	if errors.As(err, &ee) {
		out += "\n" + ee.Stderr
	}
	out = strings.ToLower(out)
	return strings.Contains(out, "download.docker.com") && strings.Contains(out, "does not have a release file")
}

func installDistroDocker(ctx context.Context, r system.Runner, f system.Files, osID, codename string) error {
	unavailable := &Error{
		Cause: fmt.Sprintf("Docker %d or later is not available for %s %s", minDockerMajor, osID, codename),
		Fix:   manualFix,
	}
	if err := f.Remove(sourcesPath); err != nil {
		return &Error{Cause: "Could not remove " + sourcesPath + ": " + err.Error(), Fix: "Delete this file (sudo rm " + sourcesPath + "), then run sudo basalith install again."}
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

// checkKey compares the fingerprint of the downloaded key with the one Docker
// publishes. On a mismatch or a gpg error, the key is deleted.
func checkKey(ctx context.Context, r system.Runner, f system.Files) error {
	res, err := r.Run(ctx, system.Cmd{Name: "gpg", Args: []string{"--batch", "--no-tty", "--show-keys", "--with-colons", keyPath}})
	// apt trusts all the keys in the file (Signed-By): it must
	// contain a single primary key, Docker's. A key added
	// after the right one would otherwise be accepted.
	fpr, pubs := "", 0
	if err == nil {
		prev := ""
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
	}
	if err == nil && pubs == 1 && strings.EqualFold(fpr, dockerKeyFPR) {
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	_ = f.Remove(keyPath)
	return &Error{
		Cause: "The Docker repository key does not match the published fingerprint",
		Fix:   "Check the fingerprint at https://docs.docker.com/engine/install/; if Docker changed its key, update Basalith.",
	}
}
