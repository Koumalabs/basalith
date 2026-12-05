package alerts

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path/filepath"
	"slices"
	"syscall"
	"time"

	"github.com/basalith/basalith/internal/system"
)

// StatePath keeps what has already been sent (0600 root), so that a
// restart does not resend anything.
const StatePath = "/var/lib/basalith/alerts-state.json"

// StateLockPath is the state lock: two checks at the same time (the
// timer and one run by hand) would read the same state and send
// each message twice.
const StateLockPath = "/var/lib/basalith/alerts-state.lock"

// stateLockWait bounds the wait for another check (a few seconds
// usually).
const stateLockWait = 2 * time.Minute

// ErrCheckBusy: another check holds the state lock beyond
// the wait.
var ErrCheckBusy = errors.New("Another alerts check has been running for more than 2 minutes: wait for it to finish, then run again.")

// lockState takes the state lock (0600 file in a folder
// owned by root: nobody else can hold it), without waiting, retried until
// wait or the end of ctx.
func lockState(ctx context.Context, f system.Files, wait time.Duration) (func(), error) {
	// The folder is only created if it is missing: it can be a link to
	// another disk, which MkdirAll would refuse.
	if _, err := f.Lstat(filepath.Dir(StateLockPath)); errors.Is(err, fs.ErrNotExist) {
		if err := f.MkdirAll(filepath.Dir(StateLockPath), 0o711, "root", "root"); err != nil {
			return nil, fmt.Errorf("lock %s: %w", StateLockPath, err)
		}
	}
	file, err := f.OpenLock(StateLockPath, 0o600)
	if err != nil {
		return nil, fmt.Errorf("lock %s: %w", StateLockPath, err)
	}
	deadline := time.Now().Add(wait)
	for {
		err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return func() { _ = file.Close() }, nil // closing releases the lock
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) || !time.Now().Before(deadline) {
			_ = file.Close()
			if errors.Is(err, syscall.EWOULDBLOCK) {
				return nil, ErrCheckBusy
			}
			return nil, fmt.Errorf("lock %s: %w", StateLockPath, err)
		}
		select {
		case <-ctx.Done():
			_ = file.Close()
			return nil, ctx.Err()
		case <-time.After(min(250*time.Millisecond, time.Until(deadline))):
		}
	}
}

// LoadState reads StatePath; missing: empty state.
func LoadState(f system.Files) (State, error) {
	st := State{Version: stateVersion, Entries: map[string]*Entry{}, Recent: map[string]*Entry{}}
	data, err := f.Read(StatePath)
	if errors.Is(err, fs.ErrNotExist) {
		return st, nil
	}
	if err != nil {
		return st, fmt.Errorf("reading %s failed: %w", StatePath, err)
	}
	var got State
	if err := json.Unmarshal(data, &got); err != nil {
		return st, fmt.Errorf("%s unreadable: %w", StatePath, err)
	}
	// Versions 1 and 2: the missing fields are zero, except LastSeen (the
	// last send, or the start) and Rank (the stage already announced), filled in
	// here so that nothing is resent. Flapping (version 2) is ignored.
	if got.Entries == nil {
		got.Entries = map[string]*Entry{}
	}
	if got.Recent == nil {
		got.Recent = map[string]*Entry{}
	}
	for _, m := range []map[string]*Entry{got.Entries, got.Recent} {
		for k, e := range m {
			if e == nil {
				delete(m, k)
				continue
			}
			if e.LastSeen.IsZero() {
				e.LastSeen = e.Since
				for _, at := range e.Sent {
					if at.After(e.LastSeen) {
						e.LastSeen = at
					}
				}
			}
			if e.Rank == 0 && len(e.Sent) > 0 {
				e.Rank = stageRank(e.Stage)
			}
		}
	}
	got.Version = stateVersion
	return got, nil
}

// SaveState writes StatePath atomically (0600 root:root).
func SaveState(f system.Files, st State) error {
	st.Version = stateVersion
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	if err := f.MkdirAll(filepath.Dir(StatePath), 0o755, "root", "root"); err != nil {
		return fmt.Errorf("writing %s failed: %w", StatePath, err)
	}
	if err := f.Write(StatePath, append(data, '\n'), 0o600, "root", "root"); err != nil {
		return fmt.Errorf("writing %s failed: %w", StatePath, err)
	}
	return nil
}

// CheckDeps is what Check needs. Senders are those of Channels;
// Log receives the run-through (unit log), masked by Channels.Secrets().
type CheckDeps struct {
	Files    system.Files
	Detect   DetectDeps
	Channels Channels
	Senders  []Sender
	Host     string
	Log      io.Writer
	Now      func() time.Time
	// StateLockWait bounds the wait for the state lock; zero: 2 minutes.
	StateLockWait time.Duration
}

// Check runs a check: Detect, Plan, one send per message due,
// Record, then SaveState. A failed send is logged and retried at the
// next check; it does not make the command fail. The state is
// saved before any send: if it cannot be, nothing goes out, otherwise
// each check would resend everything, every 5 minutes.
func Check(ctx context.Context, d CheckDeps) error {
	secrets := d.Channels.Secrets()
	logf := func(format string, a ...any) {
		fmt.Fprintln(d.Log, system.Redact(fmt.Sprintf(format, a...), secrets))
	}
	if len(d.Senders) == 0 {
		// No channel: nothing to send, so neither check nor Postgres.
		return nil
	}
	wait := d.StateLockWait
	if wait == 0 {
		wait = stateLockWait
	}
	unlock, err := lockState(ctx, d.Files, wait)
	if err != nil {
		logf("alerts: %s", err)
		return err
	}
	defer unlock()
	st, err := LoadState(d.Files)
	if err != nil {
		logf("alerts: %s; the state starts from zero", err)
	}
	var channels []string
	byName := map[string]Sender{}
	for _, s := range d.Senders {
		channels = append(channels, s.Name())
		byName[s.Name()] = s
	}
	now := d.Now()
	found := Detect(ctx, d.Detect)
	// The texts kept in the state are masked like the logs.
	for i := range found {
		p := &found[i]
		p.Title, p.Detail, p.Fix = system.Redact(p.Title, secrets), system.Redact(p.Detail, secrets), system.Redact(p.Fix, secrets)
	}
	next, msgs := Plan(st, found, channels, d.Host, now)
	for _, h := range next.Held {
		logf("alerts: %s: message held (cap of %d per 24 h)", h.Key, MaxPerDay)
	}
	if err := SaveState(d.Files, next); err != nil {
		logf("alerts: %s; no message sent", err)
		return errors.New(system.Redact(err.Error(), secrets))
	}
	if len(msgs) == 0 {
		return nil
	}
	var delivered []Message
	for _, m := range msgs {
		err := byName[m.Channel].Send(ctx, system.Redact(m.Text, secrets))
		if err != nil {
			logf("alerts: send %s failed: %s (new attempt in 5 min)", m.Channel, reason(err))
			continue
		}
		logf("alerts: %s \"%s\" sent on %s", m.Kind, m.Key, m.Channel)
		delivered = append(delivered, m)
	}
	if err := SaveState(d.Files, Record(next, delivered, now)); err != nil {
		logf("alerts: %s", err)
		return errors.New(system.Redact(err.Error(), secrets))
	}
	return nil
}

// reason returns the reason for a send failure: that of SendError, which never
// copies the URL; otherwise the error text (masked by the caller).
func reason(err error) string {
	var se *SendError
	if errors.As(err, &se) {
		return se.Reason
	}
	return err.Error()
}

// TestResult is the result of a channel's test.
type TestResult struct {
	Channel string
	Err     error
}

// Test sends a test message on each channel; only given: on those
// channels only.
func Test(ctx context.Context, senders []Sender, host string, only ...string) []TestResult {
	text := "Basalith · " + host + "\nTest message: alerts reach you here."
	var out []TestResult
	for _, s := range senders {
		if len(only) > 0 && !slices.Contains(only, s.Name()) {
			continue
		}
		out = append(out, TestResult{Channel: s.Name(), Err: s.Send(ctx, text)})
	}
	return out
}
