package pgsetup_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/basalith/basalith/internal/pgsetup"
)

func TestTune_Table(t *testing.T) {
	cases := []struct {
		name                string
		ram                 uint64
		shared, cache, main int
		work, shm           int
		summary             string
	}{
		{"1 GiB", 1 << 30, 256, 768, 64, 4, 256, "shared_buffers = 256MB · effective_cache_size = 768MB"},
		{"7,8 GiB", 8_375_000_000, 1984, 5984, 496, 19, 256, "shared_buffers = 2GB · effective_cache_size = 6GB"},
		{"64 GiB", 64 << 30, 16384, 49152, 2048, 64, 256, "shared_buffers = 16GB · effective_cache_size = 48GB"},
		{"512 MiB", 512 << 20, 128, 384, 32, 4, 128, "shared_buffers = 128MB · effective_cache_size = 384MB"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := pgsetup.Tune(c.ram, 100)
			assert.Equal(t, c.shared, got.SharedBuffersMB)
			assert.Equal(t, c.cache, got.EffectiveCacheMB)
			assert.Equal(t, c.main, got.MaintenanceWorkMemMB)
			assert.Equal(t, c.work, got.WorkMemMB)
			assert.Equal(t, 100, got.MaxConnections)
			assert.Equal(t, c.shm, got.ShmMB)
			assert.Equal(t, c.summary, got.Summary())
		})
	}
}

func TestConf_ContainsFixedSettings(t *testing.T) {
	conf := string(pgsetup.Tune(2<<30, 100).Conf())
	for _, want := range []string{
		"shared_buffers = 512MB", "effective_cache_size = 1536MB",
		"listen_addresses = '127.0.0.1'", "port = 5432", "max_connections = 100",
		"shared_preload_libraries = 'pg_stat_statements'", "track_io_timing = on",
		"random_page_cost = 1.1", "effective_io_concurrency = 200",
		"password_encryption = 'scram-sha-256'",
		"log_line_prefix = '%m [%p] %q%u@%d '",
		"hba_file = '/var/lib/postgresql/18/docker/pg_hba.conf'",
		"data_directory = '/var/lib/postgresql/18/docker'",
	} {
		assert.True(t, strings.Contains(conf, want+"\n"), "missing: %s", want)
	}
}

func TestConf_Logging(t *testing.T) {
	conf := string(pgsetup.Tune(2<<30, 100).Conf())
	for _, want := range []string{
		"logging_collector = on", "log_destination = 'jsonlog'",
		"log_directory = 'log'", "log_filename = 'postgresql-%a-%H.log'",
		"log_rotation_age = 60", "log_rotation_size = 0",
		"log_truncate_on_rotation = on", "log_min_error_statement = panic",
		"log_timezone = 'UTC'",
		"pg_stat_statements.track_utility = off", "lc_messages = 'C'",
	} {
		assert.True(t, strings.Contains(conf, want+"\n"), "missing: %s", want)
	}
}

func TestTuningConf_Port(t *testing.T) {
	assert.Equal(t, 5432, pgsetup.Tune(2<<30, 100).Port)
	conf := string(pgsetup.Tuning{Port: 5433}.Conf())
	assert.Contains(t, conf, "port = 5433\n")
	assert.Contains(t, conf, "listen_addresses = '127.0.0.1'\n", "Postgres stays local, whatever the port")
}

func TestTune_Max(t *testing.T) {
	before := pgsetup.Tune(8<<30, 100)
	assert.Equal(t, 100, before.MaxConnections)
	assert.Equal(t, 20, before.WorkMemMB, "8192 / (4 x 100)")
	assert.Equal(t, 4, pgsetup.Tune(1<<30, 1000).WorkMemMB)
	t200 := pgsetup.Tune(8<<30, 200)
	assert.Equal(t, 200, t200.MaxConnections)
	assert.Equal(t, 10, t200.WorkMemMB, "8192 / (4 x 200): recomputed")
	assert.Contains(t, string(t200.Conf()), "max_connections = 200\n")
}
