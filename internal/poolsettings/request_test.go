package poolsettings

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	testID  = "0123456789abcdef0123456789abcdef"
	testSum = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
)

func reqJSON(t *testing.T, at time.Time, mut func(map[string]any)) []byte {
	t.Helper()
	m := map[string]any{
		"id": testID, "at": at.Format(time.RFC3339),
		"values":  Defaults(),
		"digests": Digests{Ini: testSum, Postgres: testSum},
	}
	if mut != nil {
		mut(m)
	}
	b, err := json.Marshal(m)
	require.NoError(t, err)
	return b
}

func TestParseRequest(t *testing.T) {
	now := time.Date(2026, 11, 17, 10, 0, 0, 0, time.UTC)
	tests := []struct {
		name string
		raw  []byte
		err  string // empty: valid
	}{
		{"valid", reqJSON(t, now.Add(-time.Second), nil), ""},
		{"with restart", reqJSON(t, now, func(m map[string]any) { m["restart"] = true }), ""},
		{"unknown field", reqJSON(t, now, func(m map[string]any) { m["secret"] = "x" }), "request unreadable"},
		{"too big", append(reqJSON(t, now, nil), []byte(strings.Repeat(" ", 4096))...), "too big"},
		{"text after the object", append(reqJSON(t, now, nil), []byte(" {}")...), "request unreadable"},
		{"non-hexadecimal ID", reqJSON(t, now, func(m map[string]any) { m["id"] = strings.Repeat("z", 32) }), "request ID"},
		{"uppercase ID", reqJSON(t, now, func(m map[string]any) { m["id"] = strings.ToUpper(testID) }), "request ID"},
		{"date missing", reqJSON(t, now, func(m map[string]any) { delete(m, "at") }), "date missing"},
		{"2 min 1 s", reqJSON(t, now.Add(-2*time.Minute-time.Second), nil), "too old"},
		{"exactly 2 min", reqJSON(t, now.Add(-2*time.Minute), nil), ""},
		{"+10 s", reqJSON(t, now.Add(10*time.Second), nil), "future"},
		{"+5 s", reqJSON(t, now.Add(5*time.Second), nil), ""},
		{"short digest", reqJSON(t, now, func(m map[string]any) {
			m["digests"] = Digests{Ini: "abc", Postgres: testSum}
		}), "digest"},
		{"empty postgres digest", reqJSON(t, now, func(m map[string]any) {
			m["digests"] = Digests{Ini: testSum}
		}), "digest"},
		{"empty mode", reqJSON(t, now, func(m map[string]any) {
			v := Defaults()
			v.Mode = ""
			m["values"] = v
		}), "mode"},
		{"not JSON", []byte("secret-hunter2"), "request unreadable"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r, err := ParseRequest(tc.raw, now)
			if tc.err == "" {
				require.NoError(t, err)
				assert.Equal(t, testID, r.ID)
				assert.Equal(t, Defaults(), r.Want)
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.err)
			assert.NotContains(t, err.Error(), "hunter2")
			assert.NotContains(t, err.Error(), "secret")
			assert.NotContains(t, err.Error(), testSum)
			assert.NotContains(t, err.Error(), strings.Repeat("z", 32))
		})
	}
}

func TestParseRequest_RestartKept(t *testing.T) {
	now := time.Now()
	r, err := ParseRequest(reqJSON(t, now, func(m map[string]any) { m["restart"] = true }), now)
	require.NoError(t, err)
	assert.True(t, r.Restart)
	assert.Equal(t, Digests{Ini: testSum, Postgres: testSum}, r.Digests)
}
