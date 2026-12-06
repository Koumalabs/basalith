package hostcheck

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/basalith/basalith/internal/system"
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

	if d, f, err := h.postgresUIDHeld(ctx); err != nil {
		return timeoutFail(id, title, err)
	} else if d != "" {
		add(d, f)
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

// postgresUID is the uid of postgres in the postgres:18.7 image (see
// units.PostgresUID); postgresAccount is the account that Basalith reserves for it.
const (
	postgresUID     = "999"
	postgresAccount = "basalith-postgres"
)

// postgresUIDHeld returns a conflict (detail, fix) if an account other than
// basalith-postgres has uid 999: the Postgres container writes the database files
// under this uid, that account would own them. Only a timeout is
// an error.
func (h Host) postgresUIDHeld(ctx context.Context) (detail, fix string, err *timeoutError) {
	res, rerr := run(ctx, h.Runner, "getent", "passwd", postgresUID)
	if te, isTimeout := asTimeout(rerr); isTimeout {
		return "", "", te
	}
	var ee *system.ExitError
	if errors.As(rerr, &ee) && ee.Code == 2 {
		return "", "", nil // no account: the uid is free
	}
	if rerr != nil {
		return "could not check who has ID " + postgresUID + " (getent passwd " + postgresUID + ")",
			"Run \"getent passwd " + postgresUID + "\" to see the error, then press Enter.", nil
	}
	owner, _, _ := strings.Cut(strings.TrimSpace(string(res.Stdout)), ":")
	if owner == "" || owner == postgresAccount {
		return "", "", nil
	}
	fix = "Use a clean server, or delete this account if it is not needed, then press Enter."
	if safeName.MatchString(owner) {
		fix = fmt.Sprintf("Use a clean server, or delete this account if it is not needed (sudo userdel %s), then press Enter.", owner)
	}
	return fmt.Sprintf("the system account %s has ID %s, the one Postgres uses in its container: it would have access to the database files", display(owner), postgresUID), fix, nil
}
