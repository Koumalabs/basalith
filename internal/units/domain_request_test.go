package units_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/modules"
	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/units"
)

// The domain folder is the one where the console drops its request to add a
// domain, next to the alerts and pool ones, under /run/basalith.
func TestDomainSpool_Paths(t *testing.T) {
	assert.Equal(t, "/run/basalith/domain", units.DomainDropDir)
	assert.Equal(t, "/run/basalith/domain/requests", units.DomainSpoolDir)
	assert.Equal(t, units.SpoolPaths{Temp: units.DomainDropDir, Requests: units.DomainSpoolDir}, units.DomainSpool)
}

// The domain .path unit: same mechanism as the pool one, on its own folder.
func TestDomainRequestUnits_Path(t *testing.T) {
	assert.Equal(t, "basalith-domain-request.path", units.DomainRequestPath)
	assert.Equal(t, "basalith-domain-request.service", units.DomainRequestService)
	p, _ := units.DomainRequestUnits()
	golden(t, units.DomainRequestPath, p)
	u := string(p)
	for _, l := range []string{
		"DirectoryNotEmpty=/run/basalith/domain/requests\n",
		"Unit=basalith-domain-request.service\n",
		"MakeDirectory=no\n",
		"After=systemd-tmpfiles-setup.service\n",
		"WantedBy=paths.target\n",
	} {
		assert.Contains(t, u, l)
	}
	assert.NotContains(t, u, "PathChanged")
	assert.NotContains(t, u, "PathExists")
}

// The service runs "basalith domain request" as root with the hardening of
// the pool service; it also listens on port 80 (the Let's Encrypt test and
// challenge): CAP_NET_BIND_SERVICE, nothing more.
func TestDomainRequestUnits_Service(t *testing.T) {
	_, s := units.DomainRequestUnits()
	golden(t, units.DomainRequestService, s)
	u := string(s)
	for _, l := range []string{
		"Type=oneshot\n", "User=root\n", "ExecStart=/usr/local/bin/basalith domain request\n",
		"After=network-online.target docker.service\n",
		"StartLimitIntervalSec=60\n", "StartLimitBurst=30\n",
		"NoNewPrivileges=yes\n", "PrivateTmp=yes\n", "PrivateDevices=yes\n",
		"ProtectSystem=strict\n", "ProtectHome=read-only\n",
		"ReadWritePaths=/etc/basalith /var/lib/basalith -/run/basalith/domain\n",
		"CapabilityBoundingSet=CAP_CHOWN CAP_DAC_OVERRIDE CAP_NET_BIND_SERVICE\n",
		"SystemCallFilter=@system-service\n", "LockPersonality=yes\n", "MemoryDenyWriteExecute=yes\n",
	} {
		assert.Contains(t, u, l)
	}
	assert.Equal(t, 1, strings.Count(u, "ReadWritePaths="))
	assert.NotContains(t, u, "PrivateNetwork", "Let's Encrypt reaches port 80")
	assert.NotContains(t, u, "[Install]", "started by the .path unit only")
	assert.NotContains(t, u, units.UnitDir)
	assert.NotContains(t, u, "/var/log/basalith")
	assert.NotContains(t, u, "/run/basalith/pool")
}

// The two units are core: written whatever the modules, listed by Names
// (removed by uninstall), with their plain name.
// The service runs the same DNS check as the console (CheckDomainDNS reads
// the interfaces through netlink when the domain has records of the other
// family): it allows every family the console allows, or a check that passed
// in the page would fail as root.
func TestDomainRequestUnits_FamiliesCoverConsole(t *testing.T) {
	_, s := units.DomainRequestUnits()
	got := families(t, s)
	for _, f := range families(t, units.ConsoleUnit()) {
		assert.Contains(t, got, f)
	}
	assert.Contains(t, got, "AF_NETLINK")
	assert.Contains(t, string(s), "\nCapabilityBoundingSet=CAP_CHOWN CAP_DAC_OVERRIDE CAP_NET_BIND_SERVICE\n", "no CAP_NET_ADMIN: netlink only reads")
}

func TestDomainRequestUnits_Core(t *testing.T) {
	for _, n := range []string{units.DomainRequestPath, units.DomainRequestService} {
		_, ok := moduleOfForTest(n)
		assert.False(t, ok, n)
		assert.Contains(t, units.Names(), n)
		assert.Equal(t, "Console requests for the domain", units.Label(n))
	}
	for _, on := range []bool{false, true} {
		root := t.TempDir()
		f := system.Files{Root: root}
		require.NoError(t, os.MkdirAll(root+units.UnitDir, 0o755))
		set := modules.Defaults()
		for _, n := range modules.All() {
			set[n] = on
		}
		require.NoError(t, units.WriteUnits(f, set, ""))
		for _, n := range []string{units.DomainRequestPath, units.DomainRequestService} {
			got, err := os.ReadFile(root + units.UnitDir + "/" + n)
			require.NoError(t, err, n)
			golden(t, n, got)
		}
	}
}

// The console gains the domain folder, optional at startup like the others,
// on its own line, and may list the network interfaces (netlink) to show the
// AAAA record of a server with a public IPv6 address.
func TestConsoleUnit_DomainSpoolDir(t *testing.T) {
	u := string(units.ConsoleUnit())
	assert.Contains(t, u, "\nReadWritePaths=-/run/basalith/domain\n")
	assert.NotContains(t, u, " /run/basalith/domain")
	assert.Contains(t, u, "\nRestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX AF_NETLINK\n")
	assert.Contains(t, u, "\nCapabilityBoundingSet=\n", "netlink without a capability only reads")
}

// The two domain folders, in the same tmpfiles rule, with the same
// permissions.
func TestSpoolTmpfiles_Domain(t *testing.T) {
	c := string(units.SpoolTmpfiles())
	assert.Contains(t, c, "\nd /run/basalith/domain 1730 root basalith -\nd /run/basalith/domain/requests 1730 root basalith -\n")
}

func TestOpenSpoolAt_Domain(t *testing.T) {
	root := t.TempDir()
	f := system.Files{Root: root}
	ids, err := units.SpoolOwners(f)
	require.NoError(t, err)
	makeSpool(t, root)
	for _, p := range []string{units.DomainDropDir, units.DomainSpoolDir} {
		full := filepath.Join(root, p)
		require.NoError(t, os.MkdirAll(full, 0o755))
		require.NoError(t, os.Chown(full, -1, os.Getegid()))
		require.NoError(t, os.Chmod(full, 0o730|os.ModeSticky))
	}
	s, err := units.OpenSpoolAt(f, ids, units.DomainSpool)
	require.NoError(t, err)
	s.Close()

	require.NoError(t, os.Chmod(filepath.Join(root, units.DomainDropDir), 0o777))
	_, err = units.OpenSpoolAt(f, ids, units.DomainSpool)
	var se *units.SpoolError
	require.ErrorAs(t, err, &se)
	assert.Equal(t, units.DomainDropDir+" is not a 1730 root:basalith folder", se.Reason)
}

// families: the address families a unit allows.
func families(t *testing.T, unit []byte) []string {
	t.Helper()
	for _, l := range strings.Split(string(unit), "\n") {
		if v, ok := strings.CutPrefix(l, "RestrictAddressFamilies="); ok {
			return strings.Fields(v)
		}
	}
	t.Fatal("no RestrictAddressFamilies")
	return nil
}
