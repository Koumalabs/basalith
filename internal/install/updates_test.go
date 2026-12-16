package install

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/hostcheck"
	"github.com/basalith/basalith/internal/pgsetup"
	"github.com/basalith/basalith/internal/units"
	"github.com/basalith/basalith/internal/updates"
)

var updatesNow = time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)

// updatesOK: a check from 3 h ago where everything is up to date.
func updatesOK() updates.State {
	return updates.State{
		CheckedAt: updatesNow.Add(-3 * time.Hour),
		Basalith:  updates.BasalithCheck{Status: updates.StatusOK, Installed: "v1.4.1", Latest: "v1.4.1", LastSuccess: updatesNow.Add(-3 * time.Hour)},
		Postgres:  updates.PostgresCheck{Status: updates.StatusOK, Embedded: "18.6", Upstream: "18.6", EOL: time.Date(2030, 11, 14, 0, 0, 0, 0, time.UTC)},
		Ubuntu:    updates.UbuntuCheck{Status: updates.StatusOK, Unattended: true},
	}
}

// The update findings never block (doctor must not
// block upgrade): each one is a remark, with its action.
func TestHealth_UpdatesNeverBlocking(t *testing.T) {
	cases := map[string]struct {
		edit     func(*updates.State)
		ok       bool
		detail   string
		fix      string
		contains bool // detail is a part of the message
	}{
		"up to date": {edit: func(*updates.State) {}, ok: true, detail: "up to date (checked 3 h ago)"},
		"not checked yet": {edit: func(s *updates.State) { *s = updates.State{} },
			detail: "not checked yet", fix: "Run sudo basalith updates check."},
		"security": {edit: func(s *updates.State) {
			s.Basalith.Status, s.Basalith.Latest, s.Basalith.SecuritySince, s.Basalith.Security = updates.StatusAttention, "v1.4.2", "v1.4.2", true
		}, detail: "security: v1.4.2 available", fix: "Run sudo basalith upgrade."},
		"normal version available": {edit: func(s *updates.State) { s.Basalith.Latest = "v1.4.3" },
			ok: true, detail: "v1.4.3 available (sudo basalith upgrade) (checked 3 h ago)"},
		"Basalith check failed": {edit: func(s *updates.State) {
			s.Basalith = updates.BasalithCheck{Status: updates.StatusError, Installed: "v1.4.1", Error: "cannot check: invalid signature"}
		}, detail: "Basalith: cannot check: invalid signature", fix: "run sudo basalith updates check again", contains: true},
		"security known during an outage": {edit: func(s *updates.State) {
			s.Basalith = updates.BasalithCheck{Status: updates.StatusError, Installed: "v1.4.1", Latest: "v1.4.2", SecuritySince: "v1.4.2", Security: true, Error: "cannot check: timeout"}
		}, detail: "security: v1.4.2 available; Basalith: cannot check: timeout"},
		// Development binary or address with OWNER: information,
		// never a remark, Postgres being behind included (§ 5.2).
		"no source": {edit: func(s *updates.State) {
			s.Basalith = updates.BasalithCheck{Status: updates.StatusNotConfigured, Installed: "dev"}
			s.Postgres = updates.PostgresCheck{Status: updates.StatusAttention, Embedded: "18.6", Upstream: "18.7", Detail: "Postgres 18.7 is out, Basalith embeds 18.6: waiting for a Basalith release."}
		}, ok: true, detail: "no version source configured; Postgres 18.7 is out, Basalith embeds 18.6: waiting for a Basalith release (checked 3 h ago)"},
		"network off": {edit: func(s *updates.State) {
			s.Basalith = updates.BasalithCheck{Status: updates.StatusOff, Installed: "v1.4.1"}
			s.Postgres = updates.PostgresCheck{Status: updates.StatusOff, Embedded: "18.6"}
		}, ok: true, detail: "network check turned off (checked 3 h ago)"},
		"Postgres behind": {edit: func(s *updates.State) {
			s.Postgres = updates.PostgresCheck{Status: updates.StatusAttention, Embedded: "18.6", Upstream: "18.7", Detail: "Postgres 18.7 is out, Basalith embeds 18.6: waiting for a Basalith release."}
		}, detail: "Postgres 18.7 is out, Basalith embeds 18.6: waiting for a Basalith release",
			fix: "Nothing to do for now: wait for the next Basalith version."},
		// The detail and the action follow the same rule (Carries): an available
		// version that does not embed 18.7 does not say "upgrade".
		"Postgres behind, available version without it": {edit: func(s *updates.State) {
			s.Basalith.Latest, s.Basalith.Postgres = "v1.4.3", "18.6"
			s.Postgres = updates.PostgresCheck{Status: updates.StatusAttention, Embedded: "18.6", Upstream: "18.7", Detail: "Postgres 18.7 is out, Basalith embeds 18.6: waiting for a Basalith release."}
		}, detail: "Postgres 18.7 is out, Basalith embeds 18.6: waiting for a Basalith release",
			fix: "Nothing to do for now: wait for the next Basalith version."},
		"Postgres behind, available version with it": {edit: func(s *updates.State) {
			s.Basalith.Latest, s.Basalith.Postgres = "v1.4.3", "18.7"
			s.Postgres = updates.PostgresCheck{Status: updates.StatusAttention, Embedded: "18.6", Upstream: "18.7", Detail: "Postgres 18.7 is out, Basalith embeds 18.6: installs v1.4.3 (sudo basalith upgrade)."}
		}, detail: "Postgres 18.7 is out, Basalith embeds 18.6: installs v1.4.3 (sudo basalith upgrade)", fix: "Run sudo basalith upgrade."},
		"Postgres unreadable": {edit: func(s *updates.State) {
			s.Postgres = updates.PostgresCheck{Status: updates.StatusError, Embedded: "18.6", Detail: "cannot read the Postgres versions on postgresql.org"}
		}, detail: "Postgres: cannot read the Postgres versions on postgresql.org", fix: "run sudo basalith updates check again", contains: true},
		"reboot": {edit: func(s *updates.State) {
			s.Reboot = updates.RebootCheck{Required: true, Since: time.Date(2026, 11, 14, 6, 30, 0, 0, time.UTC), Packages: []string{"linux-image-6.8.0-50-generic", "libc6"}}
		}, detail: "restart pending since Nov 14", fix: "Restart the server when you can (requested by linux-image-6.8.0-50-generic, libc6): sudo reboot. Automatic restart is off; to allow it: sudo basalith updates auto-reboot on."},
		"unattended-upgrades off": {edit: func(s *updates.State) { s.Ubuntu = updates.UbuntuCheck{Status: updates.StatusAttention} },
			detail: "Ubuntu automatic updates disabled", fix: "sudo systemctl enable --now unattended-upgrades apt-daily-upgrade.timer", contains: true},
		"Ubuntu fixes blocked": {edit: func(s *updates.State) {
			s.Ubuntu = updates.UbuntuCheck{Status: updates.StatusAttention, Unattended: true, SecurityPending: 3, PendingSince: time.Date(2026, 11, 12, 8, 0, 0, 0, time.UTC)}
		}, detail: "3 Ubuntu security fixes pending since Nov 12", fix: "unattended-upgrades.log", contains: true},
		"Ubuntu fixes unreadable": {edit: func(s *updates.State) {
			s.Ubuntu = updates.UbuntuCheck{Status: updates.StatusError, Unattended: true}
		}, detail: "Ubuntu security fixes cannot be counted", fix: "Run sudo apt-get -s upgrade to see the error, and look at sudo journalctl -u basalith-updates-check.service -n 50."},
		"check too old": {edit: func(s *updates.State) { s.CheckedAt = updatesNow.Add(-55 * time.Hour) },
			detail: "last check 2 days ago", fix: "sudo systemctl status " + units.UpdatesCheckTimer, contains: true},
		// One day plus 6 h of delay at most, twice: 54 h.
		"check from 53 h ago": {edit: func(s *updates.State) { s.CheckedAt = updatesNow.Add(-53 * time.Hour) },
			ok: true, detail: "up to date (checked 2 days ago)"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			s := updatesOK()
			c.edit(&s)
			r := UpdatesResult(s, UpdatesAuto{}, updatesNow)
			assert.Equal(t, "updates", r.ID)
			assert.Equal(t, "Updates", r.Title)
			assert.False(t, r.Blocking, "never blocking")
			if c.ok {
				assert.Equal(t, hostcheck.OK, r.Status)
			} else {
				assert.Equal(t, hostcheck.Failed, r.Status)
			}
			if c.contains {
				assert.Contains(t, r.Detail, c.detail)
				assert.Contains(t, r.Fix, c.fix)
			} else {
				assert.Equal(t, c.detail, r.Detail)
				if c.fix != "" {
					assert.Equal(t, c.fix, r.Fix)
				}
			}
			if !c.ok {
				assert.NotEmpty(t, r.Fix)
			}
		})
	}
}

// Several findings: a single result, the messages and actions put end to end.
func TestUpdatesResult_Several(t *testing.T) {
	s := updatesOK()
	s.Basalith.Latest, s.Basalith.SecuritySince, s.Basalith.Security, s.Basalith.Status = "v1.4.2", "v1.4.2", true, updates.StatusAttention
	s.Reboot = updates.RebootCheck{Required: true, Since: time.Date(2025, 12, 1, 0, 0, 0, 0, time.UTC)}
	r := UpdatesResult(s, UpdatesAuto{}, updatesNow)
	assert.Equal(t, hostcheck.Failed, r.Status)
	assert.Equal(t, "security: v1.4.2 available; restart pending since Dec 1, 2025", r.Detail)
	assert.Equal(t, "Run sudo basalith upgrade. Restart the server when you can: sudo reboot. Automatic restart is off; to allow it: sudo basalith updates auto-reboot on.", r.Fix)
}

// Automatic restart on: the reboot line keeps its plain text.
func TestUpdatesResult_RebootAutoOn(t *testing.T) {
	s := updatesOK()
	s.Reboot = updates.RebootCheck{Required: true, Since: time.Date(2025, 12, 1, 0, 0, 0, 0, time.UTC)}
	r := UpdatesResult(s, UpdatesAuto{Reboot: true}, updatesNow)
	assert.Equal(t, "Restart the server when you can: sudo reboot.", r.Fix)
}

// Updates module active and network open: the security release
// installs itself tonight, doctor does not ask for "upgrade".
func TestUpdatesResult_SecurityAuto(t *testing.T) {
	s := updatesOK()
	s.Basalith.Status, s.Basalith.Latest, s.Basalith.SecuritySince, s.Basalith.Security = updates.StatusAttention, "v1.4.2", "v1.4.2", true
	for name, c := range map[string]struct {
		auto   UpdatesAuto
		detail string
		fix    string
	}{
		"module and network": {UpdatesAuto{ModuleOn: true, Network: true, Hour: "04:30"},
			"security: v1.4.2 available, installed tonight at 04:30 (server time)",
			"Nothing to do: it installs itself (run sudo basalith upgrade to install it right now)."},
		"empty hour: the default one": {UpdatesAuto{ModuleOn: true, Network: true},
			"security: v1.4.2 available, installed tonight at 04:00 (server time)", ""},
		"module off":  {UpdatesAuto{Network: true, Hour: "04:30"}, "security: v1.4.2 available", "Run sudo basalith upgrade."},
		"network off": {UpdatesAuto{ModuleOn: true, Hour: "04:30"}, "security: v1.4.2 available", "Run sudo basalith upgrade."},
	} {
		t.Run(name, func(t *testing.T) {
			r := UpdatesResult(s, c.auto, updatesNow)
			assert.Equal(t, hostcheck.Failed, r.Status)
			assert.False(t, r.Blocking, "never blocking")
			assert.Equal(t, c.detail, r.Detail)
			if c.fix != "" {
				assert.Equal(t, c.fix, r.Fix)
			}
			if c.auto.ModuleOn && c.auto.Network {
				assert.NotContains(t, r.Fix, "Run sudo basalith upgrade")
			}
		})
	}
}

// doctor passes to UpdatesResult the module, the network and the hour of basalith.conf.
func TestHealth_UpdatesResultAuto(t *testing.T) {
	fx := newHealthFix(t)
	fx.d.Now = func() time.Time { return updatesNow }
	fx.d.Config.UpdatesNetwork, fx.d.Config.UpdatesHour = true, "05:15"
	s := updatesOK()
	s.Basalith.Status, s.Basalith.Latest, s.Basalith.SecuritySince, s.Basalith.Security = updates.StatusAttention, "v1.4.2", "v1.4.2", true
	writeUpdatesState(t, fx, s)
	rs := Health(context.Background(), fx.d)
	r := byID(t, rs, "updates")
	assert.False(t, r.Blocking)
	assert.Equal(t, "security: v1.4.2 available, installed tonight at 05:15 (server time)", r.Detail)
	assert.False(t, Blocked(rs))
}

func writeUpdatesState(t *testing.T, fx *healthFix, s updates.State) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Join(fx.root, filepath.Dir(updates.StatePath)), 0o755))
	require.NoError(t, updates.WriteState(fx.d.Files, s))
}

// doctor reads the state file: absent or unreadable, a remark; the
// findings, a remark; nothing blocks.
func TestHealth_UpdatesResult(t *testing.T) {
	fx := newHealthFix(t)
	fx.d.Now = func() time.Time { return updatesNow }
	require.NoError(t, os.Remove(filepath.Join(fx.root, updates.StatePath)))
	rs := Health(context.Background(), fx.d)
	r := byID(t, rs, "updates")
	assert.Equal(t, hostcheck.Failed, r.Status)
	assert.False(t, r.Blocking)
	assert.Equal(t, "not checked yet", r.Detail)
	assert.False(t, Blocked(rs))

	s := updatesOK()
	s.Reboot = updates.RebootCheck{Required: true, Since: time.Date(2026, 11, 14, 6, 30, 0, 0, time.UTC)}
	writeUpdatesState(t, fx, s)
	r = byID(t, Health(context.Background(), fx.d), "updates")
	assert.Equal(t, hostcheck.Failed, r.Status)
	assert.False(t, r.Blocking)
	assert.Equal(t, "restart pending since Nov 14", r.Detail)

	require.NoError(t, os.WriteFile(filepath.Join(fx.root, updates.StatePath), []byte("{not json"), 0o640))
	r = byID(t, Health(context.Background(), fx.d), "updates")
	assert.Equal(t, hostcheck.Failed, r.Status)
	assert.False(t, r.Blocking)
	assert.Contains(t, r.Detail, "state file unreadable")
	assert.Contains(t, r.Fix, "sudo basalith updates check")
}

// Right after "basalith upgrade", the file still carries the old
// binary: the security update it announced is done, doctor does not
// ask for it again.
func TestHealth_UpdatesAfterUpgrade(t *testing.T) {
	fx := newHealthFix(t)
	fx.d.Now = func() time.Time { return updatesNow }
	s := updatesOK()
	s.Basalith.Status, s.Basalith.Latest, s.Basalith.SecuritySince, s.Basalith.Security = updates.StatusAttention, "v1.4.2", "v1.4.2", true
	writeUpdatesState(t, fx, s)
	fx.d.Version = "v1.4.1"
	assert.Equal(t, "security: v1.4.2 available", byID(t, Health(context.Background(), fx.d), "updates").Detail)
	fx.d.Version = "v1.4.2"
	r := byID(t, Health(context.Background(), fx.d), "updates")
	assert.Equal(t, hostcheck.OK, r.Status, r.Detail)
	assert.Equal(t, "up to date (checked 3 h ago)", r.Detail)
}

// Likewise for Postgres: the file said "installs v1.4.2"; v1.4.2
// installed embeds the upstream version, doctor no longer speaks of being behind.
func TestHealth_UpdatesPostgresAfterUpgrade(t *testing.T) {
	fx := newHealthFix(t)
	fx.d.Now = func() time.Time { return updatesNow }
	s := updatesOK()
	s.Basalith.Latest, s.Basalith.Postgres = "v1.4.2", pgsetup.Version()
	s.Postgres.Embedded, s.Postgres.Upstream = "18.0", pgsetup.Version()
	s.Postgres.Status, s.Postgres.BehindSince = updates.StatusAttention, updatesNow.Add(-24*time.Hour)
	s.Postgres.Detail = "Postgres " + pgsetup.Version() + " is out, Basalith ships 18.0: install v1.4.2 (sudo basalith upgrade)."
	writeUpdatesState(t, fx, s)
	fx.d.Version = "v1.4.2"
	r := byID(t, Health(context.Background(), fx.d), "updates")
	assert.Equal(t, hostcheck.OK, r.Status, r.Detail)
	assert.Equal(t, "up to date (checked 3 h ago)", r.Detail)
}

// The check timer is a core unit: absent, it is a
// blocking failure like the other timers, named in Absent so that
// the upgrade that adds it is not blocked by it; its service is not
// judged (the command exits with 0 as soon as the file is written).
func TestHealth_UpdatesTimerAbsent(t *testing.T) {
	fx := newHealthFix(t)
	delete(fx.units.state, units.UpdatesCheckTimer)
	r := byID(t, Health(context.Background(), fx.d), "services")
	assert.Equal(t, hostcheck.Failed, r.Status)
	assert.True(t, r.Blocking)
	assert.Equal(t, []string{units.UpdatesCheckTimer}, r.Failures)
	assert.Equal(t, []string{units.UpdatesCheckTimer}, r.Absent)

	fx = newHealthFix(t)
	fx.units.lastRun = map[string][2]string{units.UpdatesCheckService: {"exit-code", "123456789"}}
	assert.Equal(t, hostcheck.OK, byID(t, Health(context.Background(), fx.d), "services").Status)
}
