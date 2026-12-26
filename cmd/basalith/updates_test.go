package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/alerts"
	"github.com/basalith/basalith/internal/config"
	"github.com/basalith/basalith/internal/release"
	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/system/systemtest"
	"github.com/basalith/basalith/internal/updates"
)

func updatesTestDeps(t *testing.T, root string) updates.CheckDeps {
	t.Helper()
	r := systemtest.New(t)
	r.On("systemctl is-enabled", system.Result{Stdout: []byte("enabled\n")}, nil)
	r.On("apt-config shell UU APT::Periodic::Unattended-Upgrade", system.Result{Stdout: []byte("UU='1'\n")}, nil)
	r.On("apt-get -s -o Debug::NoLocking=1 upgrade", system.Result{Stdout: []byte("0 upgraded, 0 newly installed\n")}, nil)
	return updates.CheckDeps{
		Files:  system.Files{Root: root},
		Runner: r,
		Latest: func(context.Context) (release.Manifest, release.Components, error) {
			return release.Manifest{Version: "v1.4.2", SecuritySince: "v1.4.2", Postgres: "18.6", PgBouncer: "1.24.1", Summary: "Fix."}, nil, nil
		},
		PGVersions: func(context.Context) ([]byte, error) { return nil, errors.New("offline") },
		Installed:  "v1.4.1",
		BaseURL:    "https://github.com/exemple/basalith/releases",
		Network:    true,
		Now:        func() time.Time { return time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC) },
	}
}

// Findings (security update, unreadable Postgres) are not a
// failure: the file is written and nothing is returned. The previous state is
// kept (date of the last success).
func TestUpdatesVerify_ExitZeroWithFindings(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, "/var/lib/basalith"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(root, "/var/run"), 0o755))
	d := updatesTestDeps(t, root)
	prevPending := time.Date(2026, 11, 10, 0, 0, 0, 0, time.UTC)
	require.NoError(t, updates.WriteState(d.Files, updates.State{CheckedAt: prevPending, Postgres: updates.PostgresCheck{BehindSince: prevPending}}))

	require.NoError(t, updatesVerify(context.Background(), d))
	s, err := updates.ReadState(d.Files)
	require.NoError(t, err)
	assert.Equal(t, updates.StatusAttention, s.Basalith.Status)
	assert.True(t, s.Basalith.Security)
	assert.Equal(t, updates.StatusError, s.Postgres.Status)
	assert.Equal(t, prevPending, s.Postgres.BehindSince.UTC(), "previous state kept")
	assert.Equal(t, d.Now(), s.CheckedAt.UTC())
}

// The file could not be written: the only error returned.
func TestUpdatesVerify_WriteError(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, "/var/run"), 0o755))
	assert.Error(t, updatesVerify(context.Background(), updatesTestDeps(t, root)))
}

// After an install or an update: the service is started without
// being waited for (it waits for the common lock itself).
func TestStartUpdatesVerify(t *testing.T) {
	r := systemtest.New(t)
	r.On("systemctl start --no-block basalith-updates-check.service", system.Result{}, nil)
	require.NoError(t, startUpdatesVerify(context.Background(), r))
	assert.Equal(t, []string{"systemctl start --no-block basalith-updates-check.service"}, r.Lines())

	r = systemtest.New(t)
	r.On("systemctl start", system.Result{}, errors.New("Unit basalith-updates-check.service not found."))
	assert.Error(t, startUpdatesVerify(context.Background(), r))
}

// The "updates apply" settings come from basalith.conf: module,
// time slot, network, backups; the restart goes through systemctl reboot.
func TestUpdatesApplyDeps(t *testing.T) {
	root := t.TempDir()
	f := system.Files{Root: root}
	require.NoError(t, os.MkdirAll(filepath.Join(root, "/etc/basalith"), 0o755))
	r := systemtest.New(t)
	r.On("systemctl reboot", system.Result{}, nil)

	d0, err := updatesApplyDeps(f, r)
	assert.Error(t, err, "basalith.conf missing: nothing is applied")
	assert.NotNil(t, d0.Files, "the files are used to write the blocked attempt")
	assert.NotNil(t, d0.Now)

	write := func(conf string) {
		require.NoError(t, os.WriteFile(filepath.Join(root, config.DefaultFile), []byte(conf), 0o600))
	}
	write("BASALITH_PUBLIC_HOST=db.exemple.com\n")
	d, err := updatesApplyDeps(f, r)
	require.NoError(t, err)
	assert.True(t, d.ModuleOn)
	assert.True(t, d.Network)
	assert.True(t, d.BackupsOn)
	assert.Equal(t, "04:00", d.Hour)
	assert.Equal(t, r, d.Runner, "dpkg-query goes through the runner")

	write("BASALITH_PUBLIC_HOST=db.exemple.com\nBASALITH_MODULE_UPDATES=off\nBASALITH_MODULE_BACKUPS=off\nBASALITH_UPDATES_TIME=05:30\nBASALITH_UPDATES_NETWORK=off\n")
	d, err = updatesApplyDeps(f, r)
	require.NoError(t, err)
	assert.False(t, d.ModuleOn)
	assert.False(t, d.Network)
	assert.False(t, d.BackupsOn)
	assert.Equal(t, "05:30", d.Hour)

	require.NoError(t, d.Reboot(context.Background()))
	assert.Equal(t, []string{"systemctl reboot"}, r.Lines())

	// Settings reads basalith.conf again on each call.
	write("BASALITH_PUBLIC_HOST=db.exemple.com\n")
	d, err = updatesApplyDeps(f, r)
	require.NoError(t, err)
	require.NotNil(t, d.Settings)
	on, network, err := d.Settings()
	require.NoError(t, err)
	assert.True(t, on)
	assert.True(t, network)
	write("BASALITH_PUBLIC_HOST=db.exemple.com\nBASALITH_UPDATES_NETWORK=off\n")
	on, network, err = d.Settings()
	require.NoError(t, err)
	assert.True(t, on)
	assert.False(t, network)
	write("BASALITH_PUBLIC_HOST=db.exemple.com\nBASALITH_MODULE_UPDATES=off\n")
	on, _, err = d.Settings()
	require.NoError(t, err)
	assert.False(t, on)
	write("BASALITH_UPDATES_TIME=25:00\n")
	_, _, err = d.Settings()
	assert.Error(t, err)
}

// readUpdatesAlerts returns the state revised for the binary in place: right after an
// update, the file still carries the old version, which must not
// alert.
func TestReadUpdatesAlerts(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, "/var/lib/basalith"), 0o755))
	files := system.Files{Root: root}

	// Missing file: zero state, no error.
	s, as, err := readUpdatesAlerts(files, "v1.4.2", "18.6")
	require.NoError(t, err)
	assert.True(t, s.CheckedAt.IsZero())
	assert.Empty(t, as)

	checked := time.Now().Add(-time.Hour).UTC().Truncate(time.Second)
	require.NoError(t, updates.WriteState(files, updates.State{CheckedAt: checked, Basalith: updates.BasalithCheck{
		Status: updates.StatusAttention, Installed: "v1.4.1", Latest: "v1.4.2", Security: true, SecuritySince: "v1.4.2", Postgres: "18.6"}}))
	require.NoError(t, updates.WriteAttempts(files, []updates.Attempt{{At: checked, Version: "v1.4.2", Result: updates.ResultInstalled}}))

	s, as, err = readUpdatesAlerts(files, "v1.4.2", "18.6")
	require.NoError(t, err)
	assert.False(t, s.Basalith.Security, "the binary in place is already the security version")
	assert.Equal(t, "v1.4.2", s.Basalith.Installed)
	require.Len(t, as, 1)

	// Unreadable history: the state is still used, without attempts.
	require.NoError(t, os.WriteFile(filepath.Join(root, updates.AttemptsPath), []byte("{not json"), 0o640))
	s, as, err = readUpdatesAlerts(files, "v1.4.1", "18.6")
	require.ErrorIs(t, err, alerts.ErrUpdatesAttempts)
	assert.True(t, s.Basalith.Security)
	assert.Empty(t, as)

	// Unreadable state: the error, with the file's date to judge whether it is stale.
	old := time.Now().Add(-100 * time.Hour)
	p := filepath.Join(root, updates.StatePath)
	require.NoError(t, os.WriteFile(p, []byte("{not json"), 0o640))
	require.NoError(t, os.Chtimes(p, old, old))
	s, _, err = readUpdatesAlerts(files, "v1.4.1", "18.6")
	require.Error(t, err)
	assert.WithinDuration(t, old, s.CheckedAt, time.Second)
}

// A state file edited by hand puts nothing foreign into the alerts.
func TestReadUpdatesAlerts_ValidatesFields(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, "/var/lib/basalith"), 0o755))
	files := system.Files{Root: root}
	checked := time.Now().Add(-time.Hour).UTC().Truncate(time.Second)
	require.NoError(t, updates.WriteState(files, updates.State{CheckedAt: checked,
		Basalith: updates.BasalithCheck{Status: updates.StatusAttention, Installed: "v1.4.1", Latest: "v9\n@everyone",
			Postgres: "18.6\x1b[31m", Security: true, Error: "x\x1b[31m‮" + strings.Repeat("é", 1000)},
		Postgres: updates.PostgresCheck{Status: updates.StatusAttention, Embedded: "18.6", Upstream: "<script>", Detail: "d\x1b[0m"},
		Reboot:   updates.RebootCheck{Packages: []string{"libc6", "bad pkg\n"}},
	}))
	s, _, err := readUpdatesAlerts(files, "v1.4.1", "18.6")
	require.NoError(t, err)
	assert.Empty(t, s.Basalith.Latest)
	assert.Empty(t, s.Basalith.Postgres)
	assert.Empty(t, s.Postgres.Upstream)
	assert.False(t, s.Basalith.Security)
	assert.NotContains(t, s.Basalith.Error, "\x1b")
	assert.NotContains(t, s.Postgres.Detail, "\x1b")
	assert.LessOrEqual(t, len([]rune(s.Basalith.Error)), 200)
	assert.Equal(t, []string{"libc6"}, s.Reboot.Packages)
}

// Unreadable history: the ErrUpdatesAttempts error, the state stays readable.
func TestReadUpdatesAlerts_AttemptsErrorIsMarked(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, "/var/lib/basalith"), 0o755))
	files := system.Files{Root: root}
	require.NoError(t, updates.WriteState(files, updates.State{CheckedAt: time.Now().UTC()}))
	require.NoError(t, os.WriteFile(filepath.Join(root, updates.AttemptsPath), []byte("{not json"), 0o640))
	s, as, err := readUpdatesAlerts(files, "v1.4.1", "18.6")
	require.ErrorIs(t, err, alerts.ErrUpdatesAttempts)
	assert.Empty(t, as)
	assert.False(t, s.CheckedAt.IsZero())
}

// The automatic restart follows BASALITH_UPDATES_REBOOT, read again on each
// call; off when absent, and off (with an error) when the file is unreadable.
func TestUpdatesApplyDeps_AutoReboot(t *testing.T) {
	root := t.TempDir()
	f := system.Files{Root: root}
	require.NoError(t, os.MkdirAll(filepath.Join(root, "/etc/basalith"), 0o755))
	write := func(conf string) {
		require.NoError(t, os.WriteFile(filepath.Join(root, config.DefaultFile), []byte(conf), 0o600))
	}
	write("BASALITH_PUBLIC_HOST=db.exemple.com\n")
	d, err := updatesApplyDeps(f, systemtest.New(t))
	require.NoError(t, err)
	require.NotNil(t, d.AutoReboot)
	on, err := d.AutoReboot()
	require.NoError(t, err)
	assert.False(t, on, "absent means off")

	write("BASALITH_PUBLIC_HOST=db.exemple.com\nBASALITH_UPDATES_REBOOT=on\n")
	on, err = d.AutoReboot()
	require.NoError(t, err)
	assert.True(t, on)

	write("BASALITH_PUBLIC_HOST=db.exemple.com\nBASALITH_UPDATES_REBOOT=yes\n")
	on, err = d.AutoReboot()
	assert.Error(t, err)
	assert.False(t, on, "a typo never restarts")
}
