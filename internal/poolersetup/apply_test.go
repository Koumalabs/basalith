package poolersetup_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/poolersetup"
	"github.com/basalith/basalith/internal/system"
)

var wantSettings = poolersetup.PoolSettings{Mode: "session", MaxClientConn: 500, DefaultPoolSize: 7, ReservePoolSize: 2}

func TestSetPoolLines(t *testing.T) {
	ini := poolersetup.DefaultConfig(6432).Ini()
	got, err := poolersetup.SetPoolLines(ini, wantSettings)
	require.NoError(t, err)
	s := poolersetup.ParseIni(got)
	assert.Equal(t, "session", s.PoolMode)
	assert.Equal(t, 500, s.MaxClientConn)
	assert.Equal(t, 7, s.DefaultPoolSize)
	assert.Equal(t, 2, s.ReservePoolSize)
	assert.Equal(t, 6432, s.ListenPort)
	assert.Contains(t, string(got), "server_idle_timeout = 60\n")
	assert.Contains(t, string(got), "max_prepared_statements = 200\n")

	t.Run("missing key", func(t *testing.T) {
		_, err := poolersetup.SetPoolLines([]byte("[pgbouncer]\npool_mode = session\ndefault_pool_size = 20\nreserve_pool_size = 0\n"), wantSettings)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "max_client_conn")
	})
	t.Run("duplicate key", func(t *testing.T) {
		dup := append(append([]byte{}, ini...), []byte("pool_mode = session\n")...)
		_, err := poolersetup.SetPoolLines(dup, wantSettings)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "pool_mode")
	})
	t.Run("key outside [pgbouncer] ignored", func(t *testing.T) {
		withOther := append(append([]byte{}, ini...), []byte("\n[other]\npool_mode = statement\nmax_client_conn = 1\n")...)
		got, err := poolersetup.SetPoolLines(withOther, wantSettings)
		require.NoError(t, err)
		assert.Contains(t, string(got), "[other]\npool_mode = statement\nmax_client_conn = 1\n")
		assert.Equal(t, 500, poolersetup.ParseIni(got).MaxClientConn)
	})
	t.Run("refused value", func(t *testing.T) {
		bad := wantSettings
		bad.Mode = "session\nlisten_port = 1"
		_, err := poolersetup.SetPoolLines(ini, bad)
		require.Error(t, err)
	})
}

const applyIni = "/pgbouncer.ini"

func applyFixture(t *testing.T) (system.Files, []byte) {
	t.Helper()
	root := t.TempDir()
	f := system.Files{Root: root}
	old := poolersetup.DefaultConfig(6432).Ini()
	require.NoError(t, os.WriteFile(filepath.Join(root, "pgbouncer.ini"), old, 0o644))
	return f, old
}

func showFor(s poolersetup.PoolSettings) map[string]string {
	return map[string]string{
		"pool_mode":         s.Mode,
		"max_client_conn":   strconv.Itoa(s.MaxClientConn),
		"default_pool_size": strconv.Itoa(s.DefaultPoolSize),
		"reserve_pool_size": strconv.Itoa(s.ReservePoolSize),
	}
}

func TestApplySettings_Success(t *testing.T) {
	f, _ := applyFixture(t)
	reloads := 0
	defer poolersetup.SetReload(func(context.Context, string) error { reloads++; return nil })()
	defer poolersetup.SetShowConfig(func(context.Context, string) (map[string]string, error) { return showFor(wantSettings), nil })()
	require.NoError(t, poolersetup.ApplySettings(context.Background(), f, applyIni, "dsn", wantSettings))
	assert.Equal(t, 1, reloads)
	got, _ := f.Read(applyIni)
	assert.Equal(t, 500, poolersetup.ParseIni(got).MaxClientConn)
}

func TestApplySettings_RestoresOnMismatch(t *testing.T) {
	f, old := applyFixture(t)
	reloads := 0
	defer poolersetup.SetReload(func(context.Context, string) error { reloads++; return nil })()
	read := showFor(wantSettings)
	read["default_pool_size"] = "20"
	defer poolersetup.SetShowConfig(func(context.Context, string) (map[string]string, error) { return read, nil })()
	err := poolersetup.ApplySettings(context.Background(), f, applyIni, "dsn", wantSettings)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "default_pool_size")
	assert.Contains(t, err.Error(), "PgBouncer runs with the old settings")
	assert.Equal(t, 2, reloads)
	got, _ := f.Read(applyIni)
	assert.Equal(t, string(old), string(got))
}

func TestApplySettings_SecondReloadFailureSaysSo(t *testing.T) {
	f, old := applyFixture(t)
	reloads := 0
	defer poolersetup.SetReload(func(context.Context, string) error {
		reloads++
		if reloads == 2 {
			return errors.New("console unreachable")
		}
		return nil
	})()
	defer poolersetup.SetShowConfig(func(context.Context, string) (map[string]string, error) {
		return map[string]string{}, nil
	})()
	err := poolersetup.ApplySettings(context.Background(), f, applyIni, "dsn", wantSettings)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "PgBouncer did not reread the old file: run sudo basalith install")
	assert.NotContains(t, err.Error(), "runs with the old settings")
	got, _ := f.Read(applyIni)
	assert.Equal(t, string(old), string(got), "the old file is put back anyway")
}

func TestApplySettings_FirstReloadFailureRestores(t *testing.T) {
	f, old := applyFixture(t)
	reloads := 0
	defer poolersetup.SetReload(func(context.Context, string) error {
		reloads++
		if reloads == 1 {
			return errors.New("RELOAD refused")
		}
		return nil
	})()
	defer poolersetup.SetShowConfig(func(context.Context, string) (map[string]string, error) {
		t.Fatal("SHOW CONFIG must not be called")
		return nil, nil
	})()
	err := poolersetup.ApplySettings(context.Background(), f, applyIni, "dsn", wantSettings)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "RELOAD refused")
	assert.Contains(t, err.Error(), "PgBouncer runs with the old settings")
	got, _ := f.Read(applyIni)
	assert.Equal(t, string(old), string(got))
}

func TestApplySettings_ShowConfigFailureRestores(t *testing.T) {
	f, old := applyFixture(t)
	defer poolersetup.SetReload(func(context.Context, string) error { return nil })()
	defer poolersetup.SetShowConfig(func(context.Context, string) (map[string]string, error) {
		return nil, errors.New("SHOW CONFIG: boom")
	})()
	err := poolersetup.ApplySettings(context.Background(), f, applyIni, "dsn", wantSettings)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "boom")
	assert.Contains(t, err.Error(), "PgBouncer runs with the old settings")
	got, _ := f.Read(applyIni)
	assert.Equal(t, string(old), string(got))
}

func TestApplySettings_UnreadableIniTouchesNothing(t *testing.T) {
	f := system.Files{Root: t.TempDir()}
	defer poolersetup.SetReload(func(context.Context, string) error { t.Fatal("unexpected RELOAD"); return nil })()
	err := poolersetup.ApplySettings(context.Background(), f, applyIni, "dsn", wantSettings)
	require.Error(t, err)
}
