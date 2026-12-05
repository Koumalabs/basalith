package inventory_test

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/basalith/basalith/internal/config"
	"github.com/basalith/basalith/internal/hostcheck"
	"github.com/basalith/basalith/internal/inventory"
	"github.com/basalith/basalith/internal/modules"
	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/units"
)

// fakeHost simulates systemctl, journalctl and docker. By default, each unit
// requested is loaded and active; units overrides properties per unit.
type fakeHost struct {
	t  *testing.T
	mu sync.Mutex

	units      map[string]map[string]string
	showErr    error
	inspectOut string
	inspectErr error
	journal    map[string]string // unit → journalctl output
	journalErr map[string]error
	dockerLogs map[string]system.Result
	ufwOut     string // output of "ufw status"; empty: no ufw
	calls      []string
}

func newHost(t *testing.T) *fakeHost {
	return &fakeHost{
		t:     t,
		units: map[string]map[string]string{},
		inspectOut: "/basalith-postgres running 0 2026-11-10T08:00:00.123456789Z\n" +
			"/basalith-pgbouncer running 0 2026-11-10T08:00:01Z\n",
		journal:    map[string]string{},
		journalErr: map[string]error{},
		dockerLogs: map[string]system.Result{},
	}
}

func (h *fakeHost) Calls() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.calls...)
}

func (h *fakeHost) Run(_ context.Context, c system.Cmd) (system.Result, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	line := strings.Join(append([]string{c.Name}, c.Args...), " ")
	h.calls = append(h.calls, line)
	switch {
	case c.Name == "systemctl" && len(c.Args) > 2 && c.Args[0] == "show":
		if h.showErr != nil {
			return system.Result{}, h.showErr
		}
		var b strings.Builder
		for _, u := range c.Args[3:] {
			b.WriteString(h.block(u))
			b.WriteString("\n")
		}
		return system.Result{Stdout: []byte(b.String())}, nil
	case c.Name == "docker" && len(c.Args) > 0 && c.Args[0] == "inspect":
		if h.inspectErr != nil {
			return system.Result{Stdout: []byte(h.inspectOut)}, h.inspectErr
		}
		return system.Result{Stdout: []byte(h.inspectOut)}, nil
	case c.Name == "docker" && len(c.Args) > 0 && c.Args[0] == "logs":
		name := c.Args[len(c.Args)-1]
		return h.dockerLogs[name], nil
	case c.Name == "ufw":
		if h.ufwOut == "" {
			return system.Result{}, exec.ErrNotFound
		}
		return system.Result{Stdout: []byte(h.ufwOut)}, nil
	case c.Name == "journalctl":
		unit := c.Args[1]
		if err := h.journalErr[unit]; err != nil {
			return system.Result{}, err
		}
		out, ok := h.journal[unit]
		if !ok {
			out = "2026-11-14T09:59:00+0000 vps basalith[1]: started " + unit + "\n"
		}
		return system.Result{Stdout: []byte(out)}, nil
	}
	h.t.Errorf("unexpected command: %s", line)
	return system.Result{}, fmt.Errorf("unexpected command")
}

// block returns the "systemctl show" block of a unit, default properties
// overridden by h.units[u].
func (h *fakeHost) block(u string) string {
	p := map[string]string{
		"Id": u, "LoadState": "loaded", "ActiveState": "active", "SubState": "running",
		"NRestarts": "0", "ActiveEnterTimestamp": "Mon 2026-11-10 08:00:00 UTC",
		"ExecMainExitTimestamp": "", "Result": "success",
	}
	if strings.HasSuffix(u, ".timer") {
		p["SubState"] = "waiting"
		p["NextElapseUSecRealtime"] = "Sun 2026-11-15 03:00:00 UTC"
		p["LastTriggerUSec"] = "Sat 2026-11-14 03:00:00 UTC"
	}
	for k, v := range h.units[u] {
		p[k] = v
	}
	keys := make([]string, 0, len(p))
	for k := range p {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, k := range keys {
		b.WriteString(k + "=" + p[k] + "\n")
	}
	return b.String()
}

var now = time.Date(2026, 11, 14, 10, 0, 0, 0, time.UTC)

func baseConfig() config.Config {
	s := config.DefaultSettings()
	s.PublicHost = "db.exemple.fr"
	s.ACMEEmail = "acme@exemple.fr"
	s.AdminEmail = "admin@exemple.fr"
	s.ExtraPorts = []int{8080}
	return config.Config{
		Settings:            s,
		AdminDSN:            "postgres://postgres:admin-dsn-pw@127.0.0.1:5432/postgres",
		AuthPassword:        "auth-pw-123",
		PoolerAdminDSN:      "postgres://pgbouncer_admin:pooler-pw-9@127.0.0.1:6432/pgbouncer",
		ICULocale:           "fr-FR",
		ConsoleListen:       []string{"127.0.0.1:7400"},
		ConsoleHosts:        []string{"console.exemple.fr"},
		PostgresPassword:    "S3CRET-pass",
		BackupDir:           "/var/lib/basalith/backups",
		BackupRetentionDays: 14,
	}
}

func baseDeps(h *fakeHost) inventory.Deps {
	cfg := baseConfig()
	na := now.Add(60 * 24 * time.Hour)
	return inventory.Deps{
		Runner: h,
		Health: func(context.Context) []hostcheck.Result {
			return []hostcheck.Result{
				{ID: "docker", Title: "Docker", Detail: "active", Status: hostcheck.OK, Blocking: true},
				{ID: "firewall", Title: "Firewall", Detail: "UFW active, SSH and 80, 6432, 8080 open", Status: hostcheck.OK},
			}
		},
		Config:    cfg,
		ModuleSet: modules.Defaults(),
		View: func() (modules.View, error) {
			return modules.View{AlertChannels: []string{"telegram"}}, nil
		},
		PG: func(context.Context) (map[string]string, error) {
			return map[string]string{
				"server_version": "17.2", "max_connections": "100", "shared_buffers": "1GB",
				"effective_cache_size": "3GB", inventory.PGStatStatements: "on",
			}, nil
		},
		CertMode:  "letsencrypt",
		CertProbe: func(context.Context) *time.Time { return &na },
		Version:   "1.4.0",
		Now:       func() time.Time { return now },
		Masker:    system.NewMasker(inventory.Secrets(cfg)),
	}
}

func service(t *testing.T, s inventory.Snapshot, id string) inventory.Service {
	t.Helper()
	for _, sv := range s.Services {
		if sv.ID == id {
			return sv
		}
	}
	t.Fatalf("service %s missing from the inventory", id)
	return inventory.Service{}
}

func group(t *testing.T, s inventory.Snapshot, id string) inventory.Group {
	t.Helper()
	for _, g := range s.Config {
		if g.ID == id {
			return g
		}
	}
	t.Fatalf("group %s missing from the inventory", id)
	return inventory.Group{}
}

func row(t *testing.T, g inventory.Group, label string) inventory.Row {
	t.Helper()
	for _, r := range g.Rows {
		if r.Label == label {
			return r
		}
	}
	t.Fatalf("row %q missing from group %s", label, g.ID)
	return inventory.Row{}
}

var errBoom = errors.New("boom")

// unitsAll: the units that the inventory tracks.
func unitsAll() []string {
	return units.Names()
}
