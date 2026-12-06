package cache

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"syscall"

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
// Valkey closing the connection is the expected answer and the proof that it
// stopped; any other outcome (a refusal, a timeout, a connection that was
// already closed on this side) is an error: nothing says Valkey restarted.
func (a *Admin) ShutdownNoSave(ctx context.Context) error {
	err := a.do(ctx, "SHUTDOWN", "NOSAVE").Error()
	switch {
	case closedByServer(err):
		return nil
	case err == nil:
		return errors.New("stop Valkey (SHUTDOWN NOSAVE): Valkey answered instead of stopping")
	case ctx.Err() != nil:
		return fmt.Errorf("stop Valkey (SHUTDOWN NOSAVE): %w", ctx.Err())
	}
	return fmt.Errorf("stop Valkey (SHUTDOWN NOSAVE): %w", err)
}

// closedByServer says whether err is the other end closing the connection.
func closedByServer(err error) bool {
	return errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.EPIPE)
}

// DialGuard connects the watchdog to Valkey as basalith-admin on its Unix
// socket. Unlike Dial, it works while a script blocks Valkey: the login is
// accepted then, and only the PING that checks the connection gets BUSY.
// That BUSY proves a live, logged-in connection, the one SCRIPT KILL and
// SHUTDOWN NOSAVE need.
func DialGuard(ctx context.Context, socket, password string) (*Admin, error) {
	return dialGuard(ctx, socket, func(ctx context.Context, d *net.Dialer) (net.Conn, error) {
		return d.DialContext(ctx, "unix", socket)
	}, password)
}

func dialGuard(ctx context.Context, addr string, fn dialFunc, password string) (*Admin, error) {
	return dialWith(ctx, addr, fn, password, true)
}

// Ping checks the connection; IsBusy(err) while a script blocks Valkey.
func (a *Admin) Ping(ctx context.Context) error {
	if err := a.do(ctx, "PING").Error(); err != nil {
		if IsBusy(err) {
			return err
		}
		return fmt.Errorf("ping Valkey: %w", err)
	}
	return nil
}
