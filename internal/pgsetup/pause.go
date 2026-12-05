package pgsetup

import (
	"context"
	"errors"
)

// Pauser holds the clients of Postgres while it restarts (PgBouncer in
// pause): their queries wait instead of failing.
type Pauser interface {
	// Pause returns resume == nil when nothing was paused (no pooler
	// running). When it returns a resume function, the caller must call it
	// exactly once, whatever happens next.
	Pause(ctx context.Context) (resume func(context.Context) error, err error)
}

// The errors of a Pauser are matched with errors.Is against these.
var (
	// ErrPauseBlocked: busy clients kept the pause from completing; the
	// pauser released it.
	ErrPauseBlocked = errors.New("pause blocked by busy clients")
	// ErrStillPaused: the pauser could not release the pause.
	ErrStillPaused = errors.New("PgBouncer is still paused")
)
