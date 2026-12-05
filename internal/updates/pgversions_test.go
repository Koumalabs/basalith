package updates_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/updates"
)

func TestParsePGVersions(t *testing.T) {
	raw, err := os.ReadFile("testdata/versions.json")
	require.NoError(t, err)

	latest, eol, err := updates.ParsePGVersions(raw, 18)
	require.NoError(t, err)
	assert.Equal(t, "18.7", latest)
	assert.Equal(t, time.Date(2030, 11, 14, 0, 0, 0, 0, time.UTC), eol)

	latest, eol, err = updates.ParsePGVersions(raw, 17)
	require.NoError(t, err)
	assert.Equal(t, "17.12", latest)
	assert.Equal(t, time.Date(2029, 11, 8, 0, 0, 0, 0, time.UTC), eol)

	errs := map[string]struct {
		raw   string
		major int
	}{
		"major missing":     {string(raw), 99},
		"truncated json":    {string(raw[:len(raw)/2]), 18},
		"non-numeric minor": {`[{"major":"18","latestMinor":"7a","eolDate":"2030-11-14"}]`, 18},
		"empty minor":       {`[{"major":"18","latestMinor":"","eolDate":"2030-11-14"}]`, 18},
		"unreadable date":   {`[{"major":"18","latestMinor":"7","eolDate":"14/11/2030"}]`, 18},
		"duplicate major": {`[{"major":"18","latestMinor":"7","eolDate":"2030-11-14"},` +
			`{"major":"18","latestMinor":"8","eolDate":"2030-11-14"}]`, 18},
		"not a list":    {`{"major":"18"}`, 18},
		"content after": {`[{"major":"18","latestMinor":"7","eolDate":"2030-11-14"}] []`, 18},
		"invalid major": {`[{"major":"18","latestMinor":"7","eolDate":"2030-11-14"}]`, 0},
	}
	for name, c := range errs {
		t.Run(name, func(t *testing.T) {
			_, _, err := updates.ParsePGVersions([]byte(c.raw), c.major)
			require.Error(t, err)
			assert.NotContains(t, err.Error(), "7a", "the message does not copy the content received")
		})
	}
}

func TestFetchPGVersions(t *testing.T) {
	var ua, cookie, query string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ua, cookie, query = r.UserAgent(), r.Header.Get("Cookie"), r.URL.RawQuery
		_, _ = w.Write([]byte(`[]`))
	}))
	defer srv.Close()

	got, err := updates.FetchPGVersionsFrom(context.Background(), srv.Client(), srv.URL)
	require.NoError(t, err)
	assert.Equal(t, "[]", string(got))
	assert.Equal(t, "basalith", ua)
	assert.Empty(t, cookie)
	assert.Empty(t, query)
}

func TestFetchPGVersions_Errors(t *testing.T) {
	big := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(strings.Repeat("x", 1<<20+1)))
	}))
	defer big.Close()
	_, err := updates.FetchPGVersionsFrom(context.Background(), big.Client(), big.URL)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "too big")

	notFound := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "remote content", http.StatusNotFound)
	}))
	defer notFound.Close()
	_, err = updates.FetchPGVersionsFrom(context.Background(), notFound.Client(), notFound.URL)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "404")
	assert.NotContains(t, err.Error(), "remote content")
}

func TestPGVersionsURL(t *testing.T) {
	assert.Equal(t, "https://www.postgresql.org/versions.json", updates.PGVersionsURL)
}

func TestFetchPGVersions_RefusesRedirectToOtherHost(t *testing.T) {
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`[]`))
	}))
	defer other.Close()
	var hits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		if r.URL.Path == "/here" {
			_, _ = w.Write([]byte(`[]`))
			return
		}
		if r.URL.Path == "/same-host" {
			http.Redirect(w, r, "/here", http.StatusFound)
			return
		}
		http.Redirect(w, r, other.URL+"/elsewhere", http.StatusFound)
	}))
	defer srv.Close()

	_, err := updates.FetchPGVersionsFrom(context.Background(), nil, srv.URL+"/")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "redirect")

	got, err := updates.FetchPGVersionsFrom(context.Background(), nil, srv.URL+"/same-host")
	require.NoError(t, err, "a redirect on the same host is followed")
	assert.Equal(t, "[]", string(got))
}
