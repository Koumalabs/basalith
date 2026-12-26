package console

import (
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/api"
	"github.com/basalith/basalith/internal/buildinfo"
	"github.com/basalith/basalith/internal/components"
	"github.com/basalith/basalith/internal/pgsetup"
	"github.com/basalith/basalith/internal/system"
)

func TestUpdatesSource(t *testing.T) {
	src := updatesSource("/nowhere/basalith.conf", system.NewExecRunner(io.Discard))
	assert.Equal(t, buildinfo.Version, src.Installed)
	assert.Equal(t, pgsetup.Version(), src.Embedded)
	require.NotNil(t, src.Settings)
	require.NotNil(t, src.ServiceActive)
	require.NotNil(t, src.Now)
	assert.Equal(t, components.Embedded(), src.Components)
}

// The file changes between two reads (module disable, other slot):
// the next read sees it, without a restart.
func TestUpdatesSettings_ReadEachTime(t *testing.T) {
	path := filepath.Join(t.TempDir(), "basalith.conf")
	write := func(s string) { require.NoError(t, os.WriteFile(path, []byte(s), 0o640)) }
	read := updatesSettingsReader(path)

	write("BASALITH_PUBLIC_HOST=db.exemple.fr\n")
	got, err := read()
	require.NoError(t, err)
	assert.Equal(t, api.UpdatesSettings{ModuleOn: true, Network: true, Hour: "04:00"}, got, "defaults")

	write("BASALITH_PUBLIC_HOST=db.exemple.fr\nBASALITH_MODULE_UPDATES=off\nBASALITH_UPDATES_TIME=05:30\n")
	got, err = read()
	require.NoError(t, err)
	assert.Equal(t, api.UpdatesSettings{ModuleOn: false, Network: true, Hour: "05:30"}, got)

	write("BASALITH_PUBLIC_HOST=db.exemple.fr\nBASALITH_UPDATES_NETWORK=off\n")
	got, err = read()
	require.NoError(t, err)
	assert.Equal(t, api.UpdatesSettings{ModuleOn: true, Network: false, Hour: "04:00"}, got)
}

func TestUpdatesSettings_Errors(t *testing.T) {
	dir := t.TempDir()
	read := updatesSettingsReader(filepath.Join(dir, "absent.conf"))
	_, err := read()
	assert.Error(t, err)

	for name, body := range map[string]string{
		"unreadable":      "not a line\n",
		"invalid time":    "BASALITH_UPDATES_TIME=25:00\n",
		"invalid network": "BASALITH_UPDATES_NETWORK=maybe\n",
	} {
		path := filepath.Join(dir, "c.conf")
		require.NoError(t, os.WriteFile(path, []byte(body), 0o640))
		_, err := updatesSettingsReader(path)()
		assert.Error(t, err, name)
	}
}
