package updates_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/updates"
)

// The result takes the place of the attempt written before the update, and of
// no other one.
func TestReplaceAttempt(t *testing.T) {
	f := system.Files{Root: t.TempDir()}
	require.NoError(t, os.MkdirAll(filepath.Join(f.Root, filepath.Dir(updates.AttemptsPath)), 0o755))
	at := time.Date(2026, 12, 26, 9, 0, 0, 0, time.UTC)
	started := updates.Attempt{At: at, Version: "v1.4.3", Result: updates.ResultFailed, Source: updates.SourceConsole, Reason: updates.InterruptedReason}
	done := updates.Attempt{At: at.Add(time.Minute), Version: "v1.4.3", Result: updates.ResultInstalled, Source: updates.SourceConsole}
	read := func() []updates.Attempt {
		as, err := updates.ReadAttempts(f)
		require.NoError(t, err)
		return as
	}

	require.NoError(t, updates.ReplaceAttempt(f, started, done))
	assert.Equal(t, []updates.Attempt{done}, read(), "nothing to replace: added")

	require.NoError(t, updates.AddAttempt(f, started))
	require.NoError(t, updates.ReplaceAttempt(f, started, done))
	assert.Equal(t, []updates.Attempt{done, done}, read())

	earlier := started
	earlier.At = at.Add(-time.Hour)
	require.NoError(t, updates.WriteAttempts(f, []updates.Attempt{earlier}))
	require.NoError(t, updates.ReplaceAttempt(f, started, done))
	assert.Equal(t, []updates.Attempt{earlier, done}, read(), "an update cut earlier stays")
}
