package install

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"strconv"
	"time"

	"github.com/basalith/basalith/internal/system"
)

// StatePath is the install state: the steps done and the digest
// of the settings applied, with no secret and no setting (basalith.conf
// is the source of truth).
const StatePath = "/var/lib/basalith/install-state.json"

const stateVersion = 1

// StateInputs are the choices earlier versions read. This
// version writes them, copied from basalith.conf, so that a rollback
// (update rollback, --allow-downgrade) finds the domain and the
// port again; it reads them back only to migrate a state from an earlier version.
type StateInputs struct {
	Domain       string `json:"domain"`
	Email        string `json:"email"`
	AdminEmail   string `json:"adminEmail"`
	PoolerPort   int    `json:"poolerPort"`
	UseTailscale bool   `json:"useTailscale"`
}

// State is the content of install-state.json.
type State struct {
	Version int `json:"version"`
	// Inputs: copy of the choices for earlier versions (see
	// StateInputs).
	Inputs *StateInputs      `json:"inputs,omitempty"`
	Done   map[string]string `json:"done"` // step number → RFC 3339 date (UTC)
	// SettingsDigest is the digest (config.Settings.Digest) of the settings
	// the done steps were applied with: a done step
	// is skipped only if the settings have not changed since.
	SettingsDigest string `json:"settingsDigest,omitempty"`
	// SettingsInConf: basalith.conf holds the settings (written by this
	// version); Inputs is then no longer read. Absent: state from an
	// earlier version, whose choices are still in Inputs.
	SettingsInConf bool `json:"settingsInConf,omitempty"`
	// StatementsPurged: the query statistics (pg_stat_statements) were
	// cleared once track_utility was set to off. Absent from older states:
	// false, so an existing installation clears them on its first update.
	StatementsPurged bool `json:"statementsPurged,omitempty"`

	files system.Files
	path  string
}

// Load reads the state; a missing file gives an empty state.
func Load(f system.Files, path string) (State, error) {
	s := State{Version: stateVersion, Done: map[string]string{}, files: f, path: path}
	raw, err := f.Read(path)
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return State{}, fmt.Errorf("reading %s: %w", path, err)
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		return State{}, fmt.Errorf("%s is unreadable: delete it to start over from the beginning", path)
	}
	if s.Version != stateVersion {
		return State{}, fmt.Errorf("%s comes from another version of Basalith (version %d)", path, s.Version)
	}
	if s.Done == nil {
		s.Done = map[string]string{}
	}
	s.files, s.path = f, path
	return s, nil
}

// IsDone says whether the step is done.
func (s State) IsDone(step int) bool {
	_, ok := s.Done[strconv.Itoa(step)]
	return ok
}

// DoneCount counts the done steps.
func (s State) DoneCount() int { return len(s.Done) }

// MarkDone marks the step done at date at, then writes the file.
func (s State) MarkDone(step int, at time.Time) error {
	s.Done[strconv.Itoa(step)] = at.UTC().Format(time.RFC3339)
	return s.Save()
}

// Save writes the file (0600 root), atomically.
func (s State) Save() error {
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	if err := s.files.Write(s.path, append(data, '\n'), 0o600, "root", "root"); err != nil {
		return fmt.Errorf("writing %s: %w", s.path, err)
	}
	return nil
}
