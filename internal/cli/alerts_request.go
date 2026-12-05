package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/basalith/basalith/internal/alerts"
	"github.com/basalith/basalith/internal/install"
	"github.com/basalith/basalith/internal/modules"
	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/units"
	"github.com/basalith/basalith/internal/upgrade"
)

// Requests is what "basalith alerts request" needs on top of the
// alerts service.
type Requests struct {
	// Files: the requests directory (alerts.SpoolDir) and the result
	// (alerts.ResultPath).
	Files system.Files
	// Owner: the uid of the basalith user (the console), the only accepted
	// submitter.
	Owner uint32
	// Modules prepares the modules service without its own lock: the
	// command already holds the common lock, which ApplyModule would see
	// refused if it took it again. The returned function closes the log.
	Modules func() (ModuleService, func(), error)
}

const (
	// requestLockWait bounds the wait for the common lock by a request.
	requestLockWait = 10 * time.Second
	// requestMaxPasses bounds the re-reads of the directory under the lock.
	requestMaxPasses = 50
	requestBusy      = "busy: an update or an install is running, try again in a few minutes"
)

// requestRun applies the requests of one run, one by one.
type requestRun struct {
	deps    Deps
	svc     AlertsService
	d       Requests
	log     io.Writer
	lockMsg string // common lock refused: the reason, for each request
	// spool: the requests directories, opened and verified once;
	// everything goes through their descriptors, never through their path.
	spool *units.Spool
	// reader reads the requests directory (spool).
	reader spoolReader

	mods        ModuleService
	modsErr     error
	modsOpened  bool
	modsCleanup func()
	writeFailed bool
}

// runRequests reads each request of the directory (removed as soon as read, successful
// or not), discards the stale ones without doing anything, then, under the common lock
// taken only once, applies the others in the order of their date through the
// paths of "alerts configure|remove" and "module enable|disable
// alerts". As long as it holds the lock, it reads the directory again until it finds it
// empty (requestMaxPasses passes at most): a request left
// during the work is taken without waiting. One that arrives just after
// the last read restarts the service (DirectoryNotEmpty is judged again at
// the end of each pass); beyond the passes, what is left also restarts
// the service, bounded by its StartLimitBurst. The log says only
// the start of the identifier, the action and the channel; never a value or
// the content received. Code 0, unless a result could not be written.
func runRequests(cmd *cobra.Command, deps Deps, svc AlertsService, d Requests) error {
	r := &requestRun{deps: deps, svc: svc, d: d, log: cmd.ErrOrStderr()}
	if r.spool = openSpool(d.Files, units.AlertsSpool, r.log); r.spool == nil {
		return nil
	}
	defer r.spool.Close()
	r.reader = spoolReader{spool: r.spool, owner: d.Owner, maxSize: alerts.MaxRequestSize,
		maxAge: alerts.MaxRequestAge, now: deps.now, log: r.log}
	live := r.live()
	if len(live) == 0 {
		return nil
	}
	ctx := cmd.Context()
	unlock, err := r.lock(ctx)
	if err != nil {
		r.lockMsg = lockFailure(err, units.AlertsRequestService)
		fmt.Fprintln(r.log, "Common lock not taken: "+err.Error())
	} else {
		defer unlock()
	}
	defer func() {
		if r.modsCleanup != nil {
			r.modsCleanup()
		}
	}()
	r.reader.drain(live, r.live, func(p pendingRequest) {
		if !r.expired(p, deps.now()) {
			r.handle(ctx, p)
		}
	})
	if r.writeFailed {
		return &ExitError{Code: 1, Msg: "Error: the result of a request could not be written to " + alerts.ResultPath}
	}
	return nil
}

// live: the requests of the directory (read and removed), without the stale ones.
func (r *requestRun) live() []pendingRequest {
	pending := r.reader.collect()
	now := r.deps.now()
	live := pending[:0]
	for _, p := range pending {
		if !r.expired(p, now) {
			live = append(live, p)
		}
	}
	return live
}

// lock takes the common lock (deps.Lock, like takeLock) waiting at most
// requestLockWait; the error is returned as is (lockFailure
// turns it into the console message).
func (r *requestRun) lock(ctx context.Context) (func(), error) {
	if r.deps.Lock == nil {
		return func() {}, nil
	}
	return r.deps.Lock(ctx, requestLockWait)
}

// expired: the request is older than 45 s; it is discarded without a result
// (the page says "nothing was done" at 60 s).
func (r *requestRun) expired(p pendingRequest, now time.Time) bool {
	if now.Sub(p.at) <= alerts.MaxRequestAge {
		return false
	}
	fmt.Fprintln(r.log, "Request "+shortID(p.id)+": too old (more than 45 seconds), ignored")
	return true
}

// handle applies a request and writes its result.
func (r *requestRun) handle(ctx context.Context, p pendingRequest) {
	req, err := alerts.ParseRequest(p.raw, r.deps.now())
	if err != nil {
		fmt.Fprintln(r.log, "Request "+shortID(p.id)+" refused: "+err.Error())
		if p.id != "" {
			r.write(alerts.Outcome{ID: p.id, Message: err.Error()}, false, nil)
		}
		return
	}
	// The values received and cleaned mask the message, on top of
	// alerts.conf.
	secrets := slices.Clone(req.Values)
	o := alerts.Outcome{ID: req.ID, Action: req.Action, Channel: req.Channel}
	if r.lockMsg != "" {
		o.Message = r.lockMsg
	} else {
		var clean []string
		o.OK, o.Message, clean = r.apply(ctx, req)
		secrets = append(secrets, clean...)
	}
	state := "failed"
	if o.OK {
		state = "succeeded"
	}
	fmt.Fprintln(r.log, strings.TrimRight("Request "+shortID(req.ID)+": "+string(req.Action)+" "+req.Channel, " ")+": "+state)
	r.write(o, req.Action == alerts.ActTest, secrets)
}

// apply does the action through the command line paths. clean: the
// cleaned values (to mask).
func (r *requestRun) apply(ctx context.Context, req alerts.Request) (ok bool, msg string, clean []string) {
	title := channelTitles[req.Channel]
	switch req.Action {
	case alerts.ActConfigure:
		vals, err := alerts.NormalizeValues(req.Channel, req.Values)
		if err != nil {
			return false, err.Error(), nil
		}
		if err := r.svc.Configure(ctx, req.Channel, vals); err != nil {
			return false, err.Error(), vals
		}
		done := title + " saved"
		if req.Watch == nil || !*req.Watch {
			return true, done, vals
		}
		if noop, err := r.watch(ctx, true); err != nil {
			return false, done + "; monitoring not turned on: " + moduleReason(err), vals
		} else if !noop {
			done += "; monitoring turned on"
		}
		return true, done, vals
	case alerts.ActRemove:
		err := r.svc.Remove(ctx, req.Channel)
		done := title + " removed"
		switch {
		case err == nil:
			return true, done, nil
		case !errors.Is(err, ErrNoChannelLeft):
			return false, err.Error(), nil
		case req.Watch == nil || *req.Watch:
			return true, done + ". " + ErrNoChannelLeft.Error(), nil
		}
		if _, err := r.watch(ctx, false); err != nil {
			return false, done + "; monitoring not turned off: " + moduleReason(err), nil
		}
		return true, done + "; monitoring turned off", nil
	case alerts.ActTest:
		res := r.svc.TestChannel(ctx, req.Channel)
		if res.Err != nil {
			return false, title + ": " + sendReason(res.Err), nil
		}
		return true, "Test message sent on " + title, nil
	case alerts.ActWatch:
		on := *req.Watch
		noop, err := r.watch(ctx, on)
		switch {
		case err != nil && on:
			return false, "Monitoring not turned on: " + moduleReason(err), nil
		case err != nil:
			return false, "Monitoring not turned off: " + moduleReason(err), nil
		case noop && on:
			return true, "Monitoring is already on", nil
		case noop:
			return true, "Monitoring is already off", nil
		case on:
			return true, "Monitoring turned on", nil
		}
		return true, "Monitoring turned off", nil
	}
	return false, "unknown action", nil
}

// watch turns the alerts module on or off like "module enable|disable
// alerts" without a terminal (Plan without options, then Apply), under the lock
// already held. noop: the module was already in this state.
func (r *requestRun) watch(ctx context.Context, enable bool) (noop bool, err error) {
	if !r.modsOpened {
		r.modsOpened = true
		if r.d.Modules == nil {
			r.modsErr = errors.New("module change is not available")
		} else {
			r.mods, r.modsCleanup, r.modsErr = r.d.Modules()
		}
	}
	if r.modsErr != nil {
		return false, r.modsErr
	}
	p, err := r.mods.Plan(ctx, modules.Alerts, enable, install.ModuleOptions{})
	if err != nil {
		return false, err
	}
	if p.Noop {
		return true, nil
	}
	_, err = r.mods.Apply(ctx, p)
	return false, err
}

// write stores o as the result of the last request (and, for a test,
// as the last test of its channel), keeping the tests already stored.
func (r *requestRun) write(o alerts.Outcome, test bool, secrets []string) {
	o.At = r.deps.now()
	f := r.d.Files
	res, err := alerts.ReadResult(f)
	if err != nil {
		fmt.Fprintln(r.log, "Previous result unreadable: replaced (the latest tests are lost)")
		res = alerts.Result{}
	}
	res.Last = &o
	if test {
		if res.Tests == nil {
			res.Tests = map[string]alerts.Outcome{}
		}
		res.Tests[o.Channel] = o
	}
	if err := alerts.WriteResult(f, res, secrets...); err != nil {
		r.writeFailed = true
		fmt.Fprintln(r.log, "Error: result of request "+shortID(o.ID)+" not written: "+system.Redact(err.Error(), secrets))
	}
}

// lockFailure: the reason returned to the console when the common lock was not
// taken. An error other than "held" or "interrupted" gets a generic
// message: its detail (a path) goes only to the log.
// unit: the service whose log has the detail.
func lockFailure(err error, unit string) string {
	switch {
	case errors.Is(err, upgrade.ErrBusy):
		return requestBusy
	case errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded):
		return "interrupted: nothing was done"
	}
	return "Basalith's common lock could not be taken, nothing was done: see \"sudo journalctl -u " + strings.TrimSuffix(unit, ".service") + "\""
}

// moduleReason: the refusal of "module enable|disable", on one line.
func moduleReason(err error) string {
	return strings.ReplaceAll(strings.TrimPrefix(moduleErrMsg(err), "Error: "), "\n", " ")
}

// isRequestID: 32 lowercase hexadecimal characters.
func isRequestID(s string) bool {
	if len(s) != 32 {
		return false
	}
	for _, c := range s {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// shortID: the start of the identifier, for the log; "?" if it is not readable.
func shortID(id string) string {
	if len(id) < 8 {
		return "?"
	}
	return id[:8]
}
