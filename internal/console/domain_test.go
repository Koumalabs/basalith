package console

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/config"
	"github.com/basalith/basalith/internal/modules"
	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/system/systemtest"
)

const showDomainRequest = "systemctl show -p ActiveState --value basalith-domain-request.service"

// The same probe as the pool, on the domain request service.
func TestDomain_ServiceActive(t *testing.T) {
	for out, want := range map[string]bool{"active\n": true, "activating\n": true, "inactive\n": false, "failed\n": false} {
		r := systemtest.New(t).On(showDomainRequest, system.Result{Stdout: []byte(out)}, nil)
		assert.Equal(t, want, requestActive(r, "basalith-domain-request.service")(context.Background()), "%q", out)
		assert.Equal(t, []string{showDomainRequest}, r.Lines())
	}
}

// The source takes the address, the module and the mode of the
// configuration read at startup.
func TestDomain_Source(t *testing.T) {
	set := modules.Defaults()
	set[modules.Certificate] = true
	cfg := config.Config{PublicHost: "203.0.113.10", Modules: set}
	src := newDomainSource(cfg, systemtest.New(t), nil)
	require.NotNil(t, src)
	assert.Equal(t, "203.0.113.10", src.Host)
	assert.True(t, src.CertModuleOn)
	assert.Equal(t, "selfsigned", src.CertMode)
	assert.NotNil(t, src.Check)
	assert.NotNil(t, src.Interfaces)
	assert.NotNil(t, src.ServiceActive)
	assert.Empty(t, src.Files.Root)
}
