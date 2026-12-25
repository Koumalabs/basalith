package upgrade

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/hostcheck"
	"github.com/basalith/basalith/internal/install"
)

func (e *env) steps(o Options) ([]string, error) {
	var got []string
	d := e.deps()
	d.OnStep = func(s string) { got = append(got, s) }
	err := Run(context.Background(), d, o)
	return got, err
}

func TestRun_Steps(t *testing.T) {
	e := newEnv(t)
	e.applyOut = CheckingLine + "\n"
	got, err := e.steps(Options{})
	require.NoError(t, err)
	assert.Equal(t, []string{StepPrepare, StepBackup, StepInstall, StepVerify}, got)

	t.Run("a candidate that says it otherwise", func(t *testing.T) {
		got, err := newEnv(t).steps(Options{})
		require.NoError(t, err)
		assert.Equal(t, []string{StepPrepare, StepBackup, StepInstall}, got)
	})
	t.Run("rolled back", func(t *testing.T) {
		e := newEnv(t)
		e.applyOut = CheckingLine + "\n" // the old binary says it too
		e.applyErr[newBin] = errors.New("boom")
		got, err := e.steps(Options{})
		require.Error(t, err)
		assert.Equal(t, []string{StepPrepare, StepBackup, StepInstall, StepVerify, StepRollback}, got)
	})
	t.Run("refused", func(t *testing.T) {
		e := newEnv(t)
		e.backupErr = errors.New("disk full")
		got, err := e.steps(Options{})
		require.ErrorIs(t, err, ErrNothingChanged)
		assert.Equal(t, []string{StepPrepare, StepBackup}, got)
	})
}

func TestRun_SaysWhatHappenedToTheCache(t *testing.T) {
	run := func(r Report) string {
		e := newEnv(t)
		e.report = r
		require.NoError(t, e.run(Options{}))
		return e.out.String()
	}
	assert.Contains(t, run(Report{CacheKeys: "kept", CacheDowntime: 800 * time.Millisecond}),
		"The cache was restarted: its keys were kept, less than a second of downtime.\n")
	assert.Contains(t, run(Report{CacheKeys: "emptied", CacheWhy: "its keys could not be copied", CacheDowntime: 2 * time.Second}),
		"The cache was restarted and emptied: its keys could not be copied.\n")
	assert.NotContains(t, run(Report{}), "cache")
}

// Going back puts another Valkey in place too: the failure says it when the
// keys were lost on the way.
func TestRun_FailureSaysTheCacheWasEmptied(t *testing.T) {
	e := newEnv(t)
	e.applyErr[newBin] = errors.New("boom")
	e.applyOut = cacheEmptiedLine + "Valkey could not load the copy of its keys.\n"
	err := e.run(Options{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Basalith v0.3.0 was put back in place and its configuration reapplied.\nThe cache was emptied: Valkey could not load the copy of its keys.\n")
}

func TestApply_ReportsTheCache(t *testing.T) {
	c := &clock{now: t0}
	var out bytes.Buffer
	var rep Report
	require.NoError(t, Apply(context.Background(), ApplyDeps{Out: &out,
		Reconcile: func(context.Context) (install.Summary, error) {
			return install.Summary{CacheKeys: "emptied", CacheWhy: "its keys could not be copied", CacheDowntime: time.Second}, nil
		},
		Health: func(context.Context) []hostcheck.Result { return nil }, Now: c.Now, Sleep: c.Sleep,
		WriteReport: func(r Report) error { rep = r; return nil }}))
	assert.Equal(t, Report{CacheKeys: "emptied", CacheWhy: "its keys could not be copied", CacheDowntime: time.Second}, rep)
	assert.Contains(t, out.String(), "The cache was emptied: its keys could not be copied.\n"+CheckingLine+"\n")

	// An older candidate says nothing of it.
	var old Report
	require.NoError(t, json.Unmarshal([]byte(`{"postgresRestarted":true}`), &old))
	assert.Equal(t, Report{PostgresRestarted: true}, old)
}
