package units_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/basalith/basalith/internal/units"
)

func TestLabel(t *testing.T) {
	for unit, want := range map[string]string{
		units.PoolerLogService:               "Pooler log copy",
		units.ConsoleService:                 "Console",
		units.CollectorService:               "Metrics collector",
		units.LogTrimService:                 "Log cleanup",
		units.LogTrimTimer:                   "Log cleanup",
		units.CertRenewService:               "Certificate renewal",
		units.CertRenewTimer:                 "Certificate renewal",
		units.BackupService:                  "Nightly backups",
		units.BackupTimer:                    "Nightly backups",
		units.AlertsService:                  "Alert check",
		units.AlertsTimer:                    "Alert check",
		"basalith-firewall.service":          "Firewall",
		"basalith-firewall-nftables.service": "Firewall reload after nftables",
		"basalith-firewall-ssh.path":         "Firewall: new SSH port",
		"basalith-firewall-ssh.service":      "Firewall: new SSH port",
		units.InventoryService:               "Server inventory",
		units.InventoryTimer:                 "Server inventory",
		"basalith-postgres":                  "Postgres",
		"basalith-pgbouncer":                 "PgBouncer pooler",
	} {
		assert.Equal(t, want, units.Label(unit), unit)
	}
	// An unknown name is returned as is.
	assert.Equal(t, "other.service", units.Label("other.service"))
	// All the units of Names have a plain name.
	for _, u := range units.Names() {
		assert.NotEqual(t, u, units.Label(u), u)
	}
}

func TestInventoryNames(t *testing.T) {
	assert.Equal(t, "basalith-inventory.service", units.InventoryService)
	assert.Equal(t, "basalith-inventory.timer", units.InventoryTimer)
	assert.Equal(t, "/var/lib/basalith/inventory.json", units.InventoryPath)
}
