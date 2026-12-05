package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/basalith/basalith/internal/upgrade"
)

// SkippedLine is the line for a timer run skipped because another
// Basalith command holds the common lock (cert renew, alerts check).
const SkippedLine = "Run skipped: another Basalith command is running (lock " + upgrade.LockPath + "); the next timer run will do the work."

// CertReloadWait bounds the lock wait of "cert reload": started by the
// certbot hook, it must not fail because of a command of a few
// seconds, otherwise the renewed certificate would not be reloaded.
const CertReloadWait = 2 * time.Minute

// errSkipped: the timer run is skipped (SkippedLine already written).
var errSkipped = errors.New("run skipped")

// takeLock takes the common lock, waiting at most wait. Held: with
// skip and started by the timer, the SkippedLine line is written and
// errSkipped returned (the command exits with code 0); otherwise a refusal
// (upgrade.ErrBusy).
func takeLock(ctx context.Context, deps Deps, out io.Writer, wait time.Duration, skip bool) (func(), error) {
	if deps.Lock == nil {
		return func() {}, nil
	}
	unlock, err := deps.Lock(ctx, wait)
	if err == nil {
		return unlock, nil
	}
	return nil, lockRefusal(deps, out, err, skip)
}

// lockRefusal returns what a command does when the common lock is held
// (see takeLock).
func lockRefusal(deps Deps, out io.Writer, err error, skip bool) error {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		// Stopped by a signal while waiting: nothing has started.
		return &ExitError{Code: 130, Msg: "Interrupted: nothing was changed."}
	}
	if !errors.Is(err, upgrade.ErrBusy) {
		return &ExitError{Code: 1, Msg: "Error: " + err.Error()}
	}
	if skip && deps.FromTimer != nil && deps.FromTimer() {
		fmt.Fprintln(out, SkippedLine)
		return errSkipped
	}
	return &ExitError{Code: 1, Msg: upgrade.ErrBusy.Error()}
}

// skipped converts errSkipped into a normal exit (code 0).
func skipped(err error) error {
	if errors.Is(err, errSkipped) {
		return nil
	}
	return err
}
