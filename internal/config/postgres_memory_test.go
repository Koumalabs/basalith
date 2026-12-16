package config

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseSettings_PostgresMemory(t *testing.T) {
	for v, want := range map[string]int64{
		"2G": 2 << 30, "512M": 512 << 20, "256M": 256 << 20, "1g": 1 << 30, "768m": 768 << 20,
		"3221225472": 3 << 30,
	} {
		s, err := ParseSettings(map[string]string{KeyPostgresMemory: v})
		require.NoError(t, err, v)
		assert.Equal(t, want, s.PostgresMemory, v)
	}
	s, err := ParseSettings(map[string]string{})
	require.NoError(t, err)
	assert.Zero(t, s.PostgresMemory, "unset: computed by the installer")
}

func TestParseSettings_PostgresMemoryRefused(t *testing.T) {
	for _, v := range []string{"100M", "0", "abc", "2T", "-1G", "1.5G", "G", "2 G"} {
		_, err := ParseSettings(map[string]string{KeyPostgresMemory: v})
		require.Error(t, err, v)
		assert.Contains(t, err.Error(), KeyPostgresMemory, v)
		assert.Contains(t, err.Error(), "256M", v)
	}
}

// Unset, the key is never written and the digest of an existing server does
// not change (the value is that of the settings before the key existed).
func TestPut_PostgresMemoryOnlyWhenSet(t *testing.T) {
	s := DefaultSettings()
	s.PublicHost = "db.example.com"
	vals := map[string]string{KeyPostgresMemory: "stale"}
	s.Put(vals)
	assert.NotContains(t, vals, KeyPostgresMemory)
	assert.Equal(t, "6bb7a060b36acfbb59451658d251bc2dd680ae695b28ade05482e1708929ab42", s.Digest())

	for in, out := range map[int64]string{2 << 30: "2G", 512 << 20: "512M", 3<<30 + 1<<20: "3073M", 300<<20 + 1: "314572801"} {
		s.PostgresMemory = in
		vals = map[string]string{}
		s.Put(vals)
		assert.Equal(t, out, vals[KeyPostgresMemory])
		back, err := ParseSettings(vals)
		require.NoError(t, err)
		assert.Equal(t, in, back.PostgresMemory)
	}
	d := DefaultSettings()
	d.PublicHost = "db.example.com"
	d.PostgresMemory = 2 << 30
	assert.NotEqual(t, "6bb7a060b36acfbb59451658d251bc2dd680ae695b28ade05482e1708929ab42", d.Digest())
}
