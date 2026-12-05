package cli

import (
	"context"
	"fmt"
	"io"
	"slices"
	"time"

	"github.com/spf13/cobra"

	"github.com/basalith/basalith/internal/hostcheck"
	"github.com/basalith/basalith/internal/install"
	"github.com/basalith/basalith/internal/modules"
)

// HealthService is what `basalith status` and `basalith doctor` ask of
// the running installation (install.Health and install.Summarize).
type HealthService interface {
	// Health runs all the checks; projects are the project databases
	// whose backup is expected.
	Health(ctx context.Context, projects []string) []hostcheck.Result
	Overview(ctx context.Context) install.Overview
}

// rootMsg is the message of the commands reserved for root.
func rootMsg(sub string) string { return "Run it with sudo: sudo basalith " + sub }

func (deps Deps) now() time.Time {
	if deps.Now != nil {
		return deps.Now()
	}
	return time.Now()
}

func openHealth(deps Deps) (HealthService, error) {
	if deps.Health == nil {
		return nil, &ExitError{Code: 1, Msg: "Error: check service is not available"}
	}
	svc, err := deps.Health()
	if err != nil {
		return nil, &ExitError{Code: 1, Msg: "Error: " + err.Error()}
	}
	return svc, nil
}

// status reads the configuration (root:basalith, 0640), talks to Docker and to
// systemd: it requires root, like doctor. It exits with an error
// only for this usage problem, never because a service is unhealthy.
func newStatusCommand(deps Deps) *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "Summary of Basalith's state",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if deps.IsRoot != nil && !deps.IsRoot() {
				return &ExitError{Code: 1, Msg: rootMsg("status")}
			}
			svc, err := openHealth(deps)
			if err != nil {
				return err
			}
			ctx := cmd.Context()
			out := cmd.OutOrStdout()

			names, nerr := projectNames(ctx, deps)
			results := svc.Health(ctx, names)
			ov := svc.Overview(ctx)

			fmt.Fprintf(out, "Basalith %s\n\n", ov.Version)
			// The modules line, then one line per service, taken from the
			// Health results: no extra command. A disabled module
			// is reported as "disabled", without ✗.
			for _, id := range []string{"modules", "containers", "console", "fail2ban", "firewall"} {
				for _, r := range results {
					if r.ID == id {
						fmt.Fprintf(out, "  %s %-26s %s\n", checkSymbol(r.Status), r.Title, r.Detail)
					}
				}
			}
			now := deps.now()
			switch {
			case ov.CertUntil.IsZero():
				fmt.Fprintf(out, "  ✗ %-26s %s\n", "Certificate", "unreadable")
			default:
				// Same rule as Health: under 14 days, it is no longer ✓.
				fmt.Fprintf(out, "  %s %-26s valid until %s\n", mark(ov.CertUntil.Sub(now) >= install.DoctorThresholds.CertMinRemaining), "Certificate", install.FormatDate(ov.CertUntil))
			}
			if ov.CertFingerprint != "" {
				fmt.Fprintf(out, "  - Certificate: self-signed, fingerprint %s\n", ov.CertFingerprint)
			}
			if r, ok := upgradeCheck(deps); ok {
				results = append(results, r)
				fmt.Fprintf(out, "  ✗ %-26s %s\n", r.Title, r.Detail)
			}
			backupsOff := ov.Modules != nil && !ov.Modules.On(modules.Backups)
			switch {
			case backupsOff:
				fmt.Fprintf(out, "  - %-26s %s\n", "Last backup", "disabled")
			case ov.LastBackup.IsZero():
				fmt.Fprintf(out, "  ✗ %-26s %s\n", "Last backup", "none")
			default:
				fmt.Fprintf(out, "  ✓ %-26s %s ago\n", "Last backup", install.FormatAge(now.Sub(ov.LastBackup)))
			}
			if nerr != nil {
				fmt.Fprintf(out, "  ✗ %-26s %s\n", "Projects", "unreadable (is Postgres running?)")
			} else {
				fmt.Fprintf(out, "  ✓ %-26s %d\n", "Projects", len(names))
			}
			// The updates: a note (⚠), never a failure.
			for _, r := range results {
				if r.ID == "updates" {
					fmt.Fprintf(out, "  %s %-26s %s\n", noteSymbol(r), r.Title, r.Detail)
				}
			}

			// No domain (IP mode): a note, never red, never a pointer to doctor.
			// Doctor itself shows the full text and the way to add a domain.
			for _, r := range results {
				if r.ID == "domain" {
					fmt.Fprintf(out, "  ⚠ %-26s %s\n", r.Title, "none (connections encrypted, server not verified)")
				}
			}
			results = slices.DeleteFunc(slices.Clone(results), func(r hostcheck.Result) bool { return r.ID == "domain" })

			if backupsOff {
				// The "backups disabled" note is a choice, not a
				// failure: it does not point to doctor.
				results = slices.DeleteFunc(slices.Clone(results), func(r hostcheck.Result) bool { return r.ID == "backups" })
			}
			if nerr != nil || anyFailed(results) || ov.CertUntil.IsZero() || ov.CertUntil.Sub(now) < install.DoctorThresholds.CertMinRemaining {
				fmt.Fprintln(out, "\n→ run \"sudo basalith doctor\"")
			}
			return nil
		},
	}
}

func mark(ok bool) string {
	if ok {
		return "✓"
	}
	return "✗"
}

// noteSymbol: ⚠ for a non-blocking note, otherwise the usual symbol.
func noteSymbol(r hostcheck.Result) string {
	if r.Status == hostcheck.Failed && !r.Blocking {
		return "⚠"
	}
	return checkSymbol(r.Status)
}

func anyFailed(rs []hostcheck.Result) bool {
	for _, r := range rs {
		if r.Status == hostcheck.Failed {
			return true
		}
	}
	return false
}

// printResults writes the checks in the ✓/✗ format with their action.
func printResults(w io.Writer, rs []hostcheck.Result) {
	for _, r := range rs {
		printCheck(w, r)
	}
}
