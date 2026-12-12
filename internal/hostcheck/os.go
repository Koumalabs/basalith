package hostcheck

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/basalith/basalith/internal/system"
)

const (
	minCores = 1
	// A "1 GB" machine reports a bit less: 10% tolerance.
	minRAM  = gib * 9 / 10
	warnRAM = gib * 18 / 10
	minDisk = gib * 9
)

// supportedOS: os-release identifier → supported versions.
var supportedOS = map[string][]string{
	"ubuntu": {"24.04", "26.04"},
	"debian": {"12", "13"},
}

const supportedList = "Ubuntu 24.04, 26.04, Debian 12, 13"

func parseOSRelease(b []byte) map[string]string {
	m := map[string]string{}
	for _, l := range strings.Split(string(b), "\n") {
		k, v, found := strings.Cut(strings.TrimSpace(l), "=")
		if !found || strings.HasPrefix(k, "#") {
			continue
		}
		m[k] = strings.Trim(strings.TrimSpace(v), `"'`)
	}
	return m
}

// System checks the system, architecture, cores, RAM and disk.
func (h Host) System(ctx context.Context) Result {
	const id, title = "system", "System"
	raw, err := h.Files.Read("/etc/os-release")
	if err != nil {
		return fail(id, title, "could not read /etc/os-release: "+err.Error(),
			"Basalith installs on Ubuntu 24.04, 26.04 or Debian 12, 13.")
	}
	rel := parseOSRelease(raw)
	osID, version := strings.ToLower(rel["ID"]), rel["VERSION_ID"]
	name := rel["NAME"]
	switch osID {
	case "ubuntu":
		name = "Ubuntu"
	case "debian":
		name = "Debian"
	}
	if name == "" {
		name = "This system"
	}
	label := strings.TrimSpace(name + " " + version)

	supported := false
	for _, v := range supportedOS[osID] {
		if v == version {
			supported = true
		}
	}
	if !supported {
		return fail(id, title, fmt.Sprintf("%s is not supported (%s)", label, supportedList),
			"Reinstall the server with Ubuntu 24.04 or 26.04, or Debian 12 or 13.")
	}

	cores, ram, free, arch, err := h.resources()
	if err != nil {
		return fail(id, title, "could not read the server resources: "+err.Error(), "")
	}
	if arch != "amd64" && arch != "arm64" {
		return fail(id, title, fmt.Sprintf("architecture %s is not supported (amd64, arm64)", arch),
			"Use an amd64 or arm64 server.")
	}

	var problems []string
	if cores < minCores {
		problems = append(problems, "at least 1 core")
	}
	if ram < minRAM {
		problems = append(problems, fmt.Sprintf("at least 1 GB of RAM (%s GB detected)", formatGoFloor(ram)))
	}
	if free < minDisk {
		problems = append(problems, fmt.Sprintf("at least 10 GB free (%s GB detected)", formatGoFloor(free)))
	}
	if len(problems) > 0 {
		return fail(id, title, "server too small: it needs "+strings.Join(problems, ", "),
			"Use a server with at least 1 core, 1 GB of RAM and 10 GB of free disk.")
	}

	coreWord := "cores"
	if cores == 1 {
		coreWord = "core"
	}
	detail := fmt.Sprintf("%s · %d %s · %s GB RAM · %s GB free", label, cores, coreWord, formatGo(ram), formatGo(free))
	if ram < warnRAM {
		detail += " · warning: less than 2 GB of RAM, performance will be limited"
	}
	return ok(id, title, detail)
}

var dockerVersionRe = regexp.MustCompile(`Docker version ([0-9][^\s,]*)`)

// dockerState says whether the Docker binary is present (without reaching the daemon) and
// its version. Only a launch failure or exit code 127 mean "absent".
func dockerState(ctx context.Context, r system.Runner) (version string, present bool, err error) {
	res, err := run(ctx, r, "docker", "--version")
	if te, isTimeout := asTimeout(err); isTimeout {
		return "", false, te
	}
	if err != nil {
		var ee *system.ExitError
		if !errors.As(err, &ee) || ee.Code == 127 {
			return "", false, nil
		}
	}
	if m := dockerVersionRe.FindStringSubmatch(string(res.Stdout)); m != nil {
		version = m[1]
	}
	return version, true, nil
}

// Docker checks the presence and version of Docker. Absent is not a
// failure: the installer will put it in place. A version before 24 is blocking.
func (h Host) Docker(ctx context.Context) Result {
	const id, title = "docker", "Docker"
	version, present, err := dockerState(ctx, h.Runner)
	if te, isTimeout := asTimeout(err); isTimeout {
		return timeoutFail(id, title, te)
	}
	if !present {
		return ok(id, title, "Docker is not installed: I will install it")
	}
	if version == "" {
		return fail(id, title, "the Docker version is unreadable (docker --version)",
			"Check the Docker installation, then press Enter.")
	}
	major, perr := strconv.Atoi(strings.SplitN(version, ".", 2)[0])
	if perr == nil && major < 24 {
		// Never "apt-get remove": that Docker is not Basalith's, other
		// containers may depend on it.
		return fail(id, title, fmt.Sprintf("Docker %s is installed; Basalith needs version 24 or later", version),
			"Install Docker 24 or later from Docker's repository (https://docs.docker.com/engine/install/), then run sudo basalith install again.")
	}
	return ok(id, title, fmt.Sprintf("Docker %s is installed", version))
}
