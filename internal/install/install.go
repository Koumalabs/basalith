// Package install is the orchestrator of "basalith install": the
// preliminary checks, then the 8 idempotent steps, their state kept
// for resuming, and the events sent to the interface.
package install

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shirou/gopsutil/v4/mem"

	"github.com/basalith/basalith/internal/acme"
	"github.com/basalith/basalith/internal/auth"
	"github.com/basalith/basalith/internal/cache"
	"github.com/basalith/basalith/internal/cachesetup"
	"github.com/basalith/basalith/internal/config"
	"github.com/basalith/basalith/internal/engine"
	"github.com/basalith/basalith/internal/firewall"
	"github.com/basalith/basalith/internal/hostcheck"
	"github.com/basalith/basalith/internal/modules"
	"github.com/basalith/basalith/internal/pgsetup"
	"github.com/basalith/basalith/internal/poolersetup"
	"github.com/basalith/basalith/internal/poolsettings"
	"github.com/basalith/basalith/internal/ports"
	"github.com/basalith/basalith/internal/store"
	"github.com/basalith/basalith/internal/system"
)

// DefaultPoolerPort is the default pooler port.
const DefaultPoolerPort = 6432

// minPasswordRunes is the minimum length of the administrator password.
const minPasswordRunes = auth.MinPasswordRunes

var errAdminExists = store.ErrAdminExists

// Inputs are the user's choices, given by the options or
// the interface. basalith.conf is the source of truth: an empty, zero or nil choice means
// "not given", and the value of the file (or the default) is kept;
// a given choice wins and is written to the file.
type Inputs struct {
	Domain, Email, AdminEmail string
	// IP is the public IP address of the server, used when there is no domain.
	// After normalize, Domain holds the resolved host: the domain if given,
	// otherwise the IP; both are empty until prepare fills in the detected IP.
	IP string
	// adminEmailCopied: AdminEmail was not given, normalize copied
	// Email into it; a copy does not replace a distinct administrator email
	// already written in basalith.conf (mergeSettings).
	adminEmailCopied bool
	// AdminPassword is never written to disk.
	AdminPassword string
	PoolerPort    int
	PostgresPort  int
	ConsolePort   int
	// Without: the modules to disable; the others keep the state of the file.
	Without []modules.Name
	// With: the modules to enable (checked in the interface), even when off in
	// the file; Without wins over a module given in both.
	With []modules.Name
	// CertFile and KeyFile: the provided certificate (certificate module disabled).
	CertFile, KeyFile string
	// ExtraPorts: the ports to open in addition; non nil, it replaces the list
	// of the file.
	ExtraPorts []int
	// ClosePorts: the ports listening when the Basalith table starts
	// filtering that the user chose to close (KeepCandidates); every other
	// candidate is added to the extra lists and stays open.
	ClosePorts []firewall.PortProto
	// UseTailscale is always a choice made (options, question or resume).
	UseTailscale bool
	// AutoReboot: --auto-reboot, --no-auto-reboot or the answer to the
	// question; nil keeps the value of basalith.conf (off on a new install).
	AutoReboot *bool
	// ACMEDirectory and ACMECACert replace Let's Encrypt (tests, Pebble).
	ACMEDirectory string
	ACMECACert    []byte
}

// Summary is the summary shown at the end.
type Summary struct {
	Elapsed                                                  time.Duration
	SSHCommand, ConsoleURL, TailscaleURL, AdminEmail, LogDir string
	AdminExisted                                             bool
	// Filled by Reconcile (update): what was restarted, so that
	// the caller can say it. Run leaves them at their zero value.
	// PoolerRecreated: PgBouncer was running on another image and was recreated
	// (a few seconds of refused connections).
	PostgresRestarted, PostgresRecreated, PoolerRecreated, StatementsReset bool
	// PostgresPaused: PgBouncer held its clients during the restart or the
	// recreation of Postgres (they waited, none was refused).
	PostgresPaused bool
	// Downtime: measured cut of Postgres and the pooler (sum of the two,
	// pgsetup.Result.Downtime and poolersetup.Result.Downtime); zero without a
	// restart.
	Downtime time.Duration
	// CacheKeys, CacheWhy, CacheDowntime: what became of the keys of a Valkey
	// that was restarted (Keys, Why and Downtime of cachesetup.Result).
	CacheKeys, CacheWhy string
	CacheDowntime       time.Duration
	// Restarted: the systemd units restarted in a reconcile.
	Restarted []string
	// ProvidedCert: the certificate module is disabled; the end of
	// the installation shows ProvidedCertLines.
	ProvidedCert bool
	// ConsoleOff: the console module is disabled; no tunnel, no address,
	// no account is given.
	ConsoleOff bool
	// NoAdmin: the console is active but has no administrator account
	// (no password given): the end says how to create it.
	NoAdmin bool
	// CertFingerprint: SHA-256 fingerprint of the self-signed certificate (IP
	// mode); empty otherwise.
	CertFingerprint string
	// UnprovenAddress: the IP address the server was installed with when it
	// is on no network interface (behind NAT): nothing proved that it reaches
	// this server, the end says so (AddressUnprovenLine). Empty otherwise.
	UnprovenAddress string
	// PrivateAddress: the IP address the server was installed with when it
	// is private (local network, VPN): the end says who can connect
	// (AddressPrivateLine). Empty otherwise.
	PrivateAddress string
	// AutoReboot: AutoRebootOn or AutoRebootOff, what the updates module does
	// when Ubuntu asks for a restart; empty when the module is off.
	AutoReboot string
	// AlertsOff: the alerts module is off at the end of the run; the end
	// prints AlertsOffer (one line, nothing is asked).
	AlertsOff bool
	// Memory: what Postgres and the cache take, "Postgres memory: 1.0 GB
	// (shared buffers), cache: 410 MB" (no cache part with the module off);
	// empty when the memory could not be measured.
	Memory string
}

// AlertsOffer is the last line of the summary when the alerts module is off.
const AlertsOffer = "Get told when something breaks: sudo basalith alerts configure telegram (or discord), then sudo basalith module enable alerts."

// The value of the "Automatic restart" line at the end of the installation.
const (
	AutoRebootOn  = "on · at night, after the security updates"
	AutoRebootOff = "off · Basalith tells you when Ubuntu asks for one"
)

// AddressUnprovenLine is the line at the end of the installation when the IP
// address is on no network interface of this server.
func AddressUnprovenLine(ip string) string {
	return "Nothing proves that " + ip + " reaches this server (it is on no network interface, normal behind NAT): test a connection from your computer."
}

// AddressPrivateLine is the line at the end of the installation when the IP
// address is private.
func AddressPrivateLine(ip string) string {
	return "Only machines on the same local network or VPN can connect: " + ip + " is a private address."
}

// Installer installs Basalith on the machine.
type Installer struct {
	Runner system.Runner
	Files  system.Files
	Host   hostcheck.Host
	// Version is that of the binary: it names the PgBouncer image.
	Version string
	// Now is time.Now when it is nil.
	Now func() time.Time
	// Events receives the events; nil: none. Sending blocks (unless
	// the context is canceled): the interface must read the channel.
	Events chan<- Event
	// Log receives the course of the installation (install.log), with no secret;
	// nil: nothing. The command runner writes to it on its own.
	Log io.Writer
	// AlertChannels gives the configured alert channels, copied into
	// modules.json; nil or on error: no channel.
	AlertChannels func() ([]string, error)
	// Lock takes the lock shared with upgrade and uninstall (upgrade.FileLock)
	// for "module enable|disable"; nil: no lock (tests).
	Lock func() (func(), error)

	hooks hooks
}

// hooks are the calls that leave the machine (network, database,
// running binary); the tests replace them. Zero: the real ones.
type hooks struct {
	obtain      func(ctx context.Context, o acme.Options, domain string) (certPEM, keyPEM []byte, notAfter time.Time, err error)
	reachable   func(ctx context.Context, o acme.Options, domain string) error
	sshProbe    func(port int) func(ctx context.Context) error
	bootstrap   func(ctx context.Context, adminDSN string, secrets engine.Secrets) error
	pooler      func(ctx context.Context, r system.Runner, f system.Files, c poolersetup.Config, authPassword, adminPassword string, uid, gid int) (poolersetup.Result, error)
	createAdmin func(ctx context.Context, adminDSN, email, password string) error
	// hasAdmin says whether the console database has at least one account.
	hasAdmin func(ctx context.Context, adminDSN string) (bool, error)
	// repoint rewrites the projects.ini aliases to the Postgres port and
	// returns the number of lines rewritten.
	repoint func(ctx context.Context, cfg config.Config) (int, error)
	// reload makes PgBouncer read its certificate again (RELOAD, no downtime).
	reload     func(ctx context.Context, adminDSN string) error
	selfBinary func() ([]byte, error)
	getenv     func(string) string
	// poolUsage reads what the pool budget counts in addition to the settings.
	poolUsage func(ctx context.Context, adminDSN string) (poolsettings.Usage, error)
	// applyPooler rewrites the pgbouncer.ini settings and makes them reload.
	applyPooler func(ctx context.Context, f system.Files, iniPath, adminDSN string, s poolersetup.PoolSettings) error
	// pauser holds the clients of Postgres while it restarts (PgBouncer in
	// pause).
	pauser func(r system.Runner, f system.Files) pgsetup.Pauser
	// setMax changes max_connections and restarts Postgres.
	setMax func(ctx context.Context, r system.Runner, f system.Files, t pgsetup.Tuning, superPassword string, p pgsetup.Pauser) (pgsetup.MaxResult, error)
	// cache installs or updates Valkey (cachesetup.Ensure), removeCache
	// deletes its container (cachesetup.Remove), reloadCache makes it read
	// its certificate again (cachesetup.Reload).
	cache       func(ctx context.Context, r system.Runner, f system.Files, c cachesetup.Config, adminPassword string) (cachesetup.Result, error)
	removeCache func(ctx context.Context, r system.Runner) error
	reloadCache func(ctx context.Context, socket, adminPassword, certFile, keyFile string) error
	// login opens then closes a connection.
	login func(ctx context.Context, dsn string) error
	// cacheAdmin connects to Valkey as basalith-admin, on its socket.
	cacheAdmin func(ctx context.Context, password string) (cacheAdmin, error)
}

// withDefaults returns a copy where each missing call is the real one. The Installer
// is never modified: Checks and Run can run at the same time.
func (h hooks) withDefaults() hooks {
	if h.obtain == nil {
		h.obtain = acme.Obtain
	}
	if h.reachable == nil {
		h.reachable = acme.CheckReachable
	}
	if h.sshProbe == nil {
		h.sshProbe = firewall.DefaultProbe
	}
	if h.bootstrap == nil {
		h.bootstrap = bootstrapAuthRole
	}
	if h.pooler == nil {
		h.pooler = poolersetup.Ensure
	}
	if h.pauser == nil {
		h.pauser = func(r system.Runner, f system.Files) pgsetup.Pauser { return poolersetup.NewPauser(r, f) }
	}
	if h.createAdmin == nil {
		h.createAdmin = createAdmin
	}
	if h.repoint == nil {
		h.repoint = repointAliases
	}
	if h.reload == nil {
		h.reload = poolersetup.Reload
	}
	if h.hasAdmin == nil {
		h.hasAdmin = hasAdmin
	}
	if h.selfBinary == nil {
		h.selfBinary = selfBinary
	}
	if h.getenv == nil {
		h.getenv = os.Getenv
	}
	if h.poolUsage == nil {
		h.poolUsage = engine.PoolUsageAt
	}
	if h.applyPooler == nil {
		h.applyPooler = poolersetup.ApplySettings
	}
	if h.setMax == nil {
		h.setMax = pgsetup.SetMaxConnections
	}
	if h.cache == nil {
		h.cache = cachesetup.Ensure
	}
	if h.removeCache == nil {
		h.removeCache = cachesetup.Remove
	}
	if h.reloadCache == nil {
		h.reloadCache = cachesetup.Reload
	}
	if h.login == nil {
		h.login = login
	}
	if h.cacheAdmin == nil {
		h.cacheAdmin = func(ctx context.Context, password string) (cacheAdmin, error) {
			return cache.Dial(ctx, cachesetup.Socket, password)
		}
	}
	return h
}

// repointAliases points the migration aliases to the Postgres port of cfg.
func repointAliases(ctx context.Context, cfg config.Config) (int, error) {
	return engine.NewPgBouncerPooler(cfg.PgBouncerProjectsFile, cfg.PoolerAdminDSN, cfg.BackendHost, cfg.BackendPort).Repoint(ctx)
}

func bootstrapAuthRole(ctx context.Context, adminDSN string, secrets engine.Secrets) error {
	pool, err := pgxpool.New(ctx, adminDSN)
	if err != nil {
		return errors.New("cannot connect to Postgres (invalid administrator DSN)")
	}
	defer pool.Close()
	return engine.Bootstrap(ctx, pool, secrets)
}

func createAdmin(ctx context.Context, adminDSN, email, password string) error {
	s, err := store.Open(ctx, adminDSN)
	if err != nil {
		return err
	}
	defer s.Close()
	return s.CreateAdmin(ctx, email, password)
}

func hasAdmin(ctx context.Context, adminDSN string) (bool, error) {
	s, err := store.Open(ctx, adminDSN)
	if err != nil {
		return false, err
	}
	defer s.Close()
	return s.HasAdmin(ctx)
}

func selfBinary() ([]byte, error) {
	p, err := os.Executable()
	if err != nil {
		return nil, err
	}
	return os.ReadFile(p)
}

func (i *Installer) now() time.Time {
	if i.Now != nil {
		return i.Now()
	}
	return time.Now()
}

func (i *Installer) version() string {
	if i.Version == "" {
		return "dev"
	}
	return i.Version
}

func (i *Installer) emit(ctx context.Context, e Event) {
	if i.Events == nil {
		return
	}
	select {
	case i.Events <- e:
	case <-ctx.Done():
	}
}

func (i *Installer) logf(format string, a ...any) {
	if i.Log != nil {
		fmt.Fprintf(i.Log, format+"\n", a...)
	}
}

// ram returns the total RAM of the machine.
func (i *Installer) ram() (uint64, error) {
	if i.Host.Resources != nil {
		_, ram, _, _, err := i.Host.Resources()
		return ram, err
	}
	vm, err := mem.VirtualMemory()
	if err != nil {
		return 0, err
	}
	return vm.Total, nil
}

// memoryFloor is the smallest base measured at a first install on a busy
// server.
const memoryFloor uint64 = 512 << 20

// postgresStep is the number of the Postgres step: done, Postgres was sized.
const postgresStep = 4

// memAvailable returns the memory available to new programs (MemAvailable).
func (i *Installer) memAvailable() (uint64, error) {
	if i.Host.MemAvailable != nil {
		return i.Host.MemAvailable()
	}
	vm, err := mem.VirtualMemory()
	if err != nil {
		return 0, err
	}
	return vm.Available, nil
}

// measureBase measures the base of a first install: the total RAM on an
// almost empty server (80 % of it or more available), otherwise what is
// available, 512 MiB at least. The free memory unreadable: the total RAM,
// as before. total is the RAM measured.
func (i *Installer) measureBase() (base, total uint64, err error) {
	if total, err = i.ram(); err != nil {
		return 0, 0, err
	}
	avail, err := i.memAvailable()
	if err != nil {
		i.logf("   free memory unreadable (%s): Postgres is sized from the total RAM", shortErr(err))
		return total, total, nil
	}
	if avail >= total/10*8 {
		return total, total, nil
	}
	return min(max(avail, memoryFloor), total), total, nil
}

// memoryBase returns the memory, in bytes, Postgres and the cache are sized
// from: BASALITH_POSTGRES_MEMORY when set (at most the total RAM); otherwise the base recorded at
// the first install; otherwise, Postgres already sized (an installation
// that recorded none: an earlier version, or a dedicated server), the total
// RAM as before; otherwise (first install) the measure of measureBase.
// Read only: stepPostgres records the measure (recordMemoryBase).
func (i *Installer) memoryBase(st State, set config.Settings) (uint64, error) {
	if set.PostgresMemory > 0 {
		// Never beyond the machine: shared_buffers past the RAM keeps
		// Postgres from starting (a "20G" typo on an 8 GB server).
		want := uint64(set.PostgresMemory)
		total, err := i.ram()
		if err != nil || want <= total {
			return want, nil
		}
		i.logf("   %s (%s) is more than this machine's memory (%s): Basalith uses %s.", config.KeyPostgresMemory, sizeText(want), sizeText(total), sizeText(total))
		return total, nil
	}
	if st.Installed != nil && st.Installed.MemoryBase > 0 {
		return st.Installed.MemoryBase, nil
	}
	if st.IsDone(postgresStep) {
		return i.ram()
	}
	base, _, err := i.measureBase()
	return base, err
}

// RAMGo returns the memory Postgres is sized from, in GB, written as in the
// steps ("7.8"): that of memoryBase when the state and basalith.conf read,
// the total RAM otherwise.
func (i *Installer) RAMGo() (string, error) {
	if b, err := i.base(); err == nil {
		if set, err := parseSettings(withLegacy(b.conf, b.st)); err == nil {
			if base, err := i.memoryBase(b.st, set); err == nil {
				return formatGo(base), nil
			}
		}
	}
	ram, err := i.ram()
	if err != nil {
		return "", err
	}
	return formatGo(ram), nil
}

// alertChannels calls AlertChannels; nil or on error: no channel.
func (i *Installer) alertChannels() []string {
	if i.AlertChannels == nil {
		return nil
	}
	ch, err := i.AlertChannels()
	if err != nil {
		i.logf("alert channels unreadable: no channel copied into %s", modules.ViewPath)
		return nil
	}
	return ch
}

// Saved returns the choices read from basalith.conf (taken from the state of an
// earlier version if missing there) and the number of steps done (0:
// no installation started). An invalid setting is not an error
// here: Preview and Run refuse it, with the options that can fix it.
func (i *Installer) Saved() (Inputs, int, error) {
	b, err := i.base()
	if err != nil {
		return Inputs{}, 0, err
	}
	s, _ := parseSettings(withLegacy(b.conf, b.st))
	in := Inputs{
		Domain: s.PublicHost, Email: s.ACMEEmail, AdminEmail: s.AdminEmail,
		PoolerPort: s.PoolerPort, UseTailscale: s.Tailscale,
	}
	return in, b.st.DoneCount(), nil
}

// DetectedIP returns the address to install with when none is given: the
// first public IP address of this server (IPv4 first), otherwise its best
// private one (local network, VPN: see hostcheck.Host.PrivateIPs), or "" if
// it has none.
func (i *Installer) DetectedIP() string {
	ifaces := i.Host.Interfaces
	if ifaces == nil {
		ifaces = net.InterfaceAddrs
	}
	if addrs, err := ifaces(); err == nil {
		if ip := firstPublic(addrs, ""); ip != "" {
			return ip
		}
	}
	if ips := i.Host.PrivateIPs(); len(ips) > 0 {
		return ips[0].String()
	}
	return ""
}

// SettingChange is a basalith.conf setting that the options change.
type SettingChange struct{ Key, Old, New string }

// ChangeLine is the line that announces a changed setting.
func ChangeLine(c SettingChange) string {
	return fmt.Sprintf("Setting changed: %s %s → %s", c.Key, c.Old, c.New)
}

// Preview says what an installation with these choices would do to the settings:
// the merged settings, those that change in basalith.conf, and what
// to know before applying.
type Preview struct {
	Settings config.Settings
	Changes  []SettingChange
	Warnings []string
}

// Preview merges basalith.conf and the choices, validates the result and says
// what changes, without writing or running anything. An invalid file, or a domain
// other than that of the installation started, returns the *StepError of Run.
func (i *Installer) Preview(in Inputs) (Preview, error) {
	b, err := i.base()
	if err != nil {
		return Preview{}, err
	}
	s, err := mergeSettings(b.conf, b.st, normalize(in), true)
	if err != nil {
		return Preview{}, err
	}
	p := Preview{Settings: s}
	if !b.exists {
		// Nothing written yet: everything is new, nothing changes.
		return p, nil
	}
	// The settings from before, even invalid: ParseSettings keeps what can be read.
	old, _ := parseSettings(withLegacy(b.conf, b.st))
	before, after := settingValues(old), settingValues(s)
	keys := make([]string, 0, len(after))
	for k := range after {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if before[k] != after[k] {
			p.Changes = append(p.Changes, SettingChange{Key: k, Old: before[k], New: after[k]})
		}
	}
	// The warnings compare with the applied ports, not with the file: a
	// manual edit of basalith.conf also changes the URLs and
	// restarts Postgres (D3).
	pooler, postgres := appliedPorts(b.conf, old)
	if pooler != s.PoolerPort && b.st.IsDone(5) {
		p.Warnings = append(p.Warnings, fmt.Sprintf("The pooler port changes from %d to %d: the app URLs change (DATABASE_URL and DIRECT_URL). Copy them again from the console once the installation is finished.", pooler, s.PoolerPort))
	}
	if postgres != s.PostgresPort && b.st.IsDone(4) {
		p.Warnings = append(p.Warnings, fmt.Sprintf("The Postgres port changes from %d to %d: Postgres will restart (a few seconds of refused connections).", postgres, s.PostgresPort))
	}
	return p, nil
}

// settingValues returns all the setting keys of s, including those that
// Put does not write at their default value (updates module, slot,
// network, pool settings): a move from off to the default value is a change.
func settingValues(s config.Settings) map[string]string {
	vals := s.Values()
	if _, ok := vals[modules.Updates.Key()]; !ok {
		vals[modules.Updates.Key()] = onOff(s.Modules.On(modules.Updates))
	}
	if _, ok := vals[config.KeyUpdatesTime]; !ok {
		vals[config.KeyUpdatesTime] = s.UpdatesHour
	}
	if _, ok := vals[config.KeyUpdatesNetwork]; !ok {
		vals[config.KeyUpdatesNetwork] = onOff(s.UpdatesNetwork)
	}
	// Compared only: Put leaves the key out of the file when off.
	if _, ok := vals[config.KeyUpdatesReboot]; !ok {
		vals[config.KeyUpdatesReboot] = onOff(s.UpdatesReboot)
	}
	for k, v := range map[string]string{
		config.KeyPoolSize: strconv.Itoa(s.Pool.PoolSize), config.KeyPoolReserve: strconv.Itoa(s.Pool.Reserve),
		config.KeyPoolMode: s.Pool.Mode, config.KeyPoolClients: strconv.Itoa(s.Pool.MaxClients),
		config.KeyPGMaxConnections: strconv.Itoa(s.Pool.MaxConnections),
	} {
		if _, ok := vals[k]; !ok {
			vals[k] = v
		}
	}
	return vals
}

// appliedPorts returns the pooler and Postgres ports applied by the
// last installation: only it (loadConf) writes the port of the pooler
// administration DSN and BASALITH_BACKEND_PORT, a manual edit
// does not touch it. Absent or unreadable: those of the settings (old).
// Preview stays command-free (the TUI calls it at each keystroke): a run
// interrupted between the writing of basalith.conf and step 5 has already warned.
func appliedPorts(conf map[string]string, old config.Settings) (pooler, postgres int) {
	pooler, postgres = old.PoolerPort, old.PostgresPort
	if u, err := url.Parse(conf["BASALITH_POOLER_ADMIN_DSN"]); err == nil {
		if n, err := strconv.Atoi(u.Port()); err == nil && n > 0 {
			pooler = n
		}
	}
	if n, err := strconv.Atoi(conf["BASALITH_BACKEND_PORT"]); err == nil && n > 0 {
		postgres = n
	}
	return pooler, postgres
}

// settings returns the settings Run would apply with these choices: those of
// basalith.conf, then the given choices (read only).
func (i *Installer) settings(in Inputs) (config.Settings, error) {
	b, err := i.base()
	if err != nil {
		return config.Settings{}, err
	}
	return mergeSettings(b.conf, b.st, normalize(in), true)
}

// baseline is what the machine keeps: the state and basalith.conf.
type baseline struct {
	st     State
	conf   map[string]string
	exists bool // basalith.conf exists, or its kept copy is taken back
}

// base reads the state and basalith.conf, without writing anything.
func (i *Installer) base() (baseline, error) {
	st, err := Load(i.Files, StatePath)
	if err != nil {
		return baseline{}, stateError(err)
	}
	conf, exists, err := readConfFile(i.Files)
	if err == nil && !exists {
		// Like prepare: the copy left by "uninstall --keep-data".
		var kept map[string]string
		if kept, exists, err = readKept(i.Files); err == nil && exists {
			conf = kept
		}
	}
	if err != nil {
		var se *StepError
		if errors.As(err, &se) {
			return baseline{}, se
		}
		return baseline{}, &StepError{Cause: capitalize(err.Error()) + ".", Fix: confFix}
	}
	return baseline{st: st, conf: conf, exists: exists}, nil
}

func stateError(err error) *StepError {
	return &StepError{Cause: capitalize(err.Error()) + ".",
		Fix: "Delete " + StatePath + " to start over from the beginning (the steps are redone without duplicating anything), then run sudo basalith install again."}
}

// readConfFile reads basalith.conf; absent: empty, no error.
func readConfFile(f system.Files) (map[string]string, bool, error) {
	raw, err := f.Read(config.DefaultFile)
	switch {
	case err == nil:
		conf, err := config.ParseFile(bytes.NewReader(raw))
		if err != nil {
			return nil, true, fmt.Errorf("%s: %w", config.DefaultFile, err)
		}
		return conf, true, nil
	case errors.Is(err, fs.ErrNotExist):
		return map[string]string{}, false, nil
	default:
		return nil, false, fmt.Errorf("reading %s: %w", config.DefaultFile, err)
	}
}

// invalidConfFix: the fix for a refused basalith.conf.
const invalidConfFix = "Fix " + config.DefaultFile + ", then run sudo basalith install again."

// withLegacy copies the values of basalith.conf and takes into it, for the keys
// missing there, the choices kept in the state by an earlier version.
func withLegacy(conf map[string]string, st State) map[string]string {
	vals := make(map[string]string, len(conf))
	for k, v := range conf {
		vals[k] = v
	}
	// Written by this version, the choices of the state are only a copy for
	// earlier versions: never read back (a key removed by hand
	// takes its default value).
	if st.Inputs == nil || st.SettingsInConf {
		return vals
	}
	old := st.Inputs
	legacy := map[string]string{
		config.KeyPublicHost: old.Domain,
		config.KeyACMEEmail:  old.Email,
		config.KeyAdminEmail: old.AdminEmail,
		config.KeyTailscale:  onOff(old.UseTailscale),
	}
	if old.PoolerPort != 0 {
		legacy[config.KeyPoolerPort] = strconv.Itoa(old.PoolerPort)
	}
	for k, v := range legacy {
		if vals[k] == "" && v != "" {
			vals[k] = v
		}
	}
	return vals
}

func onOff(b bool) string {
	if b {
		return "on"
	}
	return "off"
}

// parseSettings reads the settings; the administrator email defaults to
// that of Let's Encrypt.
func parseSettings(vals map[string]string) (config.Settings, error) {
	if vals[config.KeyAdminEmail] == "" && vals[config.KeyACMEEmail] != "" {
		vals[config.KeyAdminEmail] = vals[config.KeyACMEEmail]
	}
	return config.ParseSettings(vals)
}

// mergeSettings merges basalith.conf (completed by the state of an earlier
// version) and the given choices, then validates everything. The Tailscale
// choices are only taken if tailscale is true (Reconcile keeps those of the
// file). A domain other than that of an installation started is
// refused.
func mergeSettings(conf map[string]string, st State, in Inputs, tailscale bool) (config.Settings, error) {
	vals := withLegacy(conf, st)
	// The domain of the file may have been written by hand (capitals, trailing
	// dot): compared normalized, like --domain.
	if host := normalize(Inputs{Domain: vals[config.KeyPublicHost]}).Domain; st.DoneCount() > 0 && host != "" && in.Domain != "" && in.Domain != host {
		if IsIPHost(host) {
			// An IP is changed in basalith.conf, then a plain install
			// redoes the steps (new self-signed certificate).
			return config.Settings{}, &StepError{Cause: "The installation started is for " + host + ".",
				Fix: "Run sudo basalith install --ip " + host + " again. To change the address, edit " + config.KeyPublicHost + " in " + config.DefaultFile + ", then run sudo basalith install."}
		}
		return config.Settings{}, &StepError{Cause: "The installation started is for " + host + ".",
			Fix: "Run sudo basalith install --domain " + host + " again."}
	}
	set := func(key, v string) {
		if v != "" {
			vals[key] = v
		}
	}
	port := func(key string, p int) {
		if p != 0 {
			vals[key] = strconv.Itoa(p)
		}
	}
	set(config.KeyPublicHost, in.Domain)
	set(config.KeyACMEEmail, in.Email)
	// normalize copies --email into AdminEmail when it is not given:
	// this copy does not replace a distinct administrator email already
	// written in the file; a given --admin-email, even equal, replaces it.
	if !in.adminEmailCopied || vals[config.KeyAdminEmail] == "" {
		set(config.KeyAdminEmail, in.AdminEmail)
	}
	if tailscale {
		vals[config.KeyTailscale] = onOff(in.UseTailscale)
	}
	if in.AutoReboot != nil {
		// Settings.Put writes the key only when on: off leaves it out of the file.
		vals[config.KeyUpdatesReboot] = onOff(*in.AutoReboot)
	}
	port(config.KeyPoolerPort, in.PoolerPort)
	port(config.KeyPostgresPort, in.PostgresPort)
	port(config.KeyConsolePort, in.ConsolePort)
	for _, n := range in.With {
		vals[n.Key()] = "on"
	}
	for _, n := range in.Without {
		vals[n.Key()] = "off"
	}
	set(config.KeyTLSCertFile, in.CertFile)
	set(config.KeyTLSKeyFile, in.KeyFile)
	if in.ExtraPorts != nil {
		// in.ExtraPorts replaces the TCP list; the UDP ports already in
		// basalith.conf stay. An unreadable old value is replaced whole,
		// UDP ports included (as before, the flag overwrote the key).
		_, udp, _ := config.ParseExtraPorts(vals[config.KeyExtraPorts])
		vals[config.KeyExtraPorts] = config.FormatExtraPorts(in.ExtraPorts, udp)
	}
	s, err := parseSettings(vals)
	if err != nil {
		return config.Settings{}, &StepError{Cause: "basalith.conf is invalid: " + err.Error() + ".", Fix: invalidConfFix}
	}
	return s, nil
}

// withSettings returns the choices as the merged settings give them:
// the steps read only those.
func (in Inputs) withSettings(s config.Settings) Inputs {
	in.Domain, in.Email, in.AdminEmail = s.PublicHost, s.ACMEEmail, s.AdminEmail
	in.UseTailscale = s.Tailscale
	in.PoolerPort, in.PostgresPort, in.ConsolePort = s.PoolerPort, s.PostgresPort, s.ConsolePort
	in.Without = s.Modules.Off()
	in.CertFile, in.KeyFile = s.TLSCertFile, s.TLSKeyFile
	in.ExtraPorts = s.ExtraPorts
	return in
}

// Tailscale says whether Tailscale is running on the machine, with its IPv4 and its
// MagicDNS name (read only).
func (i *Installer) Tailscale(ctx context.Context) (ip, dnsName string, ok bool) {
	return hostcheck.Tailscale(ctx, i.Runner)
}

// OpenLog opens install.log for appending (0600 root, in /var/log/basalith in
// 0700): each run is appended to the previous one.
func OpenLog(f system.Files) (*os.File, error) {
	if err := f.MkdirAll(filepath.Clean(LogDir), 0o700, "root", "root"); err != nil {
		return nil, err
	}
	p := LogPath
	if f.Root != "" {
		p = filepath.Join(f.Root, LogPath)
	}
	file, err := os.OpenFile(p, os.O_WRONLY|os.O_APPEND|os.O_CREATE|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, fmt.Errorf("opening %s: %w", LogPath, err)
	}
	if err := file.Chmod(0o600); err != nil {
		_ = file.Close()
		return nil, fmt.Errorf("chmod of %s: %w", LogPath, err)
	}
	return file, nil
}

// secrets are the passwords generated once, kept in basalith.conf.
type secrets struct {
	postgres, auth, admin, explorer string
}

// run is the state of a Run launch.
type run struct {
	i       *Installer
	h       hooks
	ctx     context.Context
	in      Inputs
	step    int
	title   string
	secrets secrets
	conf    map[string]string
	cfg     config.Config
	// settings are the merged settings (basalith.conf and the choices).
	settings     config.Settings
	redact       []string
	tsIP, tsName string
	adminExisted bool
	// noAdmin: step 8 was redone with no administrator account.
	noAdmin      bool
	restoredKept bool // basalith.conf taken back from ConfKeptPath
	// reconcile: update (Reconcile). All the steps are redone, without
	// creating an administrator account; the state is not rewritten.
	reconcile bool
	// reapply: the settings changed since the steps done were
	// applied. These are redone as in Reconcile, but the state is
	// written as in Run; a step not done yet is done as in Run.
	reapply bool
	// redoing: the current step is already done and is redone (Reconcile or
	// reapply): valid certificate kept, no account created, units
	// restarted.
	redoing bool
	// unchanged: the current step changed nothing ("unchanged" detail).
	unchanged bool
	pg        pgsetup.Result
	valkey    cachesetup.Result
	pooler    poolersetup.Result
	// st is the current state (for the markers set by the steps).
	st        *State
	reset     bool
	restarted []string
	// updatesTimerChanged: writeUnits rewrote a basalith-updates-auto.timer
	// different from the one in place (slot changed); step 7 restarts it.
	updatesTimerChanged bool
	// lines: the details shown, in order (ApplyModule returns them).
	lines []string
	// progress receives each detail line as it happens (AddDomain); nil: none.
	progress func(string)
	// edit changes the values read from basalith.conf before their validation
	// (ApplyModule: the module key); nil: nothing.
	edit func(conf map[string]string)
	// moduleChange: "module enable|disable" (ApplyModule). modules.json
	// is written only once the change succeeded.
	moduleChange bool
	// moduleFirewall: the module change replays step 2 (firewall,
	// certificate, cache): the table may be loaded.
	moduleFirewall bool
}

// loadsFirewall says whether this run may load the Basalith table: step 2
// runs (not done yet, settings changed, update) or the module change
// replays it.
func (r *run) loadsFirewall(st State, s config.Settings) bool {
	if r.moduleChange {
		return r.moduleFirewall
	}
	return r.reconcile || !st.IsDone(2) || st.SettingsDigest != s.Digest()
}

func (r *run) detail(d string) {
	d = system.Redact(d, r.redact)
	r.lines = append(r.lines, d)
	if r.progress != nil {
		r.progress(d)
	}
	r.i.logf("   %s", d)
	r.i.emit(r.ctx, Event{Kind: StepDetail, Step: r.step, Title: r.title, Detail: d})
}

func normalize(in Inputs) Inputs {
	in.Domain = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(in.Domain), "."))
	if ip, ok := canonicalIP(in.Domain); ok {
		in.Domain = ip
	}
	in.IP = strings.TrimSpace(in.IP)
	if ip, ok := canonicalIP(in.IP); ok {
		in.IP = ip
		if in.Domain == "" {
			in.Domain = ip
		}
	}
	if in.Domain != "" && in.Domain != in.IP {
		// A domain wins over an IP.
		in.IP = ""
	}
	in.Email = strings.TrimSpace(in.Email)
	in.AdminEmail = strings.TrimSpace(in.AdminEmail)
	if in.AdminEmail == "" {
		in.AdminEmail = in.Email
		in.adminEmailCopied = in.Email != ""
	}
	in.CertFile = strings.TrimSpace(in.CertFile)
	in.KeyFile = strings.TrimSpace(in.KeyFile)
	return in
}

// canonicalIP parses an IP address, with or without brackets, and returns its
// canonical form (IPv6 lowercase, compressed, without brackets).
func canonicalIP(s string) (string, bool) {
	s = strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(s), "["), "]")
	ip := net.ParseIP(s)
	if ip == nil {
		return s, false
	}
	return ip.String(), true
}

// IsIPHost says whether host (BASALITH_PUBLIC_HOST) is an IP address and not
// a domain name.
func IsIPHost(host string) bool { return ports.IsIPHost(host) }

// closesHTTP says whether the firewall leaves port 80 closed: without the
// certificate module, or without a domain (IP mode), Basalith does not
// listen on it (ports.ClosesHTTP, the one rule).
func closesHTTP(s config.Settings) bool { return ports.ClosesHTTP(s) }

// IPMode says whether the server runs in IP mode: its host is an IP address
// and the certificate module is on (Basalith makes the certificate). With the
// module off, the provided certificate is used as it is.
func IPMode(s config.Settings) bool {
	return IsIPHost(s.PublicHost) && s.Modules.On(modules.Certificate)
}

// sslMode is the sslmode applications use: a self-signed certificate cannot
// be verified, so IP mode asks for encryption only; with a domain, the
// certificate and the name are verified.
func sslMode(s config.Settings) string {
	if IPMode(s) {
		return "require"
	}
	return "verify-full"
}

// Validate checks the choices before any change. The administrator
// password is checked only once the modules are known (prepare).
func (in Inputs) Validate() error {
	in = normalize(in)
	switch {
	case in.Domain == "" && in.IP != "":
		return fmt.Errorf("invalid IP address: %q (for example 203.0.113.5)", in.IP)
	case IsIPHost(in.Domain):
		if ip := net.ParseIP(in.Domain); !hostcheck.IsReachableIP(ip) {
			return fmt.Errorf("%s. Give this server's IP address", hostcheck.UnreachableIPDetail(ip))
		}
	// An empty domain is allowed: prepare fills in the detected public IP.
	case in.Domain != "" && (strings.ContainsAny(in.Domain, " /:@\t\r\n") || !strings.Contains(in.Domain, ".")):
		return fmt.Errorf("invalid domain name: %q (for example db.example.com)", in.Domain)
	case !strings.Contains(in.Email, "@") || strings.ContainsAny(in.Email, " \t\r\n"):
		return fmt.Errorf("invalid email address: %q", in.Email)
	case !strings.Contains(in.AdminEmail, "@") || strings.ContainsAny(in.AdminEmail, " \t\r\n"):
		return fmt.Errorf("invalid administrator email address: %q", in.AdminEmail)
	}
	// Zero: not given. Ports that clash with each other are refused by
	// the merged settings (Preview, Run).
	for _, p := range []struct {
		what string
		port int
	}{{"pooler", in.PoolerPort}, {"Postgres", in.PostgresPort}, {"console", in.ConsolePort}} {
		if p.port != 0 && (p.port < 1 || p.port > 65535) {
			return fmt.Errorf("%s port %d is invalid (between 1 and 65535)", p.what, p.port)
		}
	}
	for _, p := range in.ExtraPorts {
		if p < 1 || p > 65535 {
			return fmt.Errorf("port to open %d is invalid (between 1 and 65535)", p)
		}
	}
	return nil
}

// PrepTitle is the title of the failures from before step 1 (Event.Step is 0).
const PrepTitle = "Preparation"

// Run executes the 9 steps, skipping those already done, and sends the
// events. A failed step stops everything and returns a *StepError; a
// failure from before step 1 too, with a StepFailed of step 0 (PrepTitle).
// A cancellation returns the context error, without a failure event.
func (i *Installer) Run(ctx context.Context, in Inputs) (Summary, error) {
	start := i.now()
	in = normalize(in)
	if err := in.Validate(); err != nil {
		return Summary{}, err
	}
	r := &run{i: i, h: i.hooks.withDefaults(), ctx: ctx, in: in, redact: []string{in.AdminPassword}}
	return i.drive(r, start)
}

// errUnfinished: Reconcile only brings a finished installation back in line.
var errUnfinished = errors.New("the installation is not finished: run sudo basalith install again")

// Reconcile redoes the 9 steps, in order and regardless of those
// already done, from the settings of basalith.conf: it is the
// reconcile of "basalith upgrade". Each step is idempotent;
// the valid certificate is kept, no administrator account is created
// (no password is asked), the basalith.conf secrets that
// exist do not change and the missing ones are generated. The events
// are those of Run; a step that changes nothing ends with "unchanged".
func (i *Installer) Reconcile(ctx context.Context) (Summary, error) {
	start := i.now()
	st, err := Load(i.Files, StatePath)
	if err != nil {
		return Summary{}, err
	}
	for n := range steps {
		if !st.IsDone(n + 1) {
			return Summary{}, errUnfinished
		}
	}
	// No choice given: everything comes from basalith.conf.
	r := &run{i: i, h: i.hooks.withDefaults(), ctx: ctx, reconcile: true}
	return i.drive(r, start)
}

// drive prepares then executes the steps of r. Run and Reconcile share it:
// reconcile redoes the steps already done; Run also redoes them when
// the settings changed since they were applied (reapply).
func (i *Installer) drive(r *run, start time.Time) (Summary, error) {
	ctx := r.ctx
	st, err := r.prepare()
	r.st = &st
	if err != nil {
		if cerr := ctx.Err(); cerr != nil {
			return Summary{}, cerr
		}
		se := toStepError(err, r.redact)
		i.logf("== %s: failed: %s", PrepTitle, system.Redact(err.Error(), r.redact))
		i.logf("   cause: %s", se.Cause)
		i.logf("   action: %s", se.Fix)
		i.emit(ctx, Event{Kind: StepFailed, Step: 0, Title: PrepTitle, Err: se})
		return Summary{}, se
	}
	in := r.in
	digest := r.settings.Digest()
	r.reapply = !r.reconcile && st.DoneCount() > 0 && st.SettingsDigest != digest
	what := "installation"
	if r.reconcile {
		what = "update"
	}
	i.logf("== %s · %s of %s (Basalith %s)", start.UTC().Format(time.RFC3339), what, in.Domain, i.version())
	if r.reapply {
		i.logf("   the settings changed since the steps done were applied: they are redone")
	}
	// Steps done are going to be redone: until the end, they are no
	// longer applied with a single set of settings. The digest is cleared
	// first, so that an interrupted run (then, for example, the file
	// put back as before) redoes them all instead of skipping them.
	if (r.reapply || r.reconcile) && st.SettingsDigest != "" {
		st.SettingsDigest = ""
		if err := st.Save(); err != nil {
			se := toStepError(err, r.redact)
			i.logf("== %s: failed: %s", PrepTitle, system.Redact(err.Error(), r.redact))
			i.emit(ctx, Event{Kind: StepFailed, Step: 0, Title: PrepTitle, Err: se})
			return Summary{}, se
		}
	}
	// Step 2 installs the binary; a resume that skips it updates it here.
	if st.IsDone(2) && !r.reconcile && !r.reapply {
		if err := r.refreshBinary(); err != nil {
			se := toStepError(err, r.redact)
			i.logf("== %s: failed: %s", PrepTitle, system.Redact(err.Error(), r.redact))
			i.logf("   cause: %s", se.Cause)
			i.logf("   action: %s", se.Fix)
			i.emit(ctx, Event{Kind: StepFailed, Step: 0, Title: PrepTitle, Err: se})
			return Summary{}, se
		}
	}

	for n, s := range steps {
		r.step, r.title = n+1, s.title
		r.unchanged = false
		done := st.IsDone(r.step)
		if done && !r.reconcile && !r.reapply {
			i.logf("== Step %d/%d: %s: already done", r.step, len(steps), s.title)
			i.emit(ctx, Event{Kind: StepDone, Step: r.step, Title: s.title, Detail: DetailAlreadyDone})
			continue
		}
		// reapply never touches a step not done yet: it is done
		// as in Run (step 8 creates the account).
		r.redoing = r.reconcile || done
		i.logf("== Step %d/%d: %s", r.step, len(steps), s.title)
		i.emit(ctx, Event{Kind: StepStarted, Step: r.step, Title: s.title})
		t0 := i.now()
		detail, err := s.run(ctx, r)
		elapsed := i.now().Sub(t0)
		if err == nil {
			err = ctx.Err()
		}
		if err != nil {
			// Ctrl-C: the runner returns a command error unrelated to
			// the context; it is not a failure of the step.
			if cerr := ctx.Err(); cerr != nil {
				i.logf("   canceled")
				return Summary{}, cerr
			}
			se := toStepError(err, r.redact)
			i.logf("   failed after %s: %s", elapsed.Round(time.Second), system.Redact(err.Error(), r.redact))
			i.logf("   cause: %s", se.Cause)
			i.logf("   action: %s", se.Fix)
			i.emit(ctx, Event{Kind: StepFailed, Step: r.step, Title: s.title, Err: se, Elapsed: elapsed})
			return Summary{}, se
		}
		if !r.reconcile {
			if err := st.MarkDone(r.step, i.now()); err != nil {
				se := toStepError(err, r.redact)
				i.emit(ctx, Event{Kind: StepFailed, Step: r.step, Title: s.title, Err: se, Elapsed: elapsed})
				return Summary{}, se
			}
		}
		if r.redoing && r.unchanged {
			detail = "unchanged"
		}
		detail = system.Redact(detail, r.redact)
		i.logf("   done in %s: %s", elapsed.Round(time.Second), detail)
		i.emit(ctx, Event{Kind: StepDone, Step: r.step, Title: s.title, Detail: detail, Elapsed: elapsed})
	}

	// Step 1 may have rewritten basalith.conf after the view: rewritten
	// last, it does not look behind the file (module list).
	if err := modules.WriteView(i.Files, r.settings.View(i.alertChannels())); err != nil {
		se := toStepError(err, r.redact)
		i.logf("== %s: failed: %s", PrepTitle, system.Redact(err.Error(), r.redact))
		i.emit(ctx, Event{Kind: StepFailed, Step: 0, Title: PrepTitle, Err: se})
		return Summary{}, se
	}
	// The steps are all applied with these settings: a resume without
	// change skips them.
	if st.SettingsDigest != digest {
		st.SettingsDigest = digest
		if err := st.Save(); err != nil {
			se := toStepError(err, r.redact)
			i.logf("== %s: failed: %s", PrepTitle, system.Redact(err.Error(), r.redact))
			i.emit(ctx, Event{Kind: StepFailed, Step: 0, Title: PrepTitle, Err: se})
			return Summary{}, se
		}
	}
	if r.restoredKept {
		// The configuration taken back is now rewritten by the installation.
		if err := i.Files.Remove(ConfKeptPath); err != nil {
			i.logf("   %s could not be deleted: %v", ConfKeptPath, err)
		}
	}
	sum := r.summary(ctx)
	sum.PostgresRestarted, sum.PostgresRecreated = r.pg.Restarted, r.pg.Recreated
	sum.PostgresPaused = r.pg.Paused
	sum.PoolerRecreated = r.pooler.Recreated
	sum.Downtime = r.pg.Downtime + r.pooler.Downtime
	sum.CacheKeys, sum.CacheWhy, sum.CacheDowntime = r.valkey.Keys, r.valkey.Why, r.valkey.Downtime
	sum.StatementsReset, sum.Restarted = r.reset, r.restarted
	sum.Elapsed = i.now().Sub(start)
	if r.reconcile {
		i.logf("== Update finished in %s", sum.Elapsed.Round(time.Second))
		i.emit(ctx, Event{Kind: Finished, Title: "Basalith is up to date.", Elapsed: sum.Elapsed})
		return sum, nil
	}
	i.logf("== Installation finished in %s", sum.Elapsed.Round(time.Second))
	i.emit(ctx, Event{Kind: Finished, Title: "Basalith is installed.", Elapsed: sum.Elapsed})
	return sum, nil
}

// prepare does what comes before step 1, without running a command (except
// "tailscale status" if Tailscale is chosen): state, settings, folders,
// secrets. The merged settings are validated before any write and any
// command: an invalid basalith.conf changes nothing.
func (r *run) prepare() (State, error) {
	i := r.i
	st, err := Load(i.Files, StatePath)
	if err != nil {
		return State{}, stateError(err)
	}
	if err := r.readConf(st); err != nil {
		var se *StepError
		if errors.As(err, &se) {
			return State{}, err
		}
		return State{}, &StepError{Cause: capitalize(err.Error()) + ".", Fix: confFix}
	}
	if r.edit != nil {
		r.edit(r.conf)
	}
	if r.in.Domain == "" && withLegacy(r.conf, st)[config.KeyPublicHost] == "" {
		// No domain and no IP given, none saved: the IP detected here.
		if r.in.Domain = r.i.DetectedIP(); r.in.Domain == "" {
			return State{}, &StepError{Cause: "No IP address found on this server.",
				Fix: "Give it with --ip <address>, or give a domain with --domain."}
		}
	}
	settings, err := mergeSettings(r.conf, st, r.in, !r.reconcile)
	if err != nil {
		return State{}, err
	}
	r.settings = settings
	r.in = r.in.withSettings(settings)
	if err := r.checkPassword(st); err != nil {
		return State{}, err
	}
	if err := r.offFirewallCheck(st); err != nil {
		return State{}, err
	}
	if err := r.offCacheCheck(st); err != nil {
		return State{}, err
	}
	// The table is about to filter while it did not just before: the
	// services already running stay reachable. Only when step 2 will run:
	// a resume that skips it, or a module change that does not replay it,
	// loads no table.
	if r.loadsFirewall(st, settings) {
		kept, err := i.keepOpen(r.ctx, &settings, r.in.ClosePorts)
		var fw *firewall.Error
		if err != nil && (errors.As(err, &fw) || r.ctx.Err() != nil) {
			// Already a cause and an action, or a cancellation.
			return State{}, err
		}
		if err != nil {
			return State{}, &StepError{Cause: "Cannot list the ports to keep open: " + shortErr(err) + ".",
				Fix: "Check that ss (iproute2) and nft work (sudo ss -ltnup, sudo nft list tables), then run again."}
		}
		if len(kept) > 0 {
			i.logf("   %s", KeepLine(kept))
			r.settings = settings
			r.in = r.in.withSettings(settings)
		}
		// IP mode: 80 is no longer opened for Basalith; a site already on
		// it stays reachable.
		k, err := i.keepHTTP(r.ctx, &settings, r.in.ClosePorts)
		if err != nil && r.ctx.Err() != nil {
			return State{}, err
		}
		if err != nil {
			return State{}, &StepError{Cause: "Cannot check whether a program is using port 80: " + shortErr(err) + ".",
				Fix: "Check that ss (iproute2) and nft work (sudo ss -ltnup, sudo nft list tables), then run again."}
		}
		if k != nil {
			i.logf("   %s", KeepHTTPLine(*k))
			r.settings = settings
			r.in = r.in.withSettings(settings)
		}
	}

	if r.in.UseTailscale {
		ip, name, ok := hostcheck.Tailscale(r.ctx, i.Runner)
		if err := r.ctx.Err(); err != nil {
			return State{}, err
		}
		if !ok {
			return State{}, &StepError{Cause: "Tailscale is not running on this server.",
				Fix: "Run sudo tailscale up, or run again without --tailscale."}
		}
		r.tsIP, r.tsName = ip, name
	}

	// The state and configuration folders, with the permissions of
	// units.EnsureLayout.
	for _, d := range []struct {
		path string
		perm fs.FileMode
	}{{"/etc/basalith", 0o755}, {"/var/lib/basalith", 0o711}} {
		if err := i.Files.MkdirAll(d.path, d.perm, "root", "root"); err != nil {
			return State{}, &StepError{Cause: "Cannot create " + d.path + ": " + err.Error() + ".",
				Fix: "Check the disk space (df -h), then run sudo basalith install again."}
		}
	}
	// The basalith group only exists after step 1: before that, the file
	// stays root only (0600). It is written before the state: the choices of an
	// earlier version only leave it once copied.
	if err := r.loadConf(st); err != nil {
		return State{}, &StepError{Cause: capitalize(err.Error()) + ".", Fix: confFix}
	}
	// A module change writes the view once it succeeded: if it fails, the view
	// keeps the old state and basalith.conf, more recent, says it is behind.
	if !r.moduleChange {
		if err := modules.WriteView(i.Files, settings.View(i.alertChannels())); err != nil {
			return State{}, &StepError{Cause: capitalize(err.Error()) + ".",
				Fix: "Check the disk space (df -h /etc), then run sudo basalith install again."}
		}
	}
	// A new installation keeps the digest of the settings it starts
	// with: interrupted, it resumes without redoing its steps.
	if st.DoneCount() == 0 {
		st.SettingsDigest = settings.Digest()
	}
	// The choices an earlier version reads (rollback of an
	// update): copied from the validated settings, at each write of the state.
	st.Inputs = &StateInputs{Domain: settings.PublicHost, Email: settings.ACMEEmail, AdminEmail: settings.AdminEmail,
		PoolerPort: settings.PoolerPort, UseTailscale: settings.Tailscale}
	st.SettingsInConf = true
	if err := st.Save(); err != nil {
		return State{}, &StepError{Cause: capitalize(err.Error()) + ".",
			Fix: "Check the disk space (df -h /var/lib), then run sudo basalith install again."}
	}
	return st, nil
}

// offFirewallCheck redoes the refusal of "module disable firewall"
// (ufwKeepsOpen) when install, the TUI or upgrade (Reconcile) switch the
// firewall module from on to off (--without firewall option, unchecked box,
// basalith.conf edited by hand): step 2 would remove the "basalith"
// rules and UFW would cut the pooler. Done before any write.
// "On": step 2 is done and the view (modules.json) does not say it
// off; without a view, a version from before the modules always had it on.
// ApplyModule does this check itself, under the lock.
func (r *run) offFirewallCheck(st State) error {
	if r.moduleChange || r.settings.Modules.On(modules.Firewall) || !st.IsDone(2) {
		return nil
	}
	if v, err := modules.ReadView(r.i.Files); err == nil {
		if on, ok := v.Modules[modules.Firewall]; ok && !on {
			return nil
		}
	}
	again := "sudo basalith install"
	if r.reconcile {
		again = "sudo basalith upgrade"
	}
	return r.i.ufwKeepsOpen(r.ctx, r.settings, again)
}

// offCacheCheck refuses that install or upgrade turn the cache module from
// on to off (BASALITH_MODULE_CACHE edited by hand, --without cache, box
// unchecked): step 9 does not touch Valkey without the module, so it would
// keep running with every cache user valid, and nobody would have confirmed
// their deletion.
// "On": step 9 is done and the ACL file of Valkey exists (it holds the
// users; "module disable cache" removes it). Read only, before any write.
// ApplyModule does the change itself, confirmed.
func (r *run) offCacheCheck(st State) error {
	if r.moduleChange || r.settings.Modules.On(modules.Cache) || !st.IsDone(cacheStep) {
		return nil
	}
	if !aclExists(r.i.Files) {
		return nil
	}
	// basalith.conf still says on: only the choices (--without cache)
	// turn it off, and there is no line to put back.
	if r.conf[modules.Cache.Key()] == "on" {
		return &StepError{Cause: MsgCacheOffRefused, Fix: cacheOffFromFlagFix}
	}
	again := "sudo basalith install"
	if r.reconcile {
		again = "sudo basalith upgrade"
	}
	return &StepError{
		Cause: MsgCacheOffRefused,
		Fix:   "Put " + modules.Cache.Key() + "=\"on\" back in " + config.DefaultFile + " (or check the cache box again), then run sudo basalith module disable cache, which asks for confirmation and removes Valkey and its users. To keep the cache, just run " + again + " again with the module on.",
	}
}

// cacheOffFromFlagFix: the cache module is off only because of the
// choices, basalith.conf still has it on.
const cacheOffFromFlagFix = "Run the command again without --without cache (or with the cache box checked). To remove the cache, run sudo basalith module disable cache, which asks for confirmation."

// MsgCacheOffRefused: install or upgrade would turn the cache module off.
const MsgCacheOffRefused = "The cache module would go from on to off: install does not remove Valkey and its users, which would stay reachable."

// FirewallOffCheck is offFirewallCheck on the settings of basalith.conf,
// as Reconcile would read them: "upgrade" runs it with the binary in
// place, before any change. Read only.
func (i *Installer) FirewallOffCheck(ctx context.Context) error {
	st, err := Load(i.Files, StatePath)
	if err != nil {
		return stateError(err)
	}
	r := &run{i: i, h: i.hooks.withDefaults(), ctx: ctx, reconcile: true}
	conf, _, err := readConfFile(i.Files)
	if err != nil {
		return err
	}
	settings, err := mergeSettings(conf, st, r.in, false)
	if err != nil {
		return err
	}
	r.settings = settings
	if err := r.offFirewallCheck(st); err != nil {
		return err
	}
	return r.offCacheCheck(st)
}

// consoleStep is the step that creates the administrator account.
const consoleStep = 8

// passwordNeeded is the only rule of the administrator password: it is
// only used to create the console account, so only if the console is
// active and the step that creates it is not done yet.
func passwordNeeded(set modules.Set, consoleDone bool) bool {
	return set.On(modules.Console) && !consoleDone
}

// checkPassword applies passwordNeeded before any write. An update
// (Reconcile) never creates an account and does not ask for one.
func (r *run) checkPassword(st State) error {
	if r.reconcile || !passwordNeeded(r.settings.Modules, st.IsDone(consoleStep)) {
		return nil
	}
	if utf8.RuneCountInString(r.in.AdminPassword) < minPasswordRunes {
		return &StepError{Cause: "Administrator password too short: 12 characters minimum.",
			Fix: "Choose a password of at least 12 characters, or install without the console (--without console), then run sudo basalith install again."}
	}
	return nil
}

// NeedsPassword says whether an installation with these settings, done steps
// done (in order), asks for the administrator password.
func NeedsPassword(s config.Settings, done int) bool {
	return passwordNeeded(s.Modules, done >= consoleStep)
}

// ConfKeptPath is the copy of basalith.conf that "uninstall --keep-data"
// leaves (0600 root) next to the data kept: without it, the Postgres
// passwords would be lost. The installation takes it back, then deletes it.
const ConfKeptPath = "/var/lib/basalith/basalith.conf.kept"

// restoreKept takes ConfKeptPath back into basalith.conf. Only if
// Postgres data exist (otherwise the copy is useless: it is ignored
// and left). The copy contains the superuser password: it is
// refused if it is not a regular file of root, in 0600, without a hard link,
// opened without following a symbolic link. Nothing is written here: basalith.conf
// is written by loadConf, once the settings are validated.
func (r *run) restoreKept() (bool, error) {
	if !postgresDataExists(r.i.Files) {
		if _, err := r.i.Files.Lstat(ConfKeptPath); err == nil {
			r.i.logf("%s ignored: no Postgres data to attach it to", ConfKeptPath)
		}
	}
	conf, ok, err := readKept(r.i.Files)
	if err != nil || !ok {
		return false, err
	}
	r.conf = conf
	r.restoredKept = true
	r.i.logf("configuration taken back from the previous uninstall (%s)", ConfKeptPath)
	return true, nil
}

// readKept reads ConfKeptPath, without writing anything, when Postgres data
// exist (otherwise the copy is useless: ok is false). prepare (through
// restoreKept), Preview, settings and Saved all read it
// the same way when basalith.conf is missing.
func readKept(f system.Files) (map[string]string, bool, error) {
	if !postgresDataExists(f) {
		return nil, false, nil
	}
	kept, err := f.ReadTrusted(ConfKeptPath, 0o600)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, &StepError{
			Cause: ConfKeptPath + " is not trustworthy: " + err.Error() + ".",
			Fix:   "Check it (it must belong to root, in 0600, without a link), or put " + config.DefaultFile + " back from a backup, then run sudo basalith install again.",
		}
	}
	conf, err := config.ParseFile(bytes.NewReader(kept))
	if err != nil {
		return nil, false, fmt.Errorf("%s: %w", ConfKeptPath, err)
	}
	return conf, true, nil
}

// Keys of basalith.conf that carry a generated secret.
const (
	keyPostgresPw = "BASALITH_POSTGRES_PASSWORD"
	keyAuthPw     = "BASALITH_AUTH_PASSWORD"
	keyAdminPw    = "BASALITH_POOLER_ADMIN_PASSWORD"
	// keyExplorerPw: roles basalith_x_<project>. Basalith owns these roles and resets their
	// password at each bootstrap: lost, it is regenerated (not in readConf).
	keyExplorerPw = "BASALITH_EXPLORER_PASSWORD"
	// keyValkeyPw: basalith-admin of Valkey. Generated even with the cache
	// module off, so that enabling it needs nothing more; Valkey only ever
	// gets its SHA-256 (ACL file).
	keyValkeyPw = "BASALITH_VALKEY_ADMIN_PASSWORD"
)

// readConf reads basalith.conf again and refuses to continue if a secret already
// given to Postgres has disappeared. No write: when basalith.conf is missing and
// Postgres data exist, the ConfKeptPath copy is taken back in
// memory (restoreKept).
func (r *run) readConf(st State) error {
	conf, exists, err := readConfFile(r.i.Files)
	if err != nil {
		return err
	}
	r.conf = conf
	missing := !exists
	if missing {
		// "uninstall --keep-data" left a copy next to the data kept.
		restored, rerr := r.restoreKept()
		if rerr != nil {
			return rerr
		}
		if restored {
			missing = false
		}
	}

	// A secret already given to Postgres (step 4), to the pgbouncer_auth role
	// (step 5) or to Valkey (its ACL file) is not regenerated: each keeps the
	// old one.
	lost := []struct {
		key  string
		gone bool
	}{
		{keyPostgresPw, st.IsDone(4) || postgresDataExists(r.i.Files)},
		{keyAuthPw, st.IsDone(5)},
		// The ACL file of Valkey holds the hash of the admin password: a new
		// one would be refused, and only deleting the cache users gets out.
		{keyValkeyPw, aclExists(r.i.Files)},
	}
	for _, l := range lost {
		if r.conf[l.key] != "" || !l.gone {
			continue
		}
		if l.key == keyValkeyPw {
			return &StepError{Cause: MsgValkeyPasswordLost, Fix: valkeyLostFix}
		}
		cause := "basalith.conf has disappeared while Postgres is already installed: its passwords are lost."
		if !missing {
			cause = "basalith.conf no longer contains " + l.key + " while Postgres is already installed: this password is lost."
		}
		return &StepError{Cause: cause, Fix: lostSecretFix}
	}
	return nil
}

// loadConf generates the missing secrets (never those that exist), writes
// the merged settings and recomputes the values that depend on them, keeps the
// other keys (S3, Vercel region...) and writes the file. readConf and
// mergeSettings must run before.
func (r *run) loadConf(st State) error {
	for _, k := range []string{keyPostgresPw, keyAuthPw, keyAdminPw, keyExplorerPw, keyValkeyPw} {
		if r.conf[k] != "" {
			continue
		}
		pw, err := engine.GeneratePassword()
		if err != nil {
			return fmt.Errorf("generating a password: %w", err)
		}
		r.conf[k] = pw
	}
	r.secrets = secrets{postgres: r.conf[keyPostgresPw], auth: r.conf[keyAuthPw], admin: r.conf[keyAdminPw], explorer: r.conf[keyExplorerPw]}
	r.redact = append(r.redact, r.secrets.postgres, r.secrets.auth, r.secrets.admin, r.secrets.explorer, r.conf[keyValkeyPw], r.conf["BASALITH_S3_SECRET_KEY"], r.conf["BASALITH_S3_ACCESS_KEY"])

	console := strconv.Itoa(r.in.ConsolePort)
	listen := []string{net.JoinHostPort("127.0.0.1", console)}
	if r.in.UseTailscale {
		listen = append(listen, net.JoinHostPort(r.tsIP, console))
	}
	r.settings.Put(r.conf)
	set := map[string]string{
		"BASALITH_BACKEND_HOST":            "127.0.0.1",
		"BASALITH_SSLMODE":                 sslMode(r.settings),
		"BASALITH_PGBOUNCER_PROJECTS_FILE": poolersetup.ProjectsPath,
		"BASALITH_BACKEND_PORT":            strconv.Itoa(r.in.PostgresPort),
		"BASALITH_ADMIN_DSN":               localDSN("postgres", r.secrets.postgres, r.in.PostgresPort, "postgres"),
		"BASALITH_POOLER_ADMIN_DSN":        localDSN("pgbouncer_admin", r.secrets.admin, r.in.PoolerPort, "pgbouncer"),
		"BASALITH_CONSOLE_LISTEN":          strings.Join(listen, ","),
	}
	for k, v := range set {
		r.conf[k] = v
	}
	if r.in.UseTailscale && r.tsName != "" {
		r.conf["BASALITH_CONSOLE_HOSTS"] = r.tsName
	} else {
		delete(r.conf, "BASALITH_CONSOLE_HOSTS")
	}

	group, perm := "root", fs.FileMode(0o600)
	if st.IsDone(1) {
		group, perm = "basalith", 0o640
	}
	return r.writeConfAs(group, perm)
}

const confFix = "Check " + config.DefaultFile + " (format KEY=\"value\") and the disk space, then run sudo basalith install again."

// MsgValkeyPasswordLost: the admin password of the cache is gone while its
// ACL file, which holds its hash, is still there.
const MsgValkeyPasswordLost = "basalith.conf no longer contains " + keyValkeyPw + " while the cache is installed: Valkey would refuse a new one."

// valkeyLostFix: put the password back, or start the cache over without its
// users.
const valkeyLostFix = "Put " + keyValkeyPw + " back in " + config.DefaultFile + " from a backup of /etc/basalith, then run sudo basalith install again. Without a backup, delete " + cachesetup.ACLFile + " (every cache user is lost; Valkey starts over empty), then run sudo basalith install again."

// lostSecretFix: what can honestly be done when a secret already given
// to Postgres has disappeared.
const lostSecretFix = "Put " + config.DefaultFile + " back from a backup of /etc/basalith (or from " + ConfKeptPath + ", left by sudo basalith uninstall --keep-data), then run sudo basalith install again; without a backup, you have to start over from a blank server (sudo basalith uninstall --delete-data resets the machine)."

// aclExists says whether the ACL file of Valkey exists (a link or a special
// file counts: something is there).
func aclExists(f system.Files) bool {
	_, err := f.Lstat(cachesetup.ACLFile)
	return err == nil
}

// postgresDataExists says whether the Postgres data folder is not empty
// (container already created by a run interrupted before the end of step 4).
// lost+found does not count: the folder may be a brand new mounted volume.
func postgresDataExists(f system.Files) bool {
	entries, err := os.ReadDir(filepath.Join(f.Root, pgsetup.DataDir))
	if err != nil {
		return false
	}
	for _, e := range entries {
		if e.Name() != "lost+found" {
			return true
		}
	}
	return false
}

// writeConf writes basalith.conf readable by the console (0640 root:basalith).
func (r *run) writeConf() error { return r.writeConfAs("basalith", 0o640) }

func (r *run) writeConfAs(group string, perm fs.FileMode) error {
	data, err := config.FormatFile(r.conf)
	if err != nil {
		return err
	}
	if err := r.i.Files.Write(config.DefaultFile, data, perm, "root", group); err != nil {
		return fmt.Errorf("writing %s: %s", config.DefaultFile, system.Redact(err.Error(), r.redact))
	}
	// What the console will read: the same values, with the defaults of config.
	cfg, err := config.Load(filepath.Join(r.i.Files.Root, config.DefaultFile))
	if err != nil {
		return errors.New(system.Redact(err.Error(), r.redact))
	}
	r.cfg = cfg
	return nil
}

// localDSN: local connection on 127.0.0.1 (never localhost: ::1 is
// refused), without TLS, already allowed by the HBA.
func localDSN(user, password string, port int, db string) string {
	u := url.URL{
		Scheme:   "postgres",
		User:     url.UserPassword(user, password),
		Host:     net.JoinHostPort("127.0.0.1", strconv.Itoa(port)),
		Path:     "/" + db,
		RawQuery: "sslmode=disable",
	}
	return u.String()
}

// SSHPlaceholder replaces "user@host" in the tunnel command when UFW
// only lets SSH in through an interface whose address Basalith does not
// know.
const SSHPlaceholder = "<your-ssh-access>"

// SSHPlaceholderLine follows the tunnel command when it contains
// SSHPlaceholder.
const SSHPlaceholderLine = "(replace " + SSHPlaceholder + " with your usual SSH access: UFW does not open SSH on the public IP)"

// sshTarget returns the ssh target of the tunnel. UFW only lets SSH in to one
// address: that address; only on the Tailscale interface: the Tailscale IP;
// on another interface: SSHPlaceholder, rather than the public IP, where SSH
// does not answer. UFW unreadable, inactive, or SSH open in IPv4: public.
func (r *run) sshTarget(ctx context.Context, ports []int, user, public string) string {
	sc, err := firewall.UFWSSHScope(ctx, r.i.Runner, ports)
	if err != nil || sc.Public || sc.Iface == "" && sc.Dest == "" {
		return public
	}
	if sc.Dest != "" {
		return user + "@" + sc.Dest
	}
	if sc.Iface == tailscaleIface {
		ip := r.tsIP
		if ip == "" {
			ip, _, _ = hostcheck.Tailscale(ctx, r.i.Runner)
		}
		if ip != "" {
			return user + "@" + ip
		}
	}
	return SSHPlaceholder
}

// tailscaleIface is the interface that Tailscale creates on Linux.
const tailscaleIface = "tailscale0"

// summary prepares the summary: the ssh command to run from
// the user's computer, the console address and the account.
// unprovenAddress is the IP address the server was installed with when no
// network interface holds it (behind NAT); empty with a domain, or when the
// address is local or the interfaces cannot be read.
func (r *run) unprovenAddress() string {
	ip := net.ParseIP(r.in.Domain)
	if ip == nil {
		return ""
	}
	ifaces := r.i.Host.Interfaces
	if ifaces == nil {
		ifaces = net.InterfaceAddrs
	}
	addrs, err := ifaces()
	if err != nil {
		return ""
	}
	for _, a := range addrs {
		var local net.IP
		switch v := a.(type) {
		case *net.IPNet:
			local = v.IP
		case *net.IPAddr:
			local = v.IP
		}
		if local.Equal(ip) {
			return ""
		}
	}
	return ip.String()
}

// privateAddress is the IP address the server was installed with when it is
// private (see Summary.PrivateAddress), "" otherwise.
func (r *run) privateAddress() string {
	ip := net.ParseIP(r.in.Domain)
	if ip == nil || hostcheck.IsPublicIP(ip) {
		return ""
	}
	return ip.String()
}

// autoReboot is the value of the "Automatic restart" line: empty when the
// updates module is off (it restarts nothing).
func (r *run) autoReboot() string {
	switch {
	case !r.settings.Modules.On(modules.Updates):
		return ""
	case r.settings.UpdatesReboot:
		return AutoRebootOn
	}
	return AutoRebootOff
}

// memoryLine is Summary.Memory.
func (r *run) memoryLine() string {
	base, err := r.memoryBase()
	if err != nil {
		return ""
	}
	t := pgsetup.Tune(base, r.settings.Pool.MaxConnections)
	line := "Postgres memory: " + sizeText(uint64(t.SharedBuffersMB)<<20) + " (shared buffers)"
	if r.settings.Modules.On(modules.Cache) {
		c := r.settings.CacheMaxMemory
		if c == 0 {
			c = config.CacheMaxMemoryFor(int64(base))
		}
		line += ", cache: " + sizeText(uint64(c))
	}
	return line
}

// sizeText writes a size as "410 MB", or "1.0 GB" from 1024 MB.
func sizeText(b uint64) string {
	mb := uint64(math.Round(float64(b) / (1 << 20)))
	if mb < 1024 {
		return strconv.FormatUint(mb, 10) + " MB"
	}
	return formatGo(b) + " GB"
}

func (r *run) summary(ctx context.Context) Summary {
	if !r.settings.Modules.On(modules.Console) {
		return Summary{ConsoleOff: true, LogDir: LogDir, ProvidedCert: !r.settings.Modules.On(modules.Certificate), CertFingerprint: r.certFingerprint(),
			UnprovenAddress: r.unprovenAddress(), PrivateAddress: r.privateAddress(), AutoReboot: r.autoReboot(), AlertsOff: !r.settings.Modules.On(modules.Alerts), Memory: r.memoryLine()}
	}
	user := r.h.getenv("SUDO_USER")
	if user == "" {
		user = "root"
	}
	host := r.in.Domain
	ifaces := r.i.Host.Interfaces
	if ifaces == nil {
		ifaces = net.InterfaceAddrs
	}
	if addrs, err := ifaces(); err == nil {
		host = firstPublic(addrs, host)
	}
	target := user + "@" + host
	cmd := "ssh "
	if ports, err := hostcheck.SSHPorts(ctx, r.i.Runner, r.i.Files); err == nil && len(ports) > 0 {
		if !contains(ports, 22) {
			cmd += "-p " + strconv.Itoa(ports[0]) + " "
		}
		target = r.sshTarget(ctx, ports, user, target)
	}
	port := r.in.ConsolePort
	cmd += fmt.Sprintf("-L %d:127.0.0.1:%d %s", port, port, target)
	sum := Summary{
		SSHCommand:      cmd,
		ConsoleURL:      fmt.Sprintf("http://localhost:%d", port),
		AdminEmail:      r.in.AdminEmail,
		LogDir:          LogDir,
		AdminExisted:    r.adminExisted,
		NoAdmin:         r.noAdmin,
		ProvidedCert:    !r.settings.Modules.On(modules.Certificate),
		CertFingerprint: r.certFingerprint(),
		UnprovenAddress: r.unprovenAddress(),
		PrivateAddress:  r.privateAddress(),
		AutoReboot:      r.autoReboot(),
		AlertsOff:       !r.settings.Modules.On(modules.Alerts),
		Memory:          r.memoryLine(),
	}
	if r.in.UseTailscale && r.tsIP != "" {
		sum.TailscaleURL = "http://" + net.JoinHostPort(r.tsIP, strconv.Itoa(port))
	}
	return sum
}

// firstPublic returns the first public IPv4 (otherwise IPv6), or def.
func firstPublic(addrs []net.Addr, def string) string {
	ips := hostcheck.PublicIPs(addrs)
	for _, ip := range ips {
		if ip.To4() != nil {
			return ip.String()
		}
	}
	if len(ips) > 0 {
		return ips[0].String()
	}
	return def
}

func contains(xs []int, x int) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}

// parseOSRelease reads /etc/os-release (lowercase keys for ID).
func parseOSRelease(f system.Files) map[string]string {
	m := map[string]string{}
	raw, err := f.Read("/etc/os-release")
	if err != nil {
		return m
	}
	for _, l := range strings.Split(string(raw), "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(l), "=")
		if !ok || strings.HasPrefix(k, "#") {
			continue
		}
		m[k] = strings.Trim(strings.TrimSpace(v), `"'`)
	}
	m["ID"] = strings.ToLower(m["ID"])
	return m
}

// formatGo writes a size in GB: one decimal below 10.
func formatGo(b uint64) string {
	v := math.Round(float64(b)/(1<<30)*10) / 10
	if v < 10 {
		return strconv.FormatFloat(v, 'f', 1, 64)
	}
	return strconv.FormatFloat(v, 'f', 0, 64)
}
