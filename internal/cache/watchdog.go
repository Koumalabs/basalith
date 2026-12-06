package cache

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/valkey-io/valkey-go"
)

// Valkey runs one script at a time on its single thread: a project script
// that loops blocks every database. Past busy-reply-threshold, every other
// command gets BUSY and only SCRIPT KILL or SHUTDOWN NOSAVE get through.

var (
	// ErrBusy stands for Valkey's BUSY answer where no reply exists to carry
	// it (tests); IsBusy recognizes both.
	ErrBusy = errors.New("Valkey is busy running a script (BUSY)")
	// ErrUnkillable: the script already wrote, SCRIPT KILL cannot stop it
	// without leaving half its writes; only SHUTDOWN NOSAVE ends it.
	ErrUnkillable = errors.New("Valkey refused SCRIPT KILL: the script already wrote (UNKILLABLE)")
	// ErrNotBusy: no script was running any more when SCRIPT KILL arrived.
	ErrNotBusy = errors.New("Valkey runs no script (NOTBUSY)")
)

// IsBusy says whether err is Valkey's BUSY answer: a script has run past
// busy-reply-threshold.
func IsBusy(err error) bool { return errors.Is(err, ErrBusy) || hasCode(err, "BUSY") }

// hasCode says whether err is a Valkey error reply starting with this code.
func hasCode(err error, code string) bool {
	var verr *valkey.ValkeyError
	return errors.As(err, &verr) && strings.HasPrefix(verr.Error(), code+" ")
}

// KillScript stops the running script (SCRIPT KILL). It returns ErrUnkillable
// when the script already wrote and ErrNotBusy when none runs any more.
func (a *Admin) KillScript(ctx context.Context) error {
	err := a.do(ctx, "SCRIPT", "KILL").Error()
	switch {
	case err == nil:
		return nil
	case hasCode(err, "UNKILLABLE"):
		return ErrUnkillable
	case hasCode(err, "NOTBUSY"):
		return ErrNotBusy
	}
	return fmt.Errorf("stop the Valkey script: %w", err)
}

// ShutdownNoSave stops Valkey without saving (SHUTDOWN NOSAVE): Docker starts
// the container again (--restart unless-stopped) and the cache starts empty.
// The connection closing is the expected answer; only a refusal from Valkey
// is an error.
func (a *Admin) ShutdownNoSave(ctx context.Context) error {
	err := a.do(ctx, "SHUTDOWN", "NOSAVE").Error()
	var verr *valkey.ValkeyError
	switch {
	case errors.As(err, &verr):
		return fmt.Errorf("stop Valkey (SHUTDOWN NOSAVE): %w", err)
	case err != nil && ctx.Err() != nil:
		return fmt.Errorf("stop Valkey (SHUTDOWN NOSAVE): %w", ctx.Err())
	}
	return nil
}
