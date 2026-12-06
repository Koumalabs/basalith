package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/basalith/basalith/internal/engine"
)

// ProjectService is what the `project` commands ask of the engine.
type ProjectService interface {
	Create(ctx context.Context, name string, opts engine.CreateOptions) (engine.Credentials, error)
	List(ctx context.Context) ([]engine.ProjectInfo, error)
	ResetPassword(ctx context.Context, name string) (engine.Credentials, error)
	Delete(ctx context.Context, name string) error
	// Replace replaces the project data with what restore wrote into
	// the temporary database tmpDB, then reapplies the account permissions of the
	// database and returns the summary (see engine.Engine.Replace).
	Replace(ctx context.Context, name string, restore func(ctx context.Context, tmpDB string) error) (engine.AccountsReapplied, error)
	// ConnectionURLs returns the project URLs with PASSWORD as the password.
	ConnectionURLs(name string) engine.Credentials
	// The cache of a database (cache module).
	AddCache(ctx context.Context, name string) (engine.CacheCredentials, error)
	RemoveCache(ctx context.Context, name string) error
	ResetCachePassword(ctx context.Context, name string) (engine.CacheCredentials, error)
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
	cacheNotice   = "Password shown only once: copy these lines into Vercel (Settings → Environment Variables). Every key must start with REDIS_KEY_PREFIX."
	cancelMessage = "Canceled: nothing was deleted."
	msgCacheOff   = "The cache module is off. Turn it on first: sudo basalith module enable cache"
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

	var withCache bool
	create := credsCommand("create", "Create a project", func(svc ProjectService, ctx context.Context, name string) (engine.Credentials, error) {
		return svc.Create(ctx, name, engine.CreateOptions{Cache: withCache})
	})
	create.Flags().BoolVar(&withCache, "cache", false, "also give the database a cache (cache module)")

	project.AddCommand(
		create,
		credsCommand("reset-password", "Regenerate a project's password", ProjectService.ResetPassword),
		newListCommand(withService),
		newDeleteCommand(withService),
		newCacheCommand(withService),
	)
	return project
}

// printCredentials prints the URLs on standard output (to copy) and the
// reminder on the error output. This is the only place a password comes out.
// A cache that could not be added is a warning: the database exists.
func printCredentials(cmd *cobra.Command, creds engine.Credentials) {
	fmt.Fprintf(cmd.OutOrStdout(), "DATABASE_URL=%s\nDIRECT_URL=%s\n", creds.DatabaseURL, creds.DirectURL)
	if creds.Cache != nil {
		printCacheLines(cmd, *creds.Cache)
		fmt.Fprintln(cmd.ErrOrStderr(), cacheNotice)
	} else {
		fmt.Fprintln(cmd.ErrOrStderr(), credsNotice)
	}
	if creds.Warning != "" {
		fmt.Fprintln(cmd.ErrOrStderr(), "Warning: "+creds.Warning)
	}
}

func printCacheLines(cmd *cobra.Command, c engine.CacheCredentials) {
	fmt.Fprintf(cmd.OutOrStdout(), "REDIS_URL=%s\nREDIS_KEY_PREFIX=%s\n", c.URL, c.KeyPrefix)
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
				// The CACHE column only once a database has a cache (or
				// Valkey did not answer): with the module off, nothing changes.
				showCache := slices.ContainsFunc(infos, func(p engine.ProjectInfo) bool { return p.Cache || p.CacheUnknown })
				tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
				header := "NAME\tSIZE\tCONNECTIONS\tTABLES"
				if showCache {
					header += "\tCACHE"
				}
				fmt.Fprintln(tw, header)
				for _, p := range infos {
					tables := strconv.Itoa(p.Tables)
					if p.TablesUnknown {
						tables = "?"
					}
					line := fmt.Sprintf("%s\t%s\t%d\t%s", p.Name, formatSize(p.SizeBytes), p.Connections, tables)
					if showCache {
						line += "\t" + cacheCell(p)
					}
					fmt.Fprintln(tw, line)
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
				err := svc.Delete(cmd.Context(), name)
				if errors.Is(err, engine.ErrCacheDeletePending) {
					// The database is deleted: its cache follows when Valkey answers.
					fmt.Fprintln(cmd.ErrOrStderr(), "Warning: "+err.Error())
					return nil
				}
				return translate(err, name)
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
	case errors.Is(err, engine.ErrCacheNameReserved): // also ErrInvalidName: first
		msg = fmt.Sprintf("%s cannot have a cache: the name default and the names starting with basalith are reserved for Valkey.", name)
	case errors.Is(err, engine.ErrCacheOff):
		msg = msgCacheOff
	case errors.Is(err, engine.ErrCacheExists):
		msg = fmt.Sprintf("Database %s already has a cache. To change its password: sudo basalith project cache reset-password %s", name, name)
	case errors.Is(err, engine.ErrCacheNotFound):
		msg = fmt.Sprintf("Database %s has no cache. To add one: sudo basalith project cache add %s", name, name)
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

func cacheCell(p engine.ProjectInfo) string {
	switch {
	case p.CacheUnknown:
		return "?"
	case p.Cache:
		return "yes"
	}
	return "no"
}

// newCacheCommand: basalith project cache add|remove|reset-password <name>.
func newCacheCommand(withService func(context.Context, func(ProjectService) error) error) *cobra.Command {
	cache := &cobra.Command{Use: "cache", Short: "Manage the cache of a database (cache module)"}
	credsCommand := func(use, short string, call func(ProjectService, context.Context, string) (engine.CacheCredentials, error)) *cobra.Command {
		return &cobra.Command{
			Use:   use + " <name>",
			Short: short,
			Args:  cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				name := args[0]
				return withService(cmd.Context(), func(svc ProjectService) error {
					c, err := call(svc, cmd.Context(), name)
					if err != nil {
						return translate(err, name)
					}
					printCacheLines(cmd, c)
					if c.Warning != "" {
						fmt.Fprintln(cmd.ErrOrStderr(), "Warning: "+c.Warning)
					}
					fmt.Fprintln(cmd.ErrOrStderr(), cacheNotice)
					return nil
				})
			},
		}
	}
	var confirm string
	remove := &cobra.Command{
		Use:   "remove <name>",
		Short: "Remove the cache of a database and its keys (the database stays)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := args[0]
			typed := confirm
			if !cmd.Flags().Changed("confirm") {
				fmt.Fprint(cmd.ErrOrStderr(), "Type the database name to remove its cache and its keys: ")
				line, _ := bufio.NewReader(cmd.InOrStdin()).ReadString('\n') // EOF without input: empty, so canceled
				typed = strings.TrimSpace(line)
				if line == "" || !strings.HasSuffix(line, "\n") {
					fmt.Fprintln(cmd.ErrOrStderr())
				}
			}
			if typed != name {
				return &ExitError{Code: 1, Msg: "Canceled: nothing was removed."}
			}
			return withService(cmd.Context(), func(svc ProjectService) error {
				if err := svc.RemoveCache(cmd.Context(), name); err != nil {
					return translate(err, name)
				}
				fmt.Fprintf(cmd.ErrOrStderr(), "Cache of %s removed.\n", name)
				return nil
			})
		},
	}
	remove.Flags().StringVar(&confirm, "confirm", "", "database name, to skip the question")
	cache.AddCommand(
		credsCommand("add", "Give a database a cache", ProjectService.AddCache),
		remove,
		credsCommand("reset-password", "Regenerate the password of a database's cache", ProjectService.ResetCachePassword),
	)
	return cache
}
