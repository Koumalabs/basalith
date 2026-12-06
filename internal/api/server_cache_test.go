package api

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/store"
)

func TestServer_CacheNullWhenModuleOff(t *testing.T) {
	e := newPEnv(t)
	w := e.call("GET", "/api/v1/server", "")
	require.Equal(t, 200, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), `"cache":null`)
}

func TestServer_CacheFromLatestSample(t *testing.T) {
	e := newPEnv(t)
	now := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	reads := 0
	sample := store.CacheSample{At: now.Add(-50 * time.Second), Used: 10 << 20, Max: 64 << 20, Evicted: 7, AuthFailures: 95, Clients: 4}
	var readErr error
	e.srv.d.Cache = &CacheSource{Port: 6380, Now: func() time.Time { return now },
		Latest: func(context.Context) (store.CacheSample, bool, error) { reads++; return sample, true, readErr }}

	w := e.call("GET", "/api/v1/server", "")
	require.Equal(t, 200, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), `"cache":{"enabled":true,"port":6380,"usedBytes":10485760,"maxBytes":67108864,"evictedKeys":7,"clients":4}`)
	assert.Equal(t, 1, reads, "one read of the stored sample, no dial to Valkey")

	// A sample older than three passes: Valkey is not answering, no numbers.
	sample.At = now.Add(-4 * time.Minute)
	w = e.call("GET", "/api/v1/server", "")
	assert.Contains(t, w.Body.String(), `"cache":{"enabled":true,"port":6380,"usedBytes":null,"maxBytes":null,"evictedKeys":null,"clients":null}`)

	// Unreadable store: the page still answers.
	readErr = errors.New("store down")
	w = e.call("GET", "/api/v1/server", "")
	require.Equal(t, 200, w.Code)
	assert.Contains(t, w.Body.String(), `"cache":{"enabled":true,"port":6380,"usedBytes":null`)
}
