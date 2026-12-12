package hostcheck

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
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

// Conflicts checks that nothing else listens on the wanted ports and that no
// Postgres is installed on the host. On resume (resumed), a port held by
// its Owner is not a conflict. The other services of the machine (Nginx on
// 443, Docker containers) are not looked at: Basalith lives alongside them.
func (h Host) Conflicts(ctx context.Context, ports []PortUse, resumed bool) Result {
	const id, title = "conflicts", "Ports and Postgres"
	var details, fixes []string
	add := func(d, f string) {
		details = append(details, d)
		fixes = append(fixes, f)
	}

	wanted := map[int]PortUse{}
	for _, p := range ports {
		if _, dup := wanted[p.Port]; !dup {
			wanted[p.Port] = p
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
	// A port is Basalith's if all its sockets are held only by
	// its Owner; a single other one is enough for a conflict.
	foreign := map[int]*socket{}
	for i := range socks {
		s := &socks[i]
		use, ok := wanted[s.port]
		if !ok || foreign[s.port] != nil {
			continue
		}
		if resumed && use.Owner != "" && ownedBy(s.procs, use.Owner) {
			continue
		}
		foreign[s.port] = s
	}
	for _, p := range ports {
		s := foreign[p.Port]
		if s == nil {
			continue
		}
		delete(foreign, p.Port) // a single message per port
		use := wanted[p.Port]
		who, stop := "a program", "Stop it"
		if len(s.procs) > 0 {
			name := s.procs[0].name
			who, stop = display(name), "Stop this program"
			if safeName.MatchString(name) {
				stop = fmt.Sprintf("Stop it (sudo systemctl disable --now %s)", name)
			}
		}
		fix := stop + ", or install without the certificate module (--without certificate) with your own certificate (--cert, --key)."
		if opt, ok := portOption[use.What]; ok {
			fix = fmt.Sprintf("%s, or choose another port for %s (%s).", stop, use.What, opt)
		}
		if use.What == WhatCache {
			fix = stop + ", or choose another port for the cache (BASALITH_CACHE_PORT in /etc/basalith/basalith.conf)."
		}
		add(fmt.Sprintf("%s is listening on %d, wanted by %s", who, s.port, use.What), fix)
	}

	pg, err := h.existingPostgres(ctx)
	if te, isTimeout := asTimeout(err); isTimeout {
		return timeoutFail(id, title, te)
	}
	if pg != "" {
		add("Postgres is already installed ("+pg+")",
			"Use a clean server, or remove it after backing up your data (sudo apt-get purge 'postgresql*'), then press Enter.")
	}

	if len(details) > 0 {
		return fail(id, title, strings.Join(details, "; "), strings.Join(fixes, " "))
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
	if resumed {
		return ok(id, title, "no other Postgres; "+strings.Join(strs, ", ")+" free or already Basalith's")
	}
	return ok(id, title, "no Postgres, no service on "+strings.Join(strs, ", "))
}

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
