package main

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/alerts"
	"github.com/basalith/basalith/internal/buildinfo"
	"github.com/basalith/basalith/internal/cli"
	"github.com/basalith/basalith/internal/config"
	"github.com/basalith/basalith/internal/inventory"
	"github.com/basalith/basalith/internal/modules"
	"github.com/basalith/basalith/internal/store"
	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/testenv"
	"github.com/basalith/basalith/internal/upgrade"
)

// captureStd replaces os.Stdout and os.Stderr for the duration of fn and returns what
// was written to them.
func captureStd(t *testing.T, fn func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	require.NoError(t, err)
	oldOut, oldErr := os.Stdout, os.Stderr
	os.Stdout, os.Stderr = w, w
	done := make(chan string)
	go func() {
		b, _ := io.ReadAll(r)
		done <- string(b)
	}()
	defer func() {
		os.Stdout, os.Stderr = oldOut, oldErr
	}()
	fn()
	require.NoError(t, w.Close())
	return <-done
}

// The inventory runner logs nothing: a failing "docker logs"
// writes raw Postgres lines to its error output, which would go to the
// basalith-inventory.service log, then into the next inventory.
func TestInventoryDeps_RunnerLogsNothing(t *testing.T) {
	// Built during the capture: a runner wired to os.Stderr
	// would write into the pipe.
	got := captureStd(t, func() {
		d, closeDeps := inventoryDeps(context.Background(), config.Config{}, system.Files{Root: t.TempDir()})
		defer closeDeps()
		_, err := d.Runner.Run(context.Background(), system.Cmd{Name: "sh", Args: []string{"-c", "echo LOG-LINE >&2; exit 3"}})
		assert.Error(t, err)
	})
	assert.Empty(t, got)
}

// The masker carries the basalith.conf secrets and the alerts.conf
// tokens.
func TestInventoryDeps_MasksConfAndAlertTokens(t *testing.T) {
	root := t.TempDir()
	p := filepath.Join(root, alerts.ConfPath)
	require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
	require.NoError(t, os.WriteFile(p, []byte("BASALITH_TELEGRAM_BOT_TOKEN=987654:telegram-token\nBASALITH_DISCORD_WEBHOOK_URL=https://discord.com/api/webhooks/9/hook-secret\n"), 0o600))
	cfg := config.Config{AdminDSN: "postgres://postgres:super-password@127.0.0.1:5432/postgres", AuthPassword: "auth-password"}

	d, closeDeps := inventoryDeps(context.Background(), cfg, system.Files{Root: root})
	defer closeDeps()
	require.NotNil(t, d.Masker)
	got := d.Masker.Mask("sending 987654:telegram-token to https://discord.com/api/webhooks/9/hook-secret, auth-password, super-password")
	for _, s := range []string{"telegram-token", "hook-secret", "auth-password", "super-password"} {
		assert.NotContains(t, got, s)
	}

	// Without alerts.conf: only the configuration secrets.
	d, closeDeps = inventoryDeps(context.Background(), cfg, system.Files{Root: t.TempDir()})
	defer closeDeps()
	assert.NotContains(t, d.Masker.Mask("auth-password"), "auth-password")
}

func TestInventoryDeps_Wiring(t *testing.T) {
	cfg := config.Config{SSLMode: "disable", AdminDSN: "postgres://postgres:x@127.0.0.1:1/postgres?connect_timeout=1"}
	d, closeDeps := inventoryDeps(context.Background(), cfg, system.Files{Root: t.TempDir()})
	defer closeDeps()
	assert.NotNil(t, d.Health)
	assert.NotNil(t, d.View)
	assert.Equal(t, buildinfo.Version, d.Version)
	assert.Equal(t, modules.Defaults(), d.ModuleSet, "no modules in the conf: the default ones")
	assert.Equal(t, "none", d.CertMode)
	assert.NotNil(t, d.CertProbe)

	// Postgres unreachable: an error, without waiting longer than the timeout.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	start := time.Now()
	_, err := d.PG(ctx)
	assert.Error(t, err)
	assert.Less(t, time.Since(start), 3*time.Second)
}

// A write failure returns the "write" step and a short cause, without
// the path or the error text.
func TestInventoryStep(t *testing.T) {
	err := inventoryStep("write", &os.PathError{Op: "open", Path: "/var/lib/basalith/x", Err: os.ErrPermission})
	ie, ok := err.(*cli.InventoryError)
	require.True(t, ok)
	assert.Equal(t, "write", ie.Step)
	assert.Equal(t, "permissions", ie.Cause)
	assert.NotContains(t, ie.Error(), "/var/lib")
}

// The Postgres settings through the superuser connection (integration).
func TestPGSettings_Integration(t *testing.T) {
	s := testenv.StartStack(t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	// The Basalith database and the extension, as the install sets them up.
	st, err := store.Open(ctx, s.AdminDSN)
	require.NoError(t, err)
	st.Close()
	pg := &superuser{dsn: s.AdminDSN}
	defer pg.close()
	c, err := pg.get(ctx)
	require.NoError(t, err)
	_, err = c.Exec(ctx, "CREATE EXTENSION IF NOT EXISTS pg_stat_statements")
	require.NoError(t, err)
	vals, err := pg.settings(ctx)
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(vals[inventory.PGServerVersion], "18"), vals[inventory.PGServerVersion])
	for _, k := range []string{inventory.PGMaxConnections, inventory.PGSharedBuffers, inventory.PGEffectiveCacheSize} {
		assert.NotEmpty(t, vals[k], k)
	}
	assert.Equal(t, "on", vals[inventory.PGStatStatements])
	names, err := pg.projects(ctx)
	require.NoError(t, err)
	assert.NotNil(t, names)
}

// The Ports page takes the lists doctor's "ports" check read during Health:
// never a second reading of the machine. Before Health, nothing.
func TestInventoryDeps_PortsFromHealth(t *testing.T) {
	d, closeDeps := inventoryDeps(context.Background(), config.Config{}, system.Files{Root: t.TempDir()})
	defer closeDeps()
	require.NotNil(t, d.Ports)
	_, err := d.Ports(context.Background())
	assert.Error(t, err, "not read yet")
}

// What the console is told of an update that only root can see.
func TestUpgradeInProgress(t *testing.T) {
	f := system.Files{Root: t.TempDir()}
	p := filepath.Join(f.Root, upgrade.StatePath)
	require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
	assert.Nil(t, upgradeInProgress(f), "never updated")
	put := func(s string) { require.NoError(t, os.WriteFile(p, []byte(s), 0o600)) }
	put(`{"from":"v0.3.0","to":"v0.3.1","phase":"` + string(upgrade.Staged) + `"}`)
	assert.Equal(t, &inventory.Upgrade{Phase: inventory.UpgradeInterrupted}, upgradeInProgress(f))
	unlock, err := upgrade.FileLock(f)()
	require.NoError(t, err)
	assert.Equal(t, &inventory.Upgrade{Phase: inventory.UpgradeRunning}, upgradeInProgress(f))
	unlock()
	put("{")
	assert.Equal(t, &inventory.Upgrade{Phase: inventory.UpgradeUnknown}, upgradeInProgress(f))
}

// After Health, the Ports page gets the very lists the "ports" check read.
func TestInventoryDeps_PortsAfterHealth(t *testing.T) {
	cfg := config.Config{Settings: config.DefaultSettings()}
	cfg.Modules = modules.Defaults()
	cfg.Modules[modules.Firewall] = false
	files := system.Files{Root: t.TempDir()}
	hd := healthDeps(cfg, files)
	stub := portsStub("tcp LISTEN 0 128 0.0.0.0:3000 0.0.0.0:* users:((\"node\",pid=9,fd=3))\n")
	hd.Runner, hd.Host.Runner = stub, stub
	d, closeDeps := inventoryDepsWith(context.Background(), cfg, files, hd)
	defer closeDeps()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	d.Health(ctx)
	v, err := d.Ports(ctx)
	require.NoError(t, err)
	assert.Equal(t, "off", v.Mode)
	require.Len(t, v.Open, 1)
	assert.Equal(t, 3000, v.Open[0].Port)
	assert.Equal(t, "node", v.Open[0].Program)
}

// portsStub answers ss with out; every other command fails.
type portsStub string

func (s portsStub) Run(_ context.Context, c system.Cmd) (system.Result, error) {
	if c.Name == "ss" {
		return system.Result{Stdout: []byte(s)}, nil
	}
	return system.Result{}, errors.New("not on this machine")
}
