package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFormatParse_RoundTrip(t *testing.T) {
	in := map[string]string{
		"A": "with space", "B": `a "quote"`, "C": `back\slash`,
		"D": "hash # here", "E": "a=b=c", "F": "", "G": `end\`,
	}
	b, err := FormatFile(in)
	require.NoError(t, err)
	out, err := ParseFile(strings.NewReader(string(b)))
	require.NoError(t, err)
	assert.Equal(t, in, out)
}

func TestParseFile_CommentsAndUnquoted(t *testing.T) {
	out, err := ParseFile(strings.NewReader("# note\n\nK=raw\nQ=\"quoted\"\n"))
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"K": "raw", "Q": "quoted"}, out)
}

func TestParseFile_RejectsGarbage(t *testing.T) {
	_, err := ParseFile(strings.NewReader("A=1\nsecret-password\n"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "line 2")
	assert.NotContains(t, err.Error(), "secret")

	_, err = ParseFile(strings.NewReader("K=\"secret\\x\"\n"))
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "secret")
}

func writeConf(t *testing.T, body string) string {
	p := filepath.Join(t.TempDir(), "basalith.conf")
	require.NoError(t, os.WriteFile(p, []byte(body), 0o600))
	return p
}

func TestLoad_EnvOverridesFile(t *testing.T) {
	clearEnv(t)
	setRequired(t)
	p := writeConf(t, "BASALITH_POOLER_PORT=\"7000\"\n")
	c, err := Load(p)
	require.NoError(t, err)
	assert.Equal(t, 7000, c.PoolerPort)
	t.Setenv("BASALITH_POOLER_PORT", "8000")
	c, err = Load(p)
	require.NoError(t, err)
	assert.Equal(t, 8000, c.PoolerPort)
}

func TestLoad_FileProvidesRequired(t *testing.T) {
	clearEnv(t)
	b, err := FormatFile(map[string]string{
		"BASALITH_ADMIN_DSN": "d", "BASALITH_AUTH_PASSWORD": "a", "BASALITH_EXPLORER_PASSWORD": "e",
		"BASALITH_POOLER_ADMIN_DSN": "p", "BASALITH_PUBLIC_HOST": "h",
		"BASALITH_POSTGRES_PASSWORD": "pg", "BASALITH_POOLER_ADMIN_PASSWORD": "pa",
	})
	require.NoError(t, err)
	p := writeConf(t, string(b))
	c, err := Load(p)
	require.NoError(t, err)
	assert.Equal(t, "pg", c.PostgresPassword)
	assert.Equal(t, "pa", c.PoolerAdminPassword)
	assert.Equal(t, "e", c.ExplorerPassword)
	assert.Equal(t, "/var/lib/basalith/backups", c.BackupDir)
	assert.Equal(t, 14, c.BackupRetentionDays)
	assert.False(t, c.S3.Enabled())
}

func TestLoad_MissingFileFallsBackToEnv(t *testing.T) {
	clearEnv(t)
	setRequired(t)
	c, err := Load(filepath.Join(t.TempDir(), "absent.conf"))
	require.NoError(t, err)
	assert.Equal(t, 6432, c.PoolerPort)
	clearEnv(t)
	_, err = Load(filepath.Join(t.TempDir(), "absent.conf"))
	require.ErrorContains(t, err, "BASALITH_ADMIN_DSN")
}

func TestLoad_BadFileNoSecret(t *testing.T) {
	clearEnv(t)
	_, err := Load(writeConf(t, "secret-password\n"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "line 1")
	assert.NotContains(t, err.Error(), "secret")
}

func TestLoad_S3AllOrNothing(t *testing.T) {
	clearEnv(t)
	setRequired(t)
	t.Setenv("BASALITH_S3_BUCKET", "b")
	_, err := Load("")
	require.Error(t, err)
	for _, k := range []string{"BASALITH_S3_ENDPOINT", "BASALITH_S3_ACCESS_KEY", "BASALITH_S3_SECRET_KEY"} {
		assert.Contains(t, err.Error(), k)
	}
	assert.NotContains(t, err.Error(), "BASALITH_S3_BUCKET,")

	t.Setenv("BASALITH_S3_ENDPOINT", "https://s3.example")
	t.Setenv("BASALITH_S3_ACCESS_KEY", "k")
	t.Setenv("BASALITH_S3_SECRET_KEY", "s")
	c, err := Load("")
	require.NoError(t, err)
	assert.True(t, c.S3.Enabled())
}

func TestLoad_RetentionInvalid(t *testing.T) {
	clearEnv(t)
	setRequired(t)
	t.Setenv("BASALITH_BACKUP_RETENTION_DAYS", "zero")
	_, err := Load("")
	require.ErrorContains(t, err, "BASALITH_BACKUP_RETENTION_DAYS")
}

func TestFormatFile_RejectsControlChars(t *testing.T) {
	for _, v := range []string{"a\nb", "a\rb", "a\x00b", "a\tb"} {
		_, err := FormatFile(map[string]string{"KEY": v})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "KEY")
		assert.NotContains(t, err.Error(), "a\nb")
	}
}

func TestParseFile_SemicolonAndSingleQuote(t *testing.T) {
	out, err := ParseFile(strings.NewReader("; note\nK=v\n"))
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"K": "v"}, out)
	_, err = ParseFile(strings.NewReader("A=1\nK='secret'\n"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "line 2")
	assert.NotContains(t, err.Error(), "secret")
}

func TestLoad_QuotedValueKeepsSpaces(t *testing.T) {
	clearEnv(t)
	setRequired(t)
	c, err := Load(writeConf(t, "BASALITH_POSTGRES_PASSWORD=\" x y \"\n"))
	require.NoError(t, err)
	assert.Equal(t, " x y ", c.PostgresPassword)
}

func TestLoad_UnreadableFileGivesAction(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads everything")
	}
	clearEnv(t)
	p := writeConf(t, "A=1\n")
	require.NoError(t, os.Chmod(p, 0))
	_, err := Load(p)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "denied")
	assert.Contains(t, err.Error(), "sudo")
}
