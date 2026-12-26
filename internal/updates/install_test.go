package updates_test

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/updates"
)

const reqID = "0123456789abcdef0123456789abcdef"

func TestParseInstallRequest(t *testing.T) {
	good := func() map[string]any {
		return map[string]any{"id": reqID, "at": now.Add(-time.Minute), "version": "v0.3.1"}
	}
	parse := func(m map[string]any, tail string) (updates.InstallRequest, error) {
		raw, err := json.Marshal(m)
		require.NoError(t, err)
		return updates.ParseInstallRequest([]byte(string(raw)+tail), now)
	}
	got, err := parse(good(), "")
	require.NoError(t, err)
	assert.Equal(t, "v0.3.1", got.Version)
	assert.Equal(t, reqID, got.ID)

	for name, c := range map[string]struct {
		key  string
		val  any
		tail string
	}{
		"unknown field":  {"allowDowngrade", true, ""},
		"text after":     {"id", reqID, " {}"},
		"too big":        {"id", reqID, strings.Repeat(" ", 1024)},
		"too old":        {"at", now.Add(-121 * time.Second), ""},
		"in the future":  {"at", now.Add(6 * time.Second), ""},
		"no date":        {"at", time.Time{}, ""},
		"bad ID":         {"id", "../../etc/secret", ""},
		"bad version":    {"version", "v0.3.1; rm secret", ""},
		"dev version":    {"version", "dev", ""},
		"option instead": {"version", "--file=secret", ""},
	} {
		t.Run(name, func(t *testing.T) {
			m := good()
			m[c.key] = c.val
			_, err := parse(m, c.tail)
			require.Error(t, err)
			assert.NotContains(t, err.Error(), "secret")
		})
	}
}

func TestCheckInstall(t *testing.T) {
	s := updates.State{Basalith: updates.BasalithCheck{Status: updates.StatusError, Installed: "v0.3.0", Latest: "v0.3.1"}}
	require.NoError(t, updates.CheckInstall(s, "v0.3.0", "v0.3.1", true), "a check that fails since does not hide the version")
	for name, c := range map[string]struct {
		installed, want string
		network         bool
		says            string
	}{
		"network off":       {"v0.3.0", "v0.3.1", false, "network check is turned off"},
		"development build": {"968a6b80", "v0.3.1", true, "does not run a published version"},
		"not the latest":    {"v0.3.0", "v0.3.2", true, "not the latest version"},
		"older":             {"v0.3.0", "v0.2.0", true, "not the latest version"},
		"installed since":   {"v0.3.1", "v0.3.1", true, "already installed"},
	} {
		t.Run(name, func(t *testing.T) {
			require.ErrorContains(t, updates.CheckInstall(s, c.installed, c.want, c.network), c.says)
		})
	}
	require.Error(t, updates.CheckInstall(updates.State{}, "v0.3.0", "", true))
}

func TestRunFile(t *testing.T) {
	root := t.TempDir()
	f := system.Files{Root: root}
	p := filepath.Join(root, updates.RunPath)
	require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
	_, ok, err := updates.ReadRun(f)
	require.NoError(t, err)
	assert.False(t, ok)

	r := updates.Run{ID: reqID, From: "v0.3.0", Version: "v0.3.1", State: updates.RunInstalled, Step: "verify",
		DowntimeSeconds: 3, Held: true, Cache: updates.CacheEmptied, CacheWhy: "its keys could not be copied",
		Started: now.Add(-time.Minute).UTC(), At: now.UTC()}
	require.NoError(t, updates.WriteRun(f, r))
	got, ok, err := updates.ReadRun(f)
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, r, got)
	fi, err := os.Stat(p)
	require.NoError(t, err)
	assert.Equal(t, fs.FileMode(0o640), fi.Mode().Perm())

	r.Message = "line\nline \x1b[31m" + strings.Repeat("é", 2000)
	require.NoError(t, updates.WriteRun(f, r))
	got, _, _ = updates.ReadRun(f)
	assert.True(t, strings.HasPrefix(got.Message, "line line [31m"), got.Message)
	assert.Len(t, []rune(got.Message), 600)

	require.NoError(t, os.WriteFile(p, []byte(`{"id":"`+reqID+`","state":"paused"}`), 0o640))
	_, ok, err = updates.ReadRun(f)
	require.NoError(t, err)
	assert.False(t, ok, "a state this version does not know")
	for _, bad := range []string{"{", strings.Repeat(" ", 20<<10)} {
		require.NoError(t, os.WriteFile(p, []byte(bad), 0o640))
		_, _, err = updates.ReadRun(f)
		require.Error(t, err)
	}
	require.NoError(t, os.Remove(p))
	require.NoError(t, os.Symlink("/etc/passwd", p))
	_, _, err = updates.ReadRun(f)
	require.Error(t, err)
}

// A long backup is not an interrupted update: only a stopped service is.
func TestRun_Seen(t *testing.T) {
	r := updates.Run{State: updates.RunRunning, Started: now.Add(-6 * time.Hour)}
	assert.Equal(t, updates.RunRunning, r.Seen(true).State)
	assert.Equal(t, updates.RunInterrupted, r.Seen(false).State)
	r.State = updates.RunFailed
	assert.Equal(t, updates.RunFailed, r.Seen(false).State)
}
