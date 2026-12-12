package hostcheck

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// Postgres server package: postgresql or postgresql-16. The client
// and common packages are not conflicts.
var pgServerPkg = regexp.MustCompile(`^postgresql(-[0-9]+)?$`)

// What Basalith puts on a port (PortUse.What).
const (
	WhatPostgres    = "Postgres"
	WhatPooler      = "the pooler"
	WhatConsole     = "the console"
	WhatLetsEncrypt = "Let's Encrypt (certificate module)"
	WhatCache       = "the cache (cache module)"
)

// portOption is the install option that changes the port of each component.
var portOption = map[string]string{
	WhatPostgres: "--postgres-port",
	WhatPooler:   "--pooler-port",
	WhatConsole:  "--console-port",
}

// PortUse is a port that Basalith wants: What says what for, Owner is the
// Basalith process that listens on it once installed (postgres, pgbouncer,
// basalith), empty if none.
type PortUse struct {
	Port        int
	What, Owner string
}

// TakenPort is Basalith's Postgres port held by another program: Program is
// displayable ("a program" when unknown), Free the next free port to suggest.
// Configured: nothing listens on it yet, but the Postgres installed with apt
// is configured on it and starts at boot (it would race Basalith's after a
// restart).
type TakenPort struct {
	Port       int
	Program    string
	Free       int
	Configured bool
}

// aptPostgres is the Program of a TakenPort that is Configured.
const aptPostgres = "the Postgres installed with apt"

// PostgresPortCause is the cause of a refusal on a taken Postgres port.
func PostgresPortCause(t TakenPort) string {
	if t.Configured {
		return fmt.Sprintf("The Postgres installed with apt is configured on port %d and starts at boot.", t.Port)
	}
	return fmt.Sprintf("Port %d is used by %s.", t.Port, t.Program)
}

// PostgresPortFix is the action of a refusal on a taken Postgres port.
func PostgresPortFix(free int) string {
	if free == 0 {
		return "Choose another port: sudo basalith install --postgres-port <port>"
	}
	return fmt.Sprintf("Choose another port: sudo basalith install --postgres-port %d", free)
}

// PostgresPortQuestion is the question asked when the Postgres port is
// taken; an empty answer takes the suggested port.
func PostgresPortQuestion(t TakenPort) string {
	if t.Free == 0 {
		return PostgresPortCause(t) + " Postgres port for Basalith:"
	}
	return fmt.Sprintf("%s Postgres port for Basalith [%d]:", PostgresPortCause(t), t.Free)
}

// AptPostgresLine is the information line when a Postgres installed with apt
// is found: Basalith lives next to it.
func AptPostgresLine(apt, basalith int) string {
	return fmt.Sprintf("A Postgres installed with apt is on port %d: Basalith uses port %d.", apt, basalith)
}

// aptSamePortLine: the apt Postgres, stopped, is set to the port Basalith
// takes; it would no longer start.
func aptSamePortLine(port, free int) string {
	return fmt.Sprintf("A Postgres installed with apt is set to port %d, the port Basalith uses: it cannot start while Basalith runs. To keep both, choose another port: %s",
		port, strings.TrimPrefix(PostgresPortFix(free), "Choose another port: "))
}

// collidesWithLoopback says whether a socket on this address prevents
// Basalith's Postgres from binding 127.0.0.1: the same address, or all of
// them ("*" is an IPv6 socket that also takes IPv4).
func collidesWithLoopback(addr string) bool {
	switch addr {
	case "127.0.0.1", "0.0.0.0", "*":
		return true
	}
	return false
}

// Conflicts checks that nothing else listens on the wanted ports. On resume
// (resumed), a port held by its Owner is not a conflict. The Postgres port
// counts only when taken on 127.0.0.1 or on all addresses, where Basalith's
// Postgres listens. A Postgres installed with apt is not a conflict: Basalith
// lives next to it, and the detail says on which ports. The other services of
// the machine (Nginx on 443, Docker containers) are not looked at either.
func (h Host) Conflicts(ctx context.Context, ports []PortUse, resumed bool) Result {
	const id, title = "conflicts", "Ports and Postgres"
	var details, fixes []string
	add := func(d, f string) {
		details = append(details, d)
		fixes = append(fixes, f)
	}

	wanted := map[int]PortUse{}
	pgPort := 0
	for _, p := range ports {
		if _, dup := wanted[p.Port]; !dup {
			wanted[p.Port] = p
		}
		if p.What == WhatPostgres && pgPort == 0 {
			pgPort = p.Port
		}
	}
	socks, err := listeningSockets(ctx, h.Runner)
	if te, isTimeout := asTimeout(err); isTimeout {
		return timeoutFail(id, title, te)
	}
	if err != nil {
		return fail(id, title, "could not list the listening ports (ss): "+display(err.Error()),
			"Install iproute2 (sudo apt-get install iproute2), then press Enter.")
	}
	aptPorts, err := h.aptPostgresPorts(ctx)
	if te, isTimeout := asTimeout(err); isTimeout {
		return timeoutFail(id, title, te)
	}
	// A port is Basalith's if all its sockets are held only by
	// its Owner; a single other one is enough for a conflict.
	foreign := map[int]*socket{}
	busy := map[int]bool{}
	for i := range socks {
		s := &socks[i]
		busy[s.port] = true
		use, ok := wanted[s.port]
		if !ok || foreign[s.port] != nil {
			continue
		}
		if use.What == WhatPostgres && !collidesWithLoopback(s.addr) {
			continue
		}
		if resumed && use.Owner != "" && ownedBy(s.procs, use.Owner) &&
			(use.What != WhatPostgres || h.inContainers(s.procs)) {
			continue
		}
		foreign[s.port] = s
	}
	// free is the first port after from that nothing listens on and that
	// Basalith or the apt Postgres do not want.
	free := func(from int) int {
		for p := from + 1; p <= 65535; p++ {
			if _, taken := wanted[p]; !busy[p] && !taken && !slices.Contains(aptPorts, p) {
				return p
			}
		}
		return 0
	}
	var taken *TakenPort
	found := false // "Find the program" said once
	for _, p := range ports {
		s := foreign[p.Port]
		if s == nil {
			continue
		}
		delete(foreign, p.Port) // a single message per port
		use := wanted[p.Port]
		who := "a program"
		if len(s.procs) > 0 {
			who = display(s.procs[0].name)
		}
		if use.What == WhatPostgres {
			taken = &TakenPort{Port: s.port, Program: who, Free: free(s.port)}
			add(PostgresPortCause(*taken), PostgresPortFix(taken.Free))
			continue
		}
		// Never "stop it": the program is not Basalith's (a site on 80,
		// another service); Basalith moves out of its way.
		fix := "Let's Encrypt needs port 80 for the certificate: to keep your program on it, install without a domain (leave out --domain), " +
			"or without the certificate module (--without certificate) with your own certificate (--cert, --key)."
		if opt, ok := portOption[use.What]; ok {
			fix = fmt.Sprintf("To keep it, choose another port for %s (%s).", use.What, opt)
		}
		if use.What == WhatCache {
			fix = "To keep it, choose another port for the cache (BASALITH_CACHE_PORT in /etc/basalith/basalith.conf)."
		}
		if !found {
			fix = "Find the program with sudo ss -ltnup. " + fix
			found = true
		}
		add(fmt.Sprintf("%s is listening on %d, wanted by %s", who, s.port, use.What), fix)
	}

	// The apt Postgres, stopped, set to Basalith's port and enabled: it
	// starts at boot and races Basalith's for the port. Taken, as when it
	// runs. On a resume Basalith already lives there: the line below says it.
	if taken == nil && !resumed && pgPort != 0 && slices.Contains(aptPorts, pgPort) {
		enabled, err := h.aptPostgresEnabled(ctx)
		if te, isTimeout := asTimeout(err); isTimeout {
			return timeoutFail(id, title, te)
		}
		if enabled {
			taken = &TakenPort{Port: pgPort, Program: aptPostgres, Free: free(pgPort), Configured: true}
			details = append([]string{PostgresPortCause(*taken)}, details...)
			fixes = append([]string{PostgresPortFix(taken.Free)}, fixes...)
		}
	}

	if len(details) > 0 {
		r := fail(id, title, strings.Join(details, "; "), strings.Join(fixes, " "))
		r.PostgresPortTaken = taken
		return r
	}
	sorted := make([]int, 0, len(wanted))
	for p := range wanted {
		sorted = append(sorted, p)
	}
	sort.Ints(sorted)
	strs := make([]string, len(sorted))
	for i, p := range sorted {
		strs[i] = strconv.Itoa(p)
	}
	if len(aptPorts) > 0 {
		var info []string
		for _, p := range aptPorts {
			if p == pgPort {
				info = append(info, aptSamePortLine(p, free(p)))
				continue
			}
			info = append(info, AptPostgresLine(p, pgPort))
		}
		if resumed {
			return ok(id, title, strings.Join(info, " ")+" Ports "+strings.Join(strs, ", ")+" free or already Basalith's")
		}
		return ok(id, title, strings.Join(info, " ")+" No other service on "+strings.Join(strs, ", "))
	}
	if resumed {
		return ok(id, title, "no other Postgres; "+strings.Join(strs, ", ")+" free or already Basalith's")
	}
	return ok(id, title, "no Postgres, no service on "+strings.Join(strs, ", "))
}

// inContainers says whether every process runs in a Docker container
// (/proc/<pid>/cgroup): Basalith's Postgres does, an apt Postgres, with the
// same process name, runs in its systemd unit. Unreadable: no.
func (h Host) inContainers(procs []proc) bool {
	if len(procs) == 0 {
		return false
	}
	for _, p := range procs {
		b, err := h.Files.Read("/proc/" + strconv.Itoa(p.pid) + "/cgroup")
		if err != nil || !dockerCgroup.Match(b) {
			return false
		}
	}
	return true
}

// dockerCgroup matches the cgroup of a Docker container: "docker-<id>.scope"
// (systemd driver) or "/docker/<id>" (cgroupfs driver).
var dockerCgroup = regexp.MustCompile(`(?m)(/docker-[0-9a-f]+\.scope|/docker/[0-9a-f]+)\s*$`)

// ownedBy says whether the socket is held only by the process named owner. Without a
// known process (doubtful line), it belongs to nobody.
func ownedBy(procs []proc, owner string) bool {
	if len(procs) == 0 {
		return false
	}
	for _, p := range procs {
		if p.name != owner {
			return false
		}
	}
	return true
}

// aptPostgresPorts returns, sorted, the ports of the Postgres installed with
// apt, read from its clusters' configuration (5432 when none says
// otherwise); nil without one. Only a command timeout is an error.
func (h Host) aptPostgresPorts(ctx context.Context) ([]int, error) {
	pg, err := h.existingPostgres(ctx)
	if err != nil || pg == "" {
		return nil, err
	}
	var ports []int
	confs, _ := filepath.Glob(filepath.Join(h.Files.Root, "/etc/postgresql/*/*/postgresql.conf"))
	for _, c := range confs {
		b, err := os.ReadFile(c)
		if err != nil {
			continue
		}
		p := clusterPort(string(b))
		if !slices.Contains(ports, p) {
			ports = append(ports, p)
		}
	}
	if len(ports) == 0 {
		ports = []int{5432}
	}
	sort.Ints(ports)
	return ports, nil
}

// aptPostgresEnabled says whether the postgresql unit starts at boot
// (systemctl is-enabled says "enabled"). Only a command timeout is an error.
func (h Host) aptPostgresEnabled(ctx context.Context) (bool, error) {
	res, err := run(ctx, h.Runner, "systemctl", "is-enabled", "postgresql")
	if _, isTimeout := asTimeout(err); isTimeout {
		return false, err
	}
	return strings.TrimSpace(string(res.Stdout)) == "enabled", nil
}

// clusterPortLine is a "port = N" line of postgresql.conf.
var clusterPortLine = regexp.MustCompile(`^\s*port\s*=?\s*'?([0-9]+)'?\s*(#.*)?$`)

// clusterPort reads the port of postgresql.conf: the last setting wins,
// 5432 without one.
func clusterPort(conf string) int {
	port := 5432
	for _, l := range strings.Split(conf, "\n") {
		if m := clusterPortLine.FindStringSubmatch(l); m != nil {
			if n, err := strconv.Atoi(m[1]); err == nil && n > 0 && n <= 65535 {
				port = n
			}
		}
	}
	return port
}

// existingPostgres returns what proves an installed Postgres, or "". Only
// a command timeout is an error.
func (h Host) existingPostgres(ctx context.Context) (string, error) {
	res, err := run(ctx, h.Runner, "dpkg-query", "-W", "-f=${db:Status-Abbrev} ${Package}\\n", "postgresql*")
	if _, isTimeout := asTimeout(err); isTimeout {
		return "", err
	}
	if err == nil {
		for _, l := range strings.Split(string(res.Stdout), "\n") {
			f := strings.Fields(l)
			if len(f) == 2 && (f[0] == "ii" || f[0] == "hi") && pgServerPkg.MatchString(f[1]) {
				return "package " + f[1], nil
			}
		}
	}
	res, err = run(ctx, h.Runner, "systemctl", "is-active", "postgresql")
	if _, isTimeout := asTimeout(err); isTimeout {
		return "", err
	}
	if err == nil && strings.TrimSpace(string(res.Stdout)) == "active" {
		return "postgresql service active", nil
	}
	dir := filepath.Join(h.Files.Root, "/var/lib/postgresql")
	if entries, err := os.ReadDir(dir); err == nil && len(entries) > 0 {
		return "folder /var/lib/postgresql not empty", nil
	}
	return "", nil
}
