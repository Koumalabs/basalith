package units_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/modules"
	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/system/systemtest"
	"github.com/basalith/basalith/internal/units"
	"github.com/basalith/basalith/internal/updates"
)

func TestUpdatesSpool_Paths(t *testing.T) {
	assert.Equal(t, updates.RequestTempDir, units.UpdatesDropDir)
	assert.Equal(t, updates.RequestDir, units.UpdatesSpoolDir)
	assert.Equal(t, units.SpoolPaths{Temp: units.UpdatesDropDir, Requests: units.UpdatesSpoolDir}, units.UpdatesSpool)
	assert.Contains(t, string(units.SpoolTmpfiles()), "\nd /run/basalith/updates 1730 root basalith -\nd /run/basalith/updates/requests 1730 root basalith -\n")
	assert.Contains(t, string(units.ConsoleUnit()), "\nReadWritePaths=-/run/basalith/updates\n")
}

// The service runs the same update as the nightly one, so with the same rights
// and no time limit: a stricter hardening, or a stop halfway, would break it.
func TestUpdatesRequestUnits(t *testing.T) {
	p, s := units.UpdatesRequestUnits()
	golden(t, units.UpdatesRequestPath, p)
	golden(t, units.UpdatesRequestService, s)
	for _, l := range []string{"DirectoryNotEmpty=/run/basalith/updates/requests\n", "Unit=basalith-updates-request.service\n",
		"MakeDirectory=no\n", "After=systemd-tmpfiles-setup.service\n", "WantedBy=paths.target\n"} {
		assert.Contains(t, string(p), l)
	}
	assert.Contains(t, string(s), "ExecStart=/usr/local/bin/basalith updates request\n")
	auto, _ := units.UpdatesAutoUnits("")
	service := func(b []byte) string {
		_, body, _ := strings.Cut(string(b), "[Service]")
		return strings.NewReplacer("updates apply", "", "updates request", "").Replace(body)
	}
	assert.Equal(t, service(auto), service(s))
	assert.NotContains(t, string(s), "Timeout")
}

// Core units, whatever the modules: the updates module only rules what is
// installed without asking.
func TestUpdatesRequestUnits_Core(t *testing.T) {
	names := []string{units.UpdatesRequestPath, units.UpdatesRequestService}
	for _, n := range names {
		_, ok := moduleOfForTest(n)
		assert.False(t, ok, n)
		assert.Contains(t, units.Names(), n)
		assert.Equal(t, "Console requests for updates", units.Label(n))
	}
	root := t.TempDir()
	require.NoError(t, os.MkdirAll(root+units.UnitDir, 0o755))
	set := modules.Defaults()
	set[modules.Updates] = false
	require.NoError(t, units.WriteUnits(system.Files{Root: root}, set, ""))
	for _, n := range names {
		got, err := os.ReadFile(root + units.UnitDir + "/" + n)
		require.NoError(t, err, n)
		golden(t, n, got)
	}
}

// A rollback started by the console runs inside this service: stopping it would
// kill the rollback.
func TestRemoveUnits_NeverStopsUpdatesRequestService(t *testing.T) {
	root := t.TempDir()
	for _, n := range []string{units.UpdatesRequestPath, units.UpdatesRequestService} {
		p := filepath.Join(root, units.UnitDir, n)
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, []byte("x"), 0o644))
	}
	fk := systemtest.New(t).On("systemctl", system.Result{}, nil)
	require.NoError(t, units.RemoveUnits(context.Background(), fk, system.Files{Root: root}, units.UpdatesRequestPath, units.UpdatesRequestService))
	assert.Contains(t, fk.Lines(), "systemctl disable --now "+units.UpdatesRequestPath)
	assert.Contains(t, fk.Lines(), "systemctl disable "+units.UpdatesRequestService)
	assert.NotContains(t, fk.Lines(), "systemctl disable --now "+units.UpdatesRequestService)
	assert.NoFileExists(t, filepath.Join(root, units.UnitDir, units.UpdatesRequestService))
}
