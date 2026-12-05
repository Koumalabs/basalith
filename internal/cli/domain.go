package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/basalith/basalith/internal/install"
)

// DomainService adds a domain to a server installed without one
// (*install.Installer, through AddDomain). The common lock is held by the
// caller.
type DomainService interface {
	AddDomain(ctx context.Context, domain string, o install.DomainOptions) ([]string, error)
}

// The last lines of a successful "domain set": the URLs with sslmode=require
// (or no-verify) keep working; those pinned to the self-signed certificate
// (sslrootcert=basalith-server.pem) no longer match the served certificate.
const (
	domainUnverifiedURLs = "Applications using sslmode=require or sslmode=no-verify keep working (encrypted, not verified)."
	domainPinnedURLs     = "Applications that verify the server with basalith-server.pem stop connecting: give them the new URL."
	domainNewURLs        = "Update DATABASE_URL and DIRECT_URL in each application to verify the server (console, Connect page)."
)

func newDomainCommand(deps Deps) *cobra.Command {
	cmd := &cobra.Command{Use: "domain", Short: "Domain of the server"}
	var acmeDir, acmeCA string
	set := &cobra.Command{
		Use:   "set <domain>",
		Short: "Add a domain to a server installed without one",
		Long: "Adds a domain to a server installed with its IP address only: checks the DNS record,\n" +
			"obtains a Let's Encrypt certificate (port 80), makes PgBouncer reload it without\n" +
			"cutting connections, then writes the domain to basalith.conf.\n" +
			"Changing a domain already in place is not supported.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if deps.IsRoot != nil && !deps.IsRoot() {
				return &ExitError{Code: 1, Msg: rootMsg("domain set")}
			}
			out := cmd.OutOrStdout()
			// Each step is printed as it happens.
			o := install.DomainOptions{ACMEDirectory: acmeDir, Progress: func(l string) { fmt.Fprintln(out, "  "+l) }}
			if acmeCA != "" {
				ca, err := os.ReadFile(acmeCA)
				if err != nil {
					return &ExitError{Code: 1, Msg: "Error: could not read " + acmeCA + ": " + err.Error()}
				}
				o.ACMECACert = ca
			}
			if deps.Domain == nil {
				return &ExitError{Code: 1, Msg: "Error: domain change is not available"}
			}
			ctx := cmd.Context()
			// install, upgrade, module, pool set and another domain set take
			// the same lock.
			unlock, err := takeLock(ctx, deps, out, 0, false)
			if err != nil {
				return err
			}
			defer unlock()
			svc, cleanup, err := deps.Domain()
			if cleanup != nil {
				defer cleanup()
			}
			if err != nil {
				return &ExitError{Code: 1, Msg: "Error: " + err.Error()}
			}
			domain := strings.TrimSpace(args[0])
			fmt.Fprintf(out, "Adding the domain %s to this server.\n", domain)
			_, err = svc.AddDomain(ctx, domain, o)
			if err != nil {
				if ctx.Err() != nil {
					if errors.Is(err, install.ErrNothingChanged) {
						return &ExitError{Code: 130, Msg: "Interrupted: nothing was changed."}
					}
					return &ExitError{Code: 130, Msg: "Interrupted: run \"sudo basalith domain set " + domain + "\" again to finish."}
				}
				return &ExitError{Code: 1, Msg: errMsg(err)}
			}
			fmt.Fprintf(out, "✓ The server now uses %s.\n", strings.ToLower(strings.TrimSuffix(domain, ".")))
			fmt.Fprintln(out, domainUnverifiedURLs)
			fmt.Fprintln(out, domainPinnedURLs)
			fmt.Fprintln(out, domainNewURLs)
			return nil
		},
	}
	set.Flags().StringVar(&acmeDir, "acme-directory", "", "ACME directory (tests)")
	set.Flags().StringVar(&acmeCA, "acme-ca-cert", "", "ACME authority certificate (tests)")
	_ = set.Flags().MarkHidden("acme-directory")
	_ = set.Flags().MarkHidden("acme-ca-cert")
	cmd.AddCommand(set, newDomainRequestCommand(deps))
	return cmd
}
