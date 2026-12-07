package install

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/basalith/basalith/internal/acme"
	"github.com/basalith/basalith/internal/certfile"
	"github.com/basalith/basalith/internal/firewall"
	"github.com/basalith/basalith/internal/modules"
	"github.com/basalith/basalith/internal/poolersetup"
	"github.com/basalith/basalith/internal/system"
)

// CertSourcePath says where the copy served by PgBouncer comes from: SourceACME
// (Let's Encrypt, written right after acme.Install), SourcePending (provided
// certificate, written right before the copy) then SourceProvided (once PgBouncer
// has reloaded). File 0644 root. Absent (an installation from before the modules), it
// counts as SourceACME; only SourceACME keeps the copy at step 3.
const CertSourcePath = poolersetup.TLSDir + "/source"

// Values of CertSourcePath.
const (
	SourceACME     = "acme"
	SourceProvided = "provided"
	// SourcePending: provided certificate copied, not yet reloaded by
	// PgBouncer (or copy interrupted). The next reload redoes it.
	SourcePending = "provided-reload"
	// SourceACMEPending: Let's Encrypt certificate installed, not yet
	// reloaded by PgBouncer, which was already running. It counts as SourceACME
	// (the copy is kept); the next run of step 3 reloads.
	SourceACMEPending = "acme-reload"
	// SourceSelfSigned: certificate made by Basalith for the IP address (no
	// domain). Never renewed by Let's Encrypt.
	SourceSelfSigned = "selfsigned"
	// SourceSelfSignedPending: self-signed certificate installed, not yet
	// reloaded by PgBouncer, which was already running.
	SourceSelfSignedPending = "selfsigned-reload"
)

// The line to add to the renewal of the provided certificate, or the
// certbot script that does the same.
const (
	DeployHookLine   = "certbot renew --deploy-hook \"basalith cert reload\""
	DeployHookScript = "/etc/letsencrypt/renewal-hooks/deploy/basalith"
)

// ProvidedCertLines are the closing lines of the installation when the
// certificate module is disabled: how to make PgBouncer reload the renewed certificate.
func ProvidedCertLines() []string {
	return []string{
		"Provided certificate: after each renewal, run sudo basalith cert reload.",
		"With certbot: " + DeployHookLine,
		"or a script " + DeployHookScript + " that runs " + firewall.BinaryPath + " cert reload.",
	}
}

// writeSource writes the origin marker of the served copy.
func writeSource(f system.Files, source string) error {
	return f.Write(CertSourcePath, []byte(source+"\n"), 0o644, "root", "root")
}

// servedSource reads the origin marker; absent or unreadable: SourceACME.
func servedSource(f system.Files) string {
	b, err := f.Read(CertSourcePath)
	if err != nil {
		return SourceACME
	}
	if s := strings.TrimSpace(string(b)); s != "" {
		return s
	}
	return SourceACME
}

// copyProvided copies the provided certificate where PgBouncer reads it, unless
// the copy has the same bytes and was already reloaded (marker
// SourceProvided), and returns true when it did. The SourcePending marker
// is written before the copy: an interrupted copy is never taken for a
// Let's Encrypt certificate, and the next run redoes it. The caller
// writes SourceProvided once PgBouncer has reloaded (or stopped).
func copyProvided(f system.Files, info certfile.Info) (bool, error) {
	cur, cerr := f.Read(poolersetup.CertFile)
	key, kerr := f.Read(poolersetup.KeyFile)
	if cerr == nil && kerr == nil && bytes.Equal(cur, info.CertPEM) && bytes.Equal(key, info.KeyPEM) &&
		servedSource(f) == SourceProvided {
		return false, nil
	}
	if err := writeSource(f, SourcePending); err != nil {
		return false, err
	}
	if err := acme.Install(f, poolersetup.TLSDir, info.CertPEM, info.KeyPEM); err != nil {
		return false, err
	}
	return true, nil
}

// ReloadResult says what ReloadCert did.
type ReloadResult struct {
	// Changed: the copy was replaced, and PgBouncer reloaded.
	Changed bool
	// Valkey: Valkey reloaded it too (cache module on, Valkey running).
	Valkey   bool
	NotAfter time.Time // end of validity of the provided certificate
}

// ReloadCert is "basalith cert reload": without the certificate module, it
// checks the provided certificate (certfile.Check), copies it where PgBouncer
// reads it, then makes it reload (RELOAD, without cutting connections), and
// Valkey too when the cache module is on and Valkey runs. A failing check keeps the old copy, returns a *StepError and writes it,
// timestamped, to d.Log. An identical copy reloads nothing.
func ReloadCert(ctx context.Context, d RenewDeps) (ReloadResult, error) {
	now := time.Now
	if d.Now != nil {
		now = d.Now
	}
	reload := d.Reload
	if reload == nil {
		reload = poolersetup.Reload
	}
	if d.Config.Modules.On(modules.Certificate) {
		return ReloadResult{}, &StepError{
			Cause: "The certificate module is active: Basalith manages the certificate itself.",
			Fix:   "To renew it: sudo basalith cert renew --force.",
		}
	}
	secrets := d.secrets()

	refused := func(cause string) {
		if d.Log != nil {
			fmt.Fprintf(d.Log, "%s cert reload: refused: %s\n", now().Format(time.RFC3339), cause)
		}
	}

	info, err := certfile.Check(d.Files, d.Config.TLSCertFile, d.Config.TLSKeyFile, d.Config.PublicHost, now())
	if err != nil {
		se := &StepError{Cause: err.Error()}
		var ce *certfile.Error
		if errors.As(err, &ce) {
			se.Fix = ce.Fix
		}
		refused(se.Cause)
		return ReloadResult{}, se
	}
	changed, err := copyProvided(d.Files, info)
	if err != nil {
		se := &StepError{Cause: system.Redact(copyFailure(err), secrets),
			Fix: "Check the disk space (df -h /etc), then run sudo basalith cert reload again."}
		refused(se.Cause)
		return ReloadResult{}, se
	}
	if !changed {
		return ReloadResult{NotAfter: info.NotAfter}, nil
	}
	if err := reload(ctx, d.adminDSN(ctx)); err != nil {
		if ctx.Err() != nil {
			return ReloadResult{}, ctx.Err()
		}
		return ReloadResult{}, &StepError{
			Cause: system.Redact("The provided certificate is copied, but PgBouncer did not reload it: "+shortErr(err)+".", secrets),
			Fix:   "Run sudo basalith cert reload again, or run sudo docker restart " + poolersetup.Container + ": it will read the new certificate.",
		}
	}
	// The marker stays SourcePending until Valkey reloaded too: the next
	// cert reload redoes both.
	valkey, err := d.reloadCache(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return ReloadResult{}, ctx.Err()
		}
		return ReloadResult{}, &StepError{
			Cause: system.Redact("The provided certificate is copied, but "+MsgCacheNotReloaded+": "+shortErr(err)+".", secrets),
			Fix:   "Run sudo basalith cert reload again: it reloads the certificate without cutting connections.",
		}
	}
	if err := writeSource(d.Files, SourceProvided); err != nil {
		return ReloadResult{}, &StepError{Cause: system.Redact("PgBouncer reloaded the provided certificate, but "+CertSourcePath+" could not be written: "+shortErr(err)+".", secrets),
			Fix: "Check the disk space (df -h /etc), then run sudo basalith cert reload again."}
	}
	return ReloadResult{Changed: true, Valkey: valkey, NotAfter: info.NotAfter}, nil
}

// copyFailure is the cause of a failed copy of the provided certificate, with
// the error (a path or a system error, never the content of the key).
func copyFailure(err error) string {
	return "The provided certificate could not be copied to " + poolersetup.TLSDir + ": " + shortErr(err) + "."
}
