package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"sync"
	"syscall"
	"time"

	"github.com/basalith/basalith/internal/config"
	"github.com/basalith/basalith/internal/install"
	"github.com/basalith/basalith/internal/modules"
	"github.com/basalith/basalith/internal/release"
	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/units"
	"github.com/basalith/basalith/internal/upgrade"
)

// openUpgrade prepares `basalith upgrade`: verified download, binaries
// run for real, log /var/log/basalith/upgrade.log (0600).
func openUpgrade() (upgrade.Deps, func(), error) {
	files := system.Files{}
	logFile, err := openUpgradeLog(files)
	if err != nil {
		return upgrade.Deps{}, nil, err
	}
	r := system.NewExecRunner(logFile)
	return upgrade.Deps{
		Files:     files,
		Log:       logFile,
		Lock:      upgrade.FileLock(files),
		Secrets:   knownSecrets(),
		Now:       time.Now,
		Installed: installFinished,
		Fetch: func(ctx context.Context, version string) (release.Release, error) {
			return release.Fetcher{}.Fetch(ctx, version, runtime.GOARCH)
		},
		ReadFile:      os.ReadFile,
		HoldSignals:   holdSignals,
		Version:       upgrade.ExecVersion,
		Apply:         upgrade.ExecApply,
		SupportsApply: upgrade.ExecSupportsApply,
		Restart: func(ctx context.Context, names ...string) error {
			_, err := r.Run(ctx, system.Cmd{Name: "systemctl", Args: append([]string{"restart"}, names...)})
			return err
		},
		SupportsModules: upgrade.ExecSupportsModules,
		ModulesOff:      func() ([]modules.Name, error) { return modulesOff(files) },
		Preflight: func(ctx context.Context) error {
			return newInstaller(logFile, nil).FirewallOffCheck(ctx)
		},
		IPMode: func() (bool, error) {
			s, err := readSettings(files)
			return install.IPMode(s), err
		},
		PostgresUID: func() (int, error) {
			uid, _, err := system.LookupIDs(units.PostgresAccount, "")
			return uid, err
		},
		ProbeDir: "/var/lib/basalith",
		ForgetUnits: func(ctx context.Context) error {
			return units.RemoveUnits(ctx, r, files, upgrade.ForgottenUnits...)
		},
		DisableUnits: func(ctx context.Context, names ...string) error {
			return disableUnits(ctx, r, files, names...)
		},
	}, func() { _ = logFile.Close() }, nil
}

// disableUnits disables and stops the units that are installed: systemctl
// disable fails on a missing unit file (the firewall's SSH units with UFW or
// the module off), and would then stop none of the others.
func disableUnits(ctx context.Context, r system.Runner, f system.Files, names ...string) error {
	var present []string
	for _, n := range names {
		if _, err := f.Lstat(units.UnitDir + "/" + n); err == nil {
			present = append(present, n)
		}
	}
	if len(present) == 0 {
		return nil
	}
	_, err := r.Run(ctx, system.Cmd{Name: "systemctl", Args: append([]string{"disable", "--now"}, present...)})
	return err
}

// modulesOff reads the disabled modules in basalith.conf, or failing that in
// the module view. If neither is readable: an error, and upgrade
// fails closed.
func modulesOff(f system.Files) ([]modules.Name, error) {
	s, confErr := readSettings(f)
	if confErr == nil {
		return s.Modules.Off(), nil
	}
	v, viewErr := modules.ReadView(f)
	if viewErr != nil {
		return nil, fmt.Errorf("%s; %s", confErr, viewErr)
	}
	return v.Set().Off(), nil
}

// readSettings reads the basalith.conf settings (the file alone).
func readSettings(f system.Files) (config.Settings, error) {
	raw, err := f.Read(config.DefaultFile)
	if err != nil {
		return config.Settings{}, fmt.Errorf("could not read %s: %w", config.DefaultFile, err)
	}
	vals, err := config.ParseFile(bytes.NewReader(raw))
	if err != nil {
		return config.Settings{}, fmt.Errorf("%s unreadable: %w", config.DefaultFile, err)
	}
	s, err := config.ParseSettings(vals)
	if err != nil {
		return config.Settings{}, fmt.Errorf("%s: %w", config.DefaultFile, err)
	}
	return s, nil
}

// holdSignals: once the replacement has started, upgrade goes to the end or
// rolls back even if the terminal disappears. SIGHUP no longer stops
// the command; neither does SIGPIPE (output through a pipe, "ssh host sudo
// basalith upgrade", whose reader is gone): the write fails, nothing
// more. Ctrl-C and SIGTERM still trigger the rollback. Nothing
// is restored: the process ends with the update. A SIGHUP
// received afterwards cancels nothing: it calls onHangup (the screen stops writing).
func holdSignals(onHangup func()) {
	holdOnce.Do(func() {
		signal.Ignore(syscall.SIGHUP, syscall.SIGPIPE)
		hup := make(chan os.Signal, 1)
		signal.Notify(hup, syscall.SIGHUP) // the context no longer receives it
		go func() {
			<-hup
			hangupMu.Lock()
			defer hangupMu.Unlock()
			for _, f := range hangups {
				f()
			}
			hungUp = true
		}()
	})
	hangupMu.Lock()
	defer hangupMu.Unlock()
	if hungUp {
		onHangup()
		return
	}
	hangups = append(hangups, onHangup)
}

var (
	holdOnce sync.Once
	hangupMu sync.Mutex
	hangups  []func()
	hungUp   bool
)

// readUpgradeState reads the state of the last update (doctor, status).
func readUpgradeState() (upgrade.State, error) { return upgrade.ReadState(system.Files{}) }

// knownSecrets reads the basalith.conf secrets (root) to mask them in
// the "upgrade apply" output. A secret that the new binary generates
// during apply is not there yet: there, the masking relies on
// the installer (system.Redact in drive and toStepError, masked
// runner). Unreadable configuration: no further masking, and apply
// will report the error.
func knownSecrets() []string {
	cfg, err := config.Load(config.DefaultFile)
	if err != nil {
		return nil
	}
	return []string{cfg.AdminDSN, cfg.PoolerAdminDSN, cfg.AuthPassword, cfg.ExplorerPassword,
		cfg.PostgresPassword, cfg.PoolerAdminPassword, cfg.ValkeyAdminPassword, cfg.S3.AccessKey, cfg.S3.SecretKey}
}

// openUpgradeApply prepares `basalith upgrade apply`: the installer of
// `basalith install` (commands in install.log), as a conformance run.
func openUpgradeApply(events chan<- install.Event) (upgrade.ApplyDeps, func(), error) {
	logFile, err := install.OpenLog(system.Files{})
	if err != nil {
		return upgrade.ApplyDeps{}, nil, err
	}
	inst := newInstaller(logFile, events)
	return upgrade.ApplyDeps{
		Reconcile:   inst.Reconcile,
		Known:       upgrade.KnownFailuresFromEnv(),
		Now:         time.Now,
		Sleep:       sleepCtx,
		WriteReport: upgrade.WriteReportFromEnv,
		Notice:      updatesUpgradeNotice(system.Files{}),
		Noticed:     func() error { return install.MarkUpdatesNoticed(system.Files{}) },
	}, func() { _ = logFile.Close() }, nil
}

// updatesUpgradeNotice returns the updates module notice (upgrade.UpdatesNotice)
// from basalith.conf and the notice marker (install.UpdatesNoticePath);
// unreadable basalith.conf: nothing (the conformance run will say what is
// wrong).
func updatesUpgradeNotice(f system.Files) string {
	raw, err := f.Read(config.DefaultFile)
	if err != nil {
		return ""
	}
	vals, err := config.ParseFile(bytes.NewReader(raw))
	if err != nil {
		return ""
	}
	s, err := config.ParseSettings(vals)
	if err != nil {
		return ""
	}
	return upgrade.UpdatesNotice(vals, s, install.UpdatesNoticed(f))
}

// installFinished returns an error if the steps are not all done (a state
// from before the cache step is migrated by install.Load).
func installFinished() error {
	st, err := install.Load(system.Files{}, install.StatePath)
	if err != nil {
		return err
	}
	for n := range install.StepTitles() {
		if !st.IsDone(n + 1) {
			return errors.New("Basalith is not installed, or the install is not finished: run \"sudo basalith install\"")
		}
	}
	return nil
}

// openUpgradeLog opens upgrade.log for appending, without following a symbolic link.
func openUpgradeLog(f system.Files) (*os.File, error) {
	if err := f.MkdirAll(filepath.Clean(install.LogDir), 0o700, "root", "root"); err != nil {
		return nil, err
	}
	file, err := os.OpenFile(upgrade.LogPath, os.O_WRONLY|os.O_APPEND|os.O_CREATE|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, fmt.Errorf("opening %s: %w", upgrade.LogPath, err)
	}
	if err := file.Chmod(0o600); err != nil {
		_ = file.Close()
		return nil, fmt.Errorf("chmod of %s: %w", upgrade.LogPath, err)
	}
	return file, nil
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
