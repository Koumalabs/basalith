package cli

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/syslog"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/basalith/basalith/internal/config"
	"github.com/basalith/basalith/internal/install"
	"github.com/basalith/basalith/internal/poolsettings"
	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/units"
	"github.com/basalith/basalith/internal/upgrade"
)

// PoolService: the connection pool settings on the machine (*install.Installer).
// Show reads the values in effect; Apply applies a change
// (Installer.ApplyPool), with the common lock held by the caller.
type PoolService interface {
	Show(ctx context.Context) (PoolShow, error)
	Apply(ctx context.Context, ch install.PoolChange) poolsettings.Result
}

// PoolShow: the five settings in effect (pgbouncer.ini and the Postgres
// basalith.conf), and for each key of config.PoolKeys() whether it is written in
// basalith.conf (otherwise: the default value).
type PoolShow struct {
	Values   poolsettings.Values
	FromFile map[string]bool
	// Digests: the fingerprints of the files read; "pool set" passes them to
	// Apply, which refuses if they changed in the meantime (by the console).
	Digests poolsettings.Digests
}

// PoolRequests is what "basalith pool request" needs on top of the
// pool service: Files carries the requests directory and the result,
// Owner is the uid of basalith (the console), the only accepted submitter.
type PoolRequests struct {
	Files system.Files
	Owner uint32
}

// PoolShowFrom reads the settings in effect (poolsettings.ReadCurrent) and, in
// basalith.conf, which pool keys are written there. basalith.conf missing:
// everything comes from the defaults; unreadable: error.
func PoolShowFrom(f system.Files) (PoolShow, error) {
	cur, err := poolsettings.ReadCurrent(f)
	if err != nil {
		return PoolShow{}, err
	}
	from := map[string]bool{}
	raw, err := f.Read(config.DefaultFile)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return PoolShow{}, fmt.Errorf("reading %s: %w", config.DefaultFile, err)
	}
	conf := map[string]string{}
	if err == nil {
		if conf, err = config.ParseFile(bytes.NewReader(raw)); err != nil {
			return PoolShow{}, fmt.Errorf("%s: %w", config.DefaultFile, err)
		}
	}
	for _, k := range config.PoolKeys() {
		_, ok := conf[k]
		from[k] = ok
	}
	return PoolShow{Values: cur.Values, FromFile: from, Digests: cur.Digests}, nil
}

// poolOption: one setting, in the order of the page, with its "pool set"
// option.
type poolOption struct {
	key, label, flag string
	get              func(poolsettings.Values) string
}

var poolOptions = []poolOption{
	{config.KeyPoolSize, "Pool size", "size", func(v poolsettings.Values) string { return strconv.Itoa(v.PoolSize) }},
	{config.KeyPoolReserve, "Reserve", "reserve", func(v poolsettings.Values) string { return strconv.Itoa(v.Reserve) }},
	{config.KeyPoolMode, "Mode", "mode", func(v poolsettings.Values) string { return v.Mode }},
	{config.KeyPoolClients, "Max clients", "clients", func(v poolsettings.Values) string { return strconv.Itoa(v.MaxClients) }},
	{config.KeyPGMaxConnections, "Postgres maximum", "max-connections", func(v poolsettings.Values) string { return strconv.Itoa(v.MaxConnections) }},
}

const (
	poolNoOption = "Error: nothing to change: give at least one option (--size, --reserve, --mode, --clients, --max-connections)"
	poolRestart  = "Postgres will restart: all databases will be cut off for a few seconds."
	// poolRestartHeld: in transaction mode, PgBouncer holds the requests
	// during the restart (install.Pool, Result.Held).
	poolRestartHeld = "Postgres will restart: requests through PgBouncer wait a few seconds, none is refused."
	poolCancel      = "Canceled: nothing was changed."
)

// openPoolJournal opens the system log of "pool set" (tag
// basalith-pool); nil if it does not open (nothing is written to it). Replaced
// by the tests.
var openPoolJournal = func() io.WriteCloser {
	w, err := syslog.New(syslog.LOG_NOTICE|syslog.LOG_DAEMON, "basalith-pool")
	if err != nil {
		return nil
	}
	return w
}

func newPoolCommand(deps Deps) *cobra.Command {
	cmd := &cobra.Command{Use: "pool", Short: "View or change the connection pool settings (PgBouncer and the Postgres maximum)"}
	open := func(sub string) (PoolService, func(), error) {
		if deps.IsRoot != nil && !deps.IsRoot() {
			return nil, nil, &ExitError{Code: 1, Msg: "Error: run the command with sudo: sudo basalith pool " + sub}
		}
		if deps.Pool == nil {
			return nil, nil, &ExitError{Code: 1, Msg: "Error: pool settings are not available"}
		}
		svc, cleanup, err := deps.Pool()
		if err != nil {
			if cleanup != nil {
				cleanup()
			}
			return nil, nil, &ExitError{Code: 1, Msg: "Error: " + err.Error()}
		}
		if cleanup == nil {
			cleanup = func() {}
		}
		return svc, cleanup, nil
	}
	show := &cobra.Command{
		Use:   "show",
		Short: "Show the connection pool settings and where they come from",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			svc, cleanup, err := open("show")
			if err != nil {
				return err
			}
			defer cleanup()
			s, err := svc.Show(cmd.Context())
			if err != nil {
				return &ExitError{Code: 1, Msg: "Error: " + err.Error()}
			}
			out := cmd.OutOrStdout()
			for _, o := range poolOptions {
				from := "default"
				if s.FromFile[o.key] {
					from = "basalith.conf"
				}
				fmt.Fprintf(out, "%s: %s (%s)\n", o.label, o.get(s.Values), from)
			}
			return nil
		},
	}
	cmd.AddCommand(show, newPoolSetCommand(deps, open), newPoolRequestCommand(deps))
	return cmd
}

type poolSetFlags struct {
	yes                              bool
	size, reserve, clients, maxConns int
	mode                             string
}

func newPoolSetCommand(deps Deps, open func(string) (PoolService, func(), error)) *cobra.Command {
	var fl poolSetFlags
	cmd := &cobra.Command{
		Use:   "set",
		Short: "Change the connection pool settings",
		Long: "Change the connection pool settings. The four PgBouncer settings are reloaded without a cut;\n" +
			"the Postgres maximum (--max-connections) restarts Postgres. In transaction mode, requests through\n" +
			"PgBouncer wait a few seconds and none is refused; in session mode, all databases are cut off for a few seconds.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runPoolSet(cmd, deps, open, fl)
		},
	}
	f := cmd.Flags()
	f.IntVar(&fl.size, "size", 0, "pool size, for each database")
	f.IntVar(&fl.reserve, "reserve", 0, "reserve, for each database")
	f.StringVar(&fl.mode, "mode", "", "pool mode: transaction or session")
	f.IntVar(&fl.clients, "clients", 0, "max clients, for the whole server")
	f.IntVar(&fl.maxConns, "max-connections", 0, "Postgres maximum (restarts Postgres)")
	f.BoolVar(&fl.yes, "yes", false, "do not ask for confirmation")
	return cmd
}

func runPoolSet(cmd *cobra.Command, deps Deps, open func(string) (PoolService, func(), error), fl poolSetFlags) error {
	flags := cmd.Flags()
	changed := false
	for _, o := range poolOptions {
		changed = changed || flags.Changed(o.flag)
	}
	if !changed {
		return &ExitError{Code: 1, Msg: poolNoOption}
	}
	svc, cleanup, err := open("set")
	if err != nil {
		return err
	}
	defer cleanup()
	ctx := cmd.Context()
	out := cmd.OutOrStdout()
	s, err := svc.Show(ctx)
	if err != nil {
		return &ExitError{Code: 1, Msg: "Error: " + err.Error()}
	}
	before, want := s.Values, s.Values
	if flags.Changed("size") {
		want.PoolSize = fl.size
	}
	if flags.Changed("reserve") {
		want.Reserve = fl.reserve
	}
	if flags.Changed("mode") {
		want.Mode = strings.TrimSpace(fl.mode)
	}
	if flags.Changed("clients") {
		want.MaxClients = fl.clients
	}
	restart := flags.Changed("max-connections")
	if restart {
		want.MaxConnections = fl.maxConns
	}
	// Limits, mode and "nothing to change" show before the question: without
	// the databases (empty Usage), Validate refuses only for them. The budget is
	// checked by Apply, under the lock.
	if err := poolsettings.Validate(before, want, poolsettings.Usage{}); err != nil {
		return &ExitError{Code: 1, Msg: "Error: " + err.Error()}
	}

	fmt.Fprintf(out, "%-22s%-14s%s\n", "Setting", "Before", "After")
	for _, o := range poolOptions {
		fmt.Fprintf(out, "%-22s%-14s%s\n", o.label, o.get(before), o.get(want))
	}
	fmt.Fprintln(out)
	if restart {
		fmt.Fprintln(out, restartWarning(before, want))
	}
	if !fl.yes {
		fmt.Fprint(out, "Continue? [y/N] ")
		line, err := readAnswer(out, bufio.NewReader(cmd.InOrStdin()))
		if err != nil {
			return err
		}
		switch strings.ToLower(line) {
		case "y", "yes":
		default:
			return &ExitError{Code: 1, Msg: poolCancel}
		}
	}

	unlock, err := takeLock(ctx, deps, out, 0, false)
	if err != nil {
		return err
	}
	defer unlock()
	// The fingerprints of what was shown: a change made in the meantime
	// by the console is not silently overwritten.
	digests := s.Digests
	ch := install.PoolChange{Source: poolsettings.SourceCommand, Want: want, Digests: &digests, Restart: restart}
	if j := openPoolJournal(); j != nil {
		defer j.Close()
		ch.Log = j
	}
	res := svc.Apply(ctx, ch)
	if res.State != poolsettings.StateApplied {
		if ctx.Err() != nil {
			return &ExitError{Code: 130, Msg: "Interrupted: " + res.Message + " Run \"sudo basalith pool show\" to see the real state."}
		}
		return &ExitError{Code: 1, Msg: "Error: " + res.Message}
	}
	fmt.Fprintln(out, res.Message+".")
	return nil
}

func newPoolRequestCommand(deps Deps) *cobra.Command {
	return &cobra.Command{
		Use:    "request",
		Short:  "Apply the requests left by the console (.path unit)",
		Hidden: true,
		Args:   cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if deps.IsRoot != nil && !deps.IsRoot() {
				return &ExitError{Code: 1, Msg: "Error: run the command with sudo: sudo basalith pool request"}
			}
			if deps.PoolRequests == nil {
				return &ExitError{Code: 1, Msg: "Error: console requests are not available"}
			}
			d, err := deps.PoolRequests()
			if err != nil {
				return &ExitError{Code: 1, Msg: "Error: " + err.Error()}
			}
			return runPoolRequests(cmd, deps, d)
		},
	}
}

// poolBusy: the common lock stays held; for the pool, it can also be
// a "sudo basalith pool set".
const poolBusy = "busy: another Basalith operation (install, update or setting) is running, try again in a few minutes"

// poolLockFailure is lockFailure for "pool request".
func poolLockFailure(err error) string {
	if errors.Is(err, upgrade.ErrBusy) {
		return poolBusy
	}
	return lockFailure(err, units.PoolRequestService)
}

// poolRequestRun applies the pool setting requests, one by one.
type poolRequestRun struct {
	deps    Deps
	d       PoolRequests
	log     io.Writer
	reader  spoolReader
	lockMsg string

	svc         PoolService
	svcErr      error
	svcOpened   bool
	svcCleanup  func()
	writeFailed bool
	// restarted: an Apply restarted Postgres (or tried to); the directory
	// is not read again in this run.
	restarted bool
}

// runPoolRequests is "alerts request" for the pool: each request of the
// directory is read through its descriptor and removed right away, the stale ones (older
// than poolsettings.MaxRequestAge) discarded without a result; then, under the
// common lock taken once (waiting requestLockWait at most), the
// others are applied by date, one by one, through PoolService.Apply; the
// directory is read again under the lock until it is found empty (requestMaxPasses
// at most), except after an Apply that restarted Postgres. Lock not taken: each request gets a refusal, nothing is
// applied. The log (error output: the unit's) receives the line
// of each change. Code 0, unless a result could not be written.
func runPoolRequests(cmd *cobra.Command, deps Deps, d PoolRequests) error {
	r := &poolRequestRun{deps: deps, d: d, log: cmd.ErrOrStderr()}
	spool := openSpool(d.Files, units.PoolSpool, r.log)
	if spool == nil {
		return nil
	}
	defer spool.Close()
	r.reader = spoolReader{spool: spool, owner: d.Owner, maxSize: poolsettings.MaxRequestSize,
		maxAge: poolsettings.MaxRequestAge, now: deps.now, log: r.log}
	live := r.live()
	if len(live) == 0 {
		return nil
	}
	ctx := cmd.Context()
	unlock, err := func() (func(), error) {
		if deps.Lock == nil {
			return func() {}, nil
		}
		return deps.Lock(ctx, requestLockWait)
	}()
	if err != nil {
		r.lockMsg = poolLockFailure(err)
		fmt.Fprintln(r.log, "Common lock not taken: "+err.Error())
	} else {
		defer unlock()
	}
	defer func() {
		if r.svcCleanup != nil {
			r.svcCleanup()
		}
	}()
	// After a Postgres restart, the directory is not read again: the .path
	// unit restarts the service for the requests that arrived in the meantime, and
	// two restarts (up to several minutes each on failure) do not
	// chain under the same TimeoutStartSec.
	reread := func() []pendingRequest {
		if r.restarted {
			if r.reader.waiting() {
				fmt.Fprintln(r.log, "Postgres restarted: the following requests wait for the next trigger")
			}
			return nil
		}
		return r.live()
	}
	r.reader.drain(live, reread, func(p pendingRequest) {
		if !r.expired(p) {
			r.handle(ctx, p)
		}
	})
	if r.writeFailed {
		return &ExitError{Code: 1, Msg: "Error: the result of a request could not be written to " + poolsettings.ResultPath}
	}
	return nil
}

// live: the requests of the directory (read and removed), without the stale ones.
func (r *poolRequestRun) live() []pendingRequest {
	pending := r.reader.collect()
	live := pending[:0]
	for _, p := range pending {
		if !r.expired(p) {
			live = append(live, p)
		}
	}
	return live
}

// expired: the request is older than poolsettings.MaxRequestAge; it is
// discarded without a result.
func (r *poolRequestRun) expired(p pendingRequest) bool {
	if r.deps.now().Sub(p.at) <= poolsettings.MaxRequestAge {
		return false
	}
	fmt.Fprintln(r.log, "Request "+shortID(p.id)+": too old (more than 2 minutes), ignored")
	return true
}

// handle applies a request; a refusal before Apply (unreadable request,
// lock not taken, installer not available) is written here, the rest by
// Apply.
func (r *poolRequestRun) handle(ctx context.Context, p pendingRequest) {
	req, err := poolsettings.ParseRequest(p.raw, r.deps.now())
	if err != nil {
		fmt.Fprintln(r.log, "Request "+shortID(p.id)+" refused: "+err.Error())
		if p.id != "" {
			r.refuse(p.id, poolsettings.StateRefused, err.Error())
		}
		return
	}
	if r.lockMsg != "" {
		fmt.Fprintln(r.log, "Request "+shortID(req.ID)+" refused: "+r.lockMsg)
		r.refuse(req.ID, poolsettings.StateRefused, r.lockMsg)
		return
	}
	if !r.svcOpened {
		r.svcOpened = true
		if r.deps.Pool == nil {
			r.svcErr = errors.New("pool settings are not available")
		} else {
			r.svc, r.svcCleanup, r.svcErr = r.deps.Pool()
		}
	}
	if r.svcErr != nil {
		fmt.Fprintln(r.log, "Request "+shortID(req.ID)+": installer not available: "+r.svcErr.Error())
		r.refuse(req.ID, poolsettings.StateFailed, "Basalith could not prepare the change, nothing was changed: see \"sudo journalctl -u "+strings.TrimSuffix(units.PoolRequestService, ".service")+"\"")
		return
	}
	digests := req.Digests
	res := r.svc.Apply(ctx, install.PoolChange{ID: req.ID, Source: poolsettings.SourceConsole, At: req.At, Want: req.Want,
		Digests: &digests, Restart: req.Restart, Log: r.log})
	if res.Restart {
		r.restarted = true
	}
	// Apply writes the final result itself and does not say whether it failed:
	// read back, it must be this one, otherwise the console would never see the end.
	if got, ok, err := poolsettings.ReadResult(r.d.Files); err != nil || !ok ||
		got.ID != res.ID || got.State != res.State || !got.At.Equal(res.At) {
		r.writeFailed = true
		fmt.Fprintln(r.log, "Error: result of request "+shortID(req.ID)+" not written to "+poolsettings.ResultPath)
	}
}

// refuse writes the result of a request stopped before Apply.
func (r *poolRequestRun) refuse(id string, st poolsettings.State, msg string) {
	now := r.deps.now().UTC().Round(0)
	res := poolsettings.Result{ID: id, Source: poolsettings.SourceConsole, State: st, Message: msg, Started: now, At: now}
	if err := poolsettings.WriteResult(r.d.Files, res); err != nil {
		r.writeFailed = true
		fmt.Fprintln(r.log, "Error: result of request "+shortID(id)+" not written: "+err.Error())
	}
}

// restartWarning is the warning shown before a Postgres restart. The mode
// that counts is PgBouncer's at the restart: a higher maximum restarts
// Postgres before PgBouncer takes the new settings, a lower one after
// (install.Pool).
func restartWarning(before, want poolsettings.Values) string {
	mode := want.Mode
	if want.MaxConnections > before.MaxConnections {
		mode = before.Mode
	}
	if mode == "transaction" {
		return poolRestartHeld
	}
	return poolRestart
}
