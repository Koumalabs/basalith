package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"unicode/utf8"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/basalith/basalith/internal/auth"
	"github.com/basalith/basalith/internal/store"
)

// AdminService is what the `admin` commands ask of the store.
type AdminService interface {
	CreateAdmin(ctx context.Context, email, password string) error
	SetAdminPassword(ctx context.Context, email, password string) error
}

const minPasswordRunes = auth.MinPasswordRunes

var (
	errTooShort = &ExitError{Code: 1, Msg: "Password too short: 12 characters minimum."}
	errMismatch = &ExitError{Code: 1, Msg: "The two passwords do not match."}
)

func newAdminCommand(deps Deps) *cobra.Command {
	admin := &cobra.Command{
		Use:   "admin",
		Short: "Manage the console administrator accounts",
	}

	run := func(cmd *cobra.Command, email string, call func(AdminService, context.Context, string, string) error, success string) error {
		if !strings.Contains(email, "@") {
			return &ExitError{Code: 1, Msg: fmt.Sprintf("Invalid email address: %s.", email)}
		}
		password, err := readPassword(cmd)
		if err != nil {
			return err
		}
		if utf8.RuneCountInString(password) < minPasswordRunes {
			return errTooShort
		}
		if deps.Admins == nil {
			return &ExitError{Code: 1, Msg: "Error: account service is not available"}
		}
		svc, cleanup, err := deps.Admins(cmd.Context())
		if cleanup != nil {
			defer cleanup()
		}
		if err != nil {
			return &ExitError{Code: 1, Msg: "Error: " + err.Error()}
		}
		if err := call(svc, cmd.Context(), email, password); err != nil {
			return translateAdmin(err, email, password)
		}
		fmt.Fprintf(cmd.OutOrStdout(), success+"\n", email)
		return nil
	}

	admin.AddCommand(
		&cobra.Command{
			Use:   "create <email>",
			Short: "Create an administrator account",
			Args:  cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				return run(cmd, args[0], AdminService.CreateAdmin, "Account %s created.")
			},
		},
		&cobra.Command{
			Use:   "reset-password <email>",
			Short: "Change an administrator's password",
			Args:  cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				return run(cmd, args[0], AdminService.SetAdminPassword, "Password of %s changed; their sessions were signed out.")
			},
		},
	)
	return admin
}

// readPassword reads the password: two entries without echo on a terminal,
// a single line otherwise (for scripts).
func readPassword(cmd *cobra.Command) (string, error) {
	in := cmd.InOrStdin()
	if f, ok := in.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
		fd := int(f.Fd())
		state, err := term.GetState(fd)
		if err != nil {
			return "", &ExitError{Code: 1, Msg: "Error: could not read the password"}
		}
		return promptTwice(cmd.Context(), cmd.ErrOrStderr(),
			func() ([]byte, error) { return term.ReadPassword(fd) },
			func() { _ = term.Restore(fd, state) })
	}
	line, err := bufio.NewReader(in).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", &ExitError{Code: 1, Msg: "Error: could not read the password"}
	}
	return strings.TrimRight(line, "\r\n"), nil // EOF: empty string, so too short
}

// promptTwice asks for the password twice. The blocking read runs
// in a goroutine: if ctx is canceled (Ctrl-C), restore puts the terminal
// back in shape and the command stops with code 130.
func promptTwice(ctx context.Context, stderr io.Writer, readSecret func() ([]byte, error), restore func()) (string, error) {
	ask := func(prompt string) (string, error) {
		fmt.Fprint(stderr, prompt)
		type result struct {
			b   []byte
			err error
		}
		ch := make(chan result, 1)
		go func() {
			b, err := readSecret()
			ch <- result{b, err}
		}()
		select {
		case <-ctx.Done():
			restore()
			fmt.Fprintln(stderr)
			return "", &ExitError{Code: 130, Msg: "Canceled."}
		case r := <-ch:
			fmt.Fprintln(stderr)
			if r.err != nil {
				return "", &ExitError{Code: 1, Msg: "Error: could not read the password"}
			}
			return string(r.b), nil
		}
	}
	first, err := ask("Password (12 characters minimum): ")
	if err != nil {
		return "", err
	}
	if utf8.RuneCountInString(first) < minPasswordRunes {
		return "", errTooShort
	}
	second, err := ask("Once more: ")
	if err != nil {
		return "", err
	}
	if first != second {
		return "", errMismatch
	}
	return first, nil
}

func translateAdmin(err error, email, password string) error {
	var msg string
	switch {
	case errors.Is(err, store.ErrAdminExists):
		msg = fmt.Sprintf("Account %s already exists.", email)
	case errors.Is(err, store.ErrAdminNotFound):
		msg = fmt.Sprintf("No account %s.", email)
	case errors.Is(err, auth.ErrPasswordTooShort):
		msg = errTooShort.Msg
	default:
		msg = "Error: " + strings.ReplaceAll(err.Error(), password, "********")
	}
	return &ExitError{Code: 1, Msg: msg}
}
