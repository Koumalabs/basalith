package poolersetup

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/basalith/basalith/deploy"
)

// pinRe matches the exact version of an "apk add ... pgbouncer=X.Y.Z-rN" line.
var pinRe = regexp.MustCompile(`(?:^|\s)pgbouncer=(\d+\.\d+\.\d+)-r\d+(?:\s|\\|$)`)

var version = mustVersion()

// Version is the version of PgBouncer the embedded Dockerfile pins, "1.24.0".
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

// PinnedVersion reads the exact version a PgBouncer Dockerfile pins, without
// the Alpine revision. A comment line does not count; exactly one is required.
func PinnedVersion(dockerfile []byte) (string, error) {
	var found []string
	for _, line := range strings.Split(string(dockerfile), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "#") || !strings.Contains(line, "apk add") {
			continue
		}
		m := pinRe.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		if err := checkFallback(line, m[1]); err != nil {
			return "", err
		}
		found = append(found, m[1])
	}
	if len(found) != 1 {
		return "", fmt.Errorf("the PgBouncer Dockerfile must pin the exact version on one \"apk add ... pgbouncer=X.Y.Z-rN\" line (found: %d)", len(found))
	}
	return found[0], nil
}

// checkFallback checks the other "pgbouncer..." packages on the pinned line.
// The only one allowed is the fallback on the same minor ("pgbouncer~X.Y"),
// installed when Alpine no longer has the exact revision: release.json says
// X.Y.Z, the server may get another revision of X.Y, never another minor.
func checkFallback(line, pinned string) error {
	minor := pinned[:strings.LastIndex(pinned, ".")]
	for _, tok := range strings.Fields(line) {
		tok = strings.Trim(tok, `'"();\`)
		if !strings.HasPrefix(tok, "pgbouncer") || pinRe.MatchString(tok) {
			continue
		}
		if tok != "pgbouncer~"+minor {
			return fmt.Errorf("the PgBouncer Dockerfile may only fall back on the same minor (\"pgbouncer~%s\"), found: %q", minor, tok)
		}
	}
	return nil
}
