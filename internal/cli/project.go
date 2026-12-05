package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/basalith/basalith/internal/engine"
)

// ProjectService is what the `project` commands ask of the engine.
type ProjectService interface {
	Create(ctx context.Context, name string) (engine.Credentials, error)
	List(ctx context.Context) ([]engine.ProjectInfo, error)
	ResetPassword(ctx context.Context, name string) (engine.Credentials, error)
	Delete(ctx context.Context, name string) error
	// Replace replaces the project data with what restore wrote into
	// the temporary database tmpDB, then reapplies the account permissions of the
	// database and returns the summary (see engine.Engine.Replace).
	Replace(ctx context.Context, name string, restore func(ctx context.Context, tmpDB string) error) (engine.AccountsReapplied, error)
	// ConnectionURLs returns the project URLs with PASSWORD as the password.
	ConnectionURLs(name string) engine.Credentials
}

// ExitError asks main to end with the code Code, after writing
// Msg (if not empty) to the error output.
type ExitError struct {
	Code int
	Msg  string
}

func (e *ExitError) Error() string { return e.Msg }

// Run runs the root command and returns the process exit code.
func Run(ctx context.Context, root *cobra.Command) int {
	err := root.ExecuteContext(ctx)
	if err == nil {
		return 0
	}
	var ee *ExitError
	if errors.As(err, &ee) {
		if ee.Msg != "" {
			fmt.Fprintln(root.ErrOrStderr(), ee.Msg)
		}
		return ee.Code
	}
	fmt.Fprintln(root.ErrOrStderr(), "Error: "+err.Error())
	return 1
}

const (
	credsNotice   = "Password shown only once: copy these two lines into Vercel (Settings → Environment Variables)."
	cancelMessage = "Canceled: nothing was deleted."
)

func newProjectCommand(deps Deps) *cobra.Command {
	project := &cobra.Command{
		Use:   "project",
		Short: "Manage Postgres projects",
	}

	// withService opens the service on demand and always closes it.
	withService := func(ctx context.Context, fn func(ProjectService) error) error {
		if deps.Projects == nil {
			return &ExitError{Code: 1, Msg: "Error: project service is not available"}
		}
		svc, cleanup, err := deps.Projects(ctx)
		if cleanup != nil {
			defer cleanup()
		}
		if err != nil {
			return &ExitError{Code: 1, Msg: "Error: " + err.Error()}
		}
		return fn(svc)
	}

	credsCommand := func(use, short string, call func(ProjectService, context.Context, string) (engine.Credentials, error)) *cobra.Command {
		return &cobra.Command{
			Use:   use + " <name>",
			Short: short,
			Args:  cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				name := args[0]
				return withService(cmd.Context(), func(svc ProjectService) error {
					creds, err := call(svc, cmd.Context(), name)
					if creds.DatabaseURL != "" {
						// The valid credentials are always shown: after a partial
						// reset the password has already changed.
						printCredentials(cmd, creds)
					}
					return translate(err, name)
				})
			},
		}
	}

	project.AddCommand(
		credsCommand("create", "Create a project", ProjectService.Create),
		credsCommand("reset-password", "Regenerate a project's password", ProjectService.ResetPassword),
		newListCommand(withService),
		newDeleteCommand(withService),
	)
	return project
}

// printCredentials prints the two URLs on standard output (to copy) and the
// reminder on the error output. This is the only place a password comes out.
func printCredentials(cmd *cobra.Command, creds engine.Credentials) {
	fmt.Fprintf(cmd.OutOrStdout(), "DATABASE_URL=%s\nDIRECT_URL=%s\n", creds.DatabaseURL, creds.DirectURL)
	fmt.Fprintln(cmd.ErrOrStderr(), credsNotice)
}

func newListCommand(withService func(context.Context, func(ProjectService) error) error) *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List the projects",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return withService(cmd.Context(), func(svc ProjectService) error {
				infos, err := svc.List(cmd.Context())
				if err != nil {
					return translate(err, "")
				}
				out := cmd.OutOrStdout()
				if len(infos) == 0 {
					fmt.Fprintln(out, "No projects. Create the first one: basalith project create <name>")
					return nil
				}
				tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
				fmt.Fprintln(tw, "NAME\tSIZE\tCONNECTIONS\tTABLES")
				for _, p := range infos {
					tables := strconv.Itoa(p.Tables)
					if p.TablesUnknown {
						tables = "?"
					}
					fmt.Fprintf(tw, "%s\t%s\t%d\t%s\n", p.Name, formatSize(p.SizeBytes), p.Connections, tables)
				}
				return tw.Flush()
			})
		},
	}
}

func newDeleteCommand(withService func(context.Context, func(ProjectService) error) error) *cobra.Command {
	var confirm string
	cmd := &cobra.Command{
		Use:   "delete <name>",
		Short: "Delete a project",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := args[0]
			typed := confirm
			if !cmd.Flags().Changed("confirm") {
				fmt.Fprint(cmd.ErrOrStderr(), "Type the project name to confirm: ")
				line, _ := bufio.NewReader(cmd.InOrStdin()).ReadString('\n') // EOF without input: empty, so canceled
				typed = strings.TrimSpace(line)
				if line == "" || !strings.HasSuffix(line, "\n") {
					fmt.Fprintln(cmd.ErrOrStderr())
				}
			}
			if typed != name {
				return &ExitError{Code: 1, Msg: cancelMessage}
			}
			return withService(cmd.Context(), func(svc ProjectService) error {
				return translate(svc.Delete(cmd.Context(), name), name)
			})
		},
	}
	cmd.Flags().StringVar(&confirm, "confirm", "", "project name, to skip the question")
	return cmd
}

// translate converts an engine error into an English message.
func translate(err error, name string) error {
	if err == nil {
		return nil
	}
	var msg string
	switch {
	case errors.Is(err, engine.ErrProjectExists):
		msg = fmt.Sprintf("Project %s already exists.", name)
	case errors.Is(err, engine.ErrProjectNotFound):
		msg = fmt.Sprintf("No project %s.", name)
	case errors.Is(err, engine.ErrNotAProject):
		msg = fmt.Sprintf("%s is not a Basalith project.", name)
	case errors.Is(err, engine.ErrInvalidName):
		msg = err.Error() // already in English
	default:
		msg = "Error: " + err.Error()
	}
	return &ExitError{Code: 1, Msg: msg}
}

// formatSize writes a size in base 1024 units: "512 B", "8.2 MB",
// "128 MB". One decimal only below 10.
func formatSize(b int64) string {
	units := []string{"B", "KB", "MB", "GB", "TB"}
	v, k := float64(b), 0
	for k < len(units)-1 && v >= 1023.5 {
		v /= 1024
		k++
	}
	if k == 0 {
		return fmt.Sprintf("%d %s", b, units[0])
	}
	if r := math.Round(v*10) / 10; r < 10 {
		return fmt.Sprintf("%.1f", r) + " " + units[k]
	}
	return fmt.Sprintf("%.0f %s", v, units[k])
}
