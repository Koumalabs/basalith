package install

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/acme"
)

// Explain never renders the raw text of the ACME error: it goes to the log,
// masked, so a diagnosis stays possible (I3 of the final review).
const rawACME = "get directory at 'https://acme.test/dir': dial tcp: lookup acme.test: no such host"

func TestChecks_Port80LogsRawError(t *testing.T) {
	fx := newFixture(t)
	fx.inst.hooks.reachable = func(context.Context, acme.Options, string) error {
		return errors.New(rawACME + " " + testPassword)
	}
	res := fx.inst.Checks(context.Background(), fx.inputs())
	require.Equal(t, "port80", res[4].ID)
	log := fx.log.String()
	assert.Contains(t, log, rawACME)
	assert.NotContains(t, log, testPassword)
}

func TestInstall_CertFailureLogsRawError(t *testing.T) {
	fx := newFixture(t)
	fx.inst.hooks.obtain = func(context.Context, acme.Options, string) ([]byte, []byte, time.Time, error) {
		return nil, nil, time.Time{}, errors.New(rawACME + " " + testPassword)
	}
	_, err := fx.inst.Run(context.Background(), fx.inputs())
	var se *StepError
	require.ErrorAs(t, err, &se)
	log := fx.log.String()
	assert.Contains(t, log, rawACME)
	assert.NotContains(t, log, testPassword)
}

func TestCertRenew_ObtainFailureLogsRawError(t *testing.T) {
	fx := newRenewFix(t, 5)
	var buf bytes.Buffer
	fx.d.Log = &buf
	fx.d.Obtain = func(context.Context, acme.Options, string) ([]byte, []byte, time.Time, error) {
		return nil, nil, time.Time{}, errors.New(rawACME + " admin-secret-xyz")
	}
	_, err := RenewCert(context.Background(), fx.d, false)
	require.Error(t, err)
	assert.Contains(t, buf.String(), rawACME)
	assert.NotContains(t, buf.String(), "admin-secret-xyz")
}
