package release

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Manifest is the signed release.json of a version: what it brings,
// readable without downloading the binary.
type Manifest struct {
	Version       string `json:"version"`       // "vX.Y.Z", equal to version.txt
	SecuritySince string `json:"securitySince"` // first version of the current security fix, or empty
	Postgres      string `json:"postgres"`      // "17.5"
	PgBouncer     string `json:"pgbouncer"`     // "1.24.1"
	Summary       string `json:"summary"`       // 280 characters at most
}

const maxSummaryRunes = 280

var (
	postgresRe  = regexp.MustCompile(`^\d+\.\d+$`)
	pgbouncerRe = regexp.MustCompile(`^\d+\.\d+\.\d+$`)
	publishedRe = regexp.MustCompile(`^v\d+\.\d+\.\d+$`)
)

// Latest reads the release.json of the latest version: checksums.txt and its
// signature, then version.txt and release.json, each verified by its signed
// sum. The binary is never downloaded.
func (f Fetcher) Latest(ctx context.Context) (Manifest, error) {
	sums, served, err := f.verified(ctx, "")
	if err != nil {
		return Manifest{}, err
	}
	return f.manifest(ctx, sums, served)
}

// manifest reads the release.json of the latest version, already verified as
// served by its signed sums.
func (f Fetcher) manifest(ctx context.Context, sums []byte, served string) (Manifest, error) {
	raw, err := f.getSigned(ctx, "", "release.json", sums)
	if err != nil {
		return Manifest{}, err
	}
	return ParseManifest(raw, served)
}

// ParseManifest reads and validates a release.json. signedVersion is the version
// of version.txt (signed): the manifest must repeat it. Unknown fields
// are refused, and the messages do not repeat the received content.
func ParseManifest(raw []byte, signedVersion string) (Manifest, error) {
	var zero, m Manifest
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&m); err != nil {
		return zero, errors.New("release.json unreadable or with an unexpected field")
	}
	if _, err := dec.Token(); err != io.EOF {
		return zero, errors.New("release.json unreadable: content after the object")
	}
	signed, err := normalizeVersion(signedVersion)
	if err != nil {
		return zero, fmt.Errorf("release.json: invalid signed version: %w", err)
	}
	if v, err := normalizeVersion(m.Version); err != nil || v != signed {
		return zero, fmt.Errorf("release.json: the version does not match version.txt (%s)", signed)
	}
	m.Version = signed
	if m.SecuritySince != "" {
		if !publishedRe.MatchString(m.SecuritySince) {
			return zero, errors.New("release.json: securitySince must be empty or of the form vX.Y.Z")
		}
		c, err := CompareVersions(m.SecuritySince, m.Version)
		if err != nil || c > 0 {
			return zero, errors.New("release.json: securitySince is later than the version")
		}
	}
	if !postgresRe.MatchString(m.Postgres) {
		return zero, errors.New("release.json: postgres must be of the form X.Y")
	}
	if !pgbouncerRe.MatchString(m.PgBouncer) {
		return zero, errors.New("release.json: pgbouncer must be of the form X.Y.Z")
	}
	if utf8.RuneCountInString(m.Summary) > maxSummaryRunes {
		return zero, fmt.Errorf("release.json: summary is too long (%d characters at most)", maxSummaryRunes)
	}
	if strings.IndexFunc(m.Summary, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) }) >= 0 {
		return zero, errors.New("release.json: summary contains a control or invisible character")
	}
	return m, nil
}

// NeedsSecurity says whether the installed version precedes the announced
// security fix. False if either version is missing or is not comparable
// ("dev").
func NeedsSecurity(installed string, m Manifest) bool {
	if installed == "" || m.SecuritySince == "" {
		return false
	}
	c, err := CompareVersions(installed, m.SecuritySince)
	return err == nil && c < 0
}

// Published says whether version is a published number ("vX.Y.Z", not v0.0.0).
func Published(version string) bool {
	return publishedRe.MatchString(version) && version != "v0.0.0"
}

// Configured says whether baseURL points to real versions: the default does not
// count as long as OWNER is not replaced.
func Configured(baseURL string) bool {
	if baseURL == "" {
		baseURL = DefaultBaseURL
	}
	return !strings.Contains(baseURL, "OWNER")
}
