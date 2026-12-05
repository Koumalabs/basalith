// Package explorer reads a project's catalog and, later, its data,
// always under the project's role.
package explorer

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/basalith/basalith/internal/engine"
)

// ErrNotFound: the requested schema or table does not exist.
var ErrNotFound = errors.New("schema or table not found")

// ErrBusy: the explorer's role has reached its connection limit (engine.ExplorerConnLimit).
var ErrBusy = fmt.Errorf("Too many explorer queries are running on this project (%d at most). Wait for one to finish, or stop it, then try again.", engine.ExplorerConnLimit)

// ErrServerFull: Postgres has reached max_connections.
var ErrServerFull = errors.New("Postgres has reached its maximum number of connections (max_connections): no new connection is possible for now. Check the server page, or close connections from your applications, then try again.")

// catalogTimeout bounds each catalog read.
const catalogTimeout = 10 * time.Second

// closeTimeout bounds closing a connection, even if the HTTP request is canceled.
const closeTimeout = 5 * time.Second

// Explorer opens one connection per request, under the project's role.
type Explorer struct {
	// Connect is (*engine.Engine).ConnectProject in production.
	Connect func(ctx context.Context, project string, timeout time.Duration) (*pgx.Conn, error)

	// editorTimeout: statement_timeout of the SQL editor; zero means
	// defaultEditorTimeout. Tests reduce it.
	editorTimeout time.Duration

	// Terminate stops session pid when the cancellation was not enough;
	// (*engine.Engine).TerminateBackend in production. Nil: no forced stop.
	Terminate func(ctx context.Context, project string, pid int) error

	// Invalidate tells the engine that the project's structure may have changed
	// ((*engine.Engine).InvalidateTableCount in production). Nil: no effect.
	Invalidate func(project string)

	// cancelGrace: delay left to the cancellation before the forced stop; zero
	// means defaultCancelGrace. Tests reduce it.
	cancelGrace time.Duration
}

// New returns an Explorer wired to the engine.
func New(e *engine.Engine) *Explorer {
	return &Explorer{Connect: e.ConnectProject, Terminate: e.TerminateBackend, Invalidate: e.InvalidateTableCount}
}

// catalogSearchPath: search_path of the catalog reads. The project's own
// (which its role chooses) could put public before pg_catalog and hide
// a system operator or function there: the read would then run the
// project's code.
const catalogSearchPath = "SET search_path = pg_catalog, pg_temp"

// with opens the connection, pins search_path, runs fn, then closes the connection.
func (x *Explorer) with(ctx context.Context, project string, fn func(*pgx.Conn) error) error {
	return x.open(ctx, project, catalogTimeout, true, fn)
}

// open opens the connection with this statement_timeout, pins search_path to the
// catalog if pin, runs fn, then closes the connection. Without pin, the session
// keeps the project's default search_path.
func (x *Explorer) open(ctx context.Context, project string, timeout time.Duration, pin bool, fn func(*pgx.Conn) error) error {
	c, err := x.Connect(ctx, project, timeout)
	if errors.Is(err, engine.ErrExplorerBusy) {
		return ErrBusy
	}
	if errors.Is(err, engine.ErrServerFull) {
		return ErrServerFull
	}
	if err != nil {
		return err
	}
	defer func() {
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), closeTimeout)
		defer cancel()
		_ = c.Close(cctx)
	}()
	if pin {
		if _, err := c.Exec(ctx, catalogSearchPath); err != nil {
			return fmt.Errorf("preparing the catalog read: %w", err)
		}
	}
	return fn(c)
}
