package install

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"time"

	"github.com/basalith/basalith/internal/acme"
	"github.com/basalith/basalith/internal/cachesetup"
	"github.com/basalith/basalith/internal/config"
	"github.com/basalith/basalith/internal/modules"
	"github.com/basalith/basalith/internal/poolersetup"
	"github.com/basalith/basalith/internal/system"
)

// RenewDeps groups what RenewCert uses. Files and Config are
// required; the rest has a production value when it is nil.
type RenewDeps struct {
	Files  system.Files
	Config config.Config
	// Runner reads the port PgBouncer listens on (docker inspect, ss); nil:
	// the real commands.
	Runner system.Runner
	Now    func() time.Time
	// Obtain is acme.Obtain, Reload is poolersetup.Reload.
	Obtain func(ctx context.Context, o acme.Options, domain string) (certPEM, keyPEM []byte, notAfter time.Time, err error)
	Reload func(ctx context.Context, adminDSN string) error
	// ReloadCache is cachesetup.Reload: Valkey (cache module) reads the
	// certificate again.
	ReloadCache func(ctx context.Context, socket, adminPassword, certFile, keyFile string) error
	// Directory and CACertPEM set the ACME authority (tests); empty: Let's Encrypt.
	Directory string
	CACertPEM []byte
	// Log receives the raw, masked text of an ACME failure (install.log); nil: nothing.
	Log io.Writer
}

// RenewResult says what RenewCert did.
type RenewResult struct {
	Renewed bool
	// Reloaded: without a renewal, PgBouncer (and Valkey) reloaded a
	// certificate renewed earlier whose reload had failed (SourceACMEPending).
	Reloaded bool
	// Valkey: Valkey reloaded the certificate too (cache module on, Valkey
	// running).
	Valkey   bool
	NotAfter time.Time // end of validity of the certificate now in place
	// SelfSigned: the certificate is the one Basalith made for the IP
	// address; there is nothing to renew.
	SelfSigned bool
}

// RenewCert renews the certificate if less than 30 days remain (or
// always with force), in this order: NeedsRenewal, Obtain, Install, the
// SourceACMEPending marker, RELOAD of PgBouncer, then the
// SourceACME marker. A marker left at SourceACMEPending (failed RELOAD) makes
// the RELOAD run again, even without a renewal. Without the
// certificate module, it refuses: the provided certificate is reloaded by ReloadCert.
// It asks no question: the systemd timer runs it alone. Errors are *StepError (cause and action), with no key or
// password.
func RenewCert(ctx context.Context, d RenewDeps, force bool) (RenewResult, error) {
	now := time.Now
	if d.Now != nil {
		now = d.Now
	}
	obtain, reload := d.Obtain, d.Reload
	if obtain == nil {
		obtain = acme.Obtain
	}
	if reload == nil {
		reload = poolersetup.Reload
	}
	if !d.Config.Modules.On(modules.Certificate) {
		return RenewResult{}, &StepError{
			Cause: "The certificate module is disabled: your certificate is managed outside Basalith.",
			Fix:   "After it is renewed, run sudo basalith cert reload.",
		}
	}
	secrets := d.secrets()
	src := servedSource(d.Files)
	selfSignedSrc := src == SourceSelfSigned || src == SourceSelfSignedPending
	// Never Let's Encrypt in IP mode, decided by the configuration (not by the
	// marker): the certificate is valid for 10 years and the timer stays
	// installed for the day a domain is added. The marker only says whether a
	// reload is pending.
	if IPMode(d.Config.Settings) {
		res := RenewResult{SelfSigned: true}
		data, err := d.Files.Read(poolersetup.CertFile)
		if err == nil {
			if _, notAfter, err := acme.NeedsRenewal(data, now()); err == nil {
				res.NotAfter = notAfter
			}
		}
		if src == SourceSelfSignedPending {
			valkey, err := reloadRenewed(ctx, d, reload, secrets, SourceSelfSigned)
			if err != nil {
				return RenewResult{}, err
			}
			res.Reloaded, res.Valkey = true, valkey
		}
		return res, nil
	}

	data, readErr := d.Files.Read(poolersetup.CertFile)
	if readErr != nil && !errors.Is(readErr, fs.ErrNotExist) {
		return RenewResult{}, &StepError{Cause: "The current certificate could not be read: " + shortErr(readErr) + ".",
			Fix: "Check " + poolersetup.CertFile + " (sudo ls -l " + poolersetup.TLSDir + "), then run sudo basalith cert renew again."}
	}
	// A missing or unreadable certificate is replaced without --force.
	renew, notAfter, err := acme.NeedsRenewal(data, now())
	if readErr != nil || err != nil {
		renew = true
	}
	// A self-signed certificate left from IP mode is replaced once the
	// configuration has a domain.
	if selfSignedSrc {
		renew = true
	}
	if !renew && !force {
		if servedSource(d.Files) != SourceACMEPending {
			return RenewResult{NotAfter: notAfter}, nil
		}
		// Renewed earlier, but not yet served: only the RELOAD is redone.
		valkey, err := reloadRenewed(ctx, d, reload, secrets, SourceACME)
		if err != nil {
			return RenewResult{}, err
		}
		return RenewResult{Reloaded: true, Valkey: valkey, NotAfter: notAfter}, nil
	}

	// The domain and the account email come from basalith.conf, the source of truth.
	domain := d.Config.PublicHost
	o := acme.Options{Directory: d.Directory, CACertPEM: d.CACertPEM, Email: d.Config.ACMEEmail, AccountDir: ACMEDir, Files: d.Files}
	certPEM, keyPEM, newAfter, err := obtain(ctx, o, domain)
	if err != nil {
		if ctx.Err() != nil {
			return RenewResult{}, ctx.Err()
		}
		// Explain never renders the raw text: it goes to the log, masked.
		if d.Log != nil {
			fmt.Fprintf(d.Log, "%s cert renew: ACME error: %s\n", now().Format(time.RFC3339), system.Redact(err.Error(), secrets))
		}
		cause, fix := acme.Explain(err)
		return RenewResult{}, &StepError{Cause: "The certificate was not renewed: " + cause + ".", Fix: fix}
	}
	if err := acme.Install(d.Files, poolersetup.TLSDir, certPEM, keyPEM); err != nil {
		return RenewResult{}, &StepError{Cause: "The new certificate could not be written to " + poolersetup.TLSDir + ".",
			Fix: "Check the disk space (df -h /etc), then run sudo basalith cert renew again."}
	}
	if err := writeSource(d.Files, SourceACMEPending); err != nil {
		return RenewResult{}, markError()
	}
	valkey, err := reloadRenewed(ctx, d, reload, secrets, SourceACME)
	if err != nil {
		return RenewResult{}, err
	}
	return RenewResult{Renewed: true, Valkey: valkey, NotAfter: newAfter}, nil
}

func markError() *StepError {
	return &StepError{Cause: "The new certificate could not be marked in " + CertSourcePath + ".",
		Fix: "Check the disk space (df -h /etc), then run sudo basalith cert renew again."}
}

// ReloadRenewedFix: after a failed RELOAD on a Let's Encrypt certificate already
// renewed, `cert renew` only redoes the RELOAD (marker
// SourceACMEPending), with no new request and no downtime. `cert reload` refuses
// when the certificate module is active, and a restart would cut the
// connections.
const ReloadRenewedFix = "Run sudo basalith cert renew: it redoes the reload without cutting connections."

// reloadRenewed makes PgBouncer, then Valkey (cache module, if it runs),
// reload the installed certificate, then writes done; if one fails, the
// marker stays pending (SourceACMEPending, SourceSelfSignedPending) and the
// next run redoes both. valkey: Valkey reloaded too.
func reloadRenewed(ctx context.Context, d RenewDeps, reload func(context.Context, string) error, secrets []string, done string) (valkey bool, err error) {
	if err := reload(ctx, d.adminDSN(ctx)); err != nil {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		return false, &StepError{
			Cause: system.Redact("The certificate is renewed, but PgBouncer did not reload it: "+shortErr(err)+".", secrets),
			Fix:   ReloadRenewedFix,
		}
	}
	valkey, err = d.reloadCache(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		return false, &StepError{
			Cause: system.Redact("The certificate is renewed, but "+MsgCacheNotReloaded+": "+shortErr(err)+".", secrets),
			Fix:   ReloadRenewedFix,
		}
	}
	if err := writeSource(d.Files, done); err != nil {
		return false, markError()
	}
	return valkey, nil
}

// secrets are the passwords masked in the errors.
func (d RenewDeps) secrets() []string {
	c := d.Config
	return []string{c.PostgresPassword, c.AuthPassword, c.PoolerAdminPassword, c.ExplorerPassword, c.ValkeyAdminPassword}
}

// reloadCache makes Valkey read the served certificate again, if the cache
// module is on and Valkey runs; stopped, it reads the files when it starts.
// Without the module, nothing is asked of Docker. reloaded: Valkey reloaded
// it.
func (d RenewDeps) reloadCache(ctx context.Context) (reloaded bool, err error) {
	if !d.Config.Modules.On(modules.Cache) {
		return false, nil
	}
	running, err := containerRunning(ctx, d.runner(), cachesetup.Container)
	if err != nil || !running {
		return false, err
	}
	reload := d.ReloadCache
	if reload == nil {
		reload = cachesetup.Reload
	}
	if err := reload(ctx, d.Config.ValkeySocket, d.Config.ValkeyAdminPassword, cachesetup.CertFile, cachesetup.KeyFile); err != nil {
		return false, err
	}
	return true, nil
}

func (d RenewDeps) runner() system.Runner {
	if d.Runner == nil {
		return system.NewExecRunner(nil)
	}
	return d.Runner
}

// adminDSN is BASALITH_POOLER_ADMIN_DSN with the port PgBouncer
// really listens on: this DSN is rewritten at step 1, before step 5
// restarts PgBouncer on a new port.
func (d RenewDeps) adminDSN(ctx context.Context) string {
	return poolersetup.RunningAdminDSN(ctx, d.runner(), d.Config.PoolerAdminDSN)
}
