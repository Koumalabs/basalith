package release

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
)

// Names of the components a version brings.
const (
	ComponentPostgres  = "postgres"
	ComponentPgBouncer = "pgbouncer"
	ComponentValkey    = "valkey"
)

// componentsFile is the signed components.json of a version.
const componentsFile = "components.json"

// Component is a program Basalith runs in a container. Image identifies its
// image exactly: two versions of Basalith with the same Image run the same one.
type Component struct {
	Version string `json:"version"` // "18.7", "1.24.0"
	Image   string `json:"image"`   // reference by digest, or content tag of an image built on the server
}

// Components are the components of a version, by name. nil: unknown.
type Components map[string]Component

var (
	componentVersionRe = regexp.MustCompile(`^\d{1,4}(\.\d{1,4}){1,3}$`)
	componentImageRe   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/:@-]{0,299}$`)
)

// valid says whether c can be compared and shown.
func (c Component) valid() bool {
	return componentVersionRe.MatchString(c.Version) && componentImageRe.MatchString(c.Image)
}

// Clean returns the known components that are valid; nil if there is none.
func (cs Components) Clean() Components {
	var out Components
	for _, name := range []string{ComponentPostgres, ComponentPgBouncer, ComponentValkey} {
		if c, ok := cs[name]; ok && c.valid() {
			if out == nil {
				out = Components{}
			}
			out[name] = c
		}
	}
	return out
}

type componentsDoc struct {
	Version    string                     `json:"version"` // "vX.Y.Z", equal to version.txt
	Components map[string]json.RawMessage `json:"components"`
}

// ParseComponents reads a components.json. Unlike release.json, it is read
// leniently, so that later versions can add to it: unknown fields and
// components are ignored, and an entry that cannot be used is dropped alone.
// signedVersion is the version of version.txt (signed): the file must repeat
// it. The messages do not repeat the received content.
func ParseComponents(raw []byte, signedVersion string) (Components, error) {
	var doc componentsDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, errors.New(componentsFile + " unreadable")
	}
	signed, err := normalizeVersion(signedVersion)
	if err != nil {
		return nil, fmt.Errorf("%s: invalid signed version: %w", componentsFile, err)
	}
	if v, err := normalizeVersion(doc.Version); err != nil || v != signed {
		return nil, fmt.Errorf("%s: the version does not match version.txt (%s)", componentsFile, signed)
	}
	cs := Components{}
	for name, r := range doc.Components {
		var c Component
		if json.Unmarshal(r, &c) == nil {
			cs[name] = c
		}
	}
	if cs = cs.Clean(); cs == nil {
		return nil, errors.New(componentsFile + ": no usable component")
	}
	return cs, nil
}

// MarshalComponents writes the components.json of version.
func MarshalComponents(version string, cs Components) ([]byte, error) {
	raw, err := json.MarshalIndent(struct {
		Version    string     `json:"version"`
		Components Components `json:"components"`
	}{version, cs}, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(raw, '\n'), nil
}

// LatestWithComponents is Latest, plus the signed components.json of the same
// version. Its absence (versions up to v0.2.0) or a file that cannot be used
// gives nil components, never an error: a security update must not be hidden
// by it.
func (f Fetcher) LatestWithComponents(ctx context.Context) (Manifest, Components, error) {
	var zero Manifest
	sums, served, err := f.verified(ctx, "")
	if err != nil {
		return zero, nil, err
	}
	m, err := f.manifest(ctx, sums, served)
	if err != nil {
		return zero, nil, err
	}
	raw, err := f.getSigned(ctx, "", componentsFile, sums)
	if err != nil {
		return m, nil, nil
	}
	cs, err := ParseComponents(raw, served)
	if err != nil {
		return m, nil, nil
	}
	return m, cs, nil
}
