package release

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/release/releasetest"
)

const threeComponents = `{"version":"v1.2.3","components":{
	"postgres":{"version":"18.7","image":"postgres:18.7@sha256:aa"},
	"pgbouncer":{"version":"1.24.0","image":"basalith/pgbouncer:0123abcd"},
	"valkey":{"version":"9.2.1","image":"valkey/valkey:9.2.1@sha256:bb"}}}`

func three() Components {
	return Components{
		"postgres":  {Version: "18.7", Image: "postgres:18.7@sha256:aa"},
		"pgbouncer": {Version: "1.24.0", Image: "basalith/pgbouncer:0123abcd"},
		"valkey":    {Version: "9.2.1", Image: "valkey/valkey:9.2.1@sha256:bb"},
	}
}

func TestParseComponents(t *testing.T) {
	got, err := ParseComponents([]byte(threeComponents), "v1.2.3")
	require.NoError(t, err)
	require.Equal(t, three(), got)

	t.Run("what a later version adds is ignored", func(t *testing.T) {
		later := strings.Replace(threeComponents, `"components":{`, `"channel":"x","components":{"vector":{"version":"1.0","image":"v:1"},"future":7,`, 1)
		later = strings.Replace(later, `"version":"18.7",`, `"version":"18.7","major":18,`, 1)
		got, err := ParseComponents([]byte(later), "v1.2.3")
		require.NoError(t, err)
		require.Equal(t, three(), got)
	})
	t.Run("a bad entry is dropped alone", func(t *testing.T) {
		for _, bad := range []string{`"version":"<b>","image":"postgres:18.7"`, `"version":"18.7","image":"a b"`, `"version":"18.7"`, `"version":18,"image":"p"`} {
			got, err := ParseComponents([]byte(strings.Replace(threeComponents, `"version":"18.7","image":"postgres:18.7@sha256:aa"`, bad, 1)), "v1.2.3")
			require.NoError(t, err, bad)
			require.NotContains(t, got, "postgres", bad)
			require.Len(t, got, 2, bad)
		}
	})
	for name, raw := range map[string]string{
		"another version": strings.Replace(threeComponents, "v1.2.3", "v1.2.4", 1),
		"not JSON":        "<html>",
		"no components":   `{"version":"v1.2.3"}`,
		"none usable":     `{"version":"v1.2.3","components":{"other":{"version":"1.0","image":"o"}}}`,
	} {
		t.Run(name, func(t *testing.T) {
			got, err := ParseComponents([]byte(raw), "v1.2.3")
			require.Error(t, err)
			require.Nil(t, got)
			require.NotContains(t, err.Error(), "html")
		})
	}
}

func TestMarshalComponents_RoundTrip(t *testing.T) {
	raw, err := MarshalComponents("v1.2.3", three())
	require.NoError(t, err)
	got, err := ParseComponents(raw, "v1.2.3")
	require.NoError(t, err)
	require.Equal(t, three(), got)
}

// The version is offered whatever the state of components.json: a security
// update must never be hidden by it.
func TestLatestWithComponents(t *testing.T) {
	ctx := context.Background()
	for name, c := range map[string]struct {
		opts  releasetest.Opts
		want  Components
		asked bool
	}{
		"present":            {releasetest.Opts{Components: threeComponents}, three(), true},
		"absent (v0.2.0)":    {releasetest.Opts{}, nil, false},
		"changed on the way": {releasetest.Opts{Components: threeComponents, TamperComponents: true}, nil, true},
		"invalid":            {releasetest.Opts{Components: "{"}, nil, true},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRelease(t, c.opts)
			m, got, err := fetcherOf(r).LatestWithComponents(ctx)
			require.NoError(t, err)
			require.Equal(t, "v1.2.3", m.Version)
			require.Equal(t, c.want, got)
			require.Equal(t, c.asked, strings.Contains(strings.Join(r.Paths(), " "), "components.json"))
			require.NotContains(t, strings.Join(r.Paths(), " "), "basalith_linux_")
		})
	}
}

// v0.2.0 refuses the whole release.json on an unknown field: its servers would
// no longer see any version. New facts go to components.json.
func TestManifest_V020Fields(t *testing.T) {
	type v020 struct {
		Version       string `json:"version"`
		SecuritySince string `json:"securitySince"`
		Postgres      string `json:"postgres"`
		PgBouncer     string `json:"pgbouncer"`
		Summary       string `json:"summary"`
	}
	raw, err := json.Marshal(Manifest{Version: "v1.2.3", SecuritySince: "v1.2.3", Postgres: "18.7", PgBouncer: "1.24.0", Summary: "s"})
	require.NoError(t, err)
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var old v020
	require.NoError(t, dec.Decode(&old))
	require.Equal(t, v020{"v1.2.3", "v1.2.3", "18.7", "1.24.0", "s"}, old)
}
