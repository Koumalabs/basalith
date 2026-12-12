package install

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/basalith/basalith/internal/config"
	"github.com/basalith/basalith/internal/pgsetup"
	"github.com/basalith/basalith/internal/poolersetup"
	"github.com/basalith/basalith/internal/poolsettings"
	"github.com/basalith/basalith/internal/system"
)

// PoolChange: a change to the connection pool settings, requested by the console
// (Source poolsettings.SourceConsole, with ID and Digests) or by "sudo
// basalith pool set" (poolsettings.SourceCommand, without ID, with the Digests
// of the files it showed).
type PoolChange struct {
	ID, Source string
	// At: the date of the console request; zero for "pool set".
	// A request older than poolsettings.MaxRequestAge at the moment
	// of writing "running" is refused without doing anything.
	At   time.Time
	Want poolsettings.Values
	// Digests: the digests of the files the console or "pool set"
	// read and showed; nil: no check (no caller today).
	Digests *poolsettings.Digests
	// Restart: the request confirms the Postgres restart.
	Restart bool
	// Log receives one line per change, with no secret; nil: nothing.
	Log io.Writer
}

// Refusal messages of ApplyPool, shown as they are.
const (
	poolPendingEdit = "basalith.conf has changes not applied yet: run sudo basalith install first"
	poolStale       = "the settings changed since the page was opened, reload it"
	poolStaleCmd    = "the settings changed since they were read, run sudo basalith pool set again"
	poolNoRestart   = "the Postgres maximum changes: the request must confirm the restart"
	poolNoPostgres  = "Postgres is not responding: nothing is changed"
	poolTooOld      = "request too old, nothing was done: send it again"
	poolUnfinished  = "the last module or settings change did not finish: run sudo basalith install first"
)

// poolUsageTimeout bounds the reading of Postgres usage (variable for
// the tests).
var poolUsageTimeout = 15 * time.Second

// poolRun: one run of ApplyPool.
type poolRun struct {
	i      *Installer
	ch     PoolChange
	res    poolsettings.Result
	redact []string
}

// ApplyPool applies a change to the connection pool settings. The common lock
// (upgrade.LockPath) is held by the caller. In order: checks and
// validation against the files read again (refusal: nothing is touched), result
// "running", PgBouncer and Postgres (Postgres first when the maximum
// goes up, PgBouncer first when it goes down), then only once everything is
// verified basalith.conf and the settings digest. The final result is
// written to poolsettings.ResultPath and returned; one line goes to ch.Log.
func (i *Installer) ApplyPool(ctx context.Context, ch PoolChange) poolsettings.Result {
	p := &poolRun{i: i, ch: ch, res: poolsettings.Result{ID: ch.ID, Source: ch.Source, Started: i.stamp()}}
	return p.finish(p.apply(ctx))
}

func (p *poolRun) done(st poolsettings.State, msg string) poolsettings.State {
	p.res.State, p.res.Message = st, system.Redact(msg, p.redact)
	return st
}

func (p *poolRun) apply(ctx context.Context) poolsettings.State {
	i, ch := p.i, p.ch
	b, settings, err := i.moduleBase()
	switch {
	case errors.Is(err, errUnfinished):
		return p.done(poolsettings.StateRefused, errUnfinished.Error())
	case errors.Is(err, errChangeUnfinished):
		return p.done(poolsettings.StateRefused, poolUnfinished)
	case errors.Is(err, errPendingEdit):
		return p.done(poolsettings.StateRefused, poolPendingEdit)
	case err != nil:
		return p.done(poolsettings.StateRefused, stepMessage(err))
	}
	for _, k := range []string{keyPostgresPw, keyAuthPw, keyAdminPw, keyExplorerPw} {
		p.redact = append(p.redact, b.conf[k])
	}
	cur, err := poolsettings.ReadCurrent(i.Files)
	if err != nil {
		return p.done(poolsettings.StateRefused, err.Error())
	}
	before := cur.Values
	p.res.Before = &before
	if ch.Digests != nil && *ch.Digests != cur.Digests {
		if ch.Source == poolsettings.SourceCommand {
			return p.done(poolsettings.StateRefused, poolStaleCmd)
		}
		return p.done(poolsettings.StateRefused, poolStale)
	}
	want := ch.Want
	maxChanges, poolerChanges := want.MaxDiffers(before), want.PoolerDiffers(before)
	if maxChanges && !ch.Restart {
		return p.done(poolsettings.StateRefused, poolNoRestart)
	}
	cfg, err := config.Load(filepath.Join(i.Files.Root, config.DefaultFile))
	if err != nil {
		return p.done(poolsettings.StateFailed, "basalith.conf cannot be read ("+err.Error()+"): nothing is changed")
	}
	h := i.hooks.withDefaults()
	uctx, cancel := context.WithTimeout(ctx, poolUsageTimeout)
	usage, err := h.poolUsage(uctx, cfg.AdminDSN)
	cancel()
	if err != nil {
		return p.done(poolsettings.StateFailed, poolNoPostgres)
	}
	if err := poolsettings.Validate(before, want, usage); err != nil {
		return p.done(poolsettings.StateRefused, err.Error())
	}
	var tuning pgsetup.Tuning
	if maxChanges {
		ram, err := i.memoryBase(b.st, settings)
		if err != nil {
			return p.done(poolsettings.StateFailed, "the machine's RAM could not be measured: nothing is changed")
		}
		tuning = pgsetup.Tune(ram, want.MaxConnections)
		tuning.Port = settings.PostgresPort
	}

	// The page says "nothing was done" for a request left without a result
	// for more than MaxRequestAge (and a margin): past this age, nothing starts.
	if !ch.At.IsZero() && i.now().Sub(ch.At) > poolsettings.MaxRequestAge {
		return p.done(poolsettings.StateRefused, poolTooOld)
	}
	p.res.Restart = maxChanges
	running := p.res
	running.State, running.At = poolsettings.StateRunning, i.stamp()
	running.Message = "PgBouncer is reloading its settings"
	if maxChanges {
		running.Message = "Postgres is restarting"
	}
	if err := poolsettings.WriteResult(i.Files, running); err != nil {
		return p.done(poolsettings.StateFailed, "the result could not be written to "+poolsettings.ResultPath+": nothing is changed")
	}

	poolerApply := func() error {
		dsn := poolersetup.RunningAdminDSN(ctx, i.Runner, cfg.PoolerAdminDSN)
		return h.applyPooler(ctx, i.Files, poolersetup.IniPath, dsn, poolersetup.PoolSettings{
			Mode: want.Mode, MaxClientConn: want.MaxClients, DefaultPoolSize: want.PoolSize, ReservePoolSize: want.Reserve})
	}
	maxApply := func() *pgsetup.MaxError {
		res, err := h.setMax(ctx, i.Runner, i.Files, tuning, cfg.PostgresPassword, h.pauser(i.Runner, i.Files))
		if err != nil {
			var me *pgsetup.MaxError
			if !errors.As(err, &me) {
				me = &pgsetup.MaxError{Cause: err.Error(), Fix: "Run sudo basalith doctor.", State: pgsetup.MaxDown}
			}
			p.res.DowntimeSeconds = me.Downtime.Seconds()
			return me
		}
		p.res.DowntimeSeconds = res.Downtime.Seconds()
		p.res.Held = res.Paused
		return nil
	}
	keepsOld := " basalith.conf keeps the old values: the next sudo basalith install will put back "

	if maxChanges && want.MaxConnections > before.MaxConnections {
		if me := maxApply(); me != nil {
			return p.done(poolsettings.StateFailed, maxFailure(me)+" PgBouncer and basalith.conf did not change.")
		}
		if poolerChanges {
			if err := poolerApply(); err != nil {
				return p.done(poolsettings.StateFailed, fmt.Sprintf(
					"Postgres restarted with max_connections = %d; PgBouncer did not take the new settings: %s.%s%d.",
					want.MaxConnections, strings.TrimSuffix(err.Error(), "."), keepsOld, before.MaxConnections))
			}
		}
	} else {
		if poolerChanges {
			if err := poolerApply(); err != nil {
				return p.done(poolsettings.StateFailed, "PgBouncer did not take the new settings: "+
					strings.TrimSuffix(err.Error(), ".")+". Postgres and basalith.conf did not change.")
			}
		}
		if maxChanges {
			if me := maxApply(); me != nil {
				msg := maxFailure(me)
				if poolerChanges {
					// MaxDown: Postgres is not confirmed on the old
					// file; the Cause says where it stands.
					what := "the Postgres maximum did not change: "
					if me.State == pgsetup.MaxDown {
						what = "the change of the Postgres maximum failed: "
					}
					msg = "PgBouncer took the new settings, but " + what + msg +
						keepsOld + "the old PgBouncer settings."
				} else {
					msg += " basalith.conf did not change."
				}
				return p.done(poolsettings.StateFailed, msg)
			}
		}
	}

	if confErr, stateErr := p.writeConf(b, settings, want); confErr != nil {
		return p.done(poolsettings.StateFailed, "PgBouncer and Postgres are running with the new values, but basalith.conf could not be written ("+
			confErr.Error()+"): it keeps the old values: the next sudo basalith install will put them back. "+
			"To keep the new ones, copy them into "+config.DefaultFile+" ("+poolKeysLine(want)+"), then run sudo basalith install.")
	} else if stateErr != nil {
		return p.done(poolsettings.StateFailed, "The new settings are applied and written to basalith.conf, but the install state could not be saved ("+
			stateErr.Error()+"): run sudo basalith install, which will apply the new values. "+
			"Until then, sudo basalith pool set and sudo basalith module enable will refuse.")
	}
	after := want
	p.res.After = &after
	msg := "Settings applied"
	secs := strconv.FormatFloat(p.res.DowntimeSeconds, 'f', 1, 64)
	switch {
	case maxChanges && p.res.Held:
		msg += "; requests through PgBouncer waited " + secs + " s, none refused"
	case maxChanges:
		msg += "; Postgres cut off for " + secs + " s"
	}
	return p.done(poolsettings.StateApplied, msg)
}

// stamp: the time of a result, in UTC and without a monotonic clock (the one
// the console reads back).
func (i *Installer) stamp() time.Time { return i.now().UTC().Round(0) }

// maxFailure: the Cause of the failure (which says the real state of Postgres), then
// what to do next.
func maxFailure(me *pgsetup.MaxError) string {
	return sentence(me.Cause) + " " + sentence(me.Fix)
}

func sentence(s string) string {
	s = strings.TrimSpace(s)
	if s == "" || strings.HasSuffix(s, ".") {
		return s
	}
	return s + "."
}

// stepMessage: an error reading the state or basalith.conf, in one
// sentence.
func stepMessage(err error) string {
	var se *StepError
	if errors.As(err, &se) {
		return se.Cause + " " + se.Fix
	}
	return err.Error()
}

// writeConf writes the five pool keys to basalith.conf (only when not the
// default, like Put) then updates the settings digest: the other
// keys do not change.
func (p *poolRun) writeConf(b baseline, settings config.Settings, want poolsettings.Values) (confErr, stateErr error) {
	next := settings
	next.Pool = want
	return p.i.putKeys(b, next, config.PoolKeys())
}

// putKeys writes these keys of next to basalith.conf, as Put writes them (a
// key Put leaves out is removed), then updates the settings digest: the
// other keys do not change. Run under the common lock, after moduleBase.
func (i *Installer) putKeys(b baseline, next config.Settings, keys []string) (confErr, stateErr error) {
	vals := map[string]string{}
	next.Put(vals)
	conf := maps.Clone(b.conf)
	for _, k := range keys {
		if v, ok := vals[k]; ok {
			conf[k] = v
		} else {
			delete(conf, k)
		}
	}
	parsed, err := parseSettings(withLegacy(conf, b.st))
	if err != nil {
		return fmt.Errorf("settings unreadable: %w", err), nil
	}
	data, err := config.FormatFile(conf)
	if err != nil {
		return err, nil
	}
	if err := i.Files.Write(config.DefaultFile, data, 0o640, "root", "basalith"); err != nil {
		return err, nil
	}
	b.st.SettingsDigest = parsed.Digest()
	if err := b.st.Save(); err != nil {
		return nil, err
	}
	return nil, nil
}

// finish writes the final result and the log line.
func (p *poolRun) finish(st poolsettings.State) poolsettings.Result {
	p.res.State, p.res.At = st, p.i.stamp()
	if err := poolsettings.WriteResult(p.i.Files, p.res); err != nil {
		p.i.logf("pool result not written: %v", err)
	}
	if p.ch.Log != nil {
		fmt.Fprintln(p.ch.Log, p.logLine())
	}
	return p.res
}

// logLine: "pool, console, request 1a2b3c4d: before ...; after ...;
// result applied". A change that does not succeed gives the requested
// values and the message.
func (p *poolRun) logLine() string {
	who := "pool, " + p.ch.Source
	if p.ch.ID != "" {
		id := p.ch.ID
		if len(id) > 8 {
			id = id[:8]
		}
		who += ", request " + id
	}
	before := "before unknown"
	if p.res.Before != nil {
		before = "before " + valuesLine(*p.res.Before)
	}
	if p.res.State == poolsettings.StateApplied {
		return fmt.Sprintf("%s: %s; after %s; result %s", who, before, valuesLine(*p.res.After), p.res.State)
	}
	return fmt.Sprintf("%s: %s; requested %s; result %s: %s", who, before, valuesLine(p.ch.Want), p.res.State, p.res.Message)
}

// poolKeysLine: the five pool keys with the wanted values, to copy
// into basalith.conf.
func poolKeysLine(v poolsettings.Values) string {
	vals := []string{strconv.Itoa(v.PoolSize), strconv.Itoa(v.Reserve), v.Mode, strconv.Itoa(v.MaxClients), strconv.Itoa(v.MaxConnections)}
	var out []string
	for n, k := range config.PoolKeys() {
		out = append(out, k+"="+vals[n])
	}
	return strings.Join(out, ", ")
}

// valuesLine writes the five values; an unknown mode (coming from the request)
// is quoted, so that it cannot break the line.
func valuesLine(v poolsettings.Values) string {
	mode := v.Mode
	if !slices.Contains(poolsettings.Modes, mode) {
		mode = strconv.QuoteToASCII(mode)
	}
	return fmt.Sprintf("size=%d reserve=%d mode=%s clients=%d max_connections=%d", v.PoolSize, v.Reserve, mode, v.MaxClients, v.MaxConnections)
}
