package main

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/basalith/basalith/internal/config"
	"github.com/basalith/basalith/internal/install"
	"github.com/basalith/basalith/internal/modules"
	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/units"
)

func TestModulesOff(t *testing.T) {
	root := t.TempDir()
	f := system.Files{Root: root}
	if err := os.MkdirAll(filepath.Join(root, "/etc/basalith"), 0o755); err != nil {
		t.Fatal(err)
	}

	// Neither basalith.conf nor modules.json: error (upgrade fails closed).
	if _, err := modulesOff(f); err == nil {
		t.Fatal("unreadable state: error expected")
	} else if !strings.Contains(err.Error(), "; ") || strings.Contains(err.Error(), " ; ") {
		t.Fatalf("both causes, joined with \"; \": %v", err)
	}

	// modules.json only.
	if err := os.WriteFile(filepath.Join(root, modules.ViewPath), []byte(`{"modules":{"certificate":false,"firewall":true,"protection":true,"backups":true,"console":true,"alerts":false}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	off, err := modulesOff(f)
	if err != nil || !slices.Equal(off, []modules.Name{modules.Certificate, modules.Cache, modules.Alerts}) {
		t.Fatalf("view: %v, %v", off, err)
	}

	// basalith.conf is authoritative.
	if err := os.WriteFile(filepath.Join(root, "/etc/basalith/basalith.conf"), []byte("BASALITH_PUBLIC_HOST=db.exemple.com\nBASALITH_MODULE_FIREWALL=off\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	off, err = modulesOff(f)
	if err != nil || !slices.Equal(off, []modules.Name{modules.Firewall, modules.Cache, modules.Alerts}) {
		t.Fatalf("conf: %v, %v", off, err)
	}
}

// The updates module notice is decided before the conformance run,
// from the notice marker (written only once the notice is given, or
// by an install): never from the timer files, which
// stay after a rollback.
func TestUpdatesUpgradeNotice(t *testing.T) {
	root := t.TempDir()
	f := system.Files{Root: root}
	for _, d := range []string{"/etc/basalith", units.UnitDir, "/var/lib/basalith"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if got := updatesUpgradeNotice(f); got != "" {
		t.Fatalf("without basalith.conf: %q", got)
	}
	if err := os.WriteFile(filepath.Join(root, config.DefaultFile), []byte("BASALITH_PUBLIC_HOST=db.exemple.com\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	want := "Automatic security updates are on, every night at 04:00; to turn them off, run sudo basalith module disable updates."
	if got := updatesUpgradeNotice(f); got != want {
		t.Fatalf("first time: %q", got)
	}
	// Timer left by an attempt that was rolled back: still announced.
	if err := os.WriteFile(filepath.Join(root, units.UnitDir, units.UpdatesAutoTimer), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := updatesUpgradeNotice(f); got != want {
		t.Fatalf("timer without marker: %q", got)
	}
	// Old French module key: refused like any unknown module, so the
	// settings do not read and there is no notice.
	if err := os.WriteFile(filepath.Join(root, config.DefaultFile), []byte("BASALITH_PUBLIC_HOST=db.exemple.com\nBASALITH_MODULE_MISES_A_JOUR=on\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := updatesUpgradeNotice(f); got != "" {
		t.Fatalf("French module key: %q", got)
	}
	if err := install.MarkUpdatesNoticed(f); err != nil {
		t.Fatal(err)
	}
	if got := updatesUpgradeNotice(f); got != "" {
		t.Fatalf("already announced: %q", got)
	}
}

// BASALITH_UPDATES_NETWORK=off turns the online check off, even if another
// setting is invalid; without a readable basalith.conf, the network stays allowed.
func TestUpdatesNetwork(t *testing.T) {
	root := t.TempDir()
	f := system.Files{Root: root}
	if err := os.MkdirAll(filepath.Join(root, "/etc/basalith"), 0o755); err != nil {
		t.Fatal(err)
	}
	if !updatesNetwork(f) {
		t.Fatal("without a file: network allowed")
	}
	for conf, want := range map[string]bool{
		"BASALITH_PUBLIC_HOST=db.exemple.com\n":                                               true,
		"BASALITH_UPDATES_NETWORK=off\n":                                                      false,
		"BASALITH_UPDATES_NETWORK=on\n":                                                       true,
		"BASALITH_UPDATES_NETWORK=off\nBASALITH_POOLER_PORT=x\n":                              false,
		"BASALITH_UPDATES_NETWORK=off\nBASALITH_MODULE_INCONNU=on\nBASALITH_UPDATES_TIME=3\n": false,
		"BASALITH_UPDATES_NETWORK=Off\n":                                                      false,
		"BASALITH_UPDATES_NETWORK=0\n":                                                        false,
		"BASALITH_UPDATES_NETWORK=on\nBASALITH_POOLER_PORT=x\n":                               true,
		// Old French key: ignored.
		"BASALITH_MAJ_RESEAU=off\n":                               true,
		"BASALITH_MAJ_RESEAU=off\nBASALITH_UPDATES_NETWORK=off\n": false,
	} {
		if err := os.WriteFile(filepath.Join(root, config.DefaultFile), []byte(conf), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := updatesNetwork(f); got != want {
			t.Fatalf("%q: %v", conf, got)
		}
	}
}

// disableUnits leaves out the units that are not installed (the firewall's
// SSH units with UFW or the firewall module off): systemctl disable fails on
// a missing unit file, and the others would not be stopped.
func TestDisableUnits_SkipsMissing(t *testing.T) {
	root := t.TempDir()
	f := system.Files{Root: root}
	if err := os.MkdirAll(filepath.Join(root, units.UnitDir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, units.UnitDir, units.InventoryTimer), []byte("[Timer]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var lines []string
	r := runnerFunc(func(c system.Cmd) { lines = append(lines, strings.Join(append([]string{c.Name}, c.Args...), " ")) })
	if err := disableUnits(context.Background(), r, f, units.InventoryTimer, "basalith-firewall-ssh.path"); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(lines, []string{"systemctl disable --now " + units.InventoryTimer}) {
		t.Fatalf("commands: %q", lines)
	}

	lines = nil
	if err := disableUnits(context.Background(), r, f, "basalith-firewall-ssh.path"); err != nil {
		t.Fatal(err)
	}
	if len(lines) != 0 {
		t.Fatalf("nothing installed, nothing run: %q", lines)
	}
}

type runnerFunc func(system.Cmd)

func (f runnerFunc) Run(_ context.Context, c system.Cmd) (system.Result, error) {
	f(c)
	return system.Result{}, nil
}
