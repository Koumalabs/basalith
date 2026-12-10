package inventory_test

import (
	"context"
	"encoding/json"
	"path"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/firewall"
	"github.com/basalith/basalith/internal/hostcheck"
	"github.com/basalith/basalith/internal/inventory"
	"github.com/basalith/basalith/internal/modules"
	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/units"
)

func TestCollect_ServicesStates(t *testing.T) {
	h := newHost(t)
	h.units[units.CollectorService] = map[string]string{"NRestarts": "4"}
	h.units[units.PoolerLogService] = map[string]string{
		"ActiveState": "failed", "SubState": "failed", "Result": "exit-code",
		"ExecMainExitTimestamp": "Sat 2026-11-14 09:00:00 UTC",
	}
	h.units[units.BackupService] = map[string]string{
		"ActiveState": "inactive", "SubState": "dead",
		"ExecMainExitTimestamp": "Sat 2026-11-14 03:12:30 UTC", "Result": "success",
	}
	h.inspectOut = "/basalith-postgres running 2 2026-11-10T08:00:00.5Z\n/basalith-pgbouncer exited 0 2026-11-10T08:00:01Z\n"

	s := inventory.Collect(context.Background(), baseDeps(h))

	assert.Equal(t, now, s.At)
	assert.Equal(t, "1.4.0", s.Version)

	// Order: the containers, then the units of Names, then the inventory.
	var ids []string
	for _, sv := range s.Services {
		ids = append(ids, sv.ID)
	}
	assert.Equal(t, append([]string{"basalith-postgres", "basalith-pgbouncer"}, unitsAll()...), ids)

	c := service(t, s, units.CollectorService)
	assert.Equal(t, "service", c.Kind)
	assert.Equal(t, "Metrics collector", c.Label)
	assert.Equal(t, "", c.Module)
	assert.True(t, c.Present)
	assert.Equal(t, "active", c.Active)
	assert.Equal(t, "running", c.Sub)
	assert.Equal(t, 4, c.Restarts)
	require.NotNil(t, c.Since)
	assert.Equal(t, time.Date(2026, 11, 10, 8, 0, 0, 0, time.UTC), c.Since.UTC())
	assert.Equal(t, "", c.Error)

	p := service(t, s, units.PoolerLogService)
	assert.Equal(t, "failed", p.Active)
	assert.Equal(t, "exit-code", p.LastResult)
	assert.Nil(t, p.Since)

	tm := service(t, s, units.BackupTimer)
	assert.Equal(t, "timer", tm.Kind)
	assert.Equal(t, string(modules.Backups), tm.Module)
	require.NotNil(t, tm.LastRun)
	assert.Equal(t, time.Date(2026, 11, 14, 3, 12, 30, 0, time.UTC), tm.LastRun.UTC())
	assert.Equal(t, "success", tm.LastResult)
	require.NotNil(t, tm.NextRun)
	assert.Equal(t, time.Date(2026, 11, 15, 3, 0, 0, 0, time.UTC), tm.NextRun.UTC())

	pg := service(t, s, "basalith-postgres")
	assert.Equal(t, "container", pg.Kind)
	assert.Equal(t, "Postgres", pg.Label)
	assert.True(t, pg.Present)
	assert.Equal(t, "running", pg.Active)
	assert.Equal(t, 2, pg.Restarts)
	require.NotNil(t, pg.Since)
	assert.Equal(t, time.Date(2026, 11, 10, 8, 0, 0, 500_000_000, time.UTC), pg.Since.UTC())
	bouncer := service(t, s, "basalith-pgbouncer")
	assert.Equal(t, "exited", bouncer.Active)
	assert.Nil(t, bouncer.Since)

	// A single systemd read for all the units, with the
	// properties requested.
	var shows int
	for _, l := range h.Calls() {
		if strings.HasPrefix(l, "systemctl show") {
			shows++
			assert.True(t, strings.HasPrefix(l, "systemctl show -p Id,LoadState,ActiveState,SubState,NRestarts,ActiveEnterTimestamp,ExecMainExitTimestamp,Result,NextElapseUSecRealtime,LastTriggerUSec "), l)
		}
	}
	assert.Equal(t, 1, shows)
	assert.Contains(t, h.Calls(), "docker inspect -f {{.Name}} {{.State.Status}} {{.RestartCount}} {{.State.StartedAt}} basalith-postgres basalith-pgbouncer")

	// Logs: one entry per present unit (alerts is disabled by
	// default).
	for _, u := range unitsAll() {
		if !service(t, s, u).Present {
			continue
		}
		l, ok := s.Logs[u]
		require.True(t, ok, u)
		require.Len(t, l.Lines, 1, u)
		assert.Equal(t, "2026-11-14T09:59:00+0000", l.Lines[0].At)
		assert.False(t, l.Filtered)
	}
	assert.Contains(t, h.Calls(), "journalctl -u "+units.BackupTimer+" -n 100 --output=short-iso --no-pager")
}

func TestCollect_DisabledModule(t *testing.T) {
	h := newHost(t)
	h.units[units.CertRenewService] = map[string]string{"LoadState": "not-found", "ActiveState": "inactive", "SubState": "dead"}
	d := baseDeps(h)
	d.ModuleSet = modules.Defaults()
	d.ModuleSet[modules.Backups] = false

	s := inventory.Collect(context.Background(), d)

	for _, u := range []string{units.BackupService, units.BackupTimer} {
		sv := service(t, s, u)
		assert.False(t, sv.Present, u)
		assert.Equal(t, "", sv.Error, u)
		assert.Equal(t, string(modules.Backups), sv.Module)
		_, has := s.Logs[u]
		assert.False(t, has, u)
		for _, l := range h.Calls() {
			assert.NotContains(t, l, u)
		}
	}

	c := service(t, s, units.CertRenewService)
	assert.False(t, c.Present)
	assert.Equal(t, "missing", c.Error)
	_, has := s.Logs[units.CertRenewService]
	assert.False(t, has)

	var backup inventory.Module
	for _, m := range s.Modules {
		if m.Name == string(modules.Backups) {
			backup = m
		}
	}
	assert.False(t, backup.On)
	assert.Equal(t, []string{units.BackupService, units.BackupTimer}, backup.Units)
}

func TestCollect_NoSecretAnywhere(t *testing.T) {
	h := newHost(t)
	h.journal[units.ConsoleService] = "2026-11-14T09:00:00+0000 vps basalith[1]: connection with S3CRET-pass refused\n" +
		"2026-11-14T09:00:01+0000 vps basalith[1]: dsn postgres://postgres:admin-dsn-pw@127.0.0.1/postgres\n"
	h.dockerLogs["basalith-postgres"] = system.Result{
		Stderr: []byte("2026-11-14T09:00:00.000000000Z FATAL: failure postgres://u:S3CRET-pass@h/db\n" +
			"2026-11-14T09:00:01.000000000Z DETAIL: password admin-dsn-pw\n"),
	}
	d := baseDeps(h)
	d.Health = func(context.Context) []hostcheck.Result {
		return []hostcheck.Result{{
			ID: "postgres", Title: "Postgres", Status: hostcheck.Failed,
			Detail: "connection refused for S3CRET-pass", Fix: "check admin-dsn-pw",
		}}
	}

	s := inventory.Collect(context.Background(), d)
	data, err := json.Marshal(s)
	require.NoError(t, err)
	assert.NotContains(t, string(data), "S3CRET-pass")
	assert.NotContains(t, string(data), "admin-dsn-pw")
	assert.Contains(t, string(data), "***")

	pg := s.Logs["basalith-postgres"]
	assert.True(t, pg.Filtered)
	require.Len(t, pg.Lines, 1, "the DETAIL line is removed")
	assert.Contains(t, pg.Lines[0].Text, "postgresql://***@h/db")
}

func TestCollect_DockerDown(t *testing.T) {
	h := newHost(t)
	h.inspectOut = ""
	h.inspectErr = &system.ExitError{Cmd: "docker inspect", Code: 1, Stderr: "Cannot connect to the Docker daemon"}

	s := inventory.Collect(context.Background(), baseDeps(h))

	for _, c := range []string{"basalith-postgres", "basalith-pgbouncer"} {
		sv := service(t, s, c)
		assert.Equal(t, "docker_unreachable", sv.Error, c)
		assert.Equal(t, "docker_unreachable", s.Logs[c].Error, c)
		for _, l := range h.Calls() {
			assert.False(t, strings.HasPrefix(l, "docker logs"), l)
		}
	}
	assert.True(t, service(t, s, units.ConsoleService).Present)
	assert.NotEmpty(t, s.Logs[units.ConsoleService].Lines)
	assert.NotEmpty(t, s.Checks)
	assert.NotEmpty(t, s.Config)
}

func TestCollect_PostgresDown(t *testing.T) {
	h := newHost(t)
	d := baseDeps(h)
	d.PG = func(context.Context) (map[string]string, error) { return nil, errBoom }

	s := inventory.Collect(context.Background(), d)
	g := group(t, s, "postgres")
	assert.Equal(t, "postgres_unreachable", g.Error)
	assert.Equal(t, "5432", row(t, g, "Port").Value)
	assert.Equal(t, "fr-FR", row(t, g, "Locale ICU").Value)
	for _, r := range g.Rows {
		assert.NotEqual(t, "Version", r.Label)
	}
	// The rest is there.
	assert.Equal(t, "", group(t, s, "pooler").Error)
}

func TestCollect_ConfigGroups(t *testing.T) {
	h := newHost(t)
	s := inventory.Collect(context.Background(), baseDeps(h))

	var ids []string
	for _, g := range s.Config {
		ids = append(ids, g.ID)
	}
	assert.Equal(t, []string{"server", "postgres", "pooler", "console", "backups", "firewall", "certificate"}, ids)

	pg := group(t, s, "postgres")
	assert.Equal(t, "17.2", row(t, pg, "Version").Value)
	assert.Equal(t, "100", row(t, pg, "max_connections").Value)
	assert.Equal(t, "active", row(t, pg, "pg_stat_statements").Value)

	assert.Equal(t, "db.exemple.fr", row(t, group(t, s, "server"), "Public address").Value)
	assert.Equal(t, "Let's Encrypt", row(t, group(t, s, "pooler"), "TLS").Value)
	assert.Equal(t, "2027-01-13", row(t, group(t, s, "certificate"), "End date").Value)
	fw := group(t, s, "firewall")
	assert.Equal(t, "80, 6432, 8080", row(t, fw, "Open ports").Value)
	assert.Equal(t, "8080", row(t, fw, "Extra ports").Value)
	assert.Equal(t, "UFW active, SSH and 80, 6432, 8080 open", row(t, fw, "SSH rules found").Value)
	assert.Equal(t, "no", row(t, group(t, s, "console"), "Tailscale access").Value)
	assert.Equal(t, "no", row(t, group(t, s, "backups"), "S3 copy").Value)
}

func TestCollect_SecretsAsDefined(t *testing.T) {
	h := newHost(t)
	d := baseDeps(h)
	s := inventory.Collect(context.Background(), d)
	keys := row(t, group(t, s, "backups"), "S3 keys")
	assert.True(t, keys.Secret)
	assert.Equal(t, "missing", keys.Value)
	auth := row(t, group(t, s, "pooler"), "Authentication password")
	assert.True(t, auth.Secret)
	assert.Equal(t, "set", auth.Value)

	d.Config.S3.Endpoint = "https://s3.exemple.fr"
	d.Config.S3.Bucket = "backups"
	d.Config.S3.AccessKey = "AKIAEXEMPLE"
	d.Config.S3.SecretKey = "s3-secret-key-xyz"
	d.Masker = system.NewMasker(inventory.Secrets(d.Config))
	s = inventory.Collect(context.Background(), d)
	keys = row(t, group(t, s, "backups"), "S3 keys")
	assert.True(t, keys.Secret)
	assert.Equal(t, "set", keys.Value)
	assert.Equal(t, "https://s3.exemple.fr · backups", row(t, group(t, s, "backups"), "S3 copy").Value)
	data, _ := json.Marshal(s)
	assert.NotContains(t, string(data), "s3-secret-key-xyz")
	assert.NotContains(t, string(data), "AKIAEXEMPLE")

	d.Config.AuthPassword = ""
	s = inventory.Collect(context.Background(), d)
	assert.Equal(t, "missing", row(t, group(t, s, "pooler"), "Authentication password").Value)
}

func TestCollect_LineCap(t *testing.T) {
	h := newHost(t)
	long := strings.Repeat("é", 1000) // 2,000 bytes
	h.journal[units.ConsoleService] = "2026-11-14T09:00:00+0000 " + long + "\n"
	h.dockerLogs["basalith-pgbouncer"] = system.Result{Stdout: []byte("2026-11-14T09:00:00Z " + long + "\n")}
	var many strings.Builder
	for i := 0; i < 150; i++ {
		many.WriteString("2026-11-14T09:00:00+0000 vps x: line\n")
	}
	h.journal[units.CollectorService] = many.String()

	s := inventory.Collect(context.Background(), baseDeps(h))
	for _, id := range []string{units.ConsoleService, "basalith-pgbouncer"} {
		l := s.Logs[id]
		require.Len(t, l.Lines, 1, id)
		assert.LessOrEqual(t, len(l.Lines[0].Text), 500, id)
		assert.Greater(t, len(l.Lines[0].Text), 490, id)
		assert.True(t, utf8.ValidString(l.Lines[0].Text), id)
	}
	assert.Len(t, s.Logs[units.CollectorService].Lines, 100)
}

func TestCollect_PendingIsSkipped(t *testing.T) {
	h := newHost(t)
	d := baseDeps(h)
	d.Health = func(context.Context) []hostcheck.Result {
		return []hostcheck.Result{
			{ID: "a", Title: "A", Status: hostcheck.Pending},
			{ID: "b", Title: "B", Status: hostcheck.Skipped},
			{ID: "c", Title: "C", Status: hostcheck.OK},
			{ID: "d", Title: "D", Status: hostcheck.Failed, Blocking: true, Fix: "do this"},
		}
	}
	s := inventory.Collect(context.Background(), d)
	require.Len(t, s.Checks, 4)
	assert.Equal(t, "skipped", s.Checks[0].Status)
	assert.Equal(t, "skipped", s.Checks[1].Status)
	assert.Equal(t, "ok", s.Checks[2].Status)
	assert.Equal(t, inventory.Check{ID: "d", Title: "D", Status: "failed", Blocking: true, Fix: "do this"}, s.Checks[3])
}

func TestCollect_NothingToDoIsEmpty(t *testing.T) {
	h := newHost(t)
	d := baseDeps(h)
	d.ModuleSet[modules.Alerts] = true
	s := inventory.Collect(context.Background(), d)
	require.Len(t, s.Modules, len(modules.All()))
	for i, n := range modules.All() {
		m := s.Modules[i]
		assert.Equal(t, string(n), m.Name)
		info := modules.Describe(n)
		assert.Equal(t, info.Title, m.Title)
		if info.UserMustDo == modules.NothingToDo {
			assert.Equal(t, "", m.UserMustDo, n)
		} else {
			assert.Equal(t, info.UserMustDo, m.UserMustDo, n)
		}
		if n == modules.Alerts {
			assert.Equal(t, []string{"telegram"}, m.Channels)
		} else {
			assert.Equal(t, []string{}, m.Channels, n)
		}
	}
}

func TestCollect_EmptySlicesNotNull(t *testing.T) {
	h := newHost(t)
	h.inspectOut = ""
	h.inspectErr = errBoom
	d := baseDeps(h)
	d.Health = func(context.Context) []hostcheck.Result { return nil }
	s := inventory.Collect(context.Background(), d)
	data, err := json.Marshal(s)
	require.NoError(t, err)
	for _, k := range []string{"checks", "modules", "services", "config", "logs", "units", "channels", "rows", "lines"} {
		assert.NotContains(t, string(data), `"`+k+`":null`, k)
	}
}

func TestCollect_SystemdUnreadable(t *testing.T) {
	h := newHost(t)
	h.showErr = errBoom
	s := inventory.Collect(context.Background(), baseDeps(h))
	sv := service(t, s, units.ConsoleService)
	assert.Equal(t, "systemd_unreadable", sv.Error)
	assert.Equal(t, "", service(t, s, "basalith-postgres").Error)
}

func TestCollect_JournalUnreadable(t *testing.T) {
	h := newHost(t)
	h.journalErr[units.ConsoleService] = errBoom
	s := inventory.Collect(context.Background(), baseDeps(h))
	l := s.Logs[units.ConsoleService]
	assert.Equal(t, "journal_unreadable", l.Error)
	assert.NotNil(t, l.Lines)
}

func TestCollect_RowValuesMasked(t *testing.T) {
	h := newHost(t)
	d := baseDeps(h)
	d.Config.S3.Endpoint = "https://AK12345:SK67890@s3.exemple.fr"
	d.Config.S3.Bucket = "backups"
	s := inventory.Collect(context.Background(), d)
	data, err := json.Marshal(s)
	require.NoError(t, err)
	assert.NotContains(t, string(data), "AK12345")
	assert.NotContains(t, string(data), "SK67890")
	assert.Equal(t, "https://***@s3.exemple.fr · backups", row(t, group(t, s, "backups"), "S3 copy").Value)
}

func TestCollect_TimerNeverRan(t *testing.T) {
	h := newHost(t)
	h.units[units.BackupService] = map[string]string{
		"ActiveState": "inactive", "SubState": "dead", "ExecMainExitTimestamp": "", "Result": "success",
	}
	h.units[units.BackupTimer] = map[string]string{"LastTriggerUSec": ""}
	s := inventory.Collect(context.Background(), baseDeps(h))
	tm := service(t, s, units.BackupTimer)
	assert.Nil(t, tm.LastRun)
	assert.Equal(t, "", tm.LastResult)
	assert.Equal(t, "", service(t, s, units.BackupService).LastResult)
	require.NotNil(t, tm.NextRun)
}

func TestCollect_ViewUnreadable(t *testing.T) {
	h := newHost(t)
	d := baseDeps(h)
	d.ModuleSet[modules.Alerts] = true
	d.View = func() (modules.View, error) { return modules.View{}, errBoom }
	s := inventory.Collect(context.Background(), d)
	for _, m := range s.Modules {
		if m.Name == string(modules.Alerts) {
			assert.Equal(t, []string{}, m.Channels)
			assert.Equal(t, "modules_unreadable", m.Error)
		} else {
			assert.Equal(t, "", m.Error, m.Name)
		}
	}
}

func TestCollect_CertWithoutEnd(t *testing.T) {
	h := newHost(t)
	d := baseDeps(h)
	probes := 0
	d.CertMode = "none"
	d.CertProbe = func(context.Context) *time.Time { probes++; return nil }
	s := inventory.Collect(context.Background(), d)
	g := group(t, s, "certificate")
	assert.Equal(t, "", g.Error)
	assert.Equal(t, "no certificate", row(t, g, "End date").Value)
	assert.Equal(t, 0, probes, "without a certificate: no handshake")

	d.CertMode = "letsencrypt"
	s = inventory.Collect(context.Background(), d)
	assert.Equal(t, "certificate_unreadable", group(t, s, "certificate").Error)
	assert.Equal(t, 1, probes)
}

// doctor has just done the TLS handshake with the pooler: its date
// is used, without a second handshake every minute.
func TestCollect_CertFromTLSCheck(t *testing.T) {
	h := newHost(t)
	d := baseDeps(h)
	served := time.Date(2027, 2, 8, 12, 0, 0, 0, time.UTC)
	health := d.Health
	d.Health = func(ctx context.Context) []hostcheck.Result {
		return append(health(ctx), hostcheck.Result{ID: "tls", Title: "TLS", Status: hostcheck.OK, Blocking: true, CertNotAfter: served})
	}
	probes := 0
	d.CertProbe = func(context.Context) *time.Time { probes++; return nil }
	s := inventory.Collect(context.Background(), d)
	g := group(t, s, "certificate")
	assert.Equal(t, "", g.Error)
	assert.Equal(t, "2027-02-08", row(t, g, "End date").Value)
	assert.Equal(t, 0, probes, "date from the tls result: no handshake")

	// tls result without a date (handshake failed): the probe is run.
	d.Health = func(ctx context.Context) []hostcheck.Result {
		return append(health(ctx), hostcheck.Result{ID: "tls", Title: "TLS", Status: hostcheck.Failed, Blocking: true})
	}
	s = inventory.Collect(context.Background(), d)
	assert.Equal(t, 1, probes)
	assert.Equal(t, "certificate_unreadable", group(t, s, "certificate").Error)
}

// With UFW, basalith-firewall.service does not exist, on purpose: the installation
// removes it (install/steps.go). It is not a missing unit.
func TestCollect_FirewallUnitWithUFW(t *testing.T) {
	fw := path.Base(firewall.UnitPath)
	h := newHost(t)
	h.units[fw] = map[string]string{"LoadState": "not-found", "ActiveState": "inactive", "SubState": "dead"}
	h.ufwOut = "Status: active\n"

	s := inventory.Collect(context.Background(), baseDeps(h))

	sv := service(t, s, fw)
	assert.False(t, sv.Present)
	assert.Equal(t, "", sv.Error)
	assert.Equal(t, inventory.NoteUFW, sv.Note)
	_, has := s.Logs[fw]
	assert.False(t, has)
}

// With UFW, the other firewall units are absent on purpose too.
func TestCollect_FirewallUnitsWithUFW(t *testing.T) {
	h := newHost(t)
	for _, u := range firewall.UnitNames() {
		h.units[u] = map[string]string{"LoadState": "not-found", "ActiveState": "inactive", "SubState": "dead"}
	}
	h.ufwOut = "Status: active\n"

	s := inventory.Collect(context.Background(), baseDeps(h))

	for _, u := range firewall.UnitNames() {
		sv := service(t, s, u)
		assert.Equal(t, "", sv.Error, u)
		assert.Equal(t, inventory.NoteUFW, sv.Note, u)
	}
	// UFW is read once for the four units, not once per unit.
	var ufw int
	for _, l := range h.Calls() {
		if strings.HasPrefix(l, "ufw ") {
			ufw++
		}
	}
	assert.Equal(t, 1, ufw)
}

func TestCollect_FirewallUnitMissingWithNftables(t *testing.T) {
	fw := path.Base(firewall.UnitPath)
	h := newHost(t)
	h.units[fw] = map[string]string{"LoadState": "not-found", "ActiveState": "inactive", "SubState": "dead"}

	s := inventory.Collect(context.Background(), baseDeps(h))

	sv := service(t, s, fw)
	assert.Equal(t, inventory.ErrAbsent, sv.Error)
	assert.Equal(t, "", sv.Note)
}

// English error codes of the spec.
func TestErrorCodes_English(t *testing.T) {
	assert.Equal(t, "missing", inventory.ErrAbsent)
	assert.Equal(t, "docker_unreachable", inventory.ErrDockerUnreachable)
	assert.Equal(t, "systemd_unreadable", inventory.ErrSystemdUnreadable)
	assert.Equal(t, "journal_unreadable", inventory.ErrJournalUnreadable)
	assert.Equal(t, "postgres_unreachable", inventory.ErrPostgresUnreachable)
	assert.Equal(t, "modules_unreadable", inventory.ErrModulesUnreadable)
	assert.Equal(t, "certificate_unreadable", inventory.ErrCertUnreadable)
}

// nftables.service is inactive by default on Ubuntu and Debian: the unit that
// reloads Basalith's table after it then never runs. Waiting, not stopped.
func TestCollect_NftablesUnitWaitsForNftables(t *testing.T) {
	h := newHost(t)
	h.units[firewall.NftablesUnitName] = map[string]string{"ActiveState": "inactive", "SubState": "dead"}
	h.units["nftables.service"] = map[string]string{"ActiveState": "inactive", "SubState": "dead"}

	s := inventory.Collect(context.Background(), baseDeps(h))

	sv := service(t, s, firewall.NftablesUnitName)
	assert.True(t, sv.Present)
	assert.Equal(t, "", sv.Error)
	assert.Equal(t, inventory.NoteNftables, sv.Note)
	for _, o := range s.Services {
		assert.NotEqual(t, "nftables.service", o.ID, "nftables.service is read, not listed")
	}
}

// nftables.service running: an inactive reload unit is a real stop, no note.
func TestCollect_NftablesUnitStoppedWithNftablesRunning(t *testing.T) {
	h := newHost(t)
	h.units[firewall.NftablesUnitName] = map[string]string{"ActiveState": "inactive", "SubState": "dead"}
	h.units["nftables.service"] = map[string]string{"ActiveState": "active", "SubState": "exited"}

	s := inventory.Collect(context.Background(), baseDeps(h))

	assert.Equal(t, "", service(t, s, firewall.NftablesUnitName).Note)
}

// nftables not installed at all: the same wait.
func TestCollect_NftablesUnitWaitsWithoutNftables(t *testing.T) {
	h := newHost(t)
	h.units[firewall.NftablesUnitName] = map[string]string{"ActiveState": "inactive", "SubState": "dead"}
	h.units["nftables.service"] = map[string]string{"LoadState": "not-found", "ActiveState": "inactive", "SubState": "dead"}

	s := inventory.Collect(context.Background(), baseDeps(h))

	assert.Equal(t, inventory.NoteNftables, service(t, s, firewall.NftablesUnitName).Note)
}
