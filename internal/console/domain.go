package console

import (
	"context"
	"log/slog"
	"net"
	"time"

	"github.com/basalith/basalith/internal/api"
	"github.com/basalith/basalith/internal/config"
	"github.com/basalith/basalith/internal/hostcheck"
	"github.com/basalith/basalith/internal/install"
	"github.com/basalith/basalith/internal/modules"
	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/units"
)

// newDomainSource: the Domain page, from the configuration read at startup
// (AddDomain restarts the console once the domain is set). The DNS check
// runs here, unprivileged; the interfaces are read through netlink
// (AF_NETLINK in the console unit).
func newDomainSource(cfg config.Config, r system.Runner, log *slog.Logger) *api.DomainSource {
	return &api.DomainSource{
		Files:         system.Files{},
		Now:           time.Now,
		Host:          cfg.PublicHost,
		CertModuleOn:  cfg.Modules.On(modules.Certificate),
		CertMode:      cfg.CertMode(),
		ServiceActive: requestActive(r, units.DomainRequestService),
		Check: func(ctx context.Context, domain, ip string) hostcheck.Result {
			return install.CheckDomainDNS(ctx, hostcheck.Host{}, domain, ip)
		},
		Interfaces: net.InterfaceAddrs,
		Log:        log,
	}
}
