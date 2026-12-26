// Command manifest writes the release.json of a version (see
// internal/release.Manifest): what the version brings, readable without
// downloading the binary. It is listed in checksums.txt, so the signature
// covers it. Run by deploy/release/prepare.sh:
//
//		go run ./deploy/release/manifest -version vX.Y.Z -summary "<text>" -out build/release/release.json
//
//	  - securitySince comes from deploy/release/security-since (empty: no
//	    security release); a number newer than the version is refused;
//	    with -snapshot (make release-snapshot), it stays empty;
//	  - postgres is the binary's (pgsetup.Version);
//	  - pgbouncer is the one the Dockerfile pins ("pgbouncer=X.Y.Z-rN",
//	    without the Alpine revision; the "pgbouncer~X.Y" fallback on the same
//	    line is allowed, another minor is refused);
//	  - the output is read back by release.ParseManifest: what the server
//	    would refuse is never written.
//
// It also writes components.json next to it: the version and the exact image
// of Postgres, PgBouncer and Valkey (internal/components). release.json cannot
// carry them: v0.2.0 refuses the whole file on a field it does not know.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/basalith/basalith/internal/components"
	"github.com/basalith/basalith/internal/pgsetup"
	"github.com/basalith/basalith/internal/poolersetup"
	"github.com/basalith/basalith/internal/release"
)

const (
	securitySincePath = "deploy/release/security-since"
	dockerfilePath    = "deploy/pgbouncer/Dockerfile"
)

var tagRe = regexp.MustCompile(`^v(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})$`)

func main() {
	if err := run(os.Args[1:], os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "manifest:", err)
		os.Exit(1)
	}
}

func run(args []string, stderr io.Writer) error {
	fs := flag.NewFlagSet("manifest", flag.ContinueOnError)
	fs.SetOutput(stderr)
	version := fs.String("version", "", "published version, vX.Y.Z")
	summary := fs.String("summary", "", "summary of the version (280 characters at most), empty if none")
	out := fs.String("out", "build/release/release.json", "file to write")
	root := fs.String("root", ".", "repository root")
	snapshot := fs.Bool("snapshot", false, "local trial (make release-snapshot): securitySince left empty")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return errors.New("unexpected argument: " + fs.Arg(0))
	}
	if !tagRe.MatchString(*version) {
		return errors.New("-version must look like vX.Y.Z")
	}

	since, err := readSecuritySince(filepath.Join(*root, securitySincePath), *version, *snapshot)
	if err != nil {
		return err
	}
	dockerfile, err := os.ReadFile(filepath.Join(*root, dockerfilePath))
	if err != nil {
		return fmt.Errorf("reading the PgBouncer Dockerfile: %w", err)
	}
	bouncer, err := poolersetup.PinnedVersion(dockerfile)
	if err != nil {
		return err
	}
	m := release.Manifest{
		Version:       *version,
		SecuritySince: since,
		Postgres:      pgsetup.Version(),
		PgBouncer:     bouncer,
		Summary:       strings.TrimSpace(*summary),
	}
	raw, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	// What the server will read: refuse here rather than on users' servers.
	if _, err := release.ParseManifest(raw, *version); err != nil {
		return fmt.Errorf("the release.json produced would be refused: %w", err)
	}
	if err := write(*out, raw); err != nil {
		return err
	}

	raw, err = release.MarshalComponents(*version, components.Embedded())
	if err != nil {
		return err
	}
	read, err := release.ParseComponents(raw, *version)
	if err != nil {
		return fmt.Errorf("the components.json produced would be ignored: %w", err)
	}
	if !maps.Equal(read, components.Embedded()) {
		return errors.New("the components.json produced would be read without one of its components")
	}
	return write(filepath.Join(filepath.Dir(*out), "components.json"), raw)
}

func write(path string, raw []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, raw, 0o644)
}

// readSecuritySince reads security-since: empty, or a vX.Y.Z number that is
// not newer than the published version. In a local trial (snapshot, version
// v0.0.0), the format is checked but the number is not kept: it would always
// be newer than v0.0.0.
func readSecuritySince(path, version string, snapshot bool) (string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("reading security-since: %w", err)
	}
	since := strings.TrimSpace(string(raw))
	if since == "" {
		return "", nil
	}
	c, err := release.CompareVersions(since, version)
	if err != nil || !tagRe.MatchString(since) {
		return "", fmt.Errorf("security-since must be empty or look like vX.Y.Z (read: %q)", since)
	}
	if snapshot {
		return "", nil
	}
	if c > 0 {
		return "", fmt.Errorf("security-since (%s) is newer than the published version (%s): fix the file", since, version)
	}
	return since, nil
}
