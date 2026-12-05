package poolsettings

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"time"
)

const (
	// TempDir (tmpfs, 1730 root:basalith): the console writes its request there
	// in a temporary file starting with ".", not watched, then renames it into
	// SpoolDir (same file system: atomic rename).
	TempDir = "/run/basalith/pool"
	// SpoolDir: the requests that are ready, watched by a .path unit.
	SpoolDir = TempDir + "/requests"
	// ResultPath is the result of the last request (0640 root:basalith).
	ResultPath = "/var/lib/basalith/pool-result.json"
	// MaxRequestSize caps a request, in bytes.
	MaxRequestSize = 4096
	// MaxRequestAge: an older request is ignored and deleted.
	MaxRequestAge = 2 * time.Minute
	// RunningFor: an older "running" result is taken as
	// interrupted.
	RunningFor = 7 * time.Minute

	maxRequestFuture = 5 * time.Second
)

// Digests: hexadecimal SHA-256 of the bytes read from pgbouncer.ini and
// basalith.conf. The request carries the ones the console saw: if they
// changed since, the files were modified in the meantime.
type Digests struct {
	Ini      string `json:"pgbouncer"`
	Postgres string `json:"postgres"`
}

// Request is a change request left by the console.
type Request struct {
	ID      string    `json:"id"`
	At      time.Time `json:"at"`
	Want    Values    `json:"values"`
	Digests Digests   `json:"digests"`
	Restart bool      `json:"restart,omitempty"`
}

var (
	requestID = regexp.MustCompile(`^[0-9a-f]{32}$`)
	digestRe  = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// ParseRequest reads a request strictly. No error message
// repeats the content received. The values are not validated here: see
// Validate.
func ParseRequest(raw []byte, now time.Time) (Request, error) {
	if len(raw) > MaxRequestSize {
		return Request{}, errors.New("request too big (over 4 KiB)")
	}
	bad := errors.New("request unreadable: invalid JSON, unknown field or extra text")
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var r Request
	if err := dec.Decode(&r); err != nil {
		return Request{}, bad
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return Request{}, bad
	}
	if !requestID.MatchString(r.ID) {
		return Request{}, errors.New("invalid request ID (32 hexadecimal characters expected)")
	}
	if r.At.IsZero() {
		return Request{}, errors.New("request date missing")
	}
	if age := now.Sub(r.At); age > MaxRequestAge {
		return Request{}, errors.New("request too old (over 2 minutes)")
	} else if age < -maxRequestFuture {
		return Request{}, errors.New("request dated in the future")
	}
	if !digestRe.MatchString(r.Digests.Ini) || !digestRe.MatchString(r.Digests.Postgres) {
		return Request{}, errors.New("invalid digest (64 hexadecimal characters expected)")
	}
	if r.Want.Mode == "" {
		return Request{}, errors.New("pool mode missing")
	}
	return r, nil
}
