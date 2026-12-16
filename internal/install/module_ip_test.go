package install

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/certself"
	"github.com/basalith/basalith/internal/modules"
)

// provideIP writes a provided certificate that covers the IP address.
func provideIP(t *testing.T, root string) {
	t.Helper()
	c, k, err := certself.Generate(net.ParseIP(testPublicIP), time.Now())
	require.NoError(t, err)
	for p, data := range map[string][]byte{providedCert: c, providedKey: k} {
		full := filepath.Join(root, p)
		require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o755))
		require.NoError(t, os.WriteFile(full, data, 0o600))
	}
}

// In IP mode the certificate module never listens on 80 and never calls
// Let's Encrypt: a program on 80 is none of its business, and no text speaks
// of port 80 or of Let's Encrypt.
func TestModuleCertificate_IPMode_LeavesPort80Alone(t *testing.T) {
	fx := newFixture(t)
	fx.ipServer()
	provideIP(t, fx.root)

	off, err := fx.inst.PlanModule(context.Background(), modules.Certificate, false,
		ModuleOptions{CertFile: providedCert, KeyFile: providedKey})
	require.NoError(t, err)
	for _, a := range off.Actions {
		assert.NotContains(t, a, "Port 80", a)
	}
	_, err = fx.inst.ApplyModule(context.Background(), off)
	require.NoError(t, err)
	require.Equal(t, "off", fx.conf()["BASALITH_MODULE_CERTIFICATE"])

	// A program of the user listens on 80.
	fx.fake.On("ss -ltnpH", out(`LISTEN 0 511 0.0.0.0:80 0.0.0.0:* users:(("nginx",pid=1234,fd=6))`+"\n"), nil)
	reachable, obtained := fx.reachable, fx.obtained
	on, err := fx.inst.PlanModule(context.Background(), modules.Certificate, true, ModuleOptions{})
	require.NoError(t, err, "nginx on 80 does not matter in IP mode")
	text := strings.Join(on.Actions, "\n")
	assert.NotContains(t, text, "Port 80")
	assert.NotContains(t, text, "Let's Encrypt")
	assert.Contains(t, text, "self-signed")

	_, err = fx.inst.ApplyModule(context.Background(), on)
	require.NoError(t, err)
	assert.Equal(t, reachable, fx.reachable, "no Let's Encrypt test of port 80")
	assert.Equal(t, obtained, fx.obtained, "no Let's Encrypt certificate")
	assert.Equal(t, "on", fx.conf()["BASALITH_MODULE_CERTIFICATE"])
	assert.Equal(t, "selfsigned\n", fx.read(CertSourcePath))
}

// With a domain, disabling the module says 80 is closed again only when the
// user did not keep it open himself.
func TestPlanModule_DisableCertificate_Port80KeptByUser(t *testing.T) {
	fx := newFixture(t)
	fx.installed()
	provide(t, fx.root, testDomain, 80)
	p, err := fx.inst.PlanModule(context.Background(), modules.Certificate, false,
		ModuleOptions{CertFile: providedCert, KeyFile: providedKey})
	require.NoError(t, err)
	assert.Contains(t, p.Actions, "Port 80 is closed again.")

	m := fx.conf()
	m["BASALITH_FIREWALL_EXTRA_PORTS"] = "80"
	fx.writeConf(m)
	st := fx.state()
	st.SettingsDigest = fx.confSettings().Digest()
	require.NoError(t, st.Save())
	p, err = fx.inst.PlanModule(context.Background(), modules.Certificate, false,
		ModuleOptions{CertFile: providedCert, KeyFile: providedKey})
	require.NoError(t, err)
	assert.NotContains(t, p.Actions, "Port 80 is closed again.")
}
