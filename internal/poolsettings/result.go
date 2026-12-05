package poolsettings

import (
	"encoding/json"
	"errors"
	"io/fs"
	"time"

	"github.com/basalith/basalith/internal/system"
)

const (
	maxResultSize   = 64 << 10
	maxMessageRunes = 1000
)

// Sources of a result: the console, or the "basalith pool" command.
const (
	SourceConsole = "console"
	SourceCommand = "command"
)

// State: where the last request stands.
type State string

const (
	StateApplied State = "applied"
	StateRefused State = "refused"
	StateFailed  State = "failed"
	StateRunning State = "running"
	// StateInterrupted is never written: it is what Interrupted reads.
	StateInterrupted State = "interrupted"
)

// Result: the result of the last request, written by root, read by the
// console. Source: "console" or "command".
type Result struct {
	ID              string  `json:"id"`
	Source          string  `json:"source"`
	State           State   `json:"state"`
	Message         string  `json:"message"`
	Before          *Values `json:"before,omitempty"`
	After           *Values `json:"after,omitempty"`
	Restart         bool    `json:"restart"`
	DowntimeSeconds float64 `json:"downtimeSeconds,omitempty"`
	// Held: PgBouncer held the requests during the restart (they waited
	// DowntimeSeconds, none was refused).
	Held    bool      `json:"held,omitempty"`
	Started time.Time `json:"startedAt"`
	At      time.Time `json:"at"`
}

// Interrupted says whether a "running" result will never finish: it is older
// than RunningFor, or it comes from the console and the service that handles
// it is inactive. A result with source "command" is never taken as
// interrupted because the service is inactive (the command runs in the
// terminal, not in the service): only the 7-minute rule applies.
func (r Result) Interrupted(now time.Time, serviceActive bool) bool {
	if r.State != StateRunning {
		return false
	}
	return now.Sub(r.Started) > RunningFor || (r.Source == SourceConsole && !serviceActive)
}

// ReadResult reads ResultPath (a regular file, 64 KiB at most). Missing:
// false, no error.
func ReadResult(f system.Files) (Result, bool, error) {
	fi, err := f.Lstat(ResultPath)
	if errors.Is(err, fs.ErrNotExist) {
		return Result{}, false, nil
	}
	if err != nil {
		return Result{}, false, err
	}
	if !fi.Mode().IsRegular() {
		return Result{}, false, errors.New("the pool result file is not a regular file")
	}
	if fi.Size() > maxResultSize {
		return Result{}, false, errors.New("the pool result file is too big (over 64 KiB)")
	}
	data, err := f.Read(ResultPath)
	if errors.Is(err, fs.ErrNotExist) {
		return Result{}, false, nil
	}
	if err != nil {
		return Result{}, false, err
	}
	if len(data) > maxResultSize {
		return Result{}, false, errors.New("the pool result file is too big (over 64 KiB)")
	}
	var r Result
	if err := json.Unmarshal(data, &r); err != nil {
		return Result{}, false, errors.New("the pool result file is unreadable")
	}
	if !r.State.written() {
		// Unknown state (an older binary wrote French states): it says
		// nothing about the current request.
		return Result{}, false, nil
	}
	return r, true, nil
}

// written: a state that root writes (StateInterrupted never is).
func (s State) written() bool {
	switch s {
	case StateApplied, StateRefused, StateFailed, StateRunning:
		return true
	}
	return false
}

// WriteResult writes ResultPath atomically (0640 root:basalith: the
// console reads it). The message is cut to 1000 characters; r is not
// modified.
func WriteResult(f system.Files, r Result) error {
	if rs := []rune(r.Message); len(rs) > maxMessageRunes {
		r.Message = string(rs[:maxMessageRunes])
	}
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	return f.Write(ResultPath, append(data, '\n'), 0o640, "root", "basalith")
}
