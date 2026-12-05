package install

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"regexp"
	"strings"
	"time"

	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/units"
)

// The console's request to add a domain (Domain page), on the model of the
// pool requests (poolsettings): the console writes it to DomainTempDir then
// renames it into DomainSpoolDir; basalith-domain-request.service, as root,
// runs AddDomain and writes DomainResultPath, which the console reads.
const (
	DomainTempDir  = units.DomainDropDir
	DomainSpoolDir = units.DomainSpoolDir
	// DomainResultPath: the result of the last request (0640 root:basalith).
	// It holds texts written by Basalith only, never a secret.
	DomainResultPath = "/var/lib/basalith/domain-result.json"
	// DomainMaxRequestSize caps a request, in bytes.
	DomainMaxRequestSize = 4096
	// DomainMaxRequestAge: an older request is ignored and deleted.
	DomainMaxRequestAge = 2 * time.Minute
	// DomainRunningFor: an older "running" result is taken as interrupted
	// (the service stops at 10 minutes, TimeoutStartSec).
	DomainRunningFor = 12 * time.Minute

	domainMaxFuture      = 5 * time.Second
	domainMaxResultSize  = 64 << 10
	domainMaxResultRunes = 1000
)

// DomainNoteRestartConsole: the note of a "done" result whose only failure
// was the console restart (MsgConsoleNotRestarted).
const DomainNoteRestartConsole = "The domain is set. Restart the console to finish: sudo systemctl restart basalith-console"

// DomainNoteReloadPending is appended to DomainNoteRestartConsole when the
// PgBouncer RELOAD is still pending too (ErrReloadPending).
const DomainNoteReloadPending = " PgBouncer still serves the previous certificate: run sudo basalith cert renew."

// DomainRequest is a request left by the console.
type DomainRequest struct {
	ID     string    `json:"id"`
	At     time.Time `json:"at"`
	Domain string    `json:"domain"`
}

var domainRequestID = regexp.MustCompile(`^[0-9a-f]{32}$`)

// NormalizeDomain is the domain as AddDomain takes it: no spaces, lowercase,
// no final dot.
func NormalizeDomain(d string) string {
	return strings.ToLower(strings.TrimSuffix(strings.TrimSpace(d), "."))
}

// ValidDomain says whether d (normalized) is a domain name as --domain
// accepts it, never an IP address.
func ValidDomain(d string) bool { return validDomain(d) }

// ParseDomainRequest reads a request strictly; the domain comes back
// normalized. No error message repeats the content received.
func ParseDomainRequest(raw []byte, now time.Time) (DomainRequest, error) {
	if len(raw) > DomainMaxRequestSize {
		return DomainRequest{}, errors.New("request too big (over 4 KiB)")
	}
	bad := errors.New("request unreadable: invalid JSON, unknown field or extra text")
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var r DomainRequest
	if err := dec.Decode(&r); err != nil {
		return DomainRequest{}, bad
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return DomainRequest{}, bad
	}
	if !domainRequestID.MatchString(r.ID) {
		return DomainRequest{}, errors.New("invalid request ID (32 hexadecimal characters expected)")
	}
	if r.At.IsZero() {
		return DomainRequest{}, errors.New("request date missing")
	}
	if age := now.Sub(r.At); age > DomainMaxRequestAge {
		return DomainRequest{}, errors.New("request too old (over 2 minutes)")
	} else if age < -domainMaxFuture {
		return DomainRequest{}, errors.New("request dated in the future")
	}
	if strings.TrimSpace(r.Domain) == "" {
		return DomainRequest{}, errors.New("domain missing")
	}
	r.Domain = NormalizeDomain(r.Domain)
	if !validDomain(r.Domain) {
		return DomainRequest{}, errors.New("not a valid domain name: give the full name, for example db.example.com")
	}
	return r, nil
}

// DomainState: where the last request stands.
type DomainState string

const (
	DomainRunning DomainState = "running"
	DomainDone    DomainState = "done"
	DomainFailed  DomainState = "failed"
	DomainRefused DomainState = "refused"
	// DomainInterrupted is never written: it is what Interrupted reads.
	DomainInterrupted DomainState = "interrupted"
)

// DomainResult: the result of the last request, written by root, read by the
// console. Cause and Fix: what happened and what to do (failure or refusal),
// texts of Basalith only. Note: on a success, what is left to do
// (DomainNoteRestartConsole).
type DomainResult struct {
	ID      string      `json:"id"`
	State   DomainState `json:"state"`
	Domain  string      `json:"domain"`
	Cause   string      `json:"cause,omitempty"`
	Fix     string      `json:"fix,omitempty"`
	Note    string      `json:"note,omitempty"`
	Started time.Time   `json:"startedAt"`
	At      time.Time   `json:"at"`
}

// Interrupted says whether a "running" result will never finish: older than
// DomainRunningFor, or the service that handles it is inactive.
func (r DomainResult) Interrupted(now time.Time, serviceActive bool) bool {
	if r.State != DomainRunning {
		return false
	}
	return now.Sub(r.Started) > DomainRunningFor || !serviceActive
}

func (s DomainState) written() bool {
	switch s {
	case DomainRunning, DomainDone, DomainFailed, DomainRefused:
		return true
	}
	return false
}

// ReadDomainResult reads DomainResultPath (a regular file, 64 KiB at most).
// Missing, or an unknown state: false, no error.
func ReadDomainResult(f system.Files) (DomainResult, bool, error) {
	fi, err := f.Lstat(DomainResultPath)
	if errors.Is(err, fs.ErrNotExist) {
		return DomainResult{}, false, nil
	}
	if err != nil {
		return DomainResult{}, false, err
	}
	if !fi.Mode().IsRegular() {
		return DomainResult{}, false, errors.New("the domain result file is not a regular file")
	}
	if fi.Size() > domainMaxResultSize {
		return DomainResult{}, false, errors.New("the domain result file is too big (over 64 KiB)")
	}
	data, err := f.Read(DomainResultPath)
	if errors.Is(err, fs.ErrNotExist) {
		return DomainResult{}, false, nil
	}
	if err != nil {
		return DomainResult{}, false, err
	}
	var r DomainResult
	if err := json.Unmarshal(data, &r); err != nil {
		return DomainResult{}, false, errors.New("the domain result file is unreadable")
	}
	if !r.State.written() {
		return DomainResult{}, false, nil
	}
	return r, true, nil
}

// WriteDomainResult writes DomainResultPath atomically (0640 root:basalith:
// the console reads it). Cause and Fix are cut to 1000 characters.
func WriteDomainResult(f system.Files, r DomainResult) error {
	cut := func(s string) string {
		if rs := []rune(s); len(rs) > domainMaxResultRunes {
			return string(rs[:domainMaxResultRunes])
		}
		return s
	}
	r.Cause, r.Fix = cut(r.Cause), cut(r.Fix)
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	return f.Write(DomainResultPath, append(data, '\n'), 0o640, "root", "basalith")
}
