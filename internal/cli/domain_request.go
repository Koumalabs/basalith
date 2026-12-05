package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/spf13/cobra"

	"github.com/basalith/basalith/internal/install"
	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/units"
	"github.com/basalith/basalith/internal/upgrade"
)

// DomainRequests is what "basalith domain request" needs on top of the
// domain service: Files carries the requests directory and the result, Owner
// is the uid of basalith (the console), the only accepted submitter.
type DomainRequests struct {
	Files system.Files
	Owner uint32
}

// The result of a failure that is not one of Basalith's own texts: the raw
// error goes to the unit's log only, never to the result the console reads.
const (
	domainFailedCause = "Basalith could not add the domain."
	domainFailedFix   = "Look at sudo journalctl -u basalith-domain-request, then try again."
)

func newDomainRequestCommand(deps Deps) *cobra.Command {
	return &cobra.Command{
		Use:    "request",
		Short:  "Add the domain requested by the console (.path unit)",
		Hidden: true,
		Args:   cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if deps.IsRoot != nil && !deps.IsRoot() {
				return &ExitError{Code: 1, Msg: "Error: run the command with sudo: sudo basalith domain request"}
			}
			if deps.DomainRequests == nil {
				return &ExitError{Code: 1, Msg: "Error: console requests are not available"}
			}
			d, err := deps.DomainRequests()
			if err != nil {
				return &ExitError{Code: 1, Msg: "Error: " + err.Error()}
			}
			return runDomainRequests(cmd, deps, d)
		},
	}
}

// domainLockFailure is lockFailure for "domain request", with the pool's
// "busy" wording.
func domainLockFailure(err error) string {
	if errors.Is(err, upgrade.ErrBusy) {
		return poolBusy
	}
	return lockFailure(err, units.DomainRequestService)
}

// domainRequestRun handles the domain requests of one run, one by one.
type domainRequestRun struct {
	deps    Deps
	d       DomainRequests
	log     io.Writer
	reader  spoolReader
	lockMsg string

	svc         DomainService
	svcErr      error
	svcOpened   bool
	svcCleanup  func()
	writeFailed bool
}

// runDomainRequests is "pool request" for the domain: each request of the
// directory is read through its descriptor and removed right away, the stale
// ones (older than install.DomainMaxRequestAge) discarded without a result;
// then, under the common lock taken once (waiting requestLockWait at most),
// the others go to AddDomain by date, one by one. Before AddDomain, a
// "running" result is written; after, the final one (cause and fix on
// failure). Lock not taken: each request gets a refusal. The progress lines
// go to the log (error output: the unit's). Code 0, unless a result could not
// be written.
func runDomainRequests(cmd *cobra.Command, deps Deps, d DomainRequests) error {
	r := &domainRequestRun{deps: deps, d: d, log: cmd.ErrOrStderr()}
	spool := openSpool(d.Files, units.DomainSpool, r.log)
	if spool == nil {
		return nil
	}
	defer spool.Close()
	r.reader = spoolReader{spool: spool, owner: d.Owner, maxSize: install.DomainMaxRequestSize,
		maxAge: install.DomainMaxRequestAge, now: deps.now, log: r.log}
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
		r.lockMsg = domainLockFailure(err)
		fmt.Fprintln(r.log, "Common lock not taken: "+err.Error())
	} else {
		defer unlock()
	}
	defer func() {
		if r.svcCleanup != nil {
			r.svcCleanup()
		}
	}()
	r.reader.drain(live, r.live, func(p pendingRequest) {
		if !r.expired(p) {
			r.handle(ctx, p)
		}
	})
	if r.writeFailed {
		return &ExitError{Code: 1, Msg: "Error: the result of a request could not be written to " + install.DomainResultPath}
	}
	return nil
}

// live: the requests of the directory (read and removed), without the stale ones.
func (r *domainRequestRun) live() []pendingRequest {
	pending := r.reader.collect()
	live := pending[:0]
	for _, p := range pending {
		if !r.expired(p) {
			live = append(live, p)
		}
	}
	return live
}

func (r *domainRequestRun) expired(p pendingRequest) bool {
	if r.deps.now().Sub(p.at) <= install.DomainMaxRequestAge {
		return false
	}
	fmt.Fprintln(r.log, "Request "+shortID(p.id)+": too old (more than 2 minutes), ignored")
	return true
}

// handle runs a request.
func (r *domainRequestRun) handle(ctx context.Context, p pendingRequest) {
	req, err := install.ParseDomainRequest(p.raw, r.deps.now())
	if err != nil {
		fmt.Fprintln(r.log, "Request "+shortID(p.id)+" refused: "+err.Error())
		if p.id != "" {
			r.write(install.DomainResult{ID: p.id, State: install.DomainRefused, Cause: err.Error()}, r.deps.now())
		}
		return
	}
	if r.lockMsg != "" {
		fmt.Fprintln(r.log, "Request "+shortID(req.ID)+" refused: "+r.lockMsg)
		r.write(install.DomainResult{ID: req.ID, State: install.DomainRefused, Domain: req.Domain, Cause: r.lockMsg}, r.deps.now())
		return
	}
	started := r.deps.now()
	// Without a "running" result, the console could never follow the
	// change: nothing is done.
	if !r.write(install.DomainResult{ID: req.ID, State: install.DomainRunning, Domain: req.Domain}, started) {
		return
	}
	if !r.svcOpened {
		r.svcOpened = true
		if r.deps.Domain == nil {
			r.svcErr = errors.New("domain change is not available")
		} else {
			r.svc, r.svcCleanup, r.svcErr = r.deps.Domain()
		}
	}
	if r.svcErr != nil {
		fmt.Fprintln(r.log, "Request "+shortID(req.ID)+": installer not available: "+r.svcErr.Error())
		r.finish(req, started, install.DomainFailed, domainFailedCause+" Nothing was changed.", domainFailedFix)
		return
	}
	fmt.Fprintln(r.log, "Request "+shortID(req.ID)+": adding the domain "+req.Domain)
	o := install.DomainOptions{Progress: func(l string) { fmt.Fprintln(r.log, "  "+l) }}
	if _, err := r.svc.AddDomain(ctx, req.Domain, o); err != nil {
		var se *install.StepError
		if errors.As(err, &se) && se.Cause == install.MsgConsoleNotRestarted {
			// The domain is set: only the console restart is left to do.
			fmt.Fprintln(r.log, "Request "+shortID(req.ID)+": the server now uses "+req.Domain+", but the console did not restart")
			note := install.DomainNoteRestartConsole
			if errors.Is(err, install.ErrReloadPending) {
				note += install.DomainNoteReloadPending
			}
			r.finishNote(req, started, note)
			return
		}
		if errors.As(err, &se) && se.Cause != "" {
			fmt.Fprintln(r.log, "Request "+shortID(req.ID)+" failed: "+se.Cause)
			r.finish(req, started, install.DomainFailed, se.Cause, se.Fix)
			return
		}
		if ctx.Err() != nil {
			fmt.Fprintln(r.log, "Request "+shortID(req.ID)+" interrupted: "+err.Error())
			cause, fix := "The change was interrupted.", "Run sudo basalith domain set "+req.Domain+" to finish it."
			if errors.Is(err, install.ErrNothingChanged) {
				cause, fix = "The change was interrupted: nothing was changed.", "Try again."
			}
			r.finish(req, started, install.DomainFailed, cause, fix)
			return
		}
		// AddDomain masks its own errors; this one is only logged.
		fmt.Fprintln(r.log, "Request "+shortID(req.ID)+" failed: "+err.Error())
		r.finish(req, started, install.DomainFailed, domainFailedCause, domainFailedFix)
		return
	}
	fmt.Fprintln(r.log, "Request "+shortID(req.ID)+": the server now uses "+req.Domain)
	r.finish(req, started, install.DomainDone, "", "")
}

// finish writes the final result of a request that reached AddDomain.
func (r *domainRequestRun) finish(req install.DomainRequest, started time.Time, st install.DomainState, cause, fix string) {
	r.finishResult(req, started, install.DomainResult{ID: req.ID, State: st, Domain: req.Domain, Cause: cause, Fix: fix})
}

// finishNote writes a "done" result with what is left to do.
func (r *domainRequestRun) finishNote(req install.DomainRequest, started time.Time, note string) {
	r.finishResult(req, started, install.DomainResult{ID: req.ID, State: install.DomainDone, Domain: req.Domain, Note: note})
}

func (r *domainRequestRun) finishResult(req install.DomainRequest, started time.Time, res install.DomainResult) {
	res.Started = started.UTC().Round(0)
	res.At = r.deps.now().UTC().Round(0)
	if err := install.WriteDomainResult(r.d.Files, res); err != nil {
		r.writeFailed = true
		fmt.Fprintln(r.log, "Error: result of request "+shortID(req.ID)+" not written: "+err.Error())
	}
}

// write writes a result started (and ended, unless running) at "at"; false
// if it could not be written.
func (r *domainRequestRun) write(res install.DomainResult, at time.Time) bool {
	at = at.UTC().Round(0)
	res.Started, res.At = at, at
	if err := install.WriteDomainResult(r.d.Files, res); err != nil {
		r.writeFailed = true
		fmt.Fprintln(r.log, "Error: result of request "+shortID(res.ID)+" not written to "+install.DomainResultPath+": "+err.Error())
		return false
	}
	return true
}
