package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/units"
	"github.com/basalith/basalith/internal/updates"
	"github.com/basalith/basalith/internal/upgrade"
)

// UpdatesRequests is what "basalith updates request" needs on top of the
// deps of "updates apply": Files carries the requests directory and the
// result, Owner is the uid of basalith (the console), the only accepted
// submitter.
type UpdatesRequests struct {
	Files system.Files
	Owner uint32
}

func newUpdatesRequestCommand(deps Deps) *cobra.Command {
	return &cobra.Command{
		Use:    "request",
		Short:  "Install the version requested by the console (.path unit)",
		Hidden: true,
		Args:   cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if deps.IsRoot != nil && !deps.IsRoot() {
				return &ExitError{Code: 1, Msg: rootMsg("updates request")}
			}
			if deps.UpdatesRequests == nil || deps.UpdatesApply == nil || deps.Upgrade == nil {
				return &ExitError{Code: 1, Msg: "Error: console requests are not available"}
			}
			d, err := deps.UpdatesRequests()
			if err != nil {
				return &ExitError{Code: 1, Msg: "Error: " + err.Error()}
			}
			return runUpdatesRequest(cmd, deps, d)
		},
	}
}

// updatesRequest handles one request of the console.
type updatesRequest struct {
	deps Deps
	f    system.Files
	out  io.Writer
	run  updates.Run
	// failed: a result could not be written.
	failed bool
}

// runUpdatesRequest reads and empties the requests directory, then installs
// the version asked for by the last request, as "updates apply" does at night,
// without ever restarting the server. The directory is read once: what arrives
// during the update starts the service again, with the binary then in place.
// Code 0, unless the result could not be written.
func runUpdatesRequest(cmd *cobra.Command, deps Deps, d UpdatesRequests) error {
	r := &updatesRequest{deps: deps, f: d.Files, out: cmd.OutOrStdout()}
	spool := openSpool(d.Files, units.UpdatesSpool, r.out)
	if spool == nil {
		return nil
	}
	pending := spoolReader{spool: spool, owner: d.Owner, maxSize: updates.MaxRequestSize,
		maxAge: updates.MaxRequestAge, now: deps.now, log: r.out}.collect()
	spool.Close()
	if len(pending) == 0 {
		return nil
	}
	last := len(pending) - 1
	for _, p := range pending[:last] {
		fmt.Fprintln(r.out, "Request "+shortID(p.id)+": a later one replaces it, ignored")
	}
	r.handle(cmd.Context(), pending[last])
	if r.failed {
		return &ExitError{Code: 1, Msg: "Error: the result of a request could not be written to " + updates.RunPath}
	}
	return nil
}

func (r *updatesRequest) handle(ctx context.Context, p pendingRequest) {
	now := r.deps.now().UTC().Round(0)
	r.run = updates.Run{ID: p.id, Started: now}
	req, err := updates.ParseInstallRequest(p.raw, now)
	if err != nil {
		r.refuse(err)
		return
	}
	r.run.Version = req.Version
	ud, cleanup, err := r.allowed(ctx, req.Version)
	defer cleanup()
	if err != nil {
		r.refuse(err)
		return
	}
	// Without a "running" result, the console could never follow the update:
	// nothing is done.
	r.run.Step = upgrade.StepPrepare
	if !r.write(updates.RunRunning) {
		return
	}
	fmt.Fprintf(r.out, "Installing Basalith %s, asked for in the console…\n", req.Version)
	ud.OnStep = func(step string) {
		r.run.Step = step
		r.write(updates.RunRunning)
	}
	// In the history before it starts: a server that loses power in the middle
	// finds it there. A failure is said below, with the result.
	started := updates.Attempt{At: r.run.Started, Version: req.Version, Source: updates.SourceConsole,
		Result: updates.ResultFailed, Reason: updates.InterruptedReason}
	_ = updates.AddAttempt(r.f, started)
	res, err := autoUpgrade(ctx, r.deps, ud, r.out, req.Version)
	a := updates.Attempt{At: r.deps.now(), Version: req.Version, Source: updates.SourceConsole}
	switch {
	case err == nil:
		secs := int((res.Downtime + time.Second - 1) / time.Second)
		a.Result, a.DowntimeSeconds, a.Held, a.Cache = updates.ResultInstalled, secs, res.Held && secs > 0, res.Cache
		r.run.DowntimeSeconds, r.run.Held, r.run.Cache, r.run.CacheWhy = a.DowntimeSeconds, a.Held, a.Cache, res.CacheWhy
		r.write(updates.RunInstalled)
	case errors.Is(err, updates.ErrRefused):
		a.Result, a.Reason = updates.ResultBlocked, err.Error()
		r.refuse(err)
	default:
		a.Result, a.Reason = updates.ResultFailed, err.Error()
		r.run.Message, r.run.Inconsistent = sentence(err), errors.Is(err, upgrade.ErrInconsistent)
		r.write(updates.RunFailed)
	}
	if herr := updates.ReplaceAttempt(r.f, started, a); herr != nil {
		fmt.Fprintf(r.out, "Warning: this update is not in the history: %s\n", herr)
	}
	if err == nil {
		startUpdatesCheck(ctx, r.deps, r.out)
	}
}

// allowed says whether version may be installed now, and holds the lock that
// keeps the nightly update out until cleanup.
func (r *updatesRequest) allowed(ctx context.Context, version string) (ud upgrade.Deps, cleanup func(), err error) {
	var undo []func()
	cleanup = func() {
		for i := len(undo) - 1; i >= 0; i-- {
			undo[i]()
		}
	}
	if r.deps.UpdatesLock != nil {
		unlock, err := r.deps.UpdatesLock()
		if errors.Is(err, upgrade.ErrBusy) {
			return ud, cleanup, errors.New("an automatic update is running: try again in a few minutes")
		} else if err != nil {
			return ud, cleanup, err
		}
		undo = append(undo, unlock)
	}
	d, done, err := r.deps.UpdatesApply()
	if done != nil {
		undo = append(undo, done)
	}
	if err != nil {
		return ud, cleanup, fmt.Errorf("the settings are unreadable: %w", err)
	}
	r.run.From = d.Installed
	// A state that is missing or unreadable knows no version: CheckInstall
	// refuses it.
	st, _ := updates.ReadState(r.f)
	if err := updates.CheckInstall(st, d.Installed, version, d.Network); err != nil {
		return ud, cleanup, err
	}
	if upgradeBusy(r.deps) {
		return ud, cleanup, errors.New("another update is in progress or was interrupted: run \"sudo basalith status\"")
	}
	ud, done, err = r.deps.Upgrade()
	if done != nil {
		undo = append(undo, done)
	}
	if err != nil {
		return ud, cleanup, err
	}
	if ud.SupportsApply == nil || !ud.SupportsApply(ctx, upgrade.BinaryPath) {
		return ud, cleanup, errors.New("the version in place cannot roll back automatically: run \"sudo basalith upgrade\" yourself")
	}
	return ud, cleanup, nil
}

// refuse writes a result that says that nothing was changed.
func (r *updatesRequest) refuse(err error) {
	msg := sentence(err)
	if !strings.Contains(strings.ToLower(msg), "nothing was changed") {
		msg += " Nothing was changed."
	}
	fmt.Fprintln(r.out, "Request "+shortID(r.run.ID)+" refused: "+msg)
	if r.run.ID == "" {
		return // nobody to answer
	}
	r.run.Message = msg
	r.write(updates.RunRefused)
}

func (r *updatesRequest) write(state string) bool {
	r.run.State, r.run.At = state, r.deps.now().UTC().Round(0)
	if err := updates.WriteRun(r.f, r.run); err != nil {
		r.failed = true
		fmt.Fprintln(r.out, "Error: result not written: "+err.Error())
		return false
	}
	return true
}

// sentence turns an error into one line for the console: each of its lines
// becomes a sentence.
func sentence(err error) string {
	var out []string
	for _, l := range strings.Split(strings.TrimPrefix(err.Error(), "Error: "), "\n") {
		if l = strings.TrimSpace(l); l == "" {
			continue
		}
		if !strings.ContainsAny(l[len(l)-1:], ".:;!?") {
			l += "."
		}
		out = append(out, l)
	}
	if len(out) == 0 {
		return "Unknown error."
	}
	msg := strings.Join(out, " ")
	return strings.ToUpper(msg[:1]) + msg[1:]
}
