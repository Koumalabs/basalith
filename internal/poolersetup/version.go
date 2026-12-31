package poolersetup

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/basalith/basalith/deploy"
)

// pinRe matches the "ENV PGBOUNCER_VERSION=X.Y.Z" line: the same variable gives
// the address of the archive that is compiled, so both cannot differ.
var pinRe = regexp.MustCompile(`^ENV PGBOUNCER_VERSION=(\d+\.\d+\.\d+)$`)

var version = mustVersion()

// Version is the version of PgBouncer the embedded Dockerfile compiles, "1.26.2".
func Version() string { return version }

func mustVersion() string {
	raw, err := deploy.PgBouncer.ReadFile("pgbouncer/Dockerfile")
	if err != nil {
		panic("embedded PgBouncer Dockerfile is unreadable: " + err.Error())
	}
	v, err := PinnedVersion(raw)
	if err != nil {
		panic(err.Error())
	}
	return v
}

// PinnedVersion reads the exact version a PgBouncer Dockerfile compiles. A
// comment line does not count; exactly one is required.
func PinnedVersion(dockerfile []byte) (string, error) {
	var found []string
	for _, line := range strings.Split(string(dockerfile), "\n") {
		if !strings.Contains(line, "PGBOUNCER_VERSION=") || strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		m := pinRe.FindStringSubmatch(strings.TrimSpace(line))
		if m == nil {
			return "", fmt.Errorf("the PgBouncer Dockerfile must give the exact version as \"ENV PGBOUNCER_VERSION=X.Y.Z\", found: %q", strings.TrimSpace(line))
		}
		found = append(found, m[1])
	}
	if len(found) != 1 {
		return "", fmt.Errorf("the PgBouncer Dockerfile must have exactly one \"ENV PGBOUNCER_VERSION=X.Y.Z\" line (found: %d)", len(found))
	}
	return found[0], nil
}
