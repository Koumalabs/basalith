package cli

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/basalith/basalith/internal/cacheaccess"
	"github.com/basalith/basalith/internal/poolersetup"
	"github.com/basalith/basalith/internal/units"
)

// CacheAccessService is what the `cache` commands ask of the accesses to
// the shared Valkey cache (cacheaccess.Service).
type CacheAccessService interface {
	List(ctx context.Context) ([]cacheaccess.Access, error)
	Create(ctx context.Context, name string) (cacheaccess.Credentials, error)
	ResetPassword(ctx context.Context, name string) (cacheaccess.Credentials, error)
	Delete(ctx context.Context, name string) error
}

var _ CacheAccessService = (*cacheaccess.Service)(nil)

const (
	cacheNotice = "Password shown only once: copy these lines into Vercel (Settings → Environment Variables), for the environment of this access. Every key must start with REDIS_KEY_PREFIX."
	// cacheCANotice: without a domain the certificate is self-signed, and a
	// Redis client verifies it: the application needs it as REDIS_CA.
	cacheCANotice = "The server has no domain: its certificate is self-signed. Add REDIS_CA too, with the whole content of " + poolersetup.CertFile + " (sudo cat " + poolersetup.CertFile + ", or the Connect panel of the console), and connect with tls: { ca: process.env.REDIS_CA }. Never turn certificate verification off."
	// cacheCAUnread: self-signed mode, but the certificate could not be read
	// here (the credentials carry no CA).
	cacheCAUnread = "The certificate could not be read here: copy it with sudo cat " + poolersetup.CertFile + "."
	msgCacheOff   = "The cache module is off. Turn it on first: sudo basalith module enable cache"
)

func newCacheCommand(deps Deps) *cobra.Command {
	cache := &cobra.Command{
		Use:   "cache",
		Short: "Manage the accesses to the shared Valkey cache",
	}

	// withService checks root, opens the service and always closes it.
	withService := func(cmd *cobra.Command, sub string, fn func(CacheAccessService) error) error {
		if deps.IsRoot != nil && !deps.IsRoot() {
			return &ExitError{Code: 1, Msg: rootMsg("cache " + sub)}
		}
		if deps.CacheAccess == nil {
			return &ExitError{Code: 1, Msg: "Error: the cache service is not available"}
		}
		svc, cleanup, err := deps.CacheAccess(cmd.Context())
		if cleanup != nil {
			defer cleanup()
		}
		if err != nil {
			return cacheError(err, "")
		}
		return fn(svc)
	}

	credsCommand := func(use, short string, call func(CacheAccessService, context.Context, string) (cacheaccess.Credentials, error)) *cobra.Command {
		return &cobra.Command{
			Use:   use + " <name>",
			Short: short,
			Args:  cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				name := args[0]
				return withService(cmd, use, func(svc CacheAccessService) error {
					c, err := call(svc, cmd.Context(), name)
					if err != nil {
						return cacheError(err, name)
					}
					printCacheCredentials(cmd, c)
					return nil
				})
			},
		}
	}

	list := &cobra.Command{
		Use:   "list",
		Short: "List the cache accesses",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return withService(cmd, "list", func(svc CacheAccessService) error {
				accesses, err := svc.List(cmd.Context())
				if err != nil {
					return cacheError(err, "")
				}
				return printCacheList(cmd, accesses)
			})
		},
	}

	cache.AddCommand(
		list,
		credsCommand("create", "Create a cache access and print its credentials", CacheAccessService.Create),
		credsCommand("password", "Give a cache access a new password and print its credentials", CacheAccessService.ResetPassword),
		newCacheDeleteCommand(withService),
	)
	return cache
}

func newCacheDeleteCommand(withService func(*cobra.Command, string, func(CacheAccessService) error) error) *cobra.Command {
	var confirm string
	cmd := &cobra.Command{
		Use:   "delete <name>",
		Short: "Delete a cache access and its <name>:* keys",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := args[0]
			asked := !cmd.Flags().Changed("confirm")
			if asked && !stdinIsTerminal(cmd.InOrStdin()) {
				return &ExitError{Code: 1, Msg: "Not a terminal: add --confirm " + name + " to delete the access and its " + name + ":* keys. Nothing was deleted."}
			}
			return withService(cmd, "delete", func(svc CacheAccessService) error {
				typed := confirm
				if asked {
					fmt.Fprintf(cmd.ErrOrStderr(), "Type %s to delete the access and its %s:* keys: ", name, name)
					line, _ := bufio.NewReader(cmd.InOrStdin()).ReadString('\n') // EOF without input: empty, so canceled
					typed = strings.TrimSpace(line)
					if line == "" || !strings.HasSuffix(line, "\n") {
						fmt.Fprintln(cmd.ErrOrStderr())
					}
				}
				if typed != name {
					return &ExitError{Code: 1, Msg: cancelMessage}
				}
				if err := svc.Delete(cmd.Context(), name); err != nil {
					return cacheError(err, name)
				}
				fmt.Fprintf(cmd.OutOrStdout(), "Access %s deleted.\n", name)
				return nil
			})
		},
	}
	cmd.Flags().StringVar(&confirm, "confirm", "", "access name, to skip the question")
	return cmd
}

// printCacheList writes the table of the accesses, without trailing blanks
// (STATE is empty for a standard access).
func printCacheList(cmd *cobra.Command, accesses []cacheaccess.Access) error {
	out := cmd.OutOrStdout()
	if len(accesses) == 0 {
		fmt.Fprintln(out, "No cache access. Create the first one: sudo basalith cache create <name>")
		return nil
	}
	var b bytes.Buffer
	tw := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "NAME\tCLIENTS\tCREATED\tSTATE")
	for _, a := range accesses {
		created := "—"
		if !a.Created.IsZero() {
			created = a.Created.Local().Format("2006-01-02")
		}
		state := ""
		switch a.State {
		case cacheaccess.StateDeleting:
			state = "deletion not finished"
		case cacheaccess.StateCustom:
			state = "custom rules"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", a.Name, strconv.Itoa(a.Clients), created, state)
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	for _, line := range strings.SplitAfter(b.String(), "\n") {
		if line == "" {
			continue
		}
		fmt.Fprintln(out, strings.TrimRight(line, " \n"))
	}
	return nil
}

// printCacheCredentials prints the lines to copy on standard output and the
// reminders on the error output: REDIS_CA in self-signed mode, decided by
// the mode and not by the CA (whose reading can fail: one more line then),
// then the warning of a change that went through with a follow-up step
// failing. This is the only
// place a cache password comes out.
func printCacheCredentials(cmd *cobra.Command, c cacheaccess.Credentials) {
	fmt.Fprintf(cmd.OutOrStdout(), "REDIS_URL=%s\nREDIS_KEY_PREFIX=%s\n", c.URL, c.KeyPrefix)
	errw := cmd.ErrOrStderr()
	fmt.Fprintln(errw, cacheNotice)
	if c.SelfSigned {
		fmt.Fprintln(errw, cacheCANotice)
		if c.CA == "" {
			fmt.Fprintln(errw, cacheCAUnread)
		}
	}
	if c.Warning != "" {
		fmt.Fprintln(errw, "Warning: "+c.Warning)
	}
}

// cacheError converts an error of the cache service into an English
// message.
func cacheError(err error, name string) error {
	var msg string
	switch {
	case errors.Is(err, cacheaccess.ErrOff):
		msg = msgCacheOff
	case errors.Is(err, cacheaccess.ErrInvalidName):
		subject := name + " is not a valid access name"
		if name == "" {
			subject = "The access name is not valid"
		}
		msg = subject + ": 1 to 48 characters (lowercase letters, digits, - and _), starting with a letter."
	case errors.Is(err, cacheaccess.ErrNameReserved):
		msg = name + " is reserved: the name default and the names starting with basalith belong to Valkey and Basalith."
	case errors.Is(err, cacheaccess.ErrExists):
		msg = fmt.Sprintf("An access named %s already exists. To change its password: sudo basalith cache password %s", name, name)
	case errors.Is(err, cacheaccess.ErrDeleting):
		msg = fmt.Sprintf("The access %s's deletion is not finished: run sudo basalith cache delete %s again", name, name)
	case errors.Is(err, cacheaccess.ErrCustom):
		msg = fmt.Sprintf("%s has custom rules set by hand in Valkey: Basalith can only delete it (sudo basalith cache delete %s).", name, name)
	case errors.Is(err, cacheaccess.ErrNotFound):
		msg = fmt.Sprintf("No access named %s. See the accesses: sudo basalith cache list", name)
	case errors.Is(err, cacheaccess.ErrTimeout):
		msg = fmt.Sprintf("Valkey took too long to delete the keys of %s: the access is disabled; run sudo basalith cache delete %s again to finish.", name, name)
	case errors.Is(err, cacheaccess.ErrLockMissing):
		// Before ErrUnavailable, which it comes with: waiting will not help.
		msg = "The cache lock file " + units.CacheLockPath + " is missing: run sudo basalith upgrade."
	case errors.Is(err, cacheaccess.ErrUnavailable):
		msg = "The cache did not answer, or another cache change is under way: try again in a few seconds. If it lasts, run sudo basalith doctor."
	case errors.Is(err, cacheaccess.ErrReplied):
		msg = "Valkey refused the change: run sudo basalith doctor."
	default:
		msg = "Error: " + err.Error()
	}
	return &ExitError{Code: 1, Msg: msg}
}
