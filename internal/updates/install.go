package updates

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"regexp"
	"time"

	"github.com/basalith/basalith/internal/release"
)

// An update started from the console: the console drops an InstallRequest,
// "basalith updates request" (root) checks it, installs and writes a Run.
const (
	// RequestTempDir (tmpfs, 1730 root:basalith): the console writes its
	// request there under a name starting with ".", then renames it into
	// RequestDir, which a .path unit watches.
	RequestTempDir = "/run/basalith/updates"
	RequestDir     = RequestTempDir + "/requests"
	// RunPath is the last update started from the console, 0640 root:basalith.
	RunPath = "/var/lib/basalith/updates-install.json"
	// MaxRequestSize caps a request, in bytes.
	MaxRequestSize = 1024
	// MaxRequestAge: an older request is refused.
	MaxRequestAge = 2 * time.Minute

	maxRequestFuture = 5 * time.Second
	maxRunSize       = 16 << 10
	maxMessageRunes  = 600
)

// InstallRequest asks for the version the console showed. The version is not
// an order: root only installs the latest one it knows (CheckInstall).
type InstallRequest struct {
	ID      string    `json:"id"`
	At      time.Time `json:"at"`
	Version string    `json:"version"`
}

var requestIDRe = regexp.MustCompile(`^[0-9a-f]{32}$`)

// ParseInstallRequest reads a request strictly. No message repeats the content
// received.
func ParseInstallRequest(raw []byte, now time.Time) (InstallRequest, error) {
	if len(raw) > MaxRequestSize {
		return InstallRequest{}, errors.New("request too big (over 1 KiB)")
	}
	bad := errors.New("request unreadable: invalid JSON, unknown field or extra text")
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var r InstallRequest
	if err := dec.Decode(&r); err != nil {
		return InstallRequest{}, bad
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return InstallRequest{}, bad
	}
	switch age := now.Sub(r.At); {
	case !requestIDRe.MatchString(r.ID):
		return InstallRequest{}, errors.New("invalid request ID (32 hexadecimal characters expected)")
	case r.At.IsZero():
		return InstallRequest{}, errors.New("request date missing")
	case age > MaxRequestAge:
		return InstallRequest{}, errors.New("request too old (over 2 minutes)")
	case age < -maxRequestFuture:
		return InstallRequest{}, errors.New("request dated in the future")
	case !release.Published(r.Version):
		return InstallRequest{}, errors.New("invalid version (vX.Y.Z expected)")
	}
	return r, nil
}

// CheckInstall says whether want may be installed over installed: it must be
// the latest version s knows, and newer. network: the network check is on.
func CheckInstall(s State, installed, want string, network bool) error {
	b := s.Basalith.WithInstalled(installed)
	switch {
	case !network:
		return errors.New("the network check is turned off (BASALITH_UPDATES_NETWORK=off)")
	case !release.Published(installed):
		return errors.New("this server does not run a published version of Basalith")
	case b.Latest == "" || want != b.Latest:
		return errors.New("this is not the latest version this server knows")
	case !newer(want, installed):
		return fmt.Errorf("Basalith %s is already installed", installed)
	}
	return nil
}

// States of a Run.
const (
	RunRunning   = "running"
	RunInstalled = "installed"
	RunRefused   = "refused" // nothing was changed
	RunFailed    = "failed"  // the previous version was put back, or could not be
	// RunInterrupted is never written: it is what Seen reads.
	RunInterrupted = "interrupted"
)

// Run is the last update started from the console.
type Run struct {
	ID      string `json:"id"`
	From    string `json:"from"`
	Version string `json:"version"`
	State   string `json:"state"`
	// Step: the current one (upgrade.StepBackup…), or the last one reached.
	Step string `json:"step,omitempty"`
	// Message: why it was refused or failed, on one line, without a secret.
	Message string `json:"message,omitempty"`
	// Inconsistent: it failed and the previous version could not be put back.
	Inconsistent bool `json:"inconsistent,omitempty"`
	// DowntimeSeconds, Held, Cache: as in Attempt. CacheWhy: why the keys of
	// the cache were lost.
	DowntimeSeconds int       `json:"downtimeSeconds,omitempty"`
	Held            bool      `json:"held,omitempty"`
	Cache           string    `json:"cache,omitempty"`
	CacheWhy        string    `json:"cacheWhy,omitempty"`
	Started         time.Time `json:"startedAt"`
	At              time.Time `json:"at"`
}

// Seen returns r as it must be read: "running" while nothing runs any more
// (serviceActive false) is an update that was cut. There is no time limit: a
// backup lasts what it lasts.
func (r Run) Seen(serviceActive bool) Run {
	if r.State == RunRunning && !serviceActive {
		r.State = RunInterrupted
	}
	return r
}

// clean reviews r, written or read: only what can be shown.
func (r Run) clean() (Run, bool) {
	switch r.State {
	case RunRunning, RunInstalled, RunRefused, RunFailed:
	default:
		return Run{}, false
	}
	if !requestIDRe.MatchString(r.ID) {
		return Run{}, false
	}
	r.From, r.Version = published(r.From), published(r.Version)
	r.Message, r.CacheWhy = cleanText(r.Message, maxMessageRunes), cleanText(r.CacheWhy, maxReasonRunes)
	r.Step = cleanText(r.Step, 20)
	if r.DowntimeSeconds < 0 || r.DowntimeSeconds > 86400 {
		r.DowntimeSeconds = 0
	}
	if r.Cache != CacheKept && r.Cache != CacheEmptied {
		r.Cache = ""
	}
	return r, true
}

// ReadRun reads RunPath. Missing, or in a state this version does not know:
// false, no error.
func ReadRun(f Reader) (Run, bool, error) {
	data, err := readCapped(f, RunPath, maxRunSize)
	if errors.Is(err, fs.ErrNotExist) {
		return Run{}, false, nil
	}
	if err != nil {
		return Run{}, false, err
	}
	var r Run
	if err := json.Unmarshal(data, &r); err != nil {
		return Run{}, false, fmt.Errorf("%s unreadable", RunPath)
	}
	r, ok := r.clean()
	return r, ok, nil
}

// WriteRun writes RunPath atomically, 0640 root:basalith: the console reads it.
func WriteRun(f FS, r Run) error {
	r, ok := r.clean()
	if !ok {
		return errors.New("invalid update result")
	}
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	return f.Write(RunPath, append(data, '\n'), 0o640, "root", "basalith")
}
