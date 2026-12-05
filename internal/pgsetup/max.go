package pgsetup

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/basalith/basalith/internal/system"
)

// maxReadySeconds is the wait for Postgres after a change of
// max_connections, the one the messages announce; shorter than
// readyTimeout, because this path cuts a running service.
const maxReadySeconds = 60

// maxReadyTimeout is that wait; only the tests shorten it.
var maxReadyTimeout = maxReadySeconds * time.Second

// MaxState says in which state SetMaxConnections leaves Postgres when it
// fails.
type MaxState string

const (
	// MaxUntouched: nothing was changed or restarted.
	MaxUntouched MaxState = "intact"
	// MaxRolledBack: the old file is back and Postgres runs with it.
	MaxRolledBack MaxState = "rolled-back"
	// MaxDown: Postgres is not confirmed running on the old
	// file: it does not answer, or the old file could not be put back
	// (the cause then says whether it runs, and with what value).
	MaxDown MaxState = "down"
	// MaxPoolerPaused: the new value is applied, but PgBouncer, paused for
	// the restart, could not be resumed.
	MaxPoolerPaused MaxState = "pooler-paused"
)

// MaxResult describes a successful max_connections change.
type MaxResult struct {
	// Downtime: measured duration of the outage, from the restart to the reread
	// of the new value.
	Downtime time.Duration
	// Paused: PgBouncer held its clients during the restart (they waited,
	// none was refused).
	Paused bool
}

// MaxError is the failure of SetMaxConnections. Cause and Fix are sentences
// ready to display, without a secret.
type MaxError struct {
	Cause, Fix string
	State      MaxState
	// Downtime: duration of the outage until the end of the rollback;
	// zero if State is MaxUntouched.
	Downtime time.Duration
}

func (e *MaxError) Error() string { return e.Cause }

const reinstallFix = "Run sudo basalith install first."

// SetConnLines replaces the value of the max_connections and work_mem lines of
// conf. Each must be there exactly once (outside comments), otherwise the
// file is not the one Basalith writes: error, and no file returned.
func SetConnLines(conf []byte, maxConnections, workMemMB int) ([]byte, error) {
	want := map[string]string{
		"max_connections": strconv.Itoa(maxConnections),
		"work_mem":        strconv.Itoa(workMemMB) + "MB",
	}
	seen := map[string]int{}
	lines := strings.Split(string(conf), "\n")
	for i, l := range lines {
		k, _, ok := strings.Cut(l, "=")
		k = strings.TrimSpace(k)
		v, known := want[k]
		if !ok || !known {
			continue
		}
		seen[k]++
		lines[i] = k + " = " + v
	}
	for k := range want {
		if seen[k] != 1 {
			return nil, fmt.Errorf("basalith.conf contains %d line(s) %s instead of one", seen[k], k)
		}
	}
	return []byte(strings.Join(lines, "\n")), nil
}

// ConfMax reads the max_connections value of a file accepted by SetConnLines.
func ConfMax(conf []byte) (int, bool) {
	for _, l := range strings.Split(string(conf), "\n") {
		k, v, ok := strings.Cut(l, "=")
		if ok && strings.TrimSpace(k) == "max_connections" {
			n, err := strconv.Atoi(strings.TrimSpace(v))
			return n, err == nil
		}
	}
	return 0, false
}

// confIs says whether basalith.conf holds exactly the settings of want
// (comments and blank lines aside).
func confIs(f system.Files, want []byte) bool {
	cur, err := f.Read(ConfPath)
	return err == nil && bytes.Equal(settingsOnly(cur), settingsOnly(want))
}

// ShowMaxConnections rereads max_connections from the running Postgres.
func ShowMaxConnections(ctx context.Context, r system.Runner) (int, error) {
	res, err := docker(ctx, r, "exec", Container, "psql", "-U", "postgres", "-tAc", "SHOW max_connections")
	if err != nil {
		return 0, fmt.Errorf("reading max_connections: %w", err)
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(res.Stdout)))
	if err != nil {
		return 0, fmt.Errorf("unreadable max_connections: %q", strings.TrimSpace(string(res.Stdout)))
	}
	return n, nil
}

// SetMaxConnections changes max_connections (and work_mem, which depends on it) in
// the existing basalith.conf, without touching the rest, then restarts the
// container and rereads the value. It never recreates the container: if it
// is not running on ImageDigest and t.Port, or if the file is not
// Basalith's, it refuses without touching anything (MaxUntouched).
//
// Any failure after the write puts the old file back byte for byte and
// restarts again, even if ctx is canceled: Postgres never stays
// on a file that prevents it from starting. The error is then a
// *MaxError MaxRolledBack (it runs with the old value) or MaxDown.
//
// p (nil: none) pauses the clients of Postgres just before the restart and
// resumes them once, after the new value is read back or after the
// rollback, even if ctx is canceled. A pause that cannot be obtained puts
// the old file back without restarting (MaxUntouched).
func SetMaxConnections(ctx context.Context, r system.Runner, f system.Files, t Tuning, superPassword string, p Pauser) (MaxResult, error) {
	untouched := func(cause string) (MaxResult, error) {
		return MaxResult{}, &MaxError{Cause: cause, Fix: reinstallFix, State: MaxUntouched}
	}
	const mismatch = "The Postgres container does not match what Basalith installed."
	status, exists, err := inspect(ctx, r)
	if err != nil {
		return MaxResult{}, &MaxError{Cause: err.Error(), Fix: "Run sudo basalith doctor.", State: MaxUntouched}
	}
	if !exists || status != "running" {
		return untouched(mismatch)
	}
	image, err := containerImage(ctx, r)
	if err != nil {
		return MaxResult{}, &MaxError{Cause: err.Error(), Fix: "Run sudo basalith doctor.", State: MaxUntouched}
	}
	if image != ImageDigest {
		return untouched(mismatch)
	}
	port, err := containerPort(ctx, r, superPassword)
	if err != nil {
		return MaxResult{}, &MaxError{Cause: err.Error(), Fix: "Run sudo basalith doctor.", State: MaxUntouched}
	}
	if port != t.Port {
		return untouched(mismatch)
	}

	const edited = "The Postgres configuration file was edited by hand."
	old, err := f.Read(ConfPath)
	if err != nil {
		return untouched(edited)
	}
	conf, err := SetConnLines(old, t.MaxConnections, t.WorkMemMB)
	if err != nil {
		return untouched(edited)
	}
	oldMax, ok := ConfMax(old)
	if !ok {
		return untouched(edited)
	}
	if bytes.Equal(old, conf) {
		if n, err := ShowMaxConnections(ctx, r); err == nil && n == t.MaxConnections {
			return MaxResult{}, nil
		}
	}

	if err := f.Write(ConfPath, conf, 0o644, "root", "root"); err != nil {
		// Write is atomic: the old file should still be there. We
		// check, and rewrite it if it is not.
		if !confIs(f, old) {
			if werr := f.Write(ConfPath, old, 0o644, "root", "root"); werr != nil || !confIs(f, old) {
				return MaxResult{}, &MaxError{
					Cause: "Writing basalith.conf failed (" + err.Error() +
						"), and the old file could not be put back: Postgres still runs, but its next start is not guaranteed.",
					Fix:   "Run sudo basalith install to rewrite the file, then sudo basalith doctor.",
					State: MaxDown,
				}
			}
		}
		return MaxResult{}, &MaxError{
			Cause: "Writing basalith.conf failed: " + err.Error(),
			Fix:   "Run sudo basalith doctor.",
			State: MaxUntouched,
		}
	}

	// The requests wait from the PAUSE on: the clock starts before it.
	down := time.Now()
	var resume func(context.Context) error
	if p != nil {
		rs, perr := p.Pause(ctx)
		if perr != nil {
			if werr := f.Write(ConfPath, old, 0o644, "root", "root"); werr != nil || !confIs(f, old) {
				return MaxResult{}, &MaxError{
					Cause: "PgBouncer could not be paused, and the old basalith.conf could not be put back: Postgres still runs, but its next start is not guaranteed.",
					Fix:   "Run sudo basalith install to rewrite the file, then sudo basalith doctor.",
					State: MaxDown,
				}
			}
			cause, fix := "The change to max_connections was interrupted before the restart.", "Nothing was changed."
			var se *StartError
			if errors.As(pauseFailure(ctx, perr), &se) {
				cause, fix = se.Cause, se.Fix
			}
			return MaxResult{}, &MaxError{Cause: cause, Fix: fix, State: MaxUntouched}
		}
		resume = rs
	}
	res, err := restartMax(ctx, r, f, t, superPassword, old, oldMax, down)
	if resume == nil {
		return res, err
	}
	rerr := resume(context.WithoutCancel(ctx))
	switch {
	case rerr == nil:
		res.Paused = err == nil
		return res, err
	case err == nil:
		return res, &MaxError{
			Cause:    fmt.Sprintf("Postgres runs with max_connections = %d, but %s", t.MaxConnections, strings.TrimSuffix(rerr.Error(), ".")),
			Fix:      resumeFix,
			State:    MaxPoolerPaused,
			Downtime: res.Downtime,
		}
	default:
		var me *MaxError
		if errors.As(err, &me) {
			me.Fix += " " + strings.TrimSuffix(rerr.Error(), ".") + ": " + resumeFix
		}
		return res, err
	}
}

// restartMax restarts Postgres on the file just written and rereads the
// value; any failure rolls back (see SetMaxConnections).
func restartMax(ctx context.Context, r system.Runner, f system.Files, t Tuning, superPassword string, old []byte, oldMax int, down time.Time) (MaxResult, error) {
	cause := ""
	interrupted := func(during string) string {
		return fmt.Sprintf("The change to max_connections = %d was interrupted during %s", t.MaxConnections, during)
	}
	if _, err := docker(ctx, r, "restart", Container); err != nil {
		cause = fmt.Sprintf("The Postgres restart failed with max_connections = %d", t.MaxConnections)
		if ctx.Err() != nil {
			cause = interrupted("the Postgres restart")
		}
	} else if err := waitReadyFor(ctx, r, maxReadyTimeout); err != nil {
		if ctx.Err() != nil {
			cause = interrupted("the wait for Postgres")
		} else if errors.Is(err, errStopped) {
			cause = fmt.Sprintf("Postgres does not start with max_connections = %d", t.MaxConnections)
		} else {
			cause = fmt.Sprintf("Postgres did not come back within %d s with max_connections = %d", maxReadySeconds, t.MaxConnections)
		}
	} else if n, err := ShowMaxConnections(ctx, r); err != nil {
		cause = "Postgres came back, but max_connections could not be reread"
		if ctx.Err() != nil {
			cause = interrupted("rereading max_connections")
		}
	} else if n != t.MaxConnections {
		cause = fmt.Sprintf("Postgres came back with max_connections = %d instead of %d", n, t.MaxConnections)
	} else {
		return MaxResult{Downtime: time.Since(down)}, nil
	}
	return MaxResult{}, rollbackMax(context.WithoutCancel(ctx), r, f, superPassword, old, oldMax, cause, down)
}

// rollbackMax puts the old file back, restarts and waits for Postgres. The
// log is read before, while it still talks about the failure.
func rollbackMax(ctx context.Context, r system.Runner, f system.Files, superPassword string, old []byte, oldMax int, cause string, down time.Time) error {
	logs := ""
	var se *StartError
	if errors.As(diagnose(ctx, r, errors.New(cause)), &se) {
		logs = se.Fix
		// A value that Postgres refuses stops the start before the
		// log collector: the error is only in the output of the
		// container. Only the severity and the message line are
		// kept, cleaned and without the password.
		if !strings.Contains(logs, lastErrors) {
			res, _ := docker(ctx, r, "logs", "--tail", "30", Container)
			out := system.Redact(string(res.Stdout)+"\n"+string(res.Stderr), []string{superPassword})
			if entries := stderrTail(out); entries != "" {
				logs += lastErrors + entries
			}
		}
	}
	downFix := "Run sudo docker logs " + Container + " to see the cause, then sudo basalith doctor."
	if i := strings.Index(logs, lastErrors); i >= 0 {
		downFix += logs[i:]
	}
	if err := f.Write(ConfPath, old, 0o644, "root", "root"); err != nil {
		// No restart on a file that is not the old one: the
		// cause says in which state Postgres was left.
		state := "Postgres does not answer"
		if st, ok, _ := inspect(ctx, r); ok && st == "running" {
			state = "Postgres runs with the new file (max_connections unknown)"
			if n, serr := ShowMaxConnections(ctx, r); serr == nil {
				state = fmt.Sprintf("Postgres runs with the new file (max_connections = %d)", n)
			}
		}
		return &MaxError{
			Cause:    "The old basalith.conf could not be put back (" + err.Error() + ") after the failure: " + cause + ". " + state + ".",
			Fix:      "Run sudo basalith install to rewrite the file, then sudo basalith doctor.",
			State:    MaxDown,
			Downtime: time.Since(down),
		}
	}
	if _, err := docker(ctx, r, "restart", Container); err != nil {
		return &MaxError{
			Cause:    fmt.Sprintf("Postgres does not restart: %s, and the restart with the old value (%d) failed.", cause, oldMax),
			Fix:      downFix,
			State:    MaxDown,
			Downtime: time.Since(down),
		}
	}
	if err := waitReadyFor(ctx, r, maxReadyTimeout); err != nil {
		return &MaxError{
			Cause:    fmt.Sprintf("Postgres does not restart: %s, and it did not come back with the old value (%d).", cause, oldMax),
			Fix:      downFix,
			State:    MaxDown,
			Downtime: time.Since(down),
		}
	}
	fix := "Postgres runs, max_connections could not be reread."
	if n, err := ShowMaxConnections(ctx, r); err == nil && n == oldMax {
		fix = fmt.Sprintf("Postgres runs with the old value (%d).", n)
	} else if err == nil {
		fix = fmt.Sprintf("Postgres runs with max_connections = %d.", n)
	}
	if logs != "" {
		fix += " " + logs
	}
	return &MaxError{Cause: cause, Fix: fix, State: MaxRolledBack, Downtime: time.Since(down)}
}

// stderrSevRe recognizes a line that starts with a severity, alone or
// after the postmaster prefix ("2026-11-17 10:00:00.123 UTC [1]",
// possibly followed by "user@database").
var stderrSevRe = regexp.MustCompile(`^(?:\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}(?:\.\d+)? \S+ \[\d+\] (?:\S*@\S* )?)?(WARNING|ERROR|FATAL|PANIC):\s+`)

// stderrSkip: lines never kept, even if they mention a severity.
var stderrSkip = []string{"STATEMENT:", "DETAIL:", "HINT:", "CONTEXT:"}

// stderrProg is the prefix of the errors that the postmaster writes itself on
// its error output, before logging is in place (a refused
// value, like max_connections under superuser_reserved_connections).
const stderrProg = "postgres: "

// stderrTail returns, like logTail, the severity and message of the last
// lines of level WARNING or higher of the container output, and the errors
// written by the postmaster before its logging (DETAIL, HINT and
// STATEMENT are on other lines, so never kept).
func stderrTail(logs string) string {
	var out []string
	for _, line := range strings.Split(logs, "\n") {
		if slices.ContainsFunc(stderrSkip, func(k string) bool { return strings.Contains(line, k) }) {
			continue
		}
		var sev, msg string
		if loc := stderrSevRe.FindStringSubmatchIndex(line); loc != nil {
			sev, msg = line[loc[2]:loc[3]], line[loc[1]:]
		} else if m, ok := strings.CutPrefix(line, stderrProg); ok {
			sev, msg = "postgres", m
		} else {
			continue
		}
		m := strings.Join(strings.Fields(printable(msg)), " ")
		if m == "" {
			continue
		}
		if len(m) > logTailMsgMax {
			m = strings.ToValidUTF8(m[:logTailMsgMax], "") + "…"
		}
		out = append(out, sev+": "+m)
	}
	if len(out) > logTailEntries {
		out = out[len(out)-logTailEntries:]
	}
	return strings.Join(out, "; ")
}
