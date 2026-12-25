package updates_test

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/pgsetup"
	"github.com/basalith/basalith/internal/release"
	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/system/systemtest"
	"github.com/basalith/basalith/internal/updates"
)

var now = time.Date(2026, 11, 15, 10, 0, 0, 0, time.UTC)

type env struct {
	deps        updates.CheckDeps
	root        string
	runner      *systemtest.Fake
	latestCalls int
	pgCalls     int
	manifest    release.Manifest
	components  release.Components
	latestErr   error
	pgRaw       []byte
	pgErr       error
}

// newEnv prepares a healthy machine: Basalith v1.4.1 configured, latest
// version v1.4.1, upstream Postgres read from testdata, unattended-upgrades on,
// no fix pending, no restart requested.
func newEnv(t *testing.T) *env {
	t.Helper()
	root := t.TempDir()
	raw, err := os.ReadFile("testdata/versions.json")
	require.NoError(t, err)
	e := &env{
		root:     root,
		runner:   systemtest.New(t),
		manifest: release.Manifest{Version: "v1.4.1", Postgres: "18.6", PgBouncer: "1.24.1", Summary: "Corrections."},
		pgRaw:    raw,
	}
	e.runner.On("systemctl is-enabled unattended-upgrades", system.Result{Stdout: []byte("enabled\n")}, nil)
	e.runner.On("systemctl is-enabled apt-daily-upgrade.timer", system.Result{Stdout: []byte("enabled\n")}, nil)
	e.runner.On("apt-config shell UU APT::Periodic::Unattended-Upgrade", system.Result{Stdout: []byte("UU='1'\n")}, nil)
	e.runner.On("apt-get -s -o Debug::NoLocking=1 upgrade", system.Result{Stdout: []byte("0 upgraded, 0 newly installed\n")}, nil)
	e.writeFile(t, "/etc/apt/apt.conf.d/20auto-upgrades",
		"APT::Periodic::Update-Package-Lists \"1\";\nAPT::Periodic::Unattended-Upgrade \"1\";\n")
	e.mkdir(t, "/var/run")
	e.mkdir(t, "/var/lib/basalith")
	e.deps = updates.CheckDeps{
		// The cases assume 18.6 embedded and 18.7 in testdata, whatever
		// image the binary ships (see TestCheck_EmbeddedDefaultsToImage).
		Embedded: "18.6",
		Files:    system.Files{Root: root},
		Runner:   e.runner,
		Latest: func(context.Context) (release.Manifest, release.Components, error) {
			e.latestCalls++
			return e.manifest, e.components, e.latestErr
		},
		PGVersions: func(context.Context) ([]byte, error) {
			e.pgCalls++
			return e.pgRaw, e.pgErr
		},
		Installed: "v1.4.1",
		BaseURL:   "https://github.com/exemple/basalith/releases",
		Network:   true,
		Now:       func() time.Time { return now },
	}
	return e
}

func (e *env) mkdir(t *testing.T, p string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Join(e.root, p), 0o755))
}

func (e *env) writeFile(t *testing.T, p, content string) {
	t.Helper()
	e.mkdir(t, filepath.Dir(p))
	require.NoError(t, os.WriteFile(filepath.Join(e.root, p), []byte(content), 0o644))
}

func (e *env) check() updates.State { return updates.Check(context.Background(), e.deps) }

func TestCheck_Basalith(t *testing.T) {
	security := release.Manifest{Version: "v1.4.3", SecuritySince: "v1.4.2", Postgres: "18.7", PgBouncer: "1.24.1", Summary: "Postgres 18.7."}
	normal := release.Manifest{Version: "v1.5.0", Postgres: "18.6", PgBouncer: "1.24.1"}
	cases := map[string]struct {
		setup     func(e *env)
		status    updates.Status
		security  bool
		latest    string
		calls     int
		lastOK    time.Time
		wantError bool
	}{
		"security due": {
			setup:  func(e *env) { e.manifest = security },
			status: updates.StatusAttention, security: true, latest: "v1.4.3", calls: 1, lastOK: now,
		},
		"up to date": {
			setup:  func(*env) {},
			status: updates.StatusOK, latest: "v1.4.1", calls: 1, lastOK: now,
		},
		"regular version available": {
			setup:  func(e *env) { e.manifest = normal },
			status: updates.StatusOK, latest: "v1.5.0", calls: 1, lastOK: now,
		},
		"security already installed": {
			setup:  func(e *env) { e.manifest = security; e.deps.Installed = "v1.4.3" },
			status: updates.StatusOK, latest: "v1.4.3", calls: 1, lastOK: now,
		},
		"Latest in error": {
			setup: func(e *env) {
				e.latestErr = errors.New("invalid signature")
				e.deps.Previous.Basalith = updates.BasalithCheck{Status: updates.StatusOK, LastSuccess: now.Add(-48 * time.Hour), Latest: "v1.4.1"}
			},
			status: updates.StatusError, calls: 1, lastOK: now.Add(-48 * time.Hour), wantError: true,
		},
		"address with OWNER": {
			setup:  func(e *env) { e.deps.BaseURL = "https://github.com/OWNER/basalith/releases" },
			status: updates.StatusNotConfigured,
		},
		"empty address (default)": {
			setup:  func(e *env) { e.manifest = normal; e.deps.BaseURL = "" },
			status: updates.StatusOK, latest: "v1.5.0", calls: 1, lastOK: now,
		},
		"dev binary": {
			setup:  func(e *env) { e.deps.Installed = "dev" },
			status: updates.StatusNotConfigured,
		},
		"v0.0.0 binary": {
			setup:  func(e *env) { e.deps.Installed = "v0.0.0" },
			status: updates.StatusNotConfigured,
		},
		"network off": {
			setup:  func(e *env) { e.deps.Network = false },
			status: updates.StatusOff,
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			c.setup(e)
			s := e.check()
			b := s.Basalith
			assert.Equal(t, c.status, b.Status)
			assert.Equal(t, c.security, b.Security)
			assert.Equal(t, c.latest, b.Latest)
			assert.Equal(t, c.calls, e.latestCalls)
			assert.Equal(t, c.lastOK, b.LastSuccess)
			assert.Equal(t, e.deps.Installed, b.Installed)
			assert.Equal(t, now, s.CheckedAt)
			if c.wantError {
				assert.NotEmpty(t, b.Error)
			} else {
				assert.Empty(t, b.Error)
			}
		})
	}
}

func TestCheck_BasalithCopiesManifest(t *testing.T) {
	e := newEnv(t)
	e.manifest = release.Manifest{Version: "v1.4.3", SecuritySince: "v1.4.2", Postgres: "18.7", PgBouncer: "1.24.2", Summary: "Postgres 18.7: fixes a flaw."}
	b := e.check().Basalith
	assert.Equal(t, "v1.4.2", b.SecuritySince)
	assert.Equal(t, "18.7", b.Postgres)
	assert.Equal(t, "1.24.2", b.PgBouncer)
	assert.Equal(t, "Postgres 18.7: fixes a flaw.", b.Summary)
}

func TestCheck_BasalithErrorIsCleaned(t *testing.T) {
	e := newEnv(t)
	e.latestErr = errors.New("failure\x1b[31m‮\n" + longText(1000))
	b := e.check().Basalith
	assert.NotContains(t, b.Error, "\x1b")
	assert.NotContains(t, b.Error, "\u202e")
	assert.NotContains(t, b.Error, "\n")
	assert.LessOrEqual(t, len([]rune(b.Error)), 300)
}

func longText(n int) string {
	b := make([]byte, n)
	for i := range b {
		b[i] = 'a'
	}
	return string(b)
}

func TestCheck_PostgresBehind(t *testing.T) {

	t.Run("waiting for a Basalith version", func(t *testing.T) {
		e := newEnv(t)
		p := e.check().Postgres
		assert.Equal(t, updates.StatusAttention, p.Status)
		assert.Equal(t, "18.6", p.Embedded)
		assert.Equal(t, "18.7", p.Upstream)
		assert.Equal(t, time.Date(2030, 11, 14, 0, 0, 0, 0, time.UTC), p.EOL)
		assert.Equal(t, now, p.BehindSince)
		assert.Contains(t, p.Detail, "Postgres 18.7 is out, Basalith ships 18.6")
		assert.Contains(t, p.Detail, "waiting for a Basalith version")
	})

	t.Run("a Basalith version ships it", func(t *testing.T) {
		e := newEnv(t)
		e.manifest = release.Manifest{Version: "v1.4.3", Postgres: "18.7", PgBouncer: "1.24.1"}
		p := e.check().Postgres
		assert.Equal(t, updates.StatusAttention, p.Status)
		assert.Contains(t, p.Detail, "install v1.4.3")
		assert.NotContains(t, p.Detail, "waiting")
	})

	t.Run("BehindSince carried over as long as the delay lasts", func(t *testing.T) {
		e := newEnv(t)
		e.deps.Previous.Postgres = updates.PostgresCheck{Status: updates.StatusAttention, Upstream: "18.7", BehindSince: now.Add(-8 * 24 * time.Hour)}
		assert.Equal(t, now.Add(-8*24*time.Hour), e.check().Postgres.BehindSince)
	})

	t.Run("up to date: ok, BehindSince reset to zero", func(t *testing.T) {
		e := newEnv(t)
		e.pgRaw = []byte(`[{"major":"18","latestMinor":"6","eolDate":"2030-11-14"}]`)
		e.deps.Previous.Postgres = updates.PostgresCheck{BehindSince: now.Add(-time.Hour)}
		p := e.check().Postgres
		assert.Equal(t, updates.StatusOK, p.Status)
		assert.True(t, p.BehindSince.IsZero())
		assert.Empty(t, p.Detail)
	})

	t.Run("end of support in less than 183 days", func(t *testing.T) {
		e := newEnv(t)
		e.pgRaw = []byte(`[{"major":"18","latestMinor":"6","eolDate":"2027-05-01"}]`)
		p := e.check().Postgres
		assert.Equal(t, updates.StatusAttention, p.Status)
		assert.Contains(t, p.Detail, "end of support")
		assert.Contains(t, p.Detail, "May 1, 2027")
	})

	t.Run("end of support in more than 183 days", func(t *testing.T) {
		e := newEnv(t)
		e.pgRaw = []byte(`[{"major":"18","latestMinor":"6","eolDate":"2027-05-20"}]`)
		assert.Equal(t, updates.StatusOK, e.check().Postgres.Status)
	})

	t.Run("unreadable feed: error, BehindSince kept", func(t *testing.T) {
		e := newEnv(t)
		e.pgRaw = []byte(`[{"major":`)
		e.deps.Previous.Postgres = updates.PostgresCheck{BehindSince: now.Add(-time.Hour)}
		p := e.check().Postgres
		assert.Equal(t, updates.StatusError, p.Status)
		assert.NotEmpty(t, p.Detail)
		assert.Equal(t, now.Add(-time.Hour), p.BehindSince)
	})

	t.Run("feed in error: error", func(t *testing.T) {
		e := newEnv(t)
		e.pgErr = errors.New("timeout exceeded")
		assert.Equal(t, updates.StatusError, e.check().Postgres.Status)
	})

	t.Run("network off: cut without a call", func(t *testing.T) {
		e := newEnv(t)
		e.deps.Network = false
		p := e.check().Postgres
		assert.Equal(t, updates.StatusOff, p.Status)
		assert.Equal(t, "18.6", p.Embedded)
		assert.Equal(t, 0, e.pgCalls)
	})

	t.Run("Basalith not configured: Postgres checked all the same", func(t *testing.T) {
		e := newEnv(t)
		e.deps.Installed = "dev"
		p := e.check().Postgres
		assert.Equal(t, updates.StatusAttention, p.Status)
		assert.Contains(t, p.Detail, "waiting for a Basalith version")
	})
}

func TestStateRoundTrip(t *testing.T) {
	e := newEnv(t)
	e.manifest = release.Manifest{Version: "v1.4.3", SecuritySince: "v1.4.2", Postgres: "18.7", PgBouncer: "1.24.1", Summary: "S."}
	s := e.check()
	f := system.Files{Root: e.root}
	require.NoError(t, updates.WriteState(f, s))

	fi, err := os.Stat(filepath.Join(e.root, updates.StatePath))
	require.NoError(t, err)
	assert.Equal(t, fs.FileMode(0o640), fi.Mode().Perm())

	got, err := updates.ReadState(f)
	require.NoError(t, err)
	assert.True(t, s.CheckedAt.Equal(got.CheckedAt))
	assert.Equal(t, s.Basalith.Latest, got.Basalith.Latest)
	assert.Equal(t, s.Postgres.Upstream, got.Postgres.Upstream)

	raw, err := os.ReadFile(filepath.Join(e.root, updates.StatePath))
	require.NoError(t, err)
	var top map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(raw, &top))
	assert.ElementsMatch(t, []string{"checkedAt", "basalith", "postgres", "reboot", "ubuntu"}, keys(top))
	var b map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(top["basalith"], &b))
	for _, k := range []string{"status", "installed", "latest", "securitySince", "postgres", "pgbouncer", "summary", "security", "lastSuccess"} {
		assert.Contains(t, b, k)
	}
}

func keys(m map[string]json.RawMessage) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func TestReadState_Errors(t *testing.T) {
	root := t.TempDir()
	f := system.Files{Root: root}
	_, err := updates.ReadState(f)
	assert.ErrorIs(t, err, fs.ErrNotExist)

	p := filepath.Join(root, updates.StatePath)
	require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
	require.NoError(t, os.WriteFile(p, make([]byte, 1<<20+1), 0o640))
	_, err = updates.ReadState(f)
	assert.Error(t, err)

	require.NoError(t, os.Remove(p))
	require.NoError(t, os.WriteFile(filepath.Join(root, "elsewhere.json"), []byte(`{}`), 0o640))
	require.NoError(t, os.Symlink(filepath.Join(root, "elsewhere.json"), p))
	_, err = updates.ReadState(f)
	assert.Error(t, err, "a symbolic link is refused")
}

// knownSecurity is a previous state that read a signed security version.
func knownSecurity() updates.BasalithCheck {
	return updates.BasalithCheck{
		Status: updates.StatusAttention, Installed: "v1.4.1", Latest: "v1.4.3", SecuritySince: "v1.4.2",
		Postgres: "18.7", PgBouncer: "1.24.1", Summary: "Postgres 18.7: fixes a flaw.",
		Security: true, LastSuccess: now.Add(-24 * time.Hour),
	}
}

func TestCheck_BasalithKeepsSignedFieldsDuringOutage(t *testing.T) {
	outages := map[string]func(e *env){
		"error":    func(e *env) { e.latestErr = errors.New("timeout exceeded") },
		"disabled": func(e *env) { e.deps.Network = false },
	}
	for name, outage := range outages {
		t.Run(name, func(t *testing.T) {
			t.Run("known security: still due", func(t *testing.T) {
				e := newEnv(t)
				outage(e)
				e.deps.Previous.Basalith = knownSecurity()
				b := e.check().Basalith
				assert.Equal(t, updates.Status(name), b.Status)
				assert.True(t, b.Security)
				assert.True(t, b.Available())
				assert.Equal(t, "v1.4.3", b.Latest)
				assert.Equal(t, "v1.4.2", b.SecuritySince)
				assert.Equal(t, "18.7", b.Postgres)
				assert.Equal(t, "1.24.1", b.PgBouncer)
				assert.Equal(t, "Postgres 18.7: fixes a flaw.", b.Summary)
				assert.Equal(t, now.Add(-24*time.Hour), b.LastSuccess)
			})

			t.Run("binary caught up: no longer due", func(t *testing.T) {
				e := newEnv(t)
				outage(e)
				e.deps.Installed = "v1.4.3"
				e.deps.Previous.Basalith = knownSecurity()
				b := e.check().Basalith
				assert.False(t, b.Security, "Security is recomputed, never copied")
				assert.False(t, b.Available())
				assert.Equal(t, "v1.4.3", b.Latest)
			})

			corrupt := map[string]func(b *updates.BasalithCheck){
				"unpublished Latest":      func(b *updates.BasalithCheck) { b.Latest = "dev" },
				"Latest v0.0.0":           func(b *updates.BasalithCheck) { b.Latest = "v0.0.0" },
				"SecuritySince future":    func(b *updates.BasalithCheck) { b.SecuritySince = "v1.5.0" },
				"malformed SecuritySince": func(b *updates.BasalithCheck) { b.SecuritySince = "1.4.2" },
				"malformed Postgres":      func(b *updates.BasalithCheck) { b.Postgres = "18" },
				"malformed PgBouncer":     func(b *updates.BasalithCheck) { b.PgBouncer = "1.24" },
				"summary with control":    func(b *updates.BasalithCheck) { b.Summary = "a\x1b[31mb" },
				"invisible summary":       func(b *updates.BasalithCheck) { b.Summary = "a‮b" },
				"summary too long":        func(b *updates.BasalithCheck) { b.Summary = longText(281) },
			}
			for cname, c := range corrupt {
				t.Run("corrupted field: "+cname, func(t *testing.T) {
					e := newEnv(t)
					outage(e)
					prev := knownSecurity()
					c(&prev)
					e.deps.Previous.Basalith = prev
					b := e.check().Basalith
					assert.False(t, b.Security)
					assert.Empty(t, b.Latest)
					assert.Empty(t, b.SecuritySince)
					assert.Empty(t, b.Postgres)
					assert.Empty(t, b.PgBouncer)
					assert.Empty(t, b.Summary)
				})
			}
		})
	}

	t.Run("not configured: nothing is carried over", func(t *testing.T) {
		e := newEnv(t)
		e.deps.Installed = "dev"
		e.deps.Previous.Basalith = knownSecurity()
		b := e.check().Basalith
		assert.Empty(t, b.Latest)
		assert.False(t, b.Security)
	})
}

func TestCheck_EmbeddedDefaultsToImage(t *testing.T) {
	e := newEnv(t)
	e.deps.Embedded = ""
	assert.Equal(t, pgsetup.Version(), e.check().Postgres.Embedded)
}

func TestCheck_PostgresUsesCarriedManifest(t *testing.T) {
	e := newEnv(t)
	e.latestErr = errors.New("timeout exceeded")
	e.deps.Previous.Basalith = knownSecurity()
	p := e.check().Postgres
	assert.Contains(t, p.Detail, "install v1.4.3")
}

func TestBasalithCheck_Available(t *testing.T) {
	assert.True(t, updates.BasalithCheck{Installed: "v1.4.1", Latest: "v1.5.0"}.Available())
	assert.False(t, updates.BasalithCheck{Installed: "v1.5.0", Latest: "v1.5.0"}.Available())
	assert.False(t, updates.BasalithCheck{Installed: "v1.6.0", Latest: "v1.5.0"}.Available())
	assert.False(t, updates.BasalithCheck{Installed: "dev", Latest: "v1.5.0"}.Available())
	assert.False(t, updates.BasalithCheck{Installed: "v1.4.1"}.Available())
}

func TestCheck_PostgresNoSourceMessage(t *testing.T) {
	e := newEnv(t)
	e.deps.PGVersions = nil
	p := e.check().Postgres
	assert.Equal(t, updates.StatusError, p.Status)
	assert.NotContains(t, p.Detail, "embedded")
	assert.Contains(t, p.Detail, "source")
}

// The state file keeps the binary of the last check: read again
// after an update, it is reviewed for the binary in place.
func TestBasalithCheck_WithInstalled(t *testing.T) {
	sec := updates.BasalithCheck{Status: updates.StatusAttention, Installed: "v1.4.1", Latest: "v1.4.3", SecuritySince: "v1.4.2", Security: true}

	b := sec.WithInstalled("v1.4.3")
	assert.Equal(t, "v1.4.3", b.Installed)
	assert.False(t, b.Security)
	assert.Equal(t, updates.StatusOK, b.Status)

	// Still before securitySince: still a security update.
	b = sec.WithInstalled("v1.4.0")
	assert.True(t, b.Security)
	assert.Equal(t, updates.StatusAttention, b.Status)

	// Caught up with the fix but not the latest: available, no longer security.
	b = sec.WithInstalled("v1.4.2")
	assert.False(t, b.Security)
	assert.True(t, b.Available())
	assert.Equal(t, updates.StatusOK, b.Status)

	// A status without a successful read stays as it is.
	imp := sec
	imp.Status = updates.StatusError
	b = imp.WithInstalled("v1.4.3")
	assert.Equal(t, updates.StatusError, b.Status)
	assert.False(t, b.Security)

	// Same binary, or unknown: nothing changes.
	assert.Equal(t, sec, sec.WithInstalled("v1.4.1"))
	assert.Equal(t, sec, sec.WithInstalled(""))
}

// Carries: the latest version, more recent than the one in place, ships
// at least the upstream version of Postgres.
func TestBasalithCheck_Carries(t *testing.T) {
	b := updates.BasalithCheck{Installed: "v1.4.1", Latest: "v1.4.3", Postgres: "18.7"}
	assert.True(t, b.Carries("18.7"))
	assert.False(t, b.Carries("18.8"))
	assert.False(t, b.Carries("19.1"))
	b.Installed = "v1.4.3"
	assert.False(t, b.Carries("18.7"), "already installed")
}

// ForBinary reviews the file for the binary in place: just after an
// update, it still carries the old version and the old Postgres.
func TestState_ForBinary(t *testing.T) {
	checked := now.Add(-3 * time.Hour)
	eolSoon := checked.Add(100 * 24 * time.Hour)
	behind := checked.Add(-10 * 24 * time.Hour)
	base := updates.State{
		CheckedAt: checked,
		Basalith:  updates.BasalithCheck{Status: updates.StatusOK, Installed: "v1.4.1", Latest: "v1.4.3", Postgres: "18.7"},
		Postgres: updates.PostgresCheck{Status: updates.StatusAttention, Embedded: "18.6", Upstream: "18.7", EOL: eolSoon, BehindSince: behind,
			Detail: "Postgres 18.7 is out, Basalith ships 18.6: install v1.4.3 (sudo basalith upgrade). Postgres 18 reaches end of support on " + eolSoon.Format("Jan 2, 2006") + "."},
	}

	// Same binary: nothing changes.
	assert.Equal(t, base, base.ForBinary("v1.4.1", "18.6"))

	// v1.4.3 installed, which ships 18.7: no more delay, the end of
	// support stays.
	s := base.ForBinary("v1.4.3", "18.7")
	assert.Equal(t, "v1.4.3", s.Basalith.Installed)
	assert.Equal(t, "18.7", s.Postgres.Embedded)
	assert.Equal(t, updates.StatusAttention, s.Postgres.Status)
	assert.Equal(t, "Postgres 18 reaches end of support on "+eolSoon.Format("Jan 2, 2006")+".", s.Postgres.Detail)
	assert.True(t, s.Postgres.BehindSince.IsZero())

	// Without a near end of support: ok, without a detail.
	far := base
	far.Postgres.EOL = checked.Add(1000 * 24 * time.Hour)
	far.Postgres.Detail = "Postgres 18.7 is out, Basalith ships 18.6: install v1.4.3 (sudo basalith upgrade)."
	s = far.ForBinary("v1.4.3", "18.7")
	assert.Equal(t, updates.StatusOK, s.Postgres.Status)
	assert.Empty(t, s.Postgres.Detail)

	// Update to a version that does not yet ship 18.7: the
	// delay stays, its date too, the message follows the binary in place.
	mid := far
	mid.Basalith.Latest, mid.Basalith.Postgres = "v1.4.3", "18.7"
	s = mid.ForBinary("v1.4.2", "18.6")
	assert.Equal(t, updates.StatusAttention, s.Postgres.Status)
	assert.Equal(t, behind, s.Postgres.BehindSince)
	assert.Equal(t, "Postgres 18.7 is out, Basalith ships 18.6: install v1.4.3 (sudo basalith upgrade).", s.Postgres.Detail)
	s = mid.ForBinary("v1.4.3", "18.6")
	assert.Equal(t, "Postgres 18.7 is out, Basalith ships 18.6: waiting for a Basalith version.", s.Postgres.Detail)

	// Postgres not read (error, off): left as it is.
	imp := base
	imp.Postgres = updates.PostgresCheck{Status: updates.StatusError, Embedded: "18.6", Detail: "unable to read the Postgres versions on postgresql.org", BehindSince: behind}
	assert.Equal(t, imp.Postgres, imp.ForBinary("v1.4.3", "18.7").Postgres)
}

// FailingSince: the start of the check outage, carried over as long as the
// status stays "error", reset to zero as soon as it changes.
func TestCheck_FailingSince(t *testing.T) {
	e := newEnv(t)
	e.latestErr = errors.New("offline")
	first := e.check()
	assert.Equal(t, updates.StatusError, first.Basalith.Status)
	assert.Equal(t, now, first.Basalith.FailingSince, "first outage: now")

	e.deps.Previous = first
	e.deps.Now = func() time.Time { return now.Add(30 * time.Hour) }
	second := e.check()
	assert.Equal(t, now, second.Basalith.FailingSince, "the outage lasts: start carried over")

	e.latestErr = nil
	e.deps.Previous = second
	assert.True(t, e.check().Basalith.FailingSince.IsZero(), "success: reset to zero")

	// Another cause of "error" (no source) counts too.
	e.deps.Previous = updates.State{}
	e.deps.Latest = nil
	assert.Equal(t, e.deps.Now(), e.check().Basalith.FailingSince)

	// Another status (network off, not configured) keeps nothing.
	e.deps.Previous = second
	e.deps.Network = false
	assert.True(t, e.check().Basalith.FailingSince.IsZero())
}

func TestNewer(t *testing.T) {
	assert.True(t, updates.Newer("v1.4.2", "v1.4.1"))
	assert.False(t, updates.Newer("v1.4.1", "v1.4.2"))
	assert.False(t, updates.Newer("v1.4.2", ""))
}

func TestValidPGVersion(t *testing.T) {
	for v, want := range map[string]bool{"18.6": true, "9.6": true, "": false, "18": false, "18.x": false, "18.6\n": false, "x18.6": false} {
		assert.Equal(t, want, updates.ValidPGVersion(v), v)
	}
}
