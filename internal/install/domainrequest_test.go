package install

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/units"
)

const testDomainReqID = "0123456789abcdef0123456789abcdef"

// The request folders are those of the units, the result sits next to the
// pool one.
func TestDomainRequest_Paths(t *testing.T) {
	assert.Equal(t, units.DomainDropDir, DomainTempDir)
	assert.Equal(t, units.DomainSpoolDir, DomainSpoolDir)
	assert.Equal(t, "/var/lib/basalith/domain-result.json", DomainResultPath)
	assert.Greater(t, DomainRunningFor, 10*time.Minute, "longer than the service's TimeoutStartSec")
}

func domainReqJSON(t *testing.T, at time.Time, mut func(map[string]any)) []byte {
	t.Helper()
	m := map[string]any{"id": testDomainReqID, "at": at.Format(time.RFC3339), "domain": "vps-prod.exemple.fr"}
	if mut != nil {
		mut(m)
	}
	b, err := json.Marshal(m)
	require.NoError(t, err)
	return b
}

func TestParseDomainRequest(t *testing.T) {
	now := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	tests := []struct {
		name string
		raw  []byte
		err  string // empty: valid
	}{
		{"valid", domainReqJSON(t, now.Add(-time.Second), nil), ""},
		{"unknown field", domainReqJSON(t, now, func(m map[string]any) { m["secret"] = "x" }), "request unreadable"},
		{"too big", append(domainReqJSON(t, now, nil), []byte(strings.Repeat(" ", 4096))...), "too big"},
		{"text after the object", append(domainReqJSON(t, now, nil), []byte(" {}")...), "request unreadable"},
		{"bad ID", domainReqJSON(t, now, func(m map[string]any) { m["id"] = strings.Repeat("z", 32) }), "request ID"},
		{"date missing", domainReqJSON(t, now, func(m map[string]any) { delete(m, "at") }), "date missing"},
		{"2 min 1 s", domainReqJSON(t, now.Add(-2*time.Minute-time.Second), nil), "too old"},
		{"+10 s", domainReqJSON(t, now.Add(10*time.Second), nil), "future"},
		{"domain missing", domainReqJSON(t, now, func(m map[string]any) { delete(m, "domain") }), "domain"},
		{"an IP address", domainReqJSON(t, now, func(m map[string]any) { m["domain"] = "203.0.113.10" }), "not a valid domain name"},
		{"no dot", domainReqJSON(t, now, func(m map[string]any) { m["domain"] = "localhost" }), "not a valid domain name"},
		{"a URL", domainReqJSON(t, now, func(m map[string]any) { m["domain"] = "https://vps-prod.exemple.fr" }), "not a valid domain name"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r, err := ParseDomainRequest(tc.raw, now)
			if tc.err == "" {
				require.NoError(t, err)
				assert.Equal(t, testDomainReqID, r.ID)
				assert.Equal(t, "vps-prod.exemple.fr", r.Domain)
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.err)
			assert.NotContains(t, err.Error(), "secret", "the content is never repeated")
		})
	}
}

// The domain is normalized as AddDomain does (case, final dot, spaces).
func TestParseDomainRequest_Normalizes(t *testing.T) {
	now := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	r, err := ParseDomainRequest(domainReqJSON(t, now, func(m map[string]any) { m["domain"] = " VPS-Prod.Exemple.FR. " }), now)
	require.NoError(t, err)
	assert.Equal(t, "vps-prod.exemple.fr", r.Domain)
	assert.Equal(t, "vps-prod.exemple.fr", NormalizeDomain(" VPS-Prod.Exemple.FR. "))
	assert.True(t, ValidDomain("vps-prod.exemple.fr"))
	assert.False(t, ValidDomain("203.0.113.10"))
}

func TestDomainResult_RoundTrip(t *testing.T) {
	root := t.TempDir()
	f := system.Files{Root: root}
	require.NoError(t, os.MkdirAll(filepath.Join(root, filepath.Dir(DomainResultPath)), 0o755))
	_, ok, err := ReadDomainResult(f)
	require.NoError(t, err)
	assert.False(t, ok, "missing: false, no error")

	start := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	r := DomainResult{ID: testDomainReqID, State: DomainFailed, Domain: "vps-prod.exemple.fr",
		Cause: strings.Repeat("é", 1200), Fix: "Point the A record.", Started: start, At: start.Add(time.Second)}
	require.NoError(t, WriteDomainResult(f, r))
	fi, err := os.Stat(filepath.Join(root, DomainResultPath))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o640), fi.Mode().Perm())

	got, ok, err := ReadDomainResult(f)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, 1000, len([]rune(got.Cause)), "cut")
	assert.Equal(t, DomainFailed, got.State)
	assert.Equal(t, "Point the A record.", got.Fix)
	assert.True(t, got.Started.Equal(start))

	// Unknown state: says nothing.
	require.NoError(t, os.WriteFile(filepath.Join(root, DomainResultPath), []byte(`{"state":"x"}`), 0o640))
	_, ok, err = ReadDomainResult(f)
	require.NoError(t, err)
	assert.False(t, ok)

	require.NoError(t, os.WriteFile(filepath.Join(root, DomainResultPath), []byte("not json"), 0o640))
	_, _, err = ReadDomainResult(f)
	assert.ErrorContains(t, err, "unreadable")
}

func TestDomainResult_Interrupted(t *testing.T) {
	now := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	run := func(age time.Duration, st DomainState) DomainResult {
		return DomainResult{State: st, Started: now.Add(-age)}
	}
	assert.True(t, run(time.Minute, DomainRunning).Interrupted(now, false), "service inactive")
	assert.False(t, run(time.Minute, DomainRunning).Interrupted(now, true))
	assert.True(t, run(DomainRunningFor+time.Second, DomainRunning).Interrupted(now, true))
	assert.False(t, run(time.Hour, DomainDone).Interrupted(now, false))
	assert.False(t, run(time.Hour, DomainFailed).Interrupted(now, false))
}

// A domain is LDH labels joined by dots (lowercase once normalized): it ends
// up in commands to copy, so nothing else gets through.
func TestValidDomain_LDHOnly(t *testing.T) {
	long63 := strings.Repeat("a", 63)
	for _, d := range []string{
		"vps-prod.exemple.fr", "db.example.com", "a.io", "xn--bcher-kva.example", "db.xn--p1ai",
		"1st.example.com", "a-b-c.d-e.fr", long63 + ".example.com",
		strings.Repeat(strings.Repeat("a", 62)+".", 4) + "f", // 253 characters
	} {
		assert.True(t, ValidDomain(d), d)
	}
	for _, d := range []string{
		"", "localhost", "203.0.113.10", "2001:db8::10", "1.2.3.4.5",
		"db;rm.example.com", "db$x.example.com", "db'x.example.com", `db"x.example.com`, "db`x`.example.com",
		"db x.example.com", "db/x.example.com", "db_x.example.com", "*.example.com", "db@x.fr", "db:6432.fr",
		"DB.example.com", "-db.example.com", "db-.example.com", "db..example.com", ".example.com", "example.com.",
		"exemple.fr\n", "é.example.com",
		strings.Repeat("a", 64) + ".example.com",
		strings.Repeat(strings.Repeat("a", 62)+".", 4) + "fr", // 254 characters
	} {
		assert.False(t, ValidDomain(d), "%q", d)
	}
}
