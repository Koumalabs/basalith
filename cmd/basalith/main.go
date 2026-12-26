package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/basalith/basalith/internal/backup"
	"github.com/basalith/basalith/internal/cli"
	"github.com/basalith/basalith/internal/config"
	"github.com/basalith/basalith/internal/console"
	"github.com/basalith/basalith/internal/engine"
	"github.com/basalith/basalith/internal/firewall"
	"github.com/basalith/basalith/internal/hostcheck"
	"github.com/basalith/basalith/internal/install"
	"github.com/basalith/basalith/internal/pgsetup"
	"github.com/basalith/basalith/internal/status"
	"github.com/basalith/basalith/internal/store"
	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/units"
	"github.com/basalith/basalith/internal/upgrade"
)

// stopSignals stop the running command through its context. SIGHUP is one
// of them: an SSH disconnect does not kill the command before it could stop
// cleanly (upgrade ignores it once the replacement has started).
var stopSignals = []os.Signal{os.Interrupt, syscall.SIGTERM, syscall.SIGHUP}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), stopSignals...)
	root := cli.NewRootCommand(cli.Deps{Out: os.Stdout, Err: os.Stderr, In: os.Stdin, Projects: openProjects, CacheAccess: openCacheAccess, Admins: openAdmins, Collect: runCollector, FirewallBoot: bootFirewall, Firewall: openFirewall, Backups: openBackups, Restores: openRestores, Install: openInstaller, Health: openHealth, Cert: openCert, InstallTUI: installTUI, Upgrade: openUpgrade, UpgradeApply: openUpgradeApply, FrenchLeftovers: func() []string { return install.HostFrenchLeftovers(system.Files{}) }, UpgradeState: readUpgradeState, UpgradeRunning: func() bool { return upgrade.Running(system.Files{}) }, Uninstall: openUninstall, TrimLogs: trimLogs, Modules: openModules, ModuleView: moduleView, Alerts: openAlerts, Requests: openRequests, Pool: openPool, Domain: openDomain, Passwords: openPasswords, DomainRequests: openDomainRequests, PoolRequests: openPoolRequests, Lock: commonLock, FromTimer: fromTimer, Inventory: runInventory, UpdatesVerify: runUpdatesVerify, UpdatesApply: runUpdatesApply, UpdatesRequests: openUpdatesRequests, UpdatesLock: upgrade.ApplyLock(system.Files{}), UpdatesReboot: openUpdatesReboot, BackupLock: func() (func(), error) { return backup.TryLock(system.Files{}, "") }, UpdatesStart: func(ctx context.Context) error { return startUpdatesVerify(ctx, system.NewExecRunner(io.Discard)) }, IsRoot: func() bool { return os.Geteuid() == 0 }})
	code := cli.Run(ctx, root)
	stop()
	os.Exit(code)
}

// commonLock takes the lock shared by the commands that change the machine
// (upgrade.LockPath), waiting at most wait. Before the first install, its
// directory does not exist yet: it is created with the permissions the
// install gives it.
func commonLock(ctx context.Context, wait time.Duration) (func(), error) {
	files := system.Files{}
	// Only if missing: /var/lib/basalith can be a link to another disk, which
	// MkdirAll would refuse.
	dir := filepath.Dir(upgrade.LockPath)
	if _, err := os.Stat(dir); errors.Is(err, fs.ErrNotExist) {
		if err := files.MkdirAll(dir, 0o711, "root", "root"); err != nil {
			return nil, err
		}
	}
	return upgrade.WaitLock(ctx, files, wait)
}

// fromTimer says whether systemd started the command: it gives
// INVOCATION_ID to every service it starts (timers included).
func fromTimer() bool { return os.Getenv("INVOCATION_ID") != "" }

// trimLogs caps the Postgres log directory and the pooler log (basalith
// logs trim).
func trimLogs(ctx context.Context) ([]string, error) {
	return trimLogsIn(ctx, system.NewExecRunner(io.Discard), system.Files{}, time.Now())
}

// trimLogsIn returns one line per log emptied or shortened.
func trimLogsIn(ctx context.Context, r system.Runner, f system.Files, now time.Time) ([]string, error) {
	names, err := status.Trim(ctx, r, f, pgsetup.HostLogDir, status.MaxLogFileBytes, now)
	var lines []string
	for _, n := range names {
		lines = append(lines, "Log emptied: "+n)
	}
	dropped, perr := status.TrimPoolerLog(f, units.PoolerLogPath, status.MaxPoolerLogBytes)
	if dropped > 0 {
		lines = append(lines, fmt.Sprintf("Log shortened: %s (kept the last %d MiB)", filepath.Base(units.PoolerLogPath), status.MaxPoolerLogBytes>>20))
	}
	return lines, errors.Join(err, perr)
}

// openProjects creates the engine on demand, when a `project` command runs.
func openProjects(ctx context.Context) (cli.ProjectService, func(), error) {
	cfg, err := config.Load(config.DefaultFile)
	if err != nil {
		return nil, nil, err
	}
	// Starting the engine sets up the explorer roles.
	if err := cfg.RequireExplorer(); err != nil {
		return nil, nil, err
	}
	pooler := engine.NewPgBouncerPooler(cfg.PgBouncerProjectsFile, cfg.PoolerAdminDSN, cfg.BackendHost, cfg.BackendPort)
	es := engine.Settings{
		PublicHost:  cfg.PublicHost,
		PoolerPort:  cfg.PoolerPort,
		SSLMode:     cfg.SSLMode,
		ICULocale:   cfg.ICULocale,
		BackendHost: cfg.BackendHost,
		BackendPort: cfg.BackendPort,
	}
	e, err := engine.Open(ctx, cfg.AdminDSN, engine.Secrets{AuthPassword: cfg.AuthPassword, ExplorerPassword: cfg.ExplorerPassword}, pooler, es)
	if err != nil {
		return nil, nil, err
	}
	return markNewProjects{ProjectService: e, dir: cfg.BackupDir, warn: os.Stderr, now: time.Now}, e.Close, nil
}

// openAdmins opens the console store on demand, when an `admin` command runs.
func openAdmins(ctx context.Context) (cli.AdminService, func(), error) {
	cfg, err := config.Load(config.DefaultFile)
	if err != nil {
		return nil, nil, err
	}
	s, err := store.Open(ctx, cfg.AdminDSN)
	if err != nil {
		return nil, nil, err
	}
	return s, s.Close, nil
}

// runCollector reads the configuration and starts the metrics collector
// (basalith collect) until ctx is canceled.
func runCollector(ctx context.Context) error {
	cfg, err := config.Load(config.DefaultFile)
	if err != nil {
		return err
	}
	return console.RunCollector(ctx, cfg, slog.New(slog.NewTextHandler(os.Stderr, nil)))
}

// bootFirewall reloads the firewall at boot, as root, with today's SSH ports
// (see firewall.Boot).
func bootFirewall(ctx context.Context) error {
	r := system.NewExecRunner(os.Stderr)
	return firewall.Boot(ctx, r, system.Files{}, func(ctx context.Context) ([]int, error) {
		return hostcheck.SSHPorts(ctx, r, system.Files{})
	})
}

// backupService connects `basalith backup` to the disk and to Docker.
type backupService struct {
	job backup.Job
}

func (s backupService) Run(ctx context.Context, dbs []string) backup.Report {
	return s.job.Run(ctx, dbs, time.Now())
}

func (s backupService) List(db string) ([]backup.Backup, error) {
	if db == "" {
		return backup.ListAll(s.job.Dir)
	}
	return backup.List(s.job.Dir, db)
}

// openBackups reads the configuration and prepares the backups (backup run,
// backup list); trace receives the commands that were run.
func openBackups(trace io.Writer) (cli.BackupService, error) {
	cfg, err := config.Load(config.DefaultFile)
	if err != nil {
		return nil, err
	}
	job := backup.Job{
		Dumper:    backup.Dumper{Owner: "root", Group: "basalith"},
		Runner:    system.NewExecRunner(trace),
		Dir:       cfg.BackupDir,
		Retention: time.Duration(cfg.BackupRetentionDays) * 24 * time.Hour,
	}
	if cfg.S3.Enabled() {
		// Built only by `backup run`: `backup list` does not depend on it.
		job.NewUploader = func() (backup.Uploader, error) { return backup.NewS3(cfg) }
	}
	return backupService{job: job}, nil
}

// restoreService connects `basalith restore` to the disk and to Docker.
type restoreService struct {
	dir    string
	runner system.Runner
}

func (s restoreService) Open(base, selector string) (backup.Backup, error) {
	return backup.OpenBackup(s.dir, base, selector)
}

func (s restoreService) Check(ctx context.Context, b backup.Backup) error {
	return backup.Check(ctx, s.runner, b)
}

func (s restoreService) Restore(ctx context.Context, b backup.Backup, target, owner string) error {
	return backup.Restore(ctx, s.runner, b, target, owner)
}

// openRestores reads the configuration and prepares the restore (restore).
func openRestores() (cli.RestoreService, error) {
	cfg, err := config.Load(config.DefaultFile)
	if err != nil {
		return nil, err
	}
	return restoreService{dir: cfg.BackupDir, runner: system.NewExecRunner(os.Stderr)}, nil
}
