// Package system gathers everything the installer does on the machine:
// running commands (with secret masking) and writing files
// atomically.
package system

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Masque replaces each secret in the logs and the errors.
const Masque = "••••"

// Cmd describes a command to run.
type Cmd struct {
	Name string
	Args []string
	// Stdin is passed as is to the command (never logged).
	Stdin io.Reader
	// Stdout, if set, receives the standard output as it comes:
	// Result.Stdout stays empty and the output is never logged. Used for
	// bulky outputs (pg_dump), which we do not keep in memory.
	Stdout io.Writer
	// Env is added to the environment of the current process ("KEY=value").
	Env []string
	// Secrets lists the strings to mask everywhere the command is logged.
	Secrets []string
	Dir     string
}

// Result is the output of a finished command.
type Result struct {
	Stdout, Stderr []byte
	ExitCode       int
}

// Runner runs commands. A non-zero exit code gives an *ExitError.
type Runner interface {
	Run(ctx context.Context, c Cmd) (Result, error)
}

// ExitError is returned when the command ends with a non-zero code.
// Its fields are already masked.
type ExitError struct {
	Cmd    string
	Code   int
	Stderr string
}

func (e *ExitError) Error() string {
	msg := fmt.Sprintf("the command \"%s\" failed (code %d)", e.Cmd, e.Code)
	if s := strings.TrimSpace(e.Stderr); s != "" {
		msg += ": " + s
	}
	return msg
}

// Redact replaces each non-empty secret of s with Masque. The longest
// secrets go first, so that a secret contained in another leaves
// no readable remainder.
func Redact(s string, secrets []string) string {
	list := make([]string, 0, len(secrets))
	for _, x := range secrets {
		if x != "" {
			list = append(list, x)
		}
	}
	sort.SliceStable(list, func(i, j int) bool { return len(list[i]) > len(list[j]) })
	for _, x := range list {
		s = strings.ReplaceAll(s, x, Masque)
	}
	return s
}

// CommandLine returns the masked command line: arguments and environment
// values. A variable whose value contains a secret is displayed
// "KEY=••••", the others "KEY=value".
func CommandLine(c Cmd) string {
	parts := make([]string, 0, len(c.Env)+len(c.Args)+1)
	for _, e := range c.Env {
		k, v, ok := strings.Cut(e, "=")
		if !ok {
			parts = append(parts, Redact(e, c.Secrets))
			continue
		}
		if Redact(v, c.Secrets) != v {
			v = Masque
		}
		parts = append(parts, k+"="+v)
	}
	parts = append(parts, Redact(c.Name, c.Secrets))
	for _, a := range c.Args {
		parts = append(parts, Redact(a, c.Secrets))
	}
	return strings.Join(parts, " ")
}

type execRunner struct {
	mu    sync.Mutex
	log   io.Writer
	group bool
}

// NewExecRunner really runs the commands and logs to log.
func NewExecRunner(log io.Writer) Runner {
	if log == nil {
		log = io.Discard
	}
	return &execRunner{log: log}
}

// NewGroupRunner is NewExecRunner whose commands have their own process group: a
// Ctrl-C or a hangup of the terminal, sent to the foreground group, does not
// kill them. For a command that goes to its end once started.
func NewGroupRunner(log io.Writer) Runner {
	if log == nil {
		log = io.Discard
	}
	return &execRunner{log: log, group: true}
}

func (r *execRunner) logf(format string, a ...any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	fmt.Fprintf(r.log, format, a...)
}

func (r *execRunner) Run(ctx context.Context, c Cmd) (Result, error) {
	line := CommandLine(c)
	r.logf("$ %s\n", line)

	cmd := exec.CommandContext(ctx, c.Name, c.Args...)
	cmd.Dir = c.Dir
	cmd.Stdin = c.Stdin
	if r.group {
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	}
	if len(c.Env) > 0 {
		cmd.Env = append(cmd.Environ(), c.Env...)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if c.Stdout != nil {
		cmd.Stdout = c.Stdout
	}

	start := time.Now()
	err := cmd.Run()
	dur := time.Since(start).Round(time.Millisecond)

	res := Result{Stdout: stdout.Bytes(), Stderr: stderr.Bytes()}
	if c.Stdout != nil {
		res.Stdout = nil
	}
	var ee *exec.ExitError
	switch {
	case err == nil:
	case errors.As(err, &ee):
		res.ExitCode = ee.ExitCode()
	default:
		r.logf("  failed to start after %s: %s\n", dur, Redact(err.Error(), c.Secrets))
		return res, &launchError{msg: fmt.Sprintf("could not run \"%s\": %s", line, Redact(err.Error(), c.Secrets)), err: err}
	}

	r.logf("  took %s, code %d\n", dur, res.ExitCode)
	if res.ExitCode != 0 {
		tail := lastLines(Redact(string(res.Stderr), c.Secrets), 20)
		for _, l := range strings.Split(tail, "\n") {
			if l != "" {
				r.logf("  stderr: %s\n", l)
			}
		}
		return res, &ExitError{Cmd: line, Code: res.ExitCode, Stderr: Redact(string(res.Stderr), c.Secrets)}
	}
	return res, nil
}

// launchError is returned when the command could not start. Its text is
// masked; Unwrap returns the original error (exec.ErrNotFound, for example).
type launchError struct {
	msg string
	err error
}

func (e *launchError) Error() string { return e.msg }
func (e *launchError) Unwrap() error { return e.err }

func lastLines(s string, n int) string {
	s = strings.TrimRight(s, "\n")
	lines := strings.Split(s, "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}
