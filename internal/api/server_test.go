package api

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestServer_Certificate(t *testing.T) {
	e := newPEnv(t)
	// Without CertStatus: unknown.
	w := e.call("GET", "/api/v1/server", "")
	require.Equal(t, 200, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), `"certificate":{"mode":"","notAfter":null}`)

	end := time.Date(2027, 1, 20, 12, 0, 0, 0, time.UTC)
	e.srv.d.CertStatus = func(context.Context) CertInfo { return CertInfo{Mode: "letsencrypt", NotAfter: &end} }
	w = e.call("GET", "/api/v1/server", "")
	require.Equal(t, 200, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), `"certificate":{"mode":"letsencrypt","notAfter":"2027-01-20T12:00:00Z"}`)

	e.srv.d.CertStatus = func(context.Context) CertInfo { return CertInfo{Mode: "provided"} }
	w = e.call("GET", "/api/v1/server", "")
	assert.Contains(t, w.Body.String(), `"certificate":{"mode":"provided","notAfter":null}`)
}

func TestServer_BackupTime(t *testing.T) {
	e := newPEnv(t)
	e.srv.d.BackupTime = "03:00"
	w := e.call("GET", "/api/v1/server", "")
	require.Equal(t, 200, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), `"backupTime":"03:00"`)
}

func TestServer_UTCOffset(t *testing.T) {
	e := newPEnv(t)
	prev := utcOffsetMinutes
	t.Cleanup(func() { utcOffsetMinutes = prev })
	utcOffsetMinutes = func() int { return 60 }
	w := e.call("GET", "/api/v1/server", "")
	require.Equal(t, 200, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), `"utcOffsetMinutes":60`)
}
