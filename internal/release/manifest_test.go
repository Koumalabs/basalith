package release

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/release/releasetest"
)

func TestLatest_ReadsSignedManifest(t *testing.T) {
	man := `{"version":"v1.4.2","securitySince":"v1.4.1","postgres":"17.5","pgbouncer":"1.24.1","summary":"Security fix."}`
	r := newRelease(t, releasetest.Opts{Version: "v1.4.2", Manifest: man})
	got, err := fetcherOf(r).Latest(context.Background())
	require.NoError(t, err)
	require.Equal(t, Manifest{
		Version: "v1.4.2", SecuritySince: "v1.4.1", Postgres: "17.5",
		PgBouncer: "1.24.1", Summary: "Security fix.",
	}, got)
	for _, p := range r.Paths() {
		require.NotContains(t, p, "basalith_linux_", "the binary is never downloaded")
	}
	require.Equal(t, []string{
		"/latest/download/checksums.txt",
		"/latest/download/checksums.txt.sig",
		"/latest/download/version.txt",
		"/latest/download/release.json",
	}, r.Paths())
}

func TestLatest_NoManifest(t *testing.T) {
	r := newRelease(t, releasetest.Opts{NoManifest: true})
	_, err := fetcherOf(r).Latest(context.Background())
	require.ErrorContains(t, err, "release.json")
}

func TestLatest_TamperedManifest(t *testing.T) {
	r := newRelease(t, releasetest.Opts{TamperManifest: true})
	_, err := fetcherOf(r).Latest(context.Background())
	require.ErrorContains(t, err, "incorrect checksum for release.json")
}

func TestLatest_BadSignature(t *testing.T) {
	r := newRelease(t, releasetest.Opts{})
	f := fetcherOf(r)
	f.PubPEM = releasetest.NewKey(t).Pub
	_, err := f.Latest(context.Background())
	require.ErrorContains(t, err, "invalid signature")
}

func TestLatest_ManifestVersionDiffers(t *testing.T) {
	r := newRelease(t, releasetest.Opts{Version: "v1.4.2", Manifest: releasetest.DefaultManifest("v1.4.1")})
	_, err := fetcherOf(r).Latest(context.Background())
	require.ErrorContains(t, err, "release.json")
}

func TestParseManifest(t *testing.T) {
	valid := func(mod string) string {
		return fmt.Sprintf(`{"version":"v1.4.2","securitySince":%s,"postgres":"17.5","pgbouncer":"1.24.1","summary":"ok"%s}`, `"v1.4.1"`, mod)
	}
	cases := []struct {
		name, raw, errPart string
	}{
		{"version different from version.txt", strings.Replace(valid(""), `"version":"v1.4.2"`, `"version":"v1.4.1"`, 1), "version"},
		{"securitySince in the future", strings.Replace(valid(""), `"v1.4.1"`, `"v1.5.0"`, 1), "securitySince"},
		{"securitySince unreadable", strings.Replace(valid(""), `"v1.4.1"`, `"soon"`, 1), "securitySince"},
		{"281-rune summary", strings.Replace(valid(""), `"ok"`, `"`+strings.Repeat("é", 281)+`"`, 1), "summary"},
		{"control character", strings.Replace(valid(""), `"ok"`, `"a\u001b[31mb"`, 1), "summary"},
		{"text reversal (bidi)", strings.Replace(valid(""), `"ok"`, `"a\u202eb"`, 1), "summary"},
		{"zero-width space", strings.Replace(valid(""), `"ok"`, `"a\u200bb"`, 1), "summary"},
		{"unknown field", valid(`,"url":"http://x"`), "unexpected"},
		{"invalid postgres", strings.Replace(valid(""), `"17.5"`, `"17"`, 1), "postgres"},
		{"invalid pgbouncer", strings.Replace(valid(""), `"1.24.1"`, `"1.24"`, 1), "pgbouncer"},
		{"not JSON", `not json`, "release.json"},
		{"extra JSON", valid("") + `{}`, "release.json"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := ParseManifest([]byte(c.raw), "v1.4.2")
			require.ErrorContains(t, err, c.errPart)
		})
	}

	t.Run("complete", func(t *testing.T) {
		m, err := ParseManifest([]byte(valid("")), "v1.4.2")
		require.NoError(t, err)
		require.Equal(t, Manifest{Version: "v1.4.2", SecuritySince: "v1.4.1", Postgres: "17.5", PgBouncer: "1.24.1", Summary: "ok"}, m)
	})
	t.Run("empty securitySince, version without v, 280-rune summary", func(t *testing.T) {
		raw := `{"version":"1.4.2","securitySince":"","postgres":"17.5","pgbouncer":"1.24.1","summary":"` + strings.Repeat("é", 280) + `"}`
		m, err := ParseManifest([]byte(raw), "v1.4.2")
		require.NoError(t, err)
		require.Equal(t, "v1.4.2", m.Version)
		require.Empty(t, m.SecuritySince)
	})
	t.Run("securitySince equal to the version", func(t *testing.T) {
		_, err := ParseManifest([]byte(strings.Replace(valid(""), `"v1.4.1"`, `"v1.4.2"`, 1)), "v1.4.2")
		require.NoError(t, err)
	})
}

func TestNeedsSecurity(t *testing.T) {
	m := func(since string) Manifest { return Manifest{Version: "v1.4.2", SecuritySince: since} }
	require.True(t, NeedsSecurity("v1.4.1", m("v1.4.2")))
	require.False(t, NeedsSecurity("v1.4.2", m("v1.4.2")))
	require.False(t, NeedsSecurity("v1.5.0", m("v1.4.2")))
	require.False(t, NeedsSecurity("dev", m("v1.4.2")))
	require.False(t, NeedsSecurity("", m("v1.4.2")))
	require.False(t, NeedsSecurity("v1.4.1", m("")))
}

func TestPublished(t *testing.T) {
	require.True(t, Published("v1.2.3"))
	require.False(t, Published("v0.0.0"))
	require.False(t, Published("dev"))
	require.False(t, Published(""))
	require.False(t, Published("1.2.3"))
	require.False(t, Published("v1.2.3-rc1"))
}

func TestConfigured(t *testing.T) {
	require.True(t, Configured(DefaultBaseURL))
	require.True(t, Configured(""), "empty: the default address")
	require.True(t, Configured("https://github.com/myapp/basalith/releases"))
	require.True(t, Configured("http://127.0.0.1:1234"))
	require.False(t, Configured("https://exemple.fr/OWNER/releases"))
}

func TestLatest_UserAgent(t *testing.T) {
	r := newRelease(t, releasetest.Opts{})
	_, err := fetcherOf(r).Latest(context.Background())
	require.NoError(t, err)
	require.NotEmpty(t, r.UserAgents())
	for _, ua := range r.UserAgents() {
		require.Equal(t, "basalith", ua)
	}
	r = newRelease(t, releasetest.Opts{})
	_, err = fetcherOf(r).Fetch(context.Background(), "", "amd64")
	require.NoError(t, err)
	for _, ua := range r.UserAgents() {
		require.Equal(t, "basalith", ua)
	}
}
