package updates_test

import (
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/cachesetup"
	"github.com/basalith/basalith/internal/release"
	"github.com/basalith/basalith/internal/updates"
)

func inPlace() release.Components {
	return release.Components{
		"postgres":  {Version: "18.6", Image: "postgres:18.6@sha256:aa"},
		"pgbouncer": {Version: "1.24.0", Image: "basalith/pgbouncer:0123"},
		"valkey":    {Version: "9.2.1", Image: "valkey/valkey:9.2.1@sha256:bb"},
	}
}

func TestChanges(t *testing.T) {
	latest := inPlace()
	latest["postgres"] = release.Component{Version: "18.7", Image: "postgres:18.7@sha256:cc"}
	latest["pgbouncer"] = release.Component{Version: "1.24.0", Image: "basalith/pgbouncer:4567"}
	assert.Equal(t, []updates.Change{
		{Name: "postgres", Installed: "18.6", Latest: "18.7", Kind: updates.ChangeNew},
		{Name: "pgbouncer", Installed: "1.24.0", Latest: "1.24.0", Kind: updates.ChangeRebuilt},
		{Name: "valkey", Installed: "9.2.1", Latest: "9.2.1", Kind: updates.ChangeNone},
	}, updates.Changes(inPlace(), latest, true))

	t.Run("cache off", func(t *testing.T) {
		for _, c := range updates.Changes(inPlace(), latest, false) {
			assert.NotEqual(t, "valkey", c.Name)
		}
	})
	t.Run("nothing known of the latest version", func(t *testing.T) {
		for _, c := range updates.Changes(inPlace(), nil, true) {
			assert.Equal(t, updates.ChangeUnknown, c.Kind, c.Name)
			assert.Empty(t, c.Latest, c.Name)
			assert.NotEmpty(t, c.Installed, c.Name)
		}
	})
	t.Run("one component missing", func(t *testing.T) {
		part := inPlace()
		delete(part, "valkey")
		got := updates.Changes(inPlace(), part, true)
		require.Len(t, got, 3)
		assert.Equal(t, updates.Change{Name: "valkey", Installed: "9.2.1", Kind: updates.ChangeUnknown}, got[2])
	})
}

// The components of the latest version follow it: kept over a failed check,
// never attached to another version, and never needed for a security update.
func TestCheck_Components(t *testing.T) {
	e := newEnv(t)
	e.manifest = release.Manifest{Version: "v1.4.3", SecuritySince: "v1.4.2", Postgres: "18.7", PgBouncer: "1.24.0"}
	e.components = inPlace()
	s := e.check()
	assert.Equal(t, inPlace(), s.Basalith.Components)

	e.deps.Previous, e.latestErr = s, errors.New("timeout")
	assert.Equal(t, inPlace(), e.check().Basalith.Components, "carried with the version")

	e.deps.Previous.Basalith.Latest = "bad"
	assert.Nil(t, e.check().Basalith.Components, "no version, no components")

	e.deps.Previous, e.latestErr, e.components = s, nil, nil
	got := e.check().Basalith
	assert.Nil(t, got.Components, "those of an older check are not reused for the version just read")
	assert.True(t, got.Security)
	assert.Equal(t, "v1.4.3", got.Latest)
}

func TestState_SanitizedComponents(t *testing.T) {
	cs := inPlace()
	cs["postgres"] = release.Component{Version: "18.6\x1b[31m", Image: "postgres"}
	cs["other"] = release.Component{Version: "1.0", Image: "o"}
	s := updates.State{Basalith: updates.BasalithCheck{Installed: "v1.4.1", Latest: "v1.4.3", Components: cs}}
	got := s.Sanitized().Basalith.Components
	assert.Len(t, got, 2)
	assert.NotContains(t, got, "postgres")

	s.Basalith.Latest = "bad"
	assert.Nil(t, s.Sanitized().Basalith.Components)
}

// Someone tried from the console and it failed: the night still has its own
// attempt.
func TestApply_ConsoleFailureDoesNotConsume(t *testing.T) {
	e := newApplyEnv(t)
	require.NoError(t, updates.WriteAttempts(e.files, []updates.Attempt{{At: e.now.Add(-10 * time.Hour), Version: "v1.4.3",
		Result: updates.ResultFailed, Reason: "Postgres did not start", Source: updates.SourceConsole}}))
	e.apply()
	assert.Equal(t, []string{"upgrade:v1.4.3"}, e.actions())
}

func TestAttempts_SourceAndCache(t *testing.T) {
	e := newApplyEnv(t)
	base := updates.Attempt{At: e.now.UTC(), Version: "v1.4.3", Result: updates.ResultInstalled}
	for in, want := range map[[2]string][2]string{
		{"console", "kept"}:    {"console", "kept"},
		{"console", "emptied"}: {"console", "emptied"},
		{"<b>", "maybe"}:       {"", ""},
	} {
		a := base
		a.Source, a.Cache = in[0], in[1]
		require.NoError(t, updates.WriteAttempts(e.files, []updates.Attempt{a}))
		got := e.attempts()
		require.Len(t, got, 1)
		assert.Equal(t, want, [2]string{got[0].Source, got[0].Cache})
	}
}

// The two packages name the same thing: the report of an install becomes the
// history of the updates as is.
func TestCacheWords(t *testing.T) {
	assert.Equal(t, cachesetup.KeysKept, updates.CacheKept)
	assert.Equal(t, cachesetup.KeysEmptied, updates.CacheEmptied)
}
