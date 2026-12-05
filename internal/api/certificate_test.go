package api

import (
	"context"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/certself"
)

func newCertEnv(t *testing.T, mode string) (*pEnv, []byte) {
	t.Helper()
	certPEM, _, err := certself.Generate(net.ParseIP("203.0.113.7"), time.Now())
	require.NoError(t, err)
	e := newPEnv(t)
	e.srv.d.CertPEM = func(context.Context) []byte { return certPEM }
	e.srv.d.CertMode = mode
	e.h = e.srv.handler()
	return e, certPEM
}

func TestCertificate_SelfSignedServesTheFile(t *testing.T) {
	e, certPEM := newCertEnv(t, "selfsigned")
	w := e.call("GET", "/api/v1/server/certificate.pem", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, "application/x-pem-file", w.Header().Get("Content-Type"))
	assert.Equal(t, `attachment; filename="basalith-server.pem"`, w.Header().Get("Content-Disposition"))
	assert.Equal(t, certPEM, w.Body.Bytes())
}

func TestCertificate_OtherModesAre404(t *testing.T) {
	for _, mode := range []string{"letsencrypt", "provided", "none", ""} {
		e, _ := newCertEnv(t, mode)
		w := e.call("GET", "/api/v1/server/certificate.pem", "")
		assert.Equal(t, http.StatusNotFound, w.Code, mode)
	}
}

func TestCertificate_NeedsASession(t *testing.T) {
	e, _ := newCertEnv(t, "selfsigned")
	w := e.do(newReq("GET", "/api/v1/server/certificate.pem", ""))
	assert.Equal(t, http.StatusUnauthorized, w.Code)
}

func TestCertificate_NoLeafIs404(t *testing.T) {
	e, _ := newCertEnv(t, "selfsigned")
	e.srv.d.CertPEM = func(context.Context) []byte { return nil }
	e.h = e.srv.handler()
	assert.Equal(t, http.StatusNotFound, e.call("GET", "/api/v1/server/certificate.pem", "").Code)
}
