package cli

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/basalith/basalith/internal/install"
)

// CertService renews the certificate (install.RenewCert) or reloads the
// provided certificate (install.ReloadCert).
type CertService interface {
	Renew(ctx context.Context, force bool) (install.RenewResult, error)
	Reload(ctx context.Context) (install.ReloadResult, error)
}

// CertACME replaces Let's Encrypt (tests, Pebble), like the hidden options
// of "basalith install"; zero: Let's Encrypt.
type CertACME struct {
	Directory string
	CACertPEM []byte
}

func newCertCommand(deps Deps) *cobra.Command {
	cert := &cobra.Command{Use: "cert", Short: "TLS certificate"}
	var force bool
	var acmeDir, acmeCA string
	renew := &cobra.Command{
		Use:   "renew",
		Short: "Renew the certificate if it has less than 30 days left (run twice a day by systemd)",
		Long: "Renews the TLS certificate if it has less than 30 days left.\n\n" +
			"With --force, the renewal is done even if more than 30 days are left.\n" +
			"Always requests a new certificate: Let's Encrypt limits repeated requests.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if deps.IsRoot != nil && !deps.IsRoot() {
				return &ExitError{Code: 1, Msg: rootMsg("cert renew")}
			}
			if deps.Cert == nil {
				return &ExitError{Code: 1, Msg: "Error: certificate service is not available"}
			}
			// The common lock before reading the configuration: a module change
			// must not happen during a renewal. If it is held, the
			// timer skips its run (the next one will do the work).
			unlock, err := takeLock(cmd.Context(), deps, cmd.OutOrStdout(), 0, true)
			if err != nil {
				return skipped(err)
			}
			defer unlock()
			a := CertACME{Directory: acmeDir}
			if acmeCA != "" {
				ca, err := os.ReadFile(acmeCA)
				if err != nil {
					return &ExitError{Code: 1, Msg: "Error: could not read " + acmeCA + ": " + err.Error()}
				}
				a.CACertPEM = ca
			}
			svc, err := deps.Cert(a)
			if err != nil {
				return &ExitError{Code: 1, Msg: "Error: " + err.Error()}
			}
			out := cmd.OutOrStdout()
			res, err := svc.Renew(cmd.Context(), force)
			if err != nil {
				if cmd.Context().Err() != nil {
					return &ExitError{Code: 130, Msg: "Interrupted: the certificate was not changed."}
				}
				// Code 1: the systemd unit visibly fails.
				return certFailure(err)
			}
			if res.SelfSigned && !res.Reloaded {
				fmt.Fprintln(out, "Self-signed certificate: nothing to renew.")
				return nil
			}
			if res.Reloaded {
				fmt.Fprintf(out, "✓ %s reloaded the certificate that was already renewed, valid until %s.\n", reloadedBy(res.Valkey), install.FormatDate(res.NotAfter))
				return nil
			}
			if !res.Renewed {
				fmt.Fprintf(out, "Certificate valid until %s: nothing to do.\n", install.FormatDate(res.NotAfter))
				return nil
			}
			fmt.Fprintf(out, "✓ Certificate renewed, valid until %s.\n✓ %s reloaded it.\n", install.FormatDate(res.NotAfter), reloadedBy(res.Valkey))
			return nil
		},
	}
	renew.Flags().BoolVar(&force, "force", false, "renew even if more than 30 days are left (always requests a new certificate: Let's Encrypt limits repeated requests)")
	renew.Flags().StringVar(&acmeDir, "acme-directory", "", "ACME directory (tests)")
	renew.Flags().StringVar(&acmeCA, "acme-ca-cert", "", "ACME authority certificate (tests)")
	_ = renew.Flags().MarkHidden("acme-directory")
	_ = renew.Flags().MarkHidden("acme-ca-cert")
	cert.AddCommand(renew, newCertReloadCommand(deps))
	return cert
}

func newCertReloadCommand(deps Deps) *cobra.Command {
	return &cobra.Command{
		Use:   "reload",
		Short: "Reload the provided certificate after its renewal (certificate module disabled)",
		Long: "Checks the provided certificate (readable, valid, for the database domain, with its key),\n" +
			"copies it for PgBouncer, then reloads it without cutting connections.\n" +
			"A rejected certificate leaves the old one in place.\n\n" +
			"With certbot: " + install.DeployHookLine,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if deps.IsRoot != nil && !deps.IsRoot() {
				return &ExitError{Code: 1, Msg: rootMsg("cert reload")}
			}
			if deps.Cert == nil {
				return &ExitError{Code: 1, Msg: "Error: certificate service is not available"}
			}
			// Started by the certbot hook: wait for another command to finish
			// rather than fail, never skipping the reload.
			unlock, err := takeLock(cmd.Context(), deps, cmd.OutOrStdout(), CertReloadWait, false)
			if err != nil {
				if ee := (*ExitError)(nil); errors.As(err, &ee) && ee.Code == 130 {
					return &ExitError{Code: 130, Msg: reloadInterrupted}
				}
				return err
			}
			defer unlock()
			svc, err := deps.Cert(CertACME{})
			if err != nil {
				return &ExitError{Code: 1, Msg: "Error: " + err.Error()}
			}
			res, err := svc.Reload(cmd.Context())
			if err != nil {
				if cmd.Context().Err() != nil {
					return &ExitError{Code: 130, Msg: reloadInterrupted}
				}
				return certFailure(err)
			}
			out := cmd.OutOrStdout()
			if !res.Changed {
				fmt.Fprintf(out, "Provided certificate unchanged, valid until %s: nothing to do.\n", install.FormatDate(res.NotAfter))
				return nil
			}
			fmt.Fprintf(out, "✓ Provided certificate copied, valid until %s.\n✓ %s reloaded it.\n", install.FormatDate(res.NotAfter), reloadedBy(res.Valkey))
			return nil
		},
	}
}

// reloadedBy names what reloaded the certificate: PgBouncer, and Valkey
// when the cache module is on and Valkey runs.
func reloadedBy(valkey bool) string {
	if valkey {
		return "PgBouncer and Valkey"
	}
	return "PgBouncer"
}

// reloadInterrupted: "cert reload" stopped (signal), while waiting for the
// common lock or during the reload.
const reloadInterrupted = "Interrupted: the served certificate may not have been reloaded; run \"sudo basalith cert reload\" again."

// certFailure returns the failure of a certificate command: "✗ cause" then
// "→ action", code 1 (a systemd unit or a certbot hook visibly
// fails).
func certFailure(err error) error {
	var se *install.StepError
	if errors.As(err, &se) {
		msg := "✗ " + se.Cause
		if se.Fix != "" {
			msg += "\n→ " + se.Fix
		}
		return &ExitError{Code: 1, Msg: msg}
	}
	return &ExitError{Code: 1, Msg: "Error: " + err.Error()}
}
