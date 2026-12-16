package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"time"

	"github.com/basalith/basalith/internal/alerts"
	"github.com/basalith/basalith/internal/buildinfo"
	"github.com/basalith/basalith/internal/cli"
	"github.com/basalith/basalith/internal/config"
	"github.com/basalith/basalith/internal/engine"
	"github.com/basalith/basalith/internal/hostcheck"
	"github.com/basalith/basalith/internal/install"
	"github.com/basalith/basalith/internal/modules"
	"github.com/basalith/basalith/internal/pgsetup"
	"github.com/basalith/basalith/internal/release"
	"github.com/basalith/basalith/internal/store"
	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/updates"
	"github.com/basalith/basalith/internal/upgrade"
)

// memoryTimeout bounds opening the store and each read (memory,
// projects): an unreachable database does not hold back the check (it
// does not alert, doctor says so).
const memoryTimeout = 10 * time.Second

// openAlerts connects "basalith alerts" to the machine.
func openAlerts() (cli.AlertsService, error) {
	return cli.AlertsChannels{Files: system.Files{}, Check: verifyAlerts}, nil
}

// openRequests connects "basalith alerts request": only requests
// from the basalith user (the console) are accepted; a module change
// goes through the installer without its lock, since the command already
// holds the common lock.
func openRequests() (cli.Requests, error) {
	uid, _, err := system.LookupIDs("basalith", "")
	if err != nil {
		return cli.Requests{}, err
	}
	return cli.Requests{Files: system.Files{}, Owner: uint32(uid), Modules: openModulesUnderLock}, nil
}

// alertChannels gives the configured channels to the installer (modules.json and
// "module enable alerts").
func alertChannels() ([]string, error) {
	c, err := alerts.LoadChannels(system.Files{})
	return c.Configured(), err
}

// verifyAlerts is "basalith alerts check", started by the timer as
// root every 5 minutes: the doctor checks with the alert thresholds
// (same dependencies as openHealth), then the sends that are due. The
// progress goes to the unit's log. A zero now means the real time. With no channel
// configured, Check stops right away: no checks, no Postgres.
func verifyAlerts(ctx context.Context, now time.Time) error {
	cfg, err := config.Load(config.DefaultFile)
	if err != nil {
		return err
	}
	files := system.Files{}
	ch, err := alerts.LoadChannels(files)
	if err != nil {
		return err
	}
	clock := time.Now
	if !now.IsZero() {
		clock = func() time.Time { return now }
	}
	r := system.NewExecRunner(io.Discard)
	hd := install.HealthDeps{
		Runner: r, Files: files, Host: hostcheck.Host{Runner: r, Files: files},
		Config: cfg, Version: buildinfo.Version, Now: clock,
	}
	set := cfg.Modules
	if set == nil {
		set = modules.Defaults()
	}
	// A single connection to the store per check, opened on the
	// first read (none without a channel: Check stops before).
	var st *store.Store
	var stErr error
	opened := false
	openStore := func(ctx context.Context) (*store.Store, error) {
		if !opened {
			opened = true
			octx, cancel := context.WithTimeout(ctx, memoryTimeout)
			defer cancel()
			st, stErr = store.Open(octx, cfg.AdminDSN)
		}
		return st, stErr
	}
	defer func() {
		if st != nil {
			st.Close()
		}
	}()
	return alerts.Check(ctx, alerts.CheckDeps{
		Files: files,
		Detect: alerts.DetectDeps{
			AutoReboot: cfg.UpdatesReboot,
			Health: func(ctx context.Context, databases []string) []hostcheck.Result {
				d := hd
				d.Databases = databases
				return install.HealthWith(ctx, d, install.AlertThresholds)
			},
			Projects: func(ctx context.Context) ([]string, error) {
				s, err := openStore(ctx)
				if err != nil {
					return nil, err
				}
				ctx, cancel := context.WithTimeout(ctx, memoryTimeout)
				defer cancel()
				return s.ProjectNames(ctx, engine.ProjectComment)
			},
			Overview: func(ctx context.Context) install.Overview { return install.Summarize(ctx, hd) },
			Memory: func(ctx context.Context, since time.Time) ([]store.MemPoint, error) {
				s, err := openStore(ctx)
				if err != nil {
					return nil, err
				}
				ctx, cancel := context.WithTimeout(ctx, memoryTimeout)
				defer cancel()
				return s.MemSince(ctx, since)
			},
			Cache: func(ctx context.Context, since time.Time) ([]store.CacheSample, error) {
				s, err := openStore(ctx)
				if err != nil {
					return nil, err
				}
				ctx, cancel := context.WithTimeout(ctx, memoryTimeout)
				defer cancel()
				return s.CacheSince(ctx, since)
			},
			Upgrade: func() (upgrade.State, error) { return upgrade.ReadState(files) },
			Updates: func() (updates.State, []updates.Attempt, error) {
				return readUpdatesAlerts(files, buildinfo.Version, pgsetup.Version())
			},
			Modules: set,
			Now:     clock,
		},
		Channels: ch,
		Senders:  alerts.Senders(ch, nil),
		Host:     cfg.PublicHost,
		Log:      os.Stderr,
		Now:      clock,
	})
}

// readUpdatesAlerts reads the check state and the attempt history,
// with the state revised for the binary in place (the version and the Postgres it
// embeds: the file carries those of the last check, which an
// update may have replaced since). Missing file: zero state. Unreadable state:
// the error, with the file's date in CheckedAt (to judge whether it is
// stale). Unreadable history: no attempts, the state is still used
// (doctor says so).
func readUpdatesAlerts(files system.Files, version, embedded string) (updates.State, []updates.Attempt, error) {
	s, err := updates.ReadState(files)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return updates.State{}, nil, nil
	case err != nil:
		var out updates.State
		if fi, lerr := files.Lstat(updates.StatePath); lerr == nil {
			out.CheckedAt = fi.ModTime().UTC()
		}
		return out, nil, err
	}
	s = sanitizeUpdates(s)
	as, err := updates.ReadAttempts(files)
	if err != nil {
		return s.ForBinary(validVersion(version), embedded), nil, fmt.Errorf("%w: %v", alerts.ErrUpdatesAttempts, err)
	}
	return s.ForBinary(validVersion(version), embedded), as, nil
}

// validVersion returns v if it is a published version, otherwise nothing.
func validVersion(v string) string {
	if release.Published(v) {
		return v
	}
	return ""
}

// sanitizeUpdates: the state read back, cleaned (updates.State.Sanitized, as the
// console reads it), then its free texts clipped to the length of an alert.
func sanitizeUpdates(s updates.State) updates.State {
	s = s.Sanitized()
	s.Basalith.Error = alerts.Clip(s.Basalith.Error)
	s.Basalith.Summary = alerts.Clip(s.Basalith.Summary)
	s.Postgres.Detail = alerts.Clip(s.Postgres.Detail)
	return s
}
