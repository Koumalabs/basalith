// Package updates checks the updates (Basalith, upstream Postgres, requested
// restart, Ubuntu fixes) and keeps the state file that the
// console, doctor, status and the alerts read.
package updates

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"time"

	"github.com/basalith/basalith/internal/release"
)

// StatePath is the state file of the checks, written by the
// check alone (updates check), 0640 root:basalith.
const StatePath = "/var/lib/basalith/updates.json"

// Reader reads files (system.Files satisfies it).
type Reader interface {
	Read(path string) ([]byte, error)
	Lstat(path string) (fs.FileInfo, error)
}

// FS reads and writes files; Write is atomic (system.Files).
type FS interface {
	Reader
	Write(path string, data []byte, perm fs.FileMode, owner, group string) error
}

// maxStateSize bounds the reading of the state file.
const maxStateSize = 1 << 20

// Status is the state of a check.
type Status string

const (
	StatusOK            Status = "ok"
	StatusAttention     Status = "warning"
	StatusError         Status = "error"
	StatusNotConfigured Status = "not-configured" // no source of Basalith versions
	StatusOff           Status = "disabled"       // network check turned off by a setting
)

// State is the content of the state file.
type State struct {
	CheckedAt time.Time     `json:"checkedAt"`
	Basalith  BasalithCheck `json:"basalith"`
	Postgres  PostgresCheck `json:"postgres"`
	Reboot    RebootCheck   `json:"reboot"`
	Ubuntu    UbuntuCheck   `json:"ubuntu"`
}

// BasalithCheck compares the binary in place to the latest published version
// (signed release.json). Latest, SecuritySince, Postgres, PgBouncer and Summary
// are those of the last successful read of this check, empty
// otherwise. Security: the latest version is a security update for
// this server (release.NeedsSecurity).
type BasalithCheck struct {
	Status        Status `json:"status"`
	Installed     string `json:"installed"`
	Latest        string `json:"latest"`
	SecuritySince string `json:"securitySince"`
	Postgres      string `json:"postgres"`
	PgBouncer     string `json:"pgbouncer"`
	Summary       string `json:"summary"`
	// Components are the images of Latest; nil: it does not say.
	Components  release.Components `json:"components,omitempty"`
	Security    bool               `json:"security"`
	LastSuccess time.Time          `json:"lastSuccess,omitzero"`
	// FailingSince: start of the check outage (status
	// "error"), carried over as long as it lasts.
	FailingSince time.Time `json:"failingSince,omitzero"`
	Error        string    `json:"error,omitempty"`
}

// PostgresCheck compares the embedded minor to the latest upstream minor of
// the same major. BehindSince: since when upstream has been newer (zero
// otherwise), for the "Postgres behind" alert.
type PostgresCheck struct {
	Status      Status    `json:"status"`
	Embedded    string    `json:"embedded"`
	Upstream    string    `json:"upstream"`
	EOL         time.Time `json:"eol,omitzero"`
	BehindSince time.Time `json:"behindSince,omitzero"`
	Detail      string    `json:"detail,omitempty"`
}

// RebootCheck says whether Ubuntu asks for a restart (/var/run/reboot-required).
type RebootCheck struct {
	Required bool      `json:"required"`
	Since    time.Time `json:"since,omitzero"`
	Packages []string  `json:"packages,omitempty"`
}

// UbuntuCheck says whether unattended-upgrades is active and how many security
// fixes are waiting, and since when.
type UbuntuCheck struct {
	Status          Status    `json:"status"`
	Unattended      bool      `json:"unattended"`
	SecurityPending int       `json:"securityPending"`
	PendingSince    time.Time `json:"pendingSince,omitzero"`
}

// ReadState reads the state file. Missing: an error that satisfies
// errors.Is(err, fs.ErrNotExist). A symbolic link, a file that is not
// regular or is over 1 MiB is refused.
func ReadState(f Reader) (State, error) {
	data, err := readCapped(f, StatePath, maxStateSize)
	if err != nil {
		return State{}, err
	}
	var s State
	if err := json.Unmarshal(data, &s); err != nil {
		return State{}, fmt.Errorf("%s unreadable: %w", StatePath, err)
	}
	return s, nil
}

// WriteState writes the state file atomically, 0640 root:basalith:
// the console reads it.
func WriteState(f FS, s State) error {
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return f.Write(StatePath, append(data, '\n'), 0o640, "root", "basalith")
}

// readCapped reads a regular file (not a symbolic link) of at most max
// bytes. The size is checked before and after reading.
func readCapped(f Reader, path string, max int64) ([]byte, error) {
	fi, err := f.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", path)
	}
	if fi.Size() > max {
		return nil, errTooBig(path, max)
	}
	data, err := f.Read(path)
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > max {
		return nil, errTooBig(path, max)
	}
	return data, nil
}

func errTooBig(path string, max int64) error {
	return errors.New(path + " is too big (over " + fmt.Sprint(max>>10) + " KiB)")
}
