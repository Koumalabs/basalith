package poolsettings

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/basalith/basalith/internal/system"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestResult_RoundTrip(t *testing.T) {
	root := t.TempDir()
	f := system.Files{Root: root}
	require.NoError(t, os.MkdirAll(filepath.Join(root, filepath.Dir(ResultPath)), 0o755))
	_, ok, err := ReadResult(f)
	require.NoError(t, err)
	assert.False(t, ok, "missing: false, no error")

	before, after := Defaults(), Defaults()
	after.PoolSize = 20
	start := time.Date(2026, 11, 17, 10, 0, 0, 0, time.UTC)
	r := Result{ID: testID, Source: SourceConsole, State: StateApplied, Message: strings.Repeat("é", 1200),
		Before: &before, After: &after, Restart: true, DowntimeSeconds: 1.5, Started: start, At: start.Add(time.Second)}
	require.NoError(t, WriteResult(f, r))

	fi, err := os.Stat(filepath.Join(root, ResultPath))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o640), fi.Mode().Perm())

	got, ok, err := ReadResult(f)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, 1000, len([]rune(got.Message)))
	assert.Equal(t, 1200, len([]rune(r.Message)), "r is not modified")
	got.Message = r.Message
	assert.True(t, got.Started.Equal(start))
	assert.Equal(t, r.After, got.After)
	assert.Equal(t, r.Before, got.Before)
	assert.Equal(t, StateApplied, got.State)
	assert.InDelta(t, 1.5, got.DowntimeSeconds, 0)
}

func TestReadResult_Guards(t *testing.T) {
	root := t.TempDir()
	f := system.Files{Root: root}
	p := filepath.Join(root, ResultPath)
	require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))

	require.NoError(t, os.WriteFile(p, []byte("not json"), 0o640))
	_, _, err := ReadResult(f)
	assert.ErrorContains(t, err, "unreadable")

	require.NoError(t, os.WriteFile(p, []byte(strings.Repeat(" ", 64<<10+1)), 0o640))
	_, _, err = ReadResult(f)
	assert.ErrorContains(t, err, "too big")

	require.NoError(t, os.Remove(p))
	require.NoError(t, os.Symlink("/etc/hostname", p))
	_, _, err = ReadResult(f)
	assert.ErrorContains(t, err, "not a regular file")
}

func TestInterrupted(t *testing.T) {
	now := time.Date(2026, 11, 17, 10, 0, 0, 0, time.UTC)
	run := func(source string, age time.Duration, state State) Result {
		return Result{Source: source, State: state, Started: now.Add(-age)}
	}
	tests := []struct {
		name   string
		r      Result
		active bool
		want   bool
	}{
		{"console, 1 min, service inactive", run(SourceConsole, time.Minute, StateRunning), false, true},
		{"console, 1 min, service active", run(SourceConsole, time.Minute, StateRunning), true, false},
		{"command, 1 min, service inactive", run(SourceCommand, time.Minute, StateRunning), false, false},
		{"command, 7 min 1 s", run(SourceCommand, 7*time.Minute+time.Second, StateRunning), true, true},
		{"command, exactly 7 min", run(SourceCommand, 7*time.Minute, StateRunning), true, false},
		{"console, 7 min 1 s, active", run(SourceConsole, 7*time.Minute+time.Second, StateRunning), true, true},
		{"applied, old, inactive", run(SourceConsole, time.Hour, StateApplied), false, false},
		{"refused", run(SourceConsole, time.Hour, StateRefused), false, false},
		{"failed", run(SourceCommand, time.Hour, StateFailed), false, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, tc.r.Interrupted(now, tc.active))
		})
	}
}
