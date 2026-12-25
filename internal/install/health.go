package install

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/shirou/gopsutil/v4/disk"

	"github.com/basalith/basalith/internal/acme"
	"github.com/basalith/basalith/internal/backup"
	"github.com/basalith/basalith/internal/cachesetup"
	"github.com/basalith/basalith/internal/certfile"
	"github.com/basalith/basalith/internal/certself"
	"github.com/basalith/basalith/internal/config"
	"github.com/basalith/basalith/internal/firewall"
	"github.com/basalith/basalith/internal/guard"
	"github.com/basalith/basalith/internal/hostcheck"
	"github.com/basalith/basalith/internal/modules"
	"github.com/basalith/basalith/internal/pgsetup"
	"github.com/basalith/basalith/internal/poolersetup"
	"github.com/basalith/basalith/internal/poolsettings"
	"github.com/basalith/basalith/internal/ports"
	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/tlsprobe"
	"github.com/basalith/basalith/internal/units"
)

// Thresholds are the thresholds of HealthWith.
type Thresholds struct {
	// CertMinRemaining: below this, the certificate is a failure (the
	// renewal starts at 30 days, so it has two weeks of margin).
	// BackupMaxAge: maximum age of the last backup of a database.
	CertMinRemaining, BackupMaxAge time.Duration
	// DiskMinFreePercent: minimum free space of /var/lib (below: a
	// blocking failure). DiskWarnFreePercent: below it, a non-blocking
	// note (the disk is filling up). Same levels as the console (80 and
	// 90 % used).
	DiskMinFreePercent, DiskWarnFreePercent float64
}

var (
	// DoctorThresholds: those of doctor and status (one backup per night,
	// plus the timer margin).
	DoctorThresholds = Thresholds{CertMinRemaining: 14 * 24 * time.Hour, BackupMaxAge: 26 * time.Hour,
		DiskMinFreePercent: 10, DiskWarnFreePercent: 20}
	// AlertThresholds: those of the alerts, which let one missed
	// night pass before warning.
	AlertThresholds = Thresholds{CertMinRemaining: 14 * 24 * time.Hour, BackupMaxAge: 36 * time.Hour,
		DiskMinFreePercent: 10, DiskWarnFreePercent: 20}
)

const (
	// tlsTimeout bounds the TLS handshake (connection included).
	tlsTimeout = 5 * time.Second
	// healthCmdTimeout bounds each command.
	healthCmdTimeout = 10 * time.Second
)

// HealthDeps groups what Health needs. Only Runner, Files and Config
// are required; the rest has a production value when it is nil.
type HealthDeps struct {
	Runner system.Runner
	Files  system.Files
	// Host is used by the DNS check (Resolver, Interfaces).
	Host   hostcheck.Host
	Config config.Config
	// Databases: the project databases whose backup is expected, in
	// addition to "basalith" and the folders already present in BackupDir.
	Databases []string
	Version   string
	// Now is time.Now.
	Now func() time.Time
	// Dial is a net.Dialer bounded by tlsTimeout.
	Dial func(ctx context.Context, network, addr string) (net.Conn, error)
	// RootCAs verifies the pooler certificate; nil: the system authorities.
	RootCAs *x509.CertPool
	// SSHPorts is hostcheck.SSHPorts.
	SSHPorts func(ctx context.Context) ([]int, error)
	// FindSSHPorts is hostcheck.FindSSHPorts: found is false when the ports
	// are only the guess 22. nil with SSHPorts set: SSHPorts, as found.
	FindSSHPorts func(ctx context.Context) (ports []int, found bool, err error)
	// FreePercent returns the free share (0 to 100) of the disk holding path;
	// by default, gopsutil.
	FreePercent func(path string) (float64, error)
	// Stability separates the two readings of the long-running services;
	// 0: ServiceStability.
	Stability time.Duration
	// Sleep waits d, or returns the context error; nil: real waiting.
	Sleep func(ctx context.Context, d time.Duration) error
	// PoolLive reads the connection pool settings that PgBouncer and Postgres are applying
	// right now; nil: the "pool" check is absent.
	PoolLive func(ctx context.Context) (poolsettings.Values, error)
	// CacheSafe runs cache.CheckSafe through the Valkey admin socket (cache
	// module only); nil: dial Config.ValkeySocket as basalith-admin.
	CacheSafe func(ctx context.Context) error
	// OnPorts receives the port lists the "ports" check read (or the error
	// of that reading): the inventory shows them on the Ports page without
	// reading the machine a second time. nil: nothing.
	OnPorts func(v ports.View, err error)
}

// ServiceStability: a long-running service is healthy only if it keeps the
// same InvocationID and the same NRestarts over this delay. An "active"
// reading is not enough: measured on a VM, a console in a restart loop
// (Restart=on-failure, RestartSec=5) is "active" 1% of the time.
const ServiceStability = 5 * time.Second

func (d HealthDeps) sleep(ctx context.Context, t time.Duration) error {
	if d.Sleep != nil {
		return d.Sleep(ctx, t)
	}
	tm := time.NewTimer(t)
	defer tm.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-tm.C:
		return nil
	}
}

func (d HealthDeps) now() time.Time {
	if d.Now != nil {
		return d.Now()
	}
	return time.Now()
}

func (d HealthDeps) dial(ctx context.Context, addr string) (net.Conn, error) {
	if d.Dial != nil {
		return d.Dial(ctx, "tcp", addr)
	}
	nd := net.Dialer{Timeout: tlsTimeout}
	return nd.DialContext(ctx, "tcp", addr)
}

func (d HealthDeps) sshPorts(ctx context.Context) ([]int, error) {
	if d.SSHPorts != nil {
		return d.SSHPorts(ctx)
	}
	ports, _, err := d.findSSHPorts(ctx)
	return ports, err
}

func (d HealthDeps) findSSHPorts(ctx context.Context) ([]int, bool, error) {
	switch {
	case d.FindSSHPorts != nil:
		return d.FindSSHPorts(ctx)
	case d.SSHPorts != nil:
		ports, err := d.SSHPorts(ctx)
		return ports, err == nil, err
	}
	return hostcheck.FindSSHPorts(ctx, d.Runner, d.Files)
}

// onceSSH reads the SSH ports once for all the checks of one review.
func (d HealthDeps) onceSSH() HealthDeps {
	find := d.findSSHPorts
	var once sync.Once
	var ports []int
	var found bool
	var err error
	d.FindSSHPorts = func(ctx context.Context) ([]int, bool, error) {
		once.Do(func() { ports, found, err = find(ctx) })
		return slices.Clone(ports), found, err
	}
	return d
}

// cLocaleRunner runs the commands that set no environment in the C locale,
// like run: ports.CollectWith reads ss and ufw through it.
type cLocaleRunner struct{ system.Runner }

func (c cLocaleRunner) Run(ctx context.Context, cmd system.Cmd) (system.Result, error) {
	if len(cmd.Env) == 0 {
		cmd.Env = []string{"LC_ALL=C", "LANG=C", "LANGUAGE=C"}
	}
	return c.Runner.Run(ctx, cmd)
}

func (d HealthDeps) freePercent(path string) (float64, error) {
	if d.FreePercent != nil {
		return d.FreePercent(path)
	}
	u, err := disk.Usage(path)
	if err != nil {
		return 0, err
	}
	return 100 - u.UsedPercent, nil
}

// run launches a command with its timeout, in the C locale: the outputs read by
// Health do not depend on the language of the server.
func (d HealthDeps) run(ctx context.Context, name string, args ...string) (system.Result, error) {
	cctx, cancel := context.WithTimeout(ctx, healthCmdTimeout)
	defer cancel()
	return d.Runner.Run(cctx, system.Cmd{Name: name, Args: args, Env: []string{"LC_ALL=C", "LANG=C", "LANGUAGE=C"}})
}

func good(id, title, detail string) hostcheck.Result {
	return hostcheck.Result{ID: id, Title: title, Detail: detail, Status: hostcheck.OK}
}

func bad(id, title, detail, fix string) hostcheck.Result {
	return hostcheck.Result{ID: id, Title: title, Detail: detail, Fix: fix, Status: hostcheck.Failed, Blocking: true}
}

// Health is HealthWith with the doctor thresholds.
func Health(ctx context.Context, d HealthDeps) []hostcheck.Result {
	return HealthWith(ctx, d, DoctorThresholds)
}

// HealthWith reviews a running installation and returns one line per
// check, in this order: modules, containers, core services,
// console, certificate, TLS handshake, cache (its module only), listening
// sockets, other open ports (non blocking), firewall, SSH in the firewall,
// fail2ban, backups, disk, DNS,
// automatic updates, updates (non blocking). What
// belongs to a disabled module is neither read nor reported, except the
// backups (non blocking remark). Nothing is modified on the machine,
// and no result contains a secret.
func HealthWith(ctx context.Context, d HealthDeps, t Thresholds) []hostcheck.Result {
	d = d.onceSSH()
	set := d.modules()
	st := d.checkStable(ctx, set)
	tlsRes, served := d.checkTLS(ctx)
	tlsRes.CertNotAfter = served
	rs := []hostcheck.Result{
		d.checkModules(set),
		st.containers(),
	}
	if d.PoolLive != nil {
		rs = append(rs, d.checkPool(ctx))
	}
	rs = append(rs,
		st.group("services", "Core services", coreUnits, "pooler log copy, metrics collection, log cleanup, server inventory, update check and console requests active"),
		d.consoleResult(set, st),
		d.checkCert(set, st, t, served),
		tlsRes,
	)
	if set.On(modules.Cache) {
		rs = append(rs, d.checkCache(ctx))
	}
	rs = append(rs,
		d.checkSockets(ctx, set),
		d.checkOtherPorts(ctx, set),
		d.checkFirewall(ctx, set),
		d.checkSSHRules(ctx, set),
		d.checkFail2ban(ctx, set),
	)
	rs = append(rs, d.checkBackups(set, st, t)...)
	rs = append(rs, d.checkDisk(t))
	// The address check follows the host (an IP is never resolved, as in
	// the installer); the domain note only IP mode, where Basalith makes
	// the certificate.
	if IsIPHost(d.Config.PublicHost) {
		rs = append(rs, d.checkAddress(ctx))
	} else {
		rs = append(rs, d.checkDNS(ctx))
	}
	if IPMode(d.Config.Settings) {
		rs = append(rs, domainNote())
	}
	return append(rs, d.updatesAutoResult(set, st), d.checkUpdates())
}

// modules returns the active modules; a configuration without modules (zero)
// is the default modules.
func (d HealthDeps) modules() modules.Set {
	if d.Config.Modules == nil {
		return modules.Defaults()
	}
	return d.Config.Modules
}

// Blocked says whether one of the results is a blocking failure.
func Blocked(rs []hostcheck.Result) bool {
	for _, r := range rs {
		if r.Status == hostcheck.Failed && r.Blocking {
			return true
		}
	}
	return false
}

// --- containers and units ------------------------------------------------

// containerNames: the containers of the active modules; Valkey only with
// the cache module.
func containerNames(set modules.Set) []string {
	names := []string{pgsetup.Container, poolersetup.Container}
	if set.On(modules.Cache) {
		names = append(names, cachesetup.Container)
	}
	return names
}

// containerFormat: name, state, number of restarts by Docker, start of
// the current run.
const containerFormat = "{{.Name}} {{.State.Status}} {{.RestartCount}} {{.State.StartedAt}}"

// ctrRead: a container read by docker inspect.
type ctrRead struct {
	status, restarts, started string
	absent, down              bool // no container of this name; Docker is not responding
}

func (c ctrRead) instance() string { return c.started + "/" + c.restarts }

// containerProps reads the containers in one command. docker inspect returns
// those that exist and names the others ("No such object") with exit code 1.
func (d HealthDeps) containerProps(ctx context.Context, names []string) map[string]ctrRead {
	res, err := d.run(ctx, "docker", append([]string{"inspect", "-f", containerFormat}, names...)...)
	out := map[string]ctrRead{}
	for _, line := range strings.Split(string(res.Stdout), "\n") {
		f := strings.Fields(line)
		if len(f) == 4 {
			out[strings.TrimPrefix(f[0], "/")] = ctrRead{status: f[1], restarts: f[2], started: f[3]}
		}
	}
	var stderr string
	var ee *system.ExitError
	if errors.As(err, &ee) {
		stderr = strings.ToLower(ee.Stderr)
	}
	for _, n := range names {
		if _, ok := out[n]; ok {
			continue
		}
		if stderr != "" && (strings.Contains(stderr, "no such object: "+n) || strings.Contains(stderr, "no such container: "+n)) {
			out[n] = ctrRead{absent: true}
		} else {
			out[n] = ctrRead{down: true}
		}
	}
	return out
}

func containerFix(name string) string {
	fix := "Run sudo docker start " + name + ", then look at sudo docker logs --tail 50 " + name + "."
	if name == pgsetup.Container {
		fix += " The Postgres errors are also in sudo ls " + pgsetup.HostLogDir + "."
	}
	return fix
}

// containerProblem: the message and the action of an unhealthy container at one
// reading; ok if it is running.
func containerProblem(name string, c ctrRead) (ok bool, detail, fix string) {
	switch {
	case c.absent:
		return false, "absent", "Run sudo basalith install again: it recreates what is missing, without duplicating anything."
	case c.down:
		return false, "Docker is not responding", "Check Docker (sudo systemctl status docker), then run sudo basalith doctor again."
	case c.status != "running":
		return false, "stopped (" + c.status + ")", containerFix(name)
	}
	return true, "running", ""
}

type unitSpec struct {
	unit  string
	timer bool
	// service: for a timer, its service, whose last run must
	// have succeeded (lastRunFailed); empty: only the timer is judged.
	service string
}

// The units read, sorted by result. Those of a disabled module are
// not read: its step removed them.
var (
	coreUnits = []unitSpec{
		{unit: units.PoolerLogService, timer: false},
		{unit: units.CollectorService, timer: false},
		{unit: units.LogTrimTimer, timer: true},
		// An inventory that fails lets the "Server" page grow old: its
		// last run counts.
		{unit: units.InventoryTimer, timer: true, service: units.InventoryService},
		// No service: the check exits with 0 as soon as the state file
		// is written, and its findings are the "Updates" line
		// (a remark); only a missing or stopped timer is a failure.
		{unit: units.UpdatesCheckTimer, timer: true},
		// The .path unit is judged like a timer (active is enough); its
		// service is not: a refused request is not a breakdown.
		{unit: units.AlertsRequestPath, timer: true},
		{unit: units.PoolRequestPath, timer: true},
		{unit: units.DomainRequestPath, timer: true},
		{unit: units.UpdatesRequestPath, timer: true},
	}
	consoleUnits = []unitSpec{{unit: units.ConsoleService, timer: false}}
	certUnits    = []unitSpec{{unit: units.CertRenewTimer, timer: true}}
	backupUnits  = []unitSpec{{unit: units.BackupTimer, timer: true}}
	// No service: the app exits with 0 and tells its attempts in
	// the "Updates" line; only a missing or stopped timer (no
	// security update would be installed) is a failure.
	updatesAutoUnits = []unitSpec{{unit: units.UpdatesAutoTimer, timer: true}}
)

// unitShowProps: the properties read, in one command for all the units.
const unitShowProps = "Id,ActiveState,SubState,NRestarts,InvocationID,Result,ExecMainStartTimestampMonotonic"

// lastRunFailed says whether the last run of a oneshot service failed:
// Result other than success, and the service has already been started (start
// timestamp non zero).
func lastRunFailed(p map[string]string) bool {
	r, start := p["Result"], p["ExecMainStartTimestampMonotonic"]
	return r != "" && r != "success" && start != "" && start != "0"
}

// lastRunProblem: the message and the action of a timer service whose
// last run failed.
func lastRunProblem(service string) (detail, fix string) {
	if service == units.InventoryService {
		return "The server inventory fails", "Look at sudo systemctl status " + service + "."
	}
	return service + " fails", "Look at sudo systemctl status " + service + "."
}

// unitProps reads the properties of the units: Id → property → value. An
// error or a missing unit gives an empty map for it. systemctl
// separates the units by an empty line but does not guarantee the order of
// the properties in a block: we split on the blocks, then index by Id.
func (d HealthDeps) unitProps(ctx context.Context, names []string) map[string]map[string]string {
	out := map[string]map[string]string{}
	res, _ := d.run(ctx, "systemctl", append([]string{"show", "-p", unitShowProps}, names...)...)
	block := map[string]string{}
	flush := func() {
		if id := block["Id"]; id != "" {
			out[id] = block
		}
		block = map[string]string{}
	}
	for _, line := range strings.Split(string(res.Stdout), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			flush()
			continue
		}
		if k, v, ok := strings.Cut(line, "="); ok {
			block[k] = v
		}
	}
	flush()
	return out
}

func unitFix(u unitSpec) string {
	// Request .path units, stopped after too many starts
	// (start-limit-hit): the failed state is reset before
	// restarting them.
	for path, service := range map[string]string{
		units.AlertsRequestPath:  units.AlertsRequestService,
		units.PoolRequestPath:    units.PoolRequestService,
		units.DomainRequestPath:  units.DomainRequestService,
		units.UpdatesRequestPath: units.UpdatesRequestService,
	} {
		if u.unit == path {
			return "Look at sudo journalctl -u " + strings.TrimSuffix(service, ".service") + " for the cause, then run sudo systemctl reset-failed " +
				service + " " + path + " and sudo systemctl enable --now " + path + "."
		}
	}
	if u.timer {
		return "Run sudo systemctl enable --now " + u.unit + "."
	}
	return "Run sudo systemctl restart " + u.unit + ", then look at sudo journalctl -u " + u.unit + " -n 50."
}

// unitState judges a reading: a timer must be active, a service
// active and running.
func unitState(u unitSpec, p map[string]string) (ok bool, detail string) {
	st := p["ActiveState"]
	if st == "" {
		st = "unknown"
	}
	if u.timer {
		return st == "active", "is " + st
	}
	if st == "active" && p["SubState"] != "running" {
		return false, "is active (" + p["SubState"] + ")"
	}
	return st == "active", "is " + st
}

func unitInstance(p map[string]string) string { return p["InvocationID"] + "/" + p["NRestarts"] }

// stable: the readings of the containers and the units, done together by
// checkStable.
type stable struct {
	d           HealthDeps
	ctrs        []string             // the containers read (containerNames)
	cfail       map[string][2]string // container → message, action
	cinst       []string
	ufail       map[string]string    // unit → message
	uinst       map[string]string    // stable service → "unit=instance"
	ulast       map[string][2]string // timer → message, action: last run of its service failed
	interrupted bool                 // the wait was interrupted: services not judged
}

// checkStable reads the containers and units of the active modules. A
// container or a long-running service is healthy only if it is stable:
// running at the first reading, then at the second, ServiceStability
// later, with no restart in between. A single wait for all, one
// command per reading and per kind (docker inspect, systemctl show). A
// timer is read only once.
func (d HealthDeps) checkStable(ctx context.Context, set modules.Set) stable {
	all := slices.Clone(coreUnits)
	if set.On(modules.Console) {
		all = append(all, consoleUnits...)
	}
	if set.On(modules.Certificate) {
		all = append(all, certUnits...)
	}
	if set.On(modules.Backups) {
		all = append(all, backupUnits...)
	}
	if set.On(modules.Updates) {
		all = append(all, updatesAutoUnits...)
	}
	unames := make([]string, 0, len(all))
	for _, u := range all {
		unames = append(unames, u.unit)
		if u.service != "" {
			unames = append(unames, u.service)
		}
	}
	st := stable{d: d, ctrs: containerNames(set), cfail: map[string][2]string{}, ufail: map[string]string{}, uinst: map[string]string{}, ulast: map[string][2]string{}}
	c1 := d.containerProps(ctx, st.ctrs)
	u1 := d.unitProps(ctx, unames)

	var ctrs, services []string // running at the first reading
	for _, n := range st.ctrs {
		if ok, detail, fix := containerProblem(n, c1[n]); ok {
			ctrs = append(ctrs, n)
		} else {
			st.cfail[n] = [2]string{detail, fix}
		}
	}
	for _, u := range all {
		if ok, detail := unitState(u, u1[u.unit]); !ok {
			st.ufail[u.unit] = detail
		} else if u.service != "" && lastRunFailed(u1[u.service]) {
			detail, fix := lastRunProblem(u.service)
			st.ufail[u.unit] = detail
			st.ulast[u.unit] = [2]string{detail, fix}
		} else if !u.timer {
			services = append(services, u.unit)
		}
	}
	if len(ctrs)+len(services) == 0 {
		return st
	}
	stab := d.Stability
	if stab == 0 {
		stab = ServiceStability
	}
	if err := d.sleep(ctx, stab); err != nil {
		st.interrupted = true
		return st
	}
	if len(ctrs) > 0 {
		c2 := d.containerProps(ctx, ctrs)
		for _, n := range ctrs {
			a, b := c1[n], c2[n]
			ok, detail, fix := containerProblem(n, b)
			switch {
			case !ok && !b.absent && !b.down && b.restarts != a.restarts:
				st.cfail[n] = [2]string{fmt.Sprintf("restarting in a loop (%s restarts, %s)", b.restarts, b.status), fix}
			case !ok:
				st.cfail[n] = [2]string{detail, fix}
			case a.instance() != b.instance():
				st.cfail[n] = [2]string{fmt.Sprintf("restarted during the check (%s restarts)", b.restarts), containerFix(n)}
			default:
				st.cinst = append(st.cinst, n+"="+b.instance())
			}
		}
	}
	if len(services) > 0 {
		u2 := d.unitProps(ctx, services)
		for _, u := range all {
			if !slices.Contains(services, u.unit) {
				continue
			}
			a, b := u1[u.unit], u2[u.unit]
			ok, detail := unitState(u, b)
			switch {
			case !ok && b["NRestarts"] != a["NRestarts"]:
				st.ufail[u.unit] = fmt.Sprintf("restarting in a loop (%s restarts, %s)", b["NRestarts"], detail)
			case !ok:
				st.ufail[u.unit] = detail
			case unitInstance(a) != unitInstance(b):
				st.ufail[u.unit] = fmt.Sprintf("restarted during the check (%s restarts)", b["NRestarts"])
			default:
				st.uinst[u.unit] = u.unit + "=" + unitInstance(b)
			}
		}
	}
	return st
}

// interruptedResult: the stability wait was interrupted.
func interruptedResult(id, title string) hostcheck.Result {
	return bad(id, title, "check interrupted", "Run sudo basalith doctor again.")
}

func (st stable) containers() hostcheck.Result {
	const id, title = "containers", "Containers"
	if st.interrupted {
		return interruptedResult(id, title)
	}
	var probs, fixes, names []string
	for _, n := range st.ctrs {
		if f, isFailed := st.cfail[n]; isFailed {
			probs = append(probs, n+": "+f[0])
			fixes = append(fixes, f[1])
			names = append(names, n)
		}
	}
	if len(probs) > 0 {
		r := bad(id, title, strings.Join(probs, "; "), strings.Join(dedup(fixes), " "))
		r.Failures = names
		return r
	}
	r := good(id, title, joinAnd(st.ctrs)+" running")
	r.Instances = st.cinst
	return r
}

// unitIssues: the units of specs that failed, each named (Failures), with
// its message (FailureDetails) and its action; Absent: those whose
// file does not exist yet.
type unitIssues struct {
	names, details, fixes, absent []string
}

func (st stable) issues(specs []unitSpec) unitIssues {
	var is unitIssues
	for _, u := range specs {
		detail, isFailed := st.ufail[u.unit]
		if !isFailed {
			continue
		}
		is.names = append(is.names, u.unit)
		if last, ok := st.ulast[u.unit]; ok {
			is.details = append(is.details, last[0])
			is.fixes = append(is.fixes, last[1])
		} else {
			is.details = append(is.details, u.unit+" "+detail)
			is.fixes = append(is.fixes, unitFix(u))
		}
		if _, err := st.d.Files.Lstat(units.UnitDir + "/" + u.unit); errors.Is(err, fs.ErrNotExist) {
			is.absent = append(is.absent, u.unit)
		}
	}
	return is
}

// instances: the identity of the stable services of specs.
func (st stable) instances(specs []unitSpec) []string {
	var out []string
	for _, u := range specs {
		if i, ok := st.uinst[u.unit]; ok {
			out = append(out, i)
		}
	}
	return out
}

// group returns the result of a group of units without any other check.
func (st stable) group(id, title string, specs []unitSpec, okDetail string) hostcheck.Result {
	if st.interrupted {
		return interruptedResult(id, title)
	}
	if is := st.issues(specs); len(is.names) > 0 {
		r := bad(id, title, strings.Join(is.details, "; "), strings.Join(is.fixes, " "))
		r.Failures, r.Absent, r.FailureDetails = is.names, is.absent, is.details
		return r
	}
	r := good(id, title, okDetail)
	r.Instances = st.instances(specs)
	return r
}

func (d HealthDeps) consoleResult(set modules.Set, st stable) hostcheck.Result {
	if !set.On(modules.Console) {
		return good("console", "Console", "disabled")
	}
	r := st.group("console", "Console", consoleUnits, units.ConsoleService+" active")
	return d.withSpool(r)
}

// consoleSpools: the folders where the console drops its requests, with the
// page that depends on them.
var consoleSpools = []struct {
	paths units.SpoolPaths
	page  string
}{{units.AlertsSpool, "Alerts"}, {units.PoolSpool, "Pool"}, {units.DomainSpool, "Domain"}, {units.UpdatesSpool, "Updates"}}

// withSpool adds to the console line the state of the folders where it
// drops its requests (units.OpenSpoolAt). Refused, the requests service
// of this page applies nothing: it is a failure to look at, non blocking
// (the update, which redoes step 1, replaces it; a restart
// too). A same reason (/run/basalith refused, group not found) is
// said once, with the pages it affects.
func (d HealthDeps) withSpool(r hostcheck.Result) hostcheck.Result {
	ids, idErr := units.SpoolOwners(d.Files)
	var reasons []string
	pages := map[string][]string{}
	look := []string{"/run/basalith"}
	var refused []string // the paths to move aside, once each
	for _, sp := range consoleSpools {
		err := idErr
		if err == nil {
			var s *units.Spool
			if s, err = units.OpenSpoolAt(d.Files, ids, sp.paths); err == nil {
				s.Close()
				continue
			}
		}
		reason := "basalith group not found"
		var se *units.SpoolError
		if errors.As(err, &se) {
			reason = se.Reason
			if se.Path != "" && !slices.Contains(refused, se.Path) && d.occupied(ids, idErr, se.Path) {
				refused = append(refused, se.Path)
			}
		}
		if _, seen := pages[reason]; !seen {
			reasons = append(reasons, reason)
		}
		pages[reason] = append(pages[reason], sp.page)
		look = append(look, sp.paths.Temp, sp.paths.Requests)
	}
	if len(reasons) == 0 {
		return r
	}
	var parts []string
	for _, reason := range reasons {
		ps := pages[reason]
		which := "the " + ps[0] + " page cannot apply anything"
		if len(ps) > 1 {
			which = "the " + strings.Join(ps[:len(ps)-1], ", ") + " and " + ps[len(ps)-1] + " pages cannot apply anything"
		}
		parts = append(parts, "requests folder refused: "+reason+"; "+which)
	}
	detail := strings.Join(parts, "; ")
	// No rm: what occupies these paths may not be Basalith's, it is moved
	// aside. -T: a planted <path>.old link to a folder is never followed
	// (mv would move the path into it). A folder of root with the wrong
	// mode or group, or a missing one, is only for tmpfiles: moving
	// /run/basalith would take /run/basalith/valkey (the Valkey socket)
	// with it. sudo basalith install would not help: on a finished
	// installation it skips step 1 (EnsureSpool).
	fix := "Look at ls -ld " + strings.Join(look, " ")
	if len(refused) == 0 {
		fix += ", then run sudo systemd-tmpfiles --create " + units.SpoolTmpfilesPath + "."
	} else {
		for i, p := range refused {
			if i == 0 {
				fix += "; move aside what is not a folder of root (sudo mv -T " + p + " " + p + ".old"
			} else {
				fix += " and sudo mv -T " + p + " " + p + ".old"
			}
		}
		fix += "), then run sudo systemd-tmpfiles --create " + units.SpoolTmpfilesPath + "."
	}
	if r.Status == hostcheck.OK {
		r = bad(r.ID, r.Title, detail, fix)
		r.Blocking = false
		return r
	}
	r.Detail += "; " + detail
	r.Fix += " " + fix
	return r
}

// occupied says whether p holds something tmpfiles cannot fix by itself: a
// link, a file, or a folder of another account. Missing, or a folder of
// root (only its mode or group wrong): no. Owners unknown: yes, the safe
// side is to look and move it aside.
func (d HealthDeps) occupied(ids units.SpoolIDs, idErr error, p string) bool {
	fi, err := d.Files.Lstat(p)
	if err != nil {
		return !errors.Is(err, fs.ErrNotExist)
	}
	if idErr != nil || !fi.Mode().IsDir() {
		return true
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	return !ok || st.Uid != ids.Root
}

// updatesAutoResult: the timer that applies the security updates,
// read only with the updates module.
func (d HealthDeps) updatesAutoResult(set modules.Set, st stable) hostcheck.Result {
	const id, title = "updates-auto", "Automatic updates"
	if !set.On(modules.Updates) {
		return good(id, title, "disabled: Basalith only warns")
	}
	hour := d.Config.UpdatesHour
	if hour == "" {
		hour = modules.DefaultUpdatesHour
	}
	return st.group(id, title, updatesAutoUnits, units.UpdatesAutoTimer+" active, every night at "+hour)
}

// --- connection pool settings --------------------------------------------

// checkPool compares basalith.conf with what PgBouncer (SHOW CONFIG) and Postgres
// (SHOW max_connections) apply. Never blocking: a gap is fixed by
// "basalith install", and an unreadable reading is only a remark.
func (d HealthDeps) checkPool(ctx context.Context) hostcheck.Result {
	const id, title = "pool", "Connection pool settings"
	live, err := d.PoolLive(ctx)
	if err != nil {
		r := bad(id, title, "settings in place not read: "+shortErr(err), "Check that PgBouncer and Postgres respond (sudo docker ps), then run sudo basalith doctor again.")
		r.Blocking = false
		return r
	}
	want := d.Config.Settings.Pool
	var gaps []string
	num := func(who, key string, got, conf int) {
		if got != conf {
			gaps = append(gaps, fmt.Sprintf("%s applies %s = %d, basalith.conf says %d", who, key, got, conf))
		}
	}
	num("PgBouncer", "default_pool_size", live.PoolSize, want.PoolSize)
	num("PgBouncer", "reserve_pool_size", live.Reserve, want.Reserve)
	if live.Mode != want.Mode {
		gaps = append(gaps, fmt.Sprintf("PgBouncer applies pool_mode = %s, basalith.conf says %s", live.Mode, want.Mode))
	}
	num("PgBouncer", "max_client_conn", live.MaxClients, want.MaxClients)
	num("Postgres", "max_connections", live.MaxConnections, want.MaxConnections)
	if len(gaps) == 0 {
		return good(id, title, "applied as basalith.conf gives them")
	}
	r := bad(id, title, strings.Join(gaps, "; "),
		"Run sudo basalith install to apply basalith.conf, or sudo basalith pool set to change the value.")
	r.Blocking = false
	return r
}

// --- modules -------------------------------------------------------------

// moduleAdj: the "enabled" and "disabled" words for each module.
var moduleAdj = map[modules.Name][2]string{
	modules.Certificate: {"enabled", "disabled"},
	modules.Firewall:    {"enabled", "disabled"},
	modules.Protection:  {"enabled", "disabled"},
	modules.Backups:     {"enabled", "disabled"},
	modules.Cache:       {"enabled", "disabled"},
	modules.Console:     {"enabled", "disabled"},
	modules.Alerts:      {"enabled", "disabled"},
	modules.Updates:     {"enabled", "disabled"},
}

// alertChannelNames: the alert channels, as modules.json names them.
var alertChannelNames = []struct{ id, title string }{{"telegram", "Telegram"}, {"discord", "Discord"}}

// checkModules says which modules are enabled, from basalith.conf, and
// which alert channels are configured, from modules.json (never
// alerts.conf, which holds the tokens).
func (d HealthDeps) checkModules(set modules.Set) hostcheck.Result {
	var parts, run []string
	flush := func() {
		switch len(run) {
		case 0:
		case 1:
			parts = append(parts, run[0]+" "+moduleAdj[modules.Name(run[0])][0])
		default:
			parts = append(parts, strings.Join(run, ", ")+" enabled")
		}
		run = nil
	}
	for _, n := range modules.All() {
		if set.On(n) {
			run = append(run, string(n))
			continue
		}
		flush()
		parts = append(parts, string(n)+" "+moduleAdj[n][1])
	}
	flush()
	if v, err := modules.ReadView(d.Files); err == nil {
		var chans []string
		for _, c := range alertChannelNames {
			state := "not configured"
			if slices.Contains(v.AlertChannels, c.id) {
				state = "configured"
			}
			chans = append(chans, c.title+" "+state)
		}
		parts = append(parts, "alerts: "+strings.Join(chans, ", "))
	}
	return good("modules", "Modules", strings.Join(parts, " · "))
}

// --- certificate ----------------------------------------------------------

// CertRenewFix and ProvidedCertRenewFix are the actions for a certificate
// about to expire (certificate module active, or provided certificate), shared
// with the alerts.
const (
	CertRenewFix         = "Run sudo basalith cert renew --force."
	ProvidedCertRenewFix = "Renew it (for example sudo certbot renew), then run sudo basalith cert reload."
)

const certFix = CertRenewFix

// certNotAfter reads the end of validity of the copy served by PgBouncer.
func (d HealthDeps) certNotAfter() (time.Time, error) {
	data, err := d.Files.Read(poolersetup.CertFile)
	if err != nil {
		return time.Time{}, err
	}
	_, notAfter, err := acme.NeedsRenewal(data, d.now())
	return notAfter, err
}

func days(d time.Duration) int { return int(d / (24 * time.Hour)) }

// checkCert checks the certificate: with the certificate module, the copy from
// Let's Encrypt and its timer; without it, the provided certificate (the source,
// certfile.Check). In both cases, PgBouncer must serve the most
// recent certificate: served is the end of validity of the one it presented at the
// TLS handshake (zero: unknown, we rely on the CertSourcePath marker).
func (d HealthDeps) checkCert(set modules.Set, st stable, t Thresholds, served time.Time) hostcheck.Result {
	const id, title = "cert", "Certificate"
	// A certificate problem is named by its message, as a result
	// without items would be: only the timer is a separate item.
	var probs, fixes, names []string
	var timer unitIssues
	fail := func(detail, fix string) {
		probs = append(probs, detail)
		fixes = append(fixes, fix)
		names = append(names, detail)
	}
	var ok string
	now := d.now()
	if set.On(modules.Certificate) {
		notAfter, err := d.certNotAfter()
		left := notAfter.Sub(now)
		switch {
		case err != nil:
			fail("certificate unreadable in "+poolersetup.CertFile, certFix)
		case left <= 0:
			fail("expired since "+FormatDate(notAfter), certFix)
		case left < t.CertMinRemaining:
			fail(fmt.Sprintf("expires on %s (in %s): the automatic renewal did not work", FormatDate(notAfter), FormatDays(days(left))), certFix)
		case stale(served, notAfter, servedSource(d.Files) == SourceACMEPending || servedSource(d.Files) == SourceSelfSignedPending):
			fail(staleDetail("the certificate was renewed", served), d.ipStaleFix(ReloadRenewedFix))
		}
		ok = fmt.Sprintf("valid until %s (%s)", FormatDate(notAfter), FormatDays(days(left)))
		timer = st.issues(certUnits)
		probs, fixes = append(probs, timer.details...), append(fixes, timer.fixes...)
		names = append(names, timer.names...)
	} else {
		info, err := certfile.Check(d.Files, d.Config.TLSCertFile, d.Config.TLSKeyFile, d.Config.PublicHost, now)
		var ce *certfile.Error
		switch {
		case errors.As(err, &ce):
			fail(ce.Cause, ce.Fix)
		case err != nil:
			fail(err.Error(), "Check "+d.Config.TLSCertFile+" and "+d.Config.TLSKeyFile+", then run sudo basalith cert reload.")
		default:
			left := info.NotAfter.Sub(now)
			if left < t.CertMinRemaining {
				fail(fmt.Sprintf("the provided certificate expires on %s (in %s)", FormatDate(info.NotAfter), FormatDays(days(left))),
					ProvidedCertRenewFix)
			}
			pending := servedSource(d.Files) == SourcePending
			if served.IsZero() {
				// PgBouncer unreachable: the copy on disk, plus the
				// marker of a copy not yet reloaded.
				if copyAfter, err := d.certNotAfter(); err == nil && copyAfter.Before(info.NotAfter) {
					served = copyAfter
				}
			}
			if stale(served, info.NotAfter, pending) {
				fail(staleDetail("your certificate was renewed", served),
					"Run sudo basalith cert reload, and add it to the renewal: "+DeployHookLine+".")
			}
			ok = fmt.Sprintf("provided certificate, valid until %s (%s)", FormatDate(info.NotAfter), FormatDays(days(left)))
		}
	}
	if len(probs) > 0 {
		r := bad(id, title, strings.Join(probs, "; "), strings.Join(dedup(fixes), " "))
		if len(timer.names) > 0 {
			r.Failures, r.FailureDetails, r.Absent = names, probs, timer.absent
		}
		return r
	}
	return good(id, title, ok)
}

// stale says whether PgBouncer serves a certificate older than want: the one
// presented at the handshake is authoritative; unknown, the pending marker.
func stale(served, want time.Time, pending bool) bool {
	if served.IsZero() {
		return pending
	}
	return served.Before(want)
}

func staleDetail(what string, served time.Time) string {
	if served.IsZero() {
		return what + ", but PgBouncer still serves the old one"
	}
	return what + ", but PgBouncer still serves the old one (until " + FormatDate(served) + ")"
}

// --- TLS handshake ---------------------------------------------------------

// checkTLS does a handshake with the pooler, like a client, and also returns
// the end of validity of the certificate presented (zero if the
// handshake failed).
func (d HealthDeps) checkTLS(ctx context.Context) (hostcheck.Result, time.Time) {
	const id, title = "tls", "TLS"
	domain := d.Config.PublicHost
	addr := net.JoinHostPort(domain, strconv.Itoa(d.Config.PoolerPort))
	portFix := "Check that port " + strconv.Itoa(d.Config.PoolerPort) + " is open at your host and that PgBouncer is running (sudo docker ps)."
	var none time.Time

	cctx, cancel := context.WithTimeout(ctx, tlsTimeout)
	defer cancel()
	conn, err := d.dial(cctx, addr)
	if err != nil {
		return bad(id, title, "cannot connect to "+addr+": "+shortErr(err), portFix), none
	}
	defer conn.Close()

	// PgBouncer speaks the Postgres protocol: we ask for TLS (SSLRequest),
	// it answers "S", then the handshake begins. tlsprobe closes the
	// connection with a close_notify: without it, PgBouncer logs
	// "tls_sbufio_recv: read failed" at each doctor.
	// In IP mode the certificate is self-signed: no chain to verify, we pin
	// it against the file instead (below).
	ipMode := IPMode(d.Config.Settings)
	cfg := &tls.Config{ServerName: domain, MinVersion: tls.VersionTLS12, RootCAs: d.RootCAs}
	if ipMode {
		cfg = &tls.Config{MinVersion: tls.VersionTLS12, InsecureSkipVerify: true} //nolint:gosec // pinned by fingerprint below
	}
	st, err := tlsprobe.Handshake(cctx, conn, cfg)
	if errors.Is(err, tlsprobe.ErrNoTLS) {
		return bad(id, title, "PgBouncer does not offer TLS on "+addr,
			"Run sudo basalith install again to put the pooler TLS configuration back."), none
	}
	var se *tlsprobe.StepError
	if errors.As(err, &se) {
		switch se.Step {
		case tlsprobe.StepWrite:
			return bad(id, title, "TLS request refused by "+addr+": "+shortErr(err), portFix), none
		case tlsprobe.StepRead:
			return bad(id, title, addr+" does not answer the TLS request: "+shortErr(err), portFix), none
		}
	}
	if err != nil {
		return bad(id, title, "TLS handshake with "+addr+" refused: "+shortErr(err),
			"If the certificate is the cause, run sudo basalith cert renew --force; otherwise check PgBouncer (sudo docker logs --tail 50 "+poolersetup.Container+")."), none
	}
	var served time.Time
	if len(st.PeerCertificates) > 0 {
		served = st.PeerCertificates[0].NotAfter
	}
	if ipMode {
		return d.pinnedTLS(id, title, st), served
	}
	return good(id, title, fmt.Sprintf("%s · certificate valid for %s", tlsName(st.Version), domain)), served
}

// DomainFinishAnyFix: the fix for a "domain set" left unfinished, when the
// domain cannot be read from the certificate on disk.
const DomainFinishAnyFix = "Run sudo basalith domain set <domain> again, with the same domain as before, to finish."

// ipStaleFix returns fix, except on a server still in IP mode whose marker
// says Let's Encrypt (acme, acme-reload): "domain set" stopped after
// installing the certificate and before writing basalith.conf. cert renew
// does nothing there (IP mode); running domain set again finishes it. The
// domain is read from the certificate on disk.
func (d HealthDeps) ipStaleFix(fix string) string {
	if !IPMode(d.Config.Settings) {
		return fix
	}
	raw, err := d.Files.Read(CertSourcePath)
	if err != nil {
		return fix
	}
	switch strings.TrimSpace(string(raw)) {
	case SourceACME, SourceACMEPending:
	default:
		return fix
	}
	if dom := certDomain(d.Files); dom != "" {
		return "Run sudo basalith domain set " + dom + " again to finish."
	}
	return DomainFinishAnyFix
}

// certDomain: the first domain name of the certificate on disk; empty when it
// has none (self-signed on the IP) or cannot be read.
func certDomain(f system.Files) string {
	data, err := f.Read(poolersetup.CertFile)
	if err != nil {
		return ""
	}
	block, _ := pem.Decode(data)
	if block == nil {
		return ""
	}
	c, err := x509.ParseCertificate(block.Bytes)
	if err != nil || len(c.DNSNames) == 0 || !validDomain(c.DNSNames[0]) {
		return ""
	}
	return c.DNSNames[0]
}

// pinnedTLS compares the certificate PgBouncer serves in IP mode with the one
// on disk: applications cannot verify a self-signed certificate, so the
// only thing worth checking is that the pooler serves the file.
func (d HealthDeps) pinnedTLS(id, title string, st tls.ConnectionState) hostcheck.Result {
	other := bad(id, title, "PgBouncer serves another certificate than "+poolersetup.CertFile,
		d.ipStaleFix("Run sudo basalith cert renew."))
	if len(st.PeerCertificates) == 0 {
		return other
	}
	want, err := d.Files.Read(poolersetup.CertFile)
	if err != nil {
		return bad(id, title, "certificate unreadable in "+poolersetup.CertFile, certFix)
	}
	wantFP, err := certself.Fingerprint(want)
	if err != nil {
		return bad(id, title, "certificate unreadable in "+poolersetup.CertFile, certFix)
	}
	gotFP, err := certself.Fingerprint(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: st.PeerCertificates[0].Raw}))
	if err != nil || gotFP != wantFP {
		return other
	}
	short := strings.Join(strings.SplitN(gotFP, ":", 9)[:8], ":")
	return good(id, title, fmt.Sprintf("%s · self-signed certificate served (fingerprint %s…)", tlsName(st.Version), short))
}

func tlsName(v uint16) string {
	switch v {
	case tls.VersionTLS13:
		return "TLS 1.3"
	case tls.VersionTLS12:
		return "TLS 1.2"
	}
	return tls.VersionName(v)
}

// shortErr returns a network error on one line.
func shortErr(err error) string {
	return strings.Join(strings.Fields(err.Error()), " ")
}

// --- listening sockets -----------------------------------------------------

// listener is a line of "ss -ltnpH".
type listener struct {
	raw  string // local address as written by ss
	ip   net.IP // nil: wildcard "*"
	wild bool
	port int
	prog string // program that listens ("nginx"); empty: unknown
}

// ssProg reads the first program of "users:(("nginx",pid=812,fd=6),…)".
var ssProg = regexp.MustCompile(`users:\(\("([^"]+)"`)

// parseListeners reads "ss -ltnpH": "127.0.0.1:5432", "*:6432",
// "[::]:5432", "[fe80::1%eth0]:80", "127.0.0.53%lo:53", then the
// program if given. Unreadable lines are ignored.
func parseListeners(out []byte) []listener {
	var res []listener
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Fields(line)
		if len(f) < 4 {
			continue
		}
		local := f[3]
		i := strings.LastIndex(local, ":")
		if i < 0 {
			continue
		}
		port, err := strconv.Atoi(local[i+1:])
		if err != nil {
			continue
		}
		host := strings.TrimSuffix(strings.TrimPrefix(local[:i], "["), "]")
		host, _, _ = strings.Cut(host, "%") // interface zone
		l := listener{raw: local, port: port}
		if m := ssProg.FindStringSubmatch(line); m != nil {
			l.prog = m[1]
		}
		if host == "*" {
			l.wild = true
		} else if ip := net.ParseIP(host); ip != nil {
			l.ip, l.wild = ip, ip.IsUnspecified()
		} else {
			continue
		}
		res = append(res, l)
	}
	return res
}

func (d HealthDeps) listeners(ctx context.Context) ([]listener, error) {
	res, err := d.run(ctx, "ss", "-ltnpH")
	if err != nil {
		return nil, err
	}
	return parseListeners(res.Stdout), nil
}

// publicAddr says whether the listener is reachable from the Internet: wildcard or public address.
func (l listener) publicAddr() bool {
	return l.wild || len(hostcheck.PublicIPs([]net.Addr{&net.IPAddr{IP: l.ip}})) == 1
}

// basalithProg: the program name of the console and the ACME client
// (firewall.BinaryPath), as ss writes it.
const basalithProg = "basalith"

// foreign says whether a program other than Basalith holds the listener; an
// unknown program (ss without a useful -p) is not one.
func (l listener) foreign() bool { return l.prog != "" && l.prog != basalithProg }

// tailscaleV6 is the Tailscale IPv6 range.
var tailscaleV6 = func() *net.IPNet { _, n, _ := net.ParseCIDR("fd7a:115c:a1e0::/48"); return n }()

// closedPorts returns the Postgres and console ports read from the
// settings; zero (settings not read) is the default port.
func (d HealthDeps) closedPorts() (postgres, console int) {
	s := d.Config.Settings.WithDefaultPorts()
	return s.PostgresPort, s.ConsolePort
}

const (
	httpPort  = 80
	port80Fix = "Free port 80, or disable the certificate module and provide your certificate (sudo basalith module disable certificate --cert … --key …)."
)

// needsHTTP says whether Basalith uses port 80: the certificate module with
// a domain (Let's Encrypt). In IP mode a program on 80 is the user's, and
// the firewall does not open it (closesHTTP).
func (d HealthDeps) needsHTTP(set modules.Set) bool {
	s := d.Config.Settings
	s.Modules = set
	return !closesHTTP(s)
}

func (d HealthDeps) checkSockets(ctx context.Context, set modules.Set) hostcheck.Result {
	const id, title = "sockets", "Listening ports"
	ls, err := d.listeners(ctx)
	if err != nil {
		return bad(id, title, "cannot read the listening ports: "+shortErr(err),
			"Check that the ss command exists (sudo ss -ltn), then run sudo basalith doctor again.")
	}
	var tsIP, tsIP6 net.IP
	if ip, _, ok := hostcheck.Tailscale(ctx, d.Runner); ok {
		tsIP = net.ParseIP(ip)
		// The IPv6 address of the node, in fd7a:115c:a1e0::/48.
		if res, err := d.run(ctx, "tailscale", "ip", "-6"); err == nil {
			if v6 := net.ParseIP(strings.TrimSpace(strings.SplitN(string(res.Stdout), "\n", 2)[0])); v6 != nil && tailscaleV6.Contains(v6) {
				tsIP6 = v6
			}
		}
	}
	local := func(l listener) bool {
		return !l.wild && (l.ip.IsLoopback() || (tsIP != nil && l.ip.Equal(tsIP)) || (tsIP6 != nil && l.ip.Equal(tsIP6)))
	}
	var probs, fixes, newChecks, newFixes []string
	// held reports the programs other than Basalith on a port of an
	// active module; returns true if there are any. A binary from before the modules did
	// not check it: it is a new check (NewChecks).
	held := func(port int, detail func(prog string) string, fix string) bool {
		var progs []string
		for _, l := range ls {
			if l.port == port && l.foreign() && !slices.Contains(progs, l.prog) {
				progs = append(progs, l.prog)
			}
		}
		for _, p := range progs {
			probs = append(probs, detail(p))
			fixes = append(fixes, fix)
			newChecks = append(newChecks, detail(p))
			newFixes = append(newFixes, fix)
		}
		return len(progs) > 0
	}

	portPostgres, portConsole := d.closedPorts()
	type closed struct {
		port int
		name string
		fix  string
	}
	checks := []closed{{portPostgres, "Postgres", "Postgres must only listen on 127.0.0.1: check that the container is started with --network host and listen_addresses = '127.0.0.1' (sudo docker inspect " + pgsetup.Container + "), then run sudo basalith install again."}}
	if set.On(modules.Console) {
		held(portConsole, func(p string) string {
			return fmt.Sprintf("%s is listening on console port %d", p, portConsole)
		}, fmt.Sprintf("To keep it, choose another port for the console (%s in %s), then run sudo basalith install again.", config.KeyConsolePort, config.DefaultFile))
		// Exposure is judged on the console listeners only (not
		// those of another program), even when another holds the port:
		// it is an ordinary failure, never a new check.
		checks = append(checks, closed{portConsole, "The console", "The console must only listen on 127.0.0.1 (and Tailscale): check BASALITH_CONSOLE_LISTEN in " + config.DefaultFile + ", then restart it (sudo systemctl restart " + units.ConsoleService + ")."})
	}
	for _, p := range checks {
		var exposed []string
		for _, l := range ls {
			if l.port == p.port && !local(l) && !(p.name == "The console" && l.foreign()) {
				exposed = append(exposed, l.raw)
			}
		}
		if len(exposed) > 0 {
			probs = append(probs, fmt.Sprintf("%s is listening on %s: reachable from outside the server", p.name, strings.Join(exposed, ", ")))
			fixes = append(fixes, p.fix)
		}
	}
	if d.needsHTTP(set) {
		held(httpPort, func(p string) string {
			return p + " is listening on port 80: the certificate renewal (Let's Encrypt, port 80) will fail"
		}, port80Fix)
	}

	pooler := d.Config.PoolerPort
	poolerListens, poolerPublic := false, false
	for _, l := range ls {
		if l.port == pooler {
			poolerListens = true
			poolerPublic = poolerPublic || l.publicAddr()
		}
	}
	switch {
	case !poolerListens:
		probs = append(probs, fmt.Sprintf("nothing is listening on the pooler port (%d)", pooler))
		fixes = append(fixes, "Start PgBouncer: sudo docker start "+poolersetup.Container+".")
	case !poolerPublic:
		probs = append(probs, fmt.Sprintf("the pooler (%d) only listens on a local address", pooler))
		fixes = append(fixes, "PgBouncer must listen on all addresses: run sudo basalith install again.")
	}

	if len(probs) > 0 {
		r := bad(id, title, strings.Join(probs, "; "), strings.Join(dedup(fixes), " "))
		if len(newChecks) > 0 {
			// Each problem is named by its message, so that the
			// update separates the new checks from the others.
			r.Failures, r.FailureDetails = probs, probs
			r.NewChecks, r.NewCheckFixes = newChecks, newFixes
		}
		return r
	}
	if !set.On(modules.Console) {
		return good(id, title, fmt.Sprintf("Postgres local only, pooler open on port %d", pooler))
	}
	return good(id, title, fmt.Sprintf("Postgres and console local only, pooler open on port %d", pooler))
}

// checkOtherPorts reports, without blocking, the ports of the Ports page
// (ports.Build) the owner may want to know about: those Docker publishes
// (Basalith's firewall does not filter them), those the firewall blocks,
// with the command that opens each one, and, with the firewall module off,
// the ports Basalith does not know (not filtered by Basalith). SSH is the
// "firewall" and "ssh-rules" checks; Postgres and the console, "sockets".
func (d HealthDeps) checkOtherPorts(ctx context.Context, set modules.Set) hostcheck.Result {
	const id, title = "ports", "Other ports"
	settings := d.Config.Settings
	settings.Modules = set
	host := d.Host
	host.Runner, host.Files = cLocaleRunner{d.Runner}, d.Files
	// The table as the "firewall" check reads it (nft -n list table).
	filtering := func(ctx context.Context) (bool, error) {
		_, err := d.run(ctx, "nft", "-n", "list", "table", "inet", "basalith")
		return firewall.FilteringFrom(err)
	}
	v, err := ports.CollectWith(ctx, host, host.Runner, d.Files, settings, d.findSSHPorts, filtering)
	if d.OnPorts != nil {
		d.OnPorts(v, err)
	}
	if err != nil {
		return good(id, title, "not checked: "+shortErr(err))
	}
	name := func(e ports.Entry) string {
		s := strconv.Itoa(e.Port) + "/" + e.Proto
		if e.Program != "" {
			s += " (" + e.Program + ")"
		}
		return s
	}
	var items, cmds []string
	if v.Mode == "off" {
		known := d.knownPorts(ctx, set)
		for _, e := range v.Open {
			if !known[firewall.PortProto{Port: e.Port, Proto: e.Proto}] {
				items = append(items, name(e)+": not filtered by Basalith")
			}
		}
	} else {
		for _, e := range v.Blocked {
			// SSH: "firewall" and "ssh-rules"; no command: Postgres and the
			// console, which are never opened ("sockets").
			if e.Origin == ports.OriginSSH || e.Command == "" {
				continue
			}
			items = append(items, name(e)+": blocked by the firewall")
			cmds = append(cmds, e.Command)
		}
	}
	docker := len(v.Docker) > 0
	for _, e := range v.Docker {
		items = append(items, name(e)+": published by Docker, reachable from outside, not filtered by Basalith")
	}
	if len(items) == 0 {
		return good(id, title, "no other port open to everyone")
	}
	var fixes []string
	switch {
	case v.Mode == "off" && len(items) > len(v.Docker):
		// Never "stop it": the program is not Basalith's. Mode "off" is
		// the firewall module off, where "basalith firewall close" is refused.
		fixes = append(fixes, "Find the program with sudo ss -ltnup. If you do not need it reachable from the Internet, close its port in your firewall: the Basalith firewall module is off.")
	case len(cmds) == 1:
		fixes = append(fixes, "To let it in from outside, run "+cmds[0]+".")
	case len(cmds) > 1:
		fixes = append(fixes, "To let them in from outside, run "+strings.Join(cmds, " and ")+".")
	}
	if docker {
		fixes = append(fixes, "A port Docker publishes is reachable from outside: publish it on 127.0.0.1 if it must stay local.")
	}
	r := bad(id, title, strings.Join(items, "; "), strings.Join(fixes, " "))
	r.Blocking = false
	return r
}

// knownPorts: the ports Basalith knows with the firewall module off: SSH,
// the pooler, 80 with the certificate module, the cache, the kept ports,
// Postgres and, with its module, the console (the "sockets" check).
func (d HealthDeps) knownPorts(ctx context.Context, set modules.Set) map[firewall.PortProto]bool {
	tcp := func(p int) firewall.PortProto { return firewall.PortProto{Port: p, Proto: "tcp"} }
	portPostgres, portConsole := d.closedPorts()
	known := map[firewall.PortProto]bool{tcp(d.Config.PoolerPort): true, tcp(portPostgres): true}
	if set.On(modules.Console) {
		known[tcp(portConsole)] = true
	}
	if d.needsHTTP(set) {
		known[tcp(httpPort)] = true
	}
	if p := d.cachePort(set); p != 0 {
		known[tcp(p)] = true
	}
	for _, p := range d.Config.ExtraPorts {
		known[tcp(p)] = true
	}
	for _, p := range d.Config.ExtraUDPPorts {
		known[firewall.PortProto{Port: p, Proto: "udp"}] = true
	}
	if ssh, err := d.sshPorts(ctx); err == nil {
		for _, p := range ssh {
			known[tcp(p)] = true
		}
	}
	return known
}

// --- firewall --------------------------------------------------------------

// expectedPorts: the ports the firewall must let in, other than SSH, with
// what they are: the pooler, 80 with the certificate module, the cache with
// its module, the list.
func (d HealthDeps) expectedPorts(set modules.Set) (ports []int, what map[int]string) {
	what = map[int]string{d.Config.PoolerPort: "the pooler port"}
	ports = []int{d.Config.PoolerPort}
	if d.needsHTTP(set) {
		what[httpPort] = "port 80 (certificate renewal)"
		ports = append(ports, httpPort)
	}
	if p := d.cachePort(set); p != 0 {
		if _, dup := what[p]; !dup {
			what[p] = "the cache port"
			ports = append(ports, p)
		}
	}
	for _, p := range d.Config.ExtraPorts {
		if _, dup := what[p]; !dup {
			what[p] = "a port from the list"
			ports = append(ports, p)
		}
	}
	sort.Ints(ports)
	return ports, what
}

func (d HealthDeps) checkFirewall(ctx context.Context, set modules.Set) hostcheck.Result {
	const id, title = "firewall", "Firewall"
	if !set.On(modules.Firewall) {
		return good(id, title, "disabled: managed outside Basalith")
	}
	ssh, err := d.sshPorts(ctx)
	if err != nil || len(ssh) == 0 {
		return bad(id, title, "SSH ports not found", "Check that sshd is listening (sudo ss -tlnp | grep sshd), then run sudo basalith doctor again.")
	}
	mode, err := firewall.Mode(ctx, d.Runner)
	if err != nil {
		var fe *firewall.Error
		if errors.As(err, &fe) {
			return bad(id, title, fe.Cause, fe.Fix)
		}
		return bad(id, title, shortErr(err), "Check the firewall (sudo ufw status), then run sudo basalith doctor again.")
	}

	ports, what := d.expectedPorts(set)
	udp := slices.Compact(slices.Sorted(slices.Values(d.Config.ExtraUDPPorts)))
	var open, restricted, udpOpen, udpRestricted map[int]bool
	var where, reload string
	if mode == "ufw" {
		where, reload = "UFW", "Run sudo ufw allow %d/tcp."
		res, err := d.run(ctx, "ufw", "status")
		if err != nil {
			return bad(id, title, "UFW is not responding", "Check UFW (sudo ufw status), then run sudo basalith doctor again.")
		}
		open, restricted = ufwCoverage(string(res.Stdout), append(slices.Clone(ssh), ports...))
		udpOpen, udpRestricted = ufwCoverageProto(string(res.Stdout), udp, "udp")
	} else {
		where, reload = "the inet basalith table", "Run sudo systemctl restart basalith-firewall.service, or run sudo basalith install again."
		res, err := d.run(ctx, "nft", "-n", "list", "table", "inet", "basalith")
		if err != nil {
			return bad(id, title, "the inet basalith table is missing: the server is not filtered",
				"Run sudo systemctl restart basalith-firewall.service, or run sudo basalith install again.")
		}
		open = nftPorts(string(res.Stdout))
		udpOpen = nftUDPPorts(string(res.Stdout))
	}

	var probs []string
	var fixes []string
	// nftables: an SSH port missing from the table is the "ssh-rules" check
	// (reported once, with refresh); with UFW, SSH stays checked here.
	sshOpen := true
	for _, p := range ssh {
		if open[p] {
			continue
		}
		sshOpen = false
		if mode == "ufw" {
			probs = append(probs, fmt.Sprintf("SSH port %d is not accepted by %s", p, where))
			fixes = append(fixes, "Do not close your SSH session: add the rule first. "+fixFor(mode, reload, p))
		}
	}
	var limited []string
	for _, p := range ports {
		switch {
		case !open[p]:
			probs = append(probs, fmt.Sprintf("%s (%d) is not open in %s", what[p], p, where))
			fixes = append(fixes, fixFor(mode, reload, p))
		case restricted[p]:
			limited = append(limited, strconv.Itoa(p))
		}
	}
	shown := firewall.JoinPorts(ports)
	for _, p := range udp {
		switch {
		case !udpOpen[p]:
			probs = append(probs, fmt.Sprintf("a UDP port from the list (%d/udp) is not open in %s", p, where))
			if mode == "ufw" {
				fixes = append(fixes, fmt.Sprintf("Run sudo ufw allow %d/udp.", p))
			} else {
				fixes = append(fixes, reload)
			}
		case udpRestricted[p]:
			limited = append(limited, strconv.Itoa(p)+"/udp")
		}
		shown += fmt.Sprintf(", %d/udp", p)
	}
	if len(probs) > 0 {
		return bad(id, title, strings.Join(probs, "; "), strings.Join(dedup(fixes), " "))
	}
	detail := where + " active, " + shown + " open"
	if sshOpen {
		detail = where + " active, SSH and " + shown + " open"
	}
	if len(limited) > 0 {
		// A rule of yours, limited to a source: it counts, it is up to you to
		// know whether it is enough.
		detail += "; " + strings.Join(limited, ", ") + " limited by your rule (source, interface or destination)"
	}
	return good(id, title, detail)
}

// checkSSHRules compares the SSH ports sshd uses with those the loaded
// table lets in: a missing one is a blocking failure (an SSH session on it is
// cut), fixed by "basalith firewall refresh". Only real ports count: a guess
// (FindSSHPorts found false) is never a failure. Not checked with the
// firewall module off (not Basalith's) or UFW active (SSH stays with the
// user's UFW rules, see the "firewall" check).
func (d HealthDeps) checkSSHRules(ctx context.Context, set modules.Set) hostcheck.Result {
	const id, title = "ssh-rules", "SSH in the firewall"
	if !set.On(modules.Firewall) {
		return good(id, title, "not checked: the firewall is managed outside Basalith")
	}
	mode, err := firewall.Mode(ctx, d.Runner)
	if err != nil {
		return good(id, title, "not checked: the firewall mode could not be read (see Firewall)")
	}
	if mode == "ufw" {
		return good(id, title, "not checked: with UFW, SSH stays with your UFW rules (see Firewall)")
	}
	ssh, found, err := d.findSSHPorts(ctx)
	if err != nil || !found {
		return good(id, title, "not checked: the SSH ports sshd uses were not found")
	}
	res, err := d.run(ctx, "nft", "-n", "list", "table", "inet", "basalith")
	if err != nil {
		return good(id, title, "not checked: the inet basalith table is not loaded (see Firewall)")
	}
	open := nftPorts(string(res.Stdout))
	var missing []int
	for _, p := range ssh {
		if !open[p] {
			missing = append(missing, p)
		}
	}
	if len(missing) > 0 {
		return bad(id, title, "sshd listens on "+firewall.JoinPorts(missing)+", which the firewall does not let in",
			"Run sudo basalith firewall refresh.")
	}
	return good(id, title, "the firewall lets in every port sshd listens on ("+firewall.JoinPorts(ssh)+")")
}

func fixFor(mode, reload string, port int) string {
	if mode == "ufw" {
		return fmt.Sprintf(reload, port)
	}
	return reload
}

// nftPorts reads the "tcp dport … accept" ports of an "nft list table".
func nftPorts(out string) map[int]bool { return firewall.AcceptPorts(out, "tcp") }

// nftUDPPorts reads the "udp dport … accept" ports of an "nft list table".
func nftUDPPorts(out string) map[int]bool { return firewall.AcceptPorts(out, "udp") }

// ufwPorts reads "ufw status" (in the C locale): the ports that an ALLOW
// or LIMIT rule covers, commented "basalith" or not (an identical rule of
// the user is enough). The "OpenSSH" profile is port 22.
func ufwPorts(out string) map[int]bool {
	open, _ := ufwCoverage(out, nil)
	return open
}

// ufwCoverage is ufwPorts, and also says which ports are only covered
// by limited rules: to a source, to an interface ("22 on
// tailscale0") or to a destination address. A rule on all the ports
// ("Anywhere on tailscale0") covers all the ports.
func ufwCoverage(out string, each []int) (open, restricted map[int]bool) {
	return ufwCoverageProto(out, each, "tcp")
}

// ufwCoverageProto is ufwCoverage for proto, "tcp" or "udp": "N/proto" and
// "N" (both protocols) count; the SSH profiles only in tcp.
func ufwCoverageProto(out string, each []int, proto string) (open, restricted map[int]bool) {
	open, all := map[int]bool{}, map[int]bool{}
	for _, line := range strings.Split(out, "\n") {
		to, iface, toAll, from, ok := ufwAllowIn(line)
		if !ok {
			continue
		}
		var ports []int
		switch {
		case to == "OpenSSH" || to == "SSH":
			if proto != "tcp" {
				continue
			}
			ports = []int{22}
		case to == "Anywhere":
			ports = each
		default:
			p, err := strconv.Atoi(strings.TrimSuffix(to, "/"+proto))
			if err != nil {
				continue // range, list, other profile or other protocol
			}
			ports = []int{p}
		}
		for _, p := range ports {
			open[p] = true
			if iface == "" && toAll && from == "Anywhere" {
				all[p] = true
			}
		}
	}
	restricted = map[int]bool{}
	for p := range open {
		if !all[p] {
			restricted[p] = true
		}
	}
	return open, restricted
}

// ufwAllowIn reads a line of "ufw status" that lets traffic in (ALLOW or
// LIMIT, IN or with no direction): "22/tcp (v6) on tailscale0   ALLOW IN
// Anywhere (v6) # comment". to is the port or the profile, iface
// the interface, toAll false if the rule targets a destination address
// ("100.64.0.1 22/tcp"), from the source without "(v6)".
func ufwAllowIn(line string) (to, iface string, toAll bool, from string, ok bool) {
	body, _, _ := strings.Cut(line, "#")
	f := strings.Fields(body)
	ai := slices.IndexFunc(f, func(s string) bool { return s == "ALLOW" || s == "LIMIT" })
	if ai < 1 {
		return "", "", false, "", false
	}
	dst := slices.DeleteFunc(slices.Clone(f[:ai]), func(s string) bool { return s == "(v6)" })
	if k := slices.Index(dst, "on"); k >= 0 && k+1 < len(dst) {
		iface, dst = dst[k+1], dst[:k]
	}
	rest := f[ai+1:]
	if len(rest) > 0 && (rest[0] == "OUT" || rest[0] == "FWD") {
		return "", "", false, "", false // outgoing or routing: opens nothing inbound
	}
	if len(rest) > 0 && rest[0] == "IN" {
		rest = rest[1:]
	}
	from = strings.Join(slices.DeleteFunc(slices.Clone(rest), func(s string) bool { return s == "(v6)" }), " ")
	switch len(dst) {
	case 1:
		return dst[0], iface, true, from, true
	case 2:
		return dst[1], iface, false, from, true
	}
	return "", "", false, "", false
}

// --- fail2ban ----------------------------------------------------------------

func (d HealthDeps) checkFail2ban(ctx context.Context, set modules.Set) hostcheck.Result {
	const id, title = "fail2ban", "fail2ban"
	if !set.On(modules.Protection) {
		return good(id, title, "disabled")
	}
	jails := []string{guard.PoolerJail}
	detail := "the " + guard.PoolerJail + " jail watches port " + strconv.Itoa(d.Config.PoolerPort)
	if set.On(modules.Cache) {
		jails = append(jails, guard.CacheJail)
		detail += ", the " + guard.CacheJail + " jail port " + strconv.Itoa(d.Config.CachePort)
	}
	for _, jail := range jails {
		if _, err := d.run(ctx, "fail2ban-client", "status", jail); err != nil {
			return bad(id, title, "the "+jail+" jail is not responding",
				"Run sudo systemctl restart fail2ban, then sudo fail2ban-client status "+jail+"; if the jail is missing, run sudo basalith install again.")
		}
	}
	return good(id, title, detail)
}

// --- backups -------------------------------------------------------------

// systemDB is the console database, backed up like the projects.
const systemDB = "basalith"

// databases returns the databases whose backup is expected and the folders of
// BackupDir that match no project. Databases is the list of the
// engine's projects: nil means "list unknown", and the folders
// present then count as expected.
func (d HealthDeps) databases() (expected, extras []string, err error) {
	all, err := backup.ListAll(d.Config.BackupDir)
	if err != nil {
		return nil, nil, err
	}
	set := map[string]bool{systemDB: true}
	for _, n := range d.Databases {
		set[n] = true
	}
	for _, b := range all {
		switch {
		case d.Databases == nil:
			set[b.DB] = true
		case !set[b.DB] && !slices.Contains(extras, b.DB):
			extras = append(extras, b.DB)
		}
	}
	for n := range set {
		expected = append(expected, n)
	}
	sort.Strings(expected)
	sort.Strings(extras)
	return expected, extras, nil
}

// installStep7At returns the date of the end of step 7 (backups).
func (d HealthDeps) installStep7At() (time.Time, bool) {
	st, err := Load(d.Files, StatePath)
	if err != nil {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339, st.Done["7"])
	return t, err == nil
}

// checkBackups returns the result of the backups (databases and timer) and, if
// there are folders without a project, a non blocking information line. Without
// the module, a non blocking remark.
func (d HealthDeps) checkBackups(set modules.Set, st stable, t Thresholds) []hostcheck.Result {
	const id, title = "backups", "Backups"
	if !set.On(modules.Backups) {
		r := bad(id, title, "backups disabled", "To enable them again: sudo basalith module enable backups.")
		r.Blocking = false
		return []hostcheck.Result{r}
	}
	fix := "Run sudo basalith backup run, then look at sudo journalctl -u basalith-backup -n 50."
	timer := st.issues(backupUnits)
	dbs, extras, err := d.databases()
	if err != nil {
		readErr := "cannot read " + d.Config.BackupDir + ": " + shortErr(err)
		r := bad(id, title, strings.Join(append(slices.Clone(timer.details), readErr), "; "),
			strings.Join(append(timer.fixes, fix), " "))
		if len(timer.names) > 0 {
			// The read error is named apart, by its message (the key
			// "backups|..." of a binary from before the modules): a timer
			// already known as failing does not hide a new error.
			r.Failures = append(slices.Clone(timer.names), readErr)
			r.FailureDetails = append(slices.Clone(timer.details), readErr)
			r.Absent = timer.absent
		}
		return []hostcheck.Result{r}
	}
	now := d.now()
	// Right after the installation, the first backup is at 3:00.
	grace := false
	if at, ok := d.installStep7At(); ok && now.Sub(at) < t.BackupMaxAge {
		grace = true
	}
	probs, failed := slices.Clone(timer.details), slices.Clone(timer.names)
	details := slices.Clone(timer.details)
	var firsts []string
	var oldest time.Duration
	for _, db := range dbs {
		problem := func(detail string) {
			probs = append(probs, detail)
			failed = append(failed, db)
			details = append(details, detail)
		}
		b, found, err := backup.Latest(d.Config.BackupDir, db)
		// A project created since its last night (MarkCreated): its first
		// backup is still to come, and an older backup in its folder belongs
		// to a deleted project of the same name. An unreadable marker counts
		// as none: it never hides a failure.
		created, isNew, _ := backup.CreatedAt(d.Config.BackupDir, db)
		isNew = isNew && now.Sub(created) < t.BackupMaxAge && (!found || b.Time.Before(created))
		switch {
		case err != nil:
			problem(db + ": cannot read (" + shortErr(err) + ")")
		case isNew:
			firsts = append(firsts, db+": first backup tonight at 3:00")
		case !found && grace:
			firsts = append(firsts, db+": first backup tonight at 3:00")
		case !found:
			problem(db + ": no backup")
		case now.Sub(b.Time) > t.BackupMaxAge:
			problem(fmt.Sprintf("%s: last backup %s ago", db, FormatAge(now.Sub(b.Time))))
		default:
			if age := now.Sub(b.Time); age > oldest {
				oldest = age
			}
		}
	}
	var res hostcheck.Result
	switch {
	case len(probs) > 0:
		fixes := timer.fixes
		if len(probs) > len(timer.details) {
			fixes = append(fixes, fix)
		}
		res = bad(id, title, strings.Join(append(probs, firsts...), "; "), strings.Join(fixes, " "))
		res.Failures, res.FailureDetails, res.Absent = failed, details, timer.absent
	case len(firsts) > 0:
		// Expected, not a breakdown: non blocking.
		res = good(id, title, strings.Join(firsts, "; "))
	default:
		res = good(id, title, fmt.Sprintf("%d database(s), the oldest backup is %s old", len(dbs), FormatAge(oldest)))
	}
	out := []hostcheck.Result{res}
	if len(extras) > 0 {
		out = append(out, good("backups-orphans", "Old backups",
			"folders without a project (project deleted?): "+strings.Join(extras, ", ")+"; the rotation cleans them up, nothing to do"))
	}
	return out
}

// FormatAge writes "5 h" or "3 days".
func FormatAge(a time.Duration) string {
	if a < 0 {
		a = 0
	}
	if h := int(a / time.Hour); h < 48 {
		return fmt.Sprintf("%d h", h)
	}
	return fmt.Sprintf("%d days", int(a/(24*time.Hour)))
}

// --- disk ----------------------------------------------------------------

func (d HealthDeps) checkDisk(t Thresholds) hostcheck.Result {
	const id, title = "disk", "Disk"
	// The item is named: --allow-unhealthy does not compare the rounded
	// percentage, which the update itself moves (backups, image).
	named := func(r hostcheck.Result) hostcheck.Result {
		r.Failures = []string{"/var/lib"}
		return r
	}
	free, err := d.freePercent("/var/lib")
	if err != nil {
		return named(bad(id, title, "disk space unreadable: "+shortErr(err), "Run df -h /var/lib to see it."))
	}
	// No docker image prune: it would delete the user's images too.
	// Basalith already removes its old PgBouncer images; its Postgres
	// and Valkey images are pinned and in use.
	const fix = "Free up space: sudo journalctl --vacuum-size=200M for the whole system journal, a shorter backup retention (BASALITH_BACKUP_RETENTION_DAYS), or enlarge the disk at your hosting provider."
	switch {
	case free < t.DiskMinFreePercent:
		return named(bad(id, title, fmt.Sprintf("%.0f%% free on /var/lib (more than %.0f%% needed)", free, t.DiskMinFreePercent), fix))
	case free < t.DiskWarnFreePercent:
		// Filling up: a note, which neither blocks an install or an
		// update nor makes doctor fail.
		r := named(bad(id, title, fmt.Sprintf("%.0f%% free on /var/lib: the disk is filling up", free), fix))
		r.Blocking = false
		return r
	}
	return good(id, title, fmt.Sprintf("%.0f%% free on /var/lib", free))
}

// --- DNS -------------------------------------------------------------------

// checkAddress replaces the DNS check when there is no domain.
func (d HealthDeps) checkAddress(ctx context.Context) hostcheck.Result {
	r := d.Host.Address(ctx, net.ParseIP(d.Config.PublicHost))
	r.Fix = doctorFix(r.Fix)
	return r
}

// domainNote is the reminder shown in IP mode: a note, never a failure that
// blocks (so no alert and no refused update).
func domainNote() hostcheck.Result {
	return hostcheck.Result{ID: "domain", Title: "Domain", Status: hostcheck.Failed,
		Detail: "none: connections are encrypted, but applications cannot verify this server",
		Fix:    "Add a domain: console, Server > Domain, or sudo basalith domain set <domain>."}
}

func (d HealthDeps) checkDNS(ctx context.Context) hostcheck.Result {
	r := d.Host.DNS(ctx, d.Config.PublicHost)
	r.Fix = doctorFix(r.Fix)
	return r
}

func dedup(xs []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, x := range xs {
		if !seen[x] {
			seen[x] = true
			out = append(out, x)
		}
	}
	return out
}

// FormatDate writes "Feb 8, 2027", in UTC (see englishDate).
func FormatDate(t time.Time) string {
	return englishDate(t) + ", " + strconv.Itoa(t.UTC().Year())
}

// FormatDays writes "1 day" or "9 days"; less than a day is written "less
// than a day".
func FormatDays(n int) string {
	switch {
	case n < 1:
		return "less than a day"
	case n == 1:
		return "1 day"
	}
	return strconv.Itoa(n) + " days"
}

// --- summary state (basalith status) -------------------------------------

// Overview is what "basalith status" reads in addition to the Health results:
// the end of the certificate, the last backup and the active modules. The
// services, themselves, are read from the Health results (no
// more commands).
type Overview struct {
	// CertUntil is the end of validity of the certificate (zero: unreadable).
	CertUntil time.Time
	// CertFingerprint: fingerprint of the self-signed certificate (empty when
	// the certificate is not self-signed).
	CertFingerprint string
	// LastBackup is the most recent backup, all databases (zero: none).
	LastBackup time.Time
	Version    string
	// Modules: the active modules, from basalith.conf.
	Modules modules.Set
}

// Summarize reads the certificate and the backups on disk. It never returns
// an error: what it cannot read stays empty, and "basalith
// doctor" says why.
func Summarize(_ context.Context, d HealthDeps) Overview {
	ov := Overview{Version: d.Version, Modules: d.modules()}
	if t, err := d.certNotAfter(); err == nil {
		ov.CertUntil = t
	}
	if src := servedSource(d.Files); src == SourceSelfSigned || src == SourceSelfSignedPending {
		if data, err := d.Files.Read(poolersetup.CertFile); err == nil {
			ov.CertFingerprint, _ = certself.Fingerprint(data)
		}
	}
	if all, err := backup.ListAll(d.Config.BackupDir); err == nil {
		for _, b := range all {
			if b.Time.After(ov.LastBackup) {
				ov.LastBackup = b.Time
			}
		}
	}
	return ov
}

// doctorFix rewrites the DNS actions of the installer, which end with "press
// Enter", for doctor.
func doctorFix(fix string) string {
	return strings.ReplaceAll(fix, "press Enter", "run sudo basalith doctor again")
}
