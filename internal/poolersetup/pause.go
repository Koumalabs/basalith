package poolersetup

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/basalith/basalith/internal/pgsetup"
	"github.com/basalith/basalith/internal/system"
)

// pauseTimeout: how long PAUSE may wait for the transactions in progress.
// Beyond it, the pause is canceled and Postgres is not touched.
var pauseTimeout = 30 * time.Second

// resumeTimeout: limit of RECONNECT and RESUME, on a context that is never
// canceled (an interrupted update must still resume PgBouncer). It stays
// under the 10 s between SIGTERM and SIGKILL of an interrupted update.
const resumeTimeout = 8 * time.Second

// pauseAtFn is replaced in the tests.
var pauseAtFn = PauseAt

// Pauser pauses the PgBouncer of this server (satisfies pgsetup.Pauser).
type Pauser struct {
	r system.Runner
	f system.Files
}

// NewPauser returns the pauser of the PgBouncer container.
func NewPauser(r system.Runner, f system.Files) *Pauser { return &Pauser{r: r, f: f} }

// Pause pauses PgBouncer through its console. Nothing is paused (resume nil,
// no error) when the container is not running, or when its listening port
// or the pgbouncer_admin password cannot be read, or when the console does
// not answer: Postgres then restarts as without a pooler.
func (p *Pauser) Pause(ctx context.Context) (func(context.Context) error, error) {
	if st, ok, err := inspect(ctx, p.r); err != nil || !ok || st != "running" {
		return nil, nil
	}
	ini, err := p.f.Read(IniPath)
	if err != nil {
		return nil, nil
	}
	port := listenPortOf(ini)
	list, err := p.f.Read(UserlistPath)
	if err != nil {
		return nil, nil
	}
	pw := adminPasswordOf(list)
	if port == 0 || pw == "" {
		return nil, nil
	}
	// In session mode, PAUSE waits for every client to disconnect, which the
	// connection pools of the applications never do.
	if iniValue(ini, "pool_mode") == "session" {
		return nil, nil
	}
	resume, err := pauseAtFn(ctx, adminDSN(port, pw))
	var unreachable *consoleUnreachable
	if errors.As(err, &unreachable) {
		return nil, nil
	}
	return resume, err
}

// consoleUnreachable: the console refused the connection; nothing was paused.
type consoleUnreachable struct{ error }

func (e *consoleUnreachable) Unwrap() error { return e.error }

// BusyClient is a client that kept a server connection during the pause
// (transaction in progress, or a session-mode connection).
type BusyClient struct {
	User, Database, Addr string
	// Since: its last request (when it connected, if PgBouncer does not
	// give it).
	Since time.Time
}

// PauseBlocked: PAUSE did not complete within pauseTimeout. PgBouncer was
// resumed; Postgres must not be touched.
type PauseBlocked struct{ Clients []BusyClient }

// Is makes errors.Is(err, pgsetup.ErrPauseBlocked) true.
func (e *PauseBlocked) Is(target error) bool { return target == pgsetup.ErrPauseBlocked }

// stillPaused: RESUME could not be sent; errors.Is(err,
// pgsetup.ErrStillPaused) is true.
type stillPaused struct{ msg string }

func (e *stillPaused) Error() string        { return "PgBouncer is still paused: " + e.msg }
func (e *stillPaused) Is(target error) bool { return target == pgsetup.ErrStillPaused }

func (e *PauseBlocked) Error() string {
	if len(e.Clients) == 0 {
		return "no busy connection could be listed"
	}
	parts := make([]string, 0, len(e.Clients))
	for _, c := range e.Clients {
		s := c.User + "@" + c.Database + " from " + c.Addr
		if !c.Since.IsZero() {
			s += " since " + c.Since.UTC().Format("2006-01-02 15:04:05 MST")
		}
		parts = append(parts, s)
	}
	return "busy connections: " + strings.Join(parts, "; ")
}

// PauseAt sends PAUSE to the console at adminDSN and waits at most
// pauseTimeout for the server connections to be released. On success, the
// returned resume renews the server connections (RECONNECT), then sends
// RESUME. On timeout or cancel, PgBouncer is resumed before returning:
// *PauseBlocked names the clients that held it. Errors never contain the
// password.
func PauseAt(ctx context.Context, adminDSN string) (func(context.Context) error, error) {
	conn, pw, err := adminConn(ctx, adminDSN)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, &consoleUnreachable{err}
	}
	pctx, cancel := context.WithTimeout(ctx, pauseTimeout)
	_, perr := conn.Exec(pctx, "PAUSE")
	cancel()
	// A pause left by a run killed before its RESUME: this one takes it over.
	if perr == nil || alreadyPaused(perr) {
		// The same connection sends RESUME: a new one could be refused when
		// the waiting clients fill max_client_conn.
		return func(ctx context.Context) error {
			defer conn.Close(context.WithoutCancel(ctx))
			return resumeOn(ctx, conn, pw, adminDSN)
		}, nil
	}
	conn.Close(context.WithoutCancel(ctx))
	// PAUSE may be under way in PgBouncer: whatever happened, it resumes.
	// Interrupted, it resumes at once (the update is killed 10 s later).
	var busy []BusyClient
	var lerr error = errors.New("interrupted")
	if ctx.Err() == nil {
		busy, lerr = busyClients(ctx, adminDSN)
	}
	if rerr := resumeAt(ctx, adminDSN); rerr != nil {
		return nil, fmt.Errorf("PAUSE failed (%s), then %w", scrub(perr, pw), rerr)
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if pctx.Err() == nil {
		return nil, fmt.Errorf("PAUSE: %s", scrub(perr, pw))
	}
	if lerr != nil {
		busy = nil
	}
	return nil, &PauseBlocked{Clients: busy}
}

// alreadyPaused recognizes the refusal of PAUSE by a PgBouncer that is paused:
// "already paused" since 1.26, "already suspended/paused" before. An update
// pauses the PgBouncer that is still running, so both must be known.
func alreadyPaused(err error) bool {
	return strings.Contains(err.Error(), "already paused") || strings.Contains(err.Error(), "already suspended/paused")
}

// resumeOn renews the server connections and resumes PgBouncer on conn,
// the connection that paused it; if that one is gone, on a new one. Its
// context is its own (the caller's may be canceled).
func resumeOn(ctx context.Context, conn *pgx.Conn, pw, adminDSN string) error {
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), resumeTimeout)
	defer cancel()
	// RECONNECT only renews the server connections (those of the Postgres
	// that was stopped); its failure must not keep PgBouncer paused.
	_, _ = conn.Exec(rctx, "RECONNECT")
	err := resumeIfPaused(rctx, conn)
	if err == nil {
		return nil
	}
	if !conn.IsClosed() {
		return &stillPaused{"RESUME: " + scrub(err, pw)}
	}
	return resumeAt(ctx, adminDSN)
}

// resumeIfPaused sends RESUME only when SHOW STATE says PgBouncer is
// paused: RESUME on a PgBouncer that is not paused writes an ERROR line in
// its log, which the console lists as a pooler error.
func resumeIfPaused(ctx context.Context, conn *pgx.Conn) error {
	rows, err := conn.Query(ctx, "SHOW STATE", pgx.QueryExecModeSimpleProtocol)
	if err != nil {
		return err
	}
	paused := false
	for rows.Next() {
		raw := rows.RawValues()
		if len(raw) >= 2 && string(raw[0]) == "paused" {
			paused = string(raw[1]) == "yes"
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	if !paused {
		return nil
	}
	_, err = conn.Exec(ctx, "RESUME")
	return err
}

// resumeAt resumes PgBouncer on a new console connection, on its own
// context (the caller's may be canceled).
func resumeAt(ctx context.Context, adminDSN string) error {
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), resumeTimeout)
	defer cancel()
	conn, pw, err := adminConn(rctx, adminDSN)
	if err != nil {
		return &stillPaused{err.Error()}
	}
	defer conn.Close(rctx)
	_, _ = conn.Exec(rctx, "RECONNECT")
	if err := resumeIfPaused(rctx, conn); err != nil {
		return &stillPaused{"RESUME: " + scrub(err, pw)}
	}
	return nil
}

// Resume resumes PgBouncer through the console at adminDSN if it is paused,
// and does nothing otherwise. Errors never contain the password.
func Resume(ctx context.Context, adminDSN string) error {
	conn, pw, err := adminConn(ctx, adminDSN)
	if err != nil {
		return err
	}
	defer conn.Close(context.WithoutCancel(ctx))
	if err := resumeIfPaused(ctx, conn); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("RESUME: %s", scrub(err, pw))
	}
	return nil
}

// iniValue reads key in the [pgbouncer] settings of an ini ("" if absent).
func iniValue(ini []byte, key string) string {
	for _, l := range strings.Split(string(ini), "\n") {
		k, v, ok := strings.Cut(l, "=")
		if ok && strings.TrimSpace(k) == key {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// busyClients lists the clients linked to a server connection (SHOW CLIENTS,
// state active and a link), except the console's own.
func busyClients(ctx context.Context, adminDSN string) ([]BusyClient, error) {
	lctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), resumeTimeout)
	defer cancel()
	conn, pw, err := adminConn(lctx, adminDSN)
	if err != nil {
		return nil, err
	}
	defer conn.Close(lctx)
	rows, err := conn.Query(lctx, "SHOW CLIENTS", pgx.QueryExecModeSimpleProtocol)
	if err != nil {
		return nil, fmt.Errorf("SHOW CLIENTS: %s", scrub(err, pw))
	}
	defer rows.Close()
	col := map[string]int{}
	for i, fd := range rows.FieldDescriptions() {
		col[fd.Name] = i
	}
	get := func(raw [][]byte, name string) string {
		if i, ok := col[name]; ok && i < len(raw) {
			return string(raw[i])
		}
		return ""
	}
	var out []BusyClient
	for rows.Next() {
		raw := rows.RawValues()
		if get(raw, "database") == "pgbouncer" || get(raw, "state") != "active" || get(raw, "link") == "" {
			continue
		}
		// request_time: the last request of the client, the start of what holds
		// the pause for one idle in transaction; connect_time is often days old.
		at := get(raw, "request_time")
		if at == "" {
			at = get(raw, "connect_time")
		}
		since, _ := time.Parse("2006-01-02 15:04:05 MST", at)
		out = append(out, BusyClient{
			User:     get(raw, "user"),
			Database: get(raw, "database"),
			Addr:     get(raw, "addr"),
			Since:    since,
		})
	}
	return out, rows.Err()
}

var _ pgsetup.Pauser = (*Pauser)(nil)
