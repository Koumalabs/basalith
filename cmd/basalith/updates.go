package main

import (
	"bytes"
	"context"
	"io"
	"time"

	"github.com/basalith/basalith/internal/buildinfo"
	"github.com/basalith/basalith/internal/cli"
	"github.com/basalith/basalith/internal/config"
	"github.com/basalith/basalith/internal/install"
	"github.com/basalith/basalith/internal/modules"
	"github.com/basalith/basalith/internal/release"
	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/units"
	"github.com/basalith/basalith/internal/updates"
)

// runUpdatesVerify is "basalith updates check", started as root every day by
// basalith-updates-check.timer: it checks Basalith (signed release.json, without
// the binary), upstream Postgres, the requested restart and the Ubuntu
// fixes, then writes updates.StatePath.
func runUpdatesVerify(ctx context.Context) error {
	files := system.Files{}
	f := release.Fetcher{}
	return updatesVerify(ctx, updates.CheckDeps{
		Files: files,
		// The commands run (systemctl, apt) are not copied: the
		// service output only says the result.
		Runner:     system.NewExecRunner(io.Discard),
		Latest:     f.LatestWithComponents,
		PGVersions: func(ctx context.Context) ([]byte, error) { return updates.FetchPGVersions(ctx, nil) },
		Installed:  buildinfo.Version,
		BaseURL:    f.BaseURL,
		Network:    updatesNetwork(files),
		Now:        time.Now,
	})
}

// updatesNetwork reads BASALITH_UPDATES_NETWORK in basalith.conf: any value other
// than "on" turns the online check off (fail closed: a typo
// in "off" must not let it through), even if another setting
// is invalid. Missing or empty key, missing or unreadable file: allowed,
// the default value.
func updatesNetwork(f system.Files) bool {
	raw, err := f.Read(config.DefaultFile)
	if err != nil {
		return true
	}
	vals, err := config.ParseFile(bytes.NewReader(raw))
	if err != nil {
		return true
	}
	v := vals[config.KeyUpdatesNetwork]
	return v == "" || v == "on"
}

// startUpdatesVerify starts basalith-updates-check.service without waiting for it
// (cli.Deps.UpdatesStart): after an install or an update, the
// first check rebuilds the state file.
func startUpdatesVerify(ctx context.Context, r system.Runner) error {
	_, err := r.Run(ctx, system.Cmd{Name: "systemctl", Args: []string{"start", "--no-block", units.UpdatesCheckService}})
	return err
}

// updatesVerify takes the previous state (its dates), checks and writes the
// state file. Findings are not errors: only a file that cannot be
// written is one. An unreadable previous state counts as none.
func updatesVerify(ctx context.Context, d updates.CheckDeps) error {
	if prev, err := updates.ReadState(d.Files); err == nil {
		d.Previous = prev
	}
	return updates.WriteState(d.Files, updates.Check(ctx, d))
}

// runUpdatesApply prepares "basalith updates apply" (cli.Deps.UpdatesApply).
func runUpdatesApply() (updates.ApplyDeps, func(), error) {
	d, err := updatesApplyDeps(system.Files{}, system.NewExecRunner(io.Discard))
	return d, func() {}, err
}

func openUpdatesRequests() (cli.UpdatesRequests, error) {
	uid, _, err := system.LookupIDs("basalith", "")
	if err != nil {
		return cli.UpdatesRequests{}, err
	}
	return cli.UpdatesRequests{Files: system.Files{}, Owner: uint32(uid)}, nil
}

// updatesApplyDeps reads the basalith.conf settings (updates module,
// time slot, network, backup module); unreadable: an error, and nothing
// is applied (the files and the clock are returned anyway, to
// write the blocked attempt). Settings reads them again before the update and
// before the restart.
func updatesApplyDeps(files system.Files, r system.Runner) (updates.ApplyDeps, error) {
	s, err := readSettings(files)
	if err != nil {
		return updates.ApplyDeps{Files: files, Now: time.Now}, err
	}
	return updates.ApplyDeps{
		Files:     files,
		Runner:    r,
		Now:       time.Now,
		Hour:      s.UpdatesHour,
		ModuleOn:  s.Modules.On(modules.Updates),
		Network:   s.UpdatesNetwork && updatesNetwork(files),
		BackupsOn: s.Modules.On(modules.Backups),
		Installed: buildinfo.Version,
		Uptime:    func() (time.Duration, error) { return updates.ReadUptime(files) },
		Reboot: func(ctx context.Context) error {
			_, err := r.Run(ctx, system.Cmd{Name: "systemctl", Args: []string{"reboot"}})
			return err
		},
		Settings: func() (bool, bool, error) {
			s, err := readSettings(files)
			if err != nil {
				return false, false, err
			}
			return s.Modules.On(modules.Updates), s.UpdatesNetwork && updatesNetwork(files), nil
		},
		AutoReboot: func() (bool, error) {
			s, err := readSettings(files)
			if err != nil {
				return false, err
			}
			return s.UpdatesReboot, nil
		},
	}, nil
}

// rebootService connects "basalith updates auto-reboot" to the installer.
type rebootService struct{ i *install.Installer }

func (s rebootService) Get(ctx context.Context) (bool, error)  { return s.i.UpdatesReboot(ctx) }
func (s rebootService) Set(ctx context.Context, on bool) error { return s.i.SetUpdatesReboot(ctx, on) }

// openUpdatesReboot prepares the installer for "basalith updates auto-reboot".
func openUpdatesReboot() (cli.UpdatesRebootService, func(), error) {
	logFile, err := install.OpenLog(system.Files{})
	if err != nil {
		return nil, nil, err
	}
	return rebootService{newInstaller(logFile, nil)}, func() { _ = logFile.Close() }, nil
}
