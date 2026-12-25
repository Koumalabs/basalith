package main

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/components"
	"github.com/basalith/basalith/internal/pgsetup"
	"github.com/basalith/basalith/internal/release"
)

const dockerfile = `FROM alpine:3.22@sha256:49340b346798875b5592e5d420241f2f9cfba5f47e62ebb1446a1b34734e898f
# pgbouncer=9.9.9-r9 in a comment: ignored.
RUN (apk add --no-cache pgbouncer=1.24.0-r0 || apk add --no-cache 'pgbouncer~1.24') \
 && adduser -D -H -u 1001 pgbouncer
`

// fakeRoot writes a minimal repository: security-since and the Dockerfile.
func fakeRoot(t *testing.T, since, docker string) string {
	t.Helper()
	root := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, "deploy", "release"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(root, "deploy", "pgbouncer"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(root, "deploy", "release", "security-since"), []byte(since), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(root, "deploy", "pgbouncer", "Dockerfile"), []byte(docker), 0o644))
	return root
}

func generate(t *testing.T, root string, args ...string) (release.Manifest, string, error) {
	t.Helper()
	out := filepath.Join(t.TempDir(), "build", "release", "release.json")
	var stderr bytes.Buffer
	err := run(append([]string{"-root", root, "-out", out}, args...), &stderr)
	if err != nil {
		return release.Manifest{}, "", err
	}
	raw, rerr := os.ReadFile(out)
	require.NoError(t, rerr)
	// The output is exactly what the server accepts.
	version := ""
	for i, a := range args {
		if a == "-version" {
			version = args[i+1]
		}
	}
	m, perr := release.ParseManifest(raw, version)
	require.NoError(t, perr, string(raw))
	return m, string(raw), nil
}

func TestManifest(t *testing.T) {
	t.Run("empty security-since", func(t *testing.T) {
		m, raw, err := generate(t, fakeRoot(t, "", dockerfile), "-version", "v1.4.3")
		require.NoError(t, err)
		assert.Equal(t, release.Manifest{Version: "v1.4.3", Postgres: pgsetup.Version(), PgBouncer: "1.24.0"}, m)
		assert.Contains(t, raw, `"securitySince": ""`)
	})
	t.Run("security-since kept", func(t *testing.T) {
		m, _, err := generate(t, fakeRoot(t, "v1.4.2\n", dockerfile), "-version", "v1.4.3", "-summary", "Postgres 18.6: fix")
		require.NoError(t, err)
		assert.Equal(t, "v1.4.2", m.SecuritySince)
		assert.Equal(t, "Postgres 18.6: fix", m.Summary)
	})
	t.Run("security-since equal to the version", func(t *testing.T) {
		m, _, err := generate(t, fakeRoot(t, "v1.4.3", dockerfile), "-version", "v1.4.3")
		require.NoError(t, err)
		assert.Equal(t, "v1.4.3", m.SecuritySince)
	})
	t.Run("security-since newer than the version", func(t *testing.T) {
		_, _, err := generate(t, fakeRoot(t, "v1.5.0", dockerfile), "-version", "v1.4.3")
		require.ErrorContains(t, err, "security-since")
	})
	t.Run("snapshot: newer security-since ignored", func(t *testing.T) {
		m, raw, err := generate(t, fakeRoot(t, "v1.5.0\n", dockerfile), "-version", "v0.0.0", "-snapshot")
		require.NoError(t, err)
		assert.Empty(t, m.SecuritySince)
		assert.Contains(t, raw, `"securitySince": ""`)
	})
	t.Run("snapshot: unreadable security-since refused", func(t *testing.T) {
		_, _, err := generate(t, fakeRoot(t, "1.5.0", dockerfile), "-version", "v0.0.0", "-snapshot")
		require.ErrorContains(t, err, "security-since")
	})
	t.Run("unreadable security-since", func(t *testing.T) {
		_, _, err := generate(t, fakeRoot(t, "1.4.2", dockerfile), "-version", "v1.4.3")
		require.ErrorContains(t, err, "security-since")
	})
	t.Run("postgres comes from the binary", func(t *testing.T) {
		m, _, err := generate(t, fakeRoot(t, "", dockerfile), "-version", "v1.4.3")
		require.NoError(t, err)
		assert.Equal(t, pgsetup.Version(), m.Postgres)
	})
	t.Run("invalid version", func(t *testing.T) {
		_, _, err := generate(t, fakeRoot(t, "", dockerfile), "-version", "1.4.3")
		require.Error(t, err)
	})
	t.Run("missing version", func(t *testing.T) {
		_, _, err := generate(t, fakeRoot(t, "", dockerfile))
		require.Error(t, err)
	})
	t.Run("summary too long", func(t *testing.T) {
		_, _, err := generate(t, fakeRoot(t, "", dockerfile), "-version", "v1.4.3", "-summary", strings.Repeat("a", 281))
		require.Error(t, err)
	})
	t.Run("summary with a control character", func(t *testing.T) {
		_, _, err := generate(t, fakeRoot(t, "", dockerfile), "-version", "v1.4.3", "-summary", "a\x1b[31mb")
		require.Error(t, err)
	})
}

func TestManifest_Dockerfile(t *testing.T) {
	for name, tc := range map[string]struct {
		docker string
		want   string // empty: refused
	}{
		"exact":                     {"RUN apk add --no-cache pgbouncer=1.24.1-r3 \\\n && true\n", "1.24.1"},
		"no revision":               {"RUN apk add --no-cache pgbouncer=1.24.1\n", ""},
		"approximate":               {"RUN apk add --no-cache pgbouncer~1.24\n", ""},
		"fallback on the minor":     {"RUN (apk add --no-cache pgbouncer=1.24.1-r3 || apk add --no-cache 'pgbouncer~1.24') \\\n && true\n", "1.24.1"},
		"fallback without quotes":   {"RUN apk add pgbouncer=1.24.1-r3 || apk add pgbouncer~1.24\n", "1.24.1"},
		"fallback on another minor": {"RUN (apk add pgbouncer=1.24.1-r3 || apk add 'pgbouncer~1.25')\n", ""},
		"fallback on another major": {"RUN (apk add pgbouncer=1.24.1-r3 || apk add 'pgbouncer~2.24')\n", ""},
		"fallback too wide":         {"RUN (apk add pgbouncer=1.24.1-r3 || apk add 'pgbouncer~1')\n", ""},
		"fallback without version":  {"RUN (apk add pgbouncer=1.24.1-r3 || apk add pgbouncer)\n", ""},
		"missing":                   {"FROM alpine\n", ""},
		"twice":                     {"RUN apk add pgbouncer=1.24.0-r0\nRUN apk add pgbouncer=1.24.1-r0\n", ""},
		"comment only":              {"# apk add pgbouncer=1.24.0-r0\n", ""},
	} {
		t.Run(name, func(t *testing.T) {
			m, _, err := generate(t, fakeRoot(t, "", tc.docker), "-version", "v1.4.3")
			if tc.want == "" {
				require.ErrorContains(t, err, "Dockerfile")
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, m.PgBouncer)
		})
	}
}

// components.json carries the exact images of this binary, next to release.json.
func TestManifest_Components(t *testing.T) {
	out := filepath.Join(t.TempDir(), "release.json")
	require.NoError(t, run([]string{"-root", "../../..", "-version", "v9.9.9", "-out", out}, io.Discard))
	raw, err := os.ReadFile(filepath.Join(filepath.Dir(out), "components.json"))
	require.NoError(t, err)
	got, err := release.ParseComponents(raw, "v9.9.9")
	require.NoError(t, err)
	assert.Equal(t, components.Embedded(), got)
	assert.Len(t, got, 3)
}

// The real repository: the generator produces a release.json the server reads.
func TestManifest_RealRepo(t *testing.T) {
	m, _, err := generate(t, "../../..", "-version", "v9.9.9")
	require.NoError(t, err)
	assert.Equal(t, pgsetup.Version(), m.Postgres)
	assert.Regexp(t, `^\d+\.\d+\.\d+$`, m.PgBouncer)
}
