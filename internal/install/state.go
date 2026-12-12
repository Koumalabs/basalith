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

// stepCount is the number of steps (len(steps), checked by a test).
const stepCount = 9

// legacySteps is the number of steps before the cache one (Basalith 0.1).
const legacySteps = 8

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
	// Steps is the number of steps the numbering of Done counts. Absent: a
	// state from before the cache step (8 steps); Load migrates it.
	Steps int `json:"steps,omitempty"`
	// Installed is what Basalith put on the server, file by file and
	// package by package, so that uninstall names only that. Nil: a state
	// from an earlier version, unknown.
	Installed *Installed `json:"installed,omitempty"`

	files system.Files
	path  string
}

// Installed is what Basalith installed or wrote on the server. Empty fields:
// nothing of that kind (Docker already there, for example).
type Installed struct {
	// DockerPackages are the Docker packages Basalith installed (docker-ce
	// and its companions, or the distribution's docker.io).
	DockerPackages []string `json:"dockerPackages,omitempty"`
	// DockerChecked: written only by step 1 (recordDocker) once it knows
	// which Docker packages Basalith installed; DockerPackages empty then
	// means Docker was already there. False: unknown (the record was
	// created by something else, such as MemoryBase, on an older server).
	DockerChecked bool `json:"dockerChecked,omitempty"`
	// DockerSource, DockerKey: Basalith wrote /etc/apt/sources.list.d/docker.sources,
	// /etc/apt/keyrings/docker.asc (a source or key already there is never
	// Basalith's).
	DockerSource bool `json:"dockerSource,omitempty"`
	DockerKey    bool `json:"dockerKey,omitempty"`
	// Packages are the other packages Basalith installed (fail2ban and its
	// companions, see guard.Packages).
	Packages []string `json:"packages,omitempty"`
	// PackagesChecked: the fail2ban step ran with this version and knew what
	// was there before it; a package of guard.Packages missing from Packages
	// was then already there. False: unknown.
	PackagesChecked bool `json:"packagesChecked,omitempty"`
	// MemoryBase is the memory, in bytes, the settings are computed from.
	MemoryBase uint64 `json:"memoryBase,omitempty"`
}

// Load reads the state; a missing file gives an empty state.
func Load(f system.Files, path string) (State, error) {
	s := State{Version: stateVersion, Done: map[string]string{}, files: f, path: path}
	raw, err := f.Read(path)
	if errors.Is(err, fs.ErrNotExist) {
		s.Steps = stepCount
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
	s.migrate()
	s.files, s.path = f, path
	return s, nil
}

// migrate brings a state from before the cache step to the current
// numbering. The new step comes last, so the numbers of the others do not
// change. An installation that finished its 8 steps had no cache, and the
// cache module stays off on an update: its step is marked done, with the
// date of the last one, so that upgrade and module accept the installation.
// A state stopped halfway is left as it is: the missing steps, the cache
// one included, run in order. Written at the next Save; an earlier version
// ignores the key.
func (s *State) migrate() {
	if s.Steps != 0 {
		return
	}
	s.Steps = stepCount
	for n := 1; n <= legacySteps; n++ {
		if !s.IsDone(n) {
			return
		}
	}
	for n := legacySteps + 1; n <= stepCount; n++ {
		if !s.IsDone(n) {
			s.Done[strconv.Itoa(n)] = s.Done[strconv.Itoa(legacySteps)]
		}
	}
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
