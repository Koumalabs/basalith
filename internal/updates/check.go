package updates

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/basalith/basalith/internal/pgsetup"
	"github.com/basalith/basalith/internal/release"
	"github.com/basalith/basalith/internal/system"
)

// eolWarning: an end of Postgres support closer than this is a
// warning (6 months).
const eolWarning = 183 * 24 * time.Hour

// maxErrorRunes bounds the error text kept in the state file.
const maxErrorRunes = 300

// CheckDeps is what the check needs.
type CheckDeps struct {
	Files  system.Files
	Runner system.Runner
	// Latest reads the signed release.json of the latest version and its
	// components, nil if unknown (release.Fetcher.LatestWithComponents).
	Latest func(ctx context.Context) (release.Manifest, release.Components, error)
	// PGVersions reads the postgresql.org feed (FetchPGVersions).
	PGVersions func(ctx context.Context) ([]byte, error)
	Installed  string // version of the binary in place (buildinfo.Version)
	// Embedded is the Postgres version the binary ships; empty means
	// pgsetup.Version() (production). The tests pin it.
	Embedded string
	BaseURL  string // address of the versions (release.Fetcher.BaseURL)
	Network  bool   // false: no network check (BASALITH_UPDATES_NETWORK=off)
	Now      func() time.Time
	// Previous is the previous state (zero if there is none): the dates
	// (LastSuccess, BehindSince, Since, PendingSince) are carried over from it as
	// long as the situation lasts.
	Previous State
}

// Check runs all the checks. It never returns an error: each
// part carries its own status. Nothing is written (WriteState).
func Check(ctx context.Context, d CheckDeps) State {
	now := time.Now
	if d.Now != nil {
		now = d.Now
	}
	t := now()
	s := State{CheckedAt: t}
	s.Basalith = checkBasalith(ctx, d, t)
	if s.Basalith.Status == StatusError {
		s.Basalith.FailingSince = t
		if prev := d.Previous.Basalith; prev.Status == StatusError && !prev.FailingSince.IsZero() && !prev.FailingSince.After(t) {
			s.Basalith.FailingSince = prev.FailingSince
		}
	}
	s.Postgres = checkPostgres(ctx, d, s.Basalith, t)
	s.Reboot = checkReboot(d.Files, d.Previous.Reboot)
	s.Ubuntu = checkUbuntu(ctx, d.Files, d.Runner, d.Previous.Ubuntu, t)
	return s
}

func checkBasalith(ctx context.Context, d CheckDeps, now time.Time) BasalithCheck {
	b := BasalithCheck{Installed: d.Installed, LastSuccess: d.Previous.Basalith.LastSuccess}
	switch {
	case !d.Network:
		// Turning the network off does not erase a known security update.
		b.Status = StatusOff
		return b.withManifest(carried(d.Previous.Basalith))
	case !release.Published(d.Installed) || !release.Configured(d.BaseURL):
		b.Status = StatusNotConfigured
		return b
	case d.Latest == nil:
		b.Status = StatusError
		b.Error = "no source of versions"
		return b.withManifest(carried(d.Previous.Basalith))
	}
	m, cs, err := d.Latest(ctx)
	if err != nil {
		// Never "up to date" on a failure: the status is "error". The
		// last version read (signed, revalidated) is kept, so that an
		// outage does not hide a known security update.
		b.Status = StatusError
		b.Error = cleanText("unable to check: "+err.Error(), maxErrorRunes)
		return b.withManifest(carried(d.Previous.Basalith))
	}
	// m comes from release.ParseManifest: versions in the right format, summary bounded
	// and without control or invisible characters.
	b = b.withManifest(m, cs, true)
	b.LastSuccess = now
	b.Status = StatusOK
	if b.Security {
		b.Status = StatusAttention
	}
	return b
}

// withManifest copies the fields of version m and its components (if ok) and
// recomputes Security against the binary in place: it is never copied.
func (b BasalithCheck) withManifest(m release.Manifest, cs release.Components, ok bool) BasalithCheck {
	if !ok {
		return b
	}
	b.Latest, b.SecuritySince = m.Version, m.SecuritySince
	b.Postgres, b.PgBouncer, b.Summary = m.Postgres, m.PgBouncer, m.Summary
	b.Components = cs
	b.Security = b.Available() && release.NeedsSecurity(b.Installed, m)
	return b
}

// carried returns the latest version read by a previous check,
// revalidated like a received release.json (release.ParseManifest). A single
// invalid field: nothing is carried over. Its components follow it, those that
// are still valid.
func carried(prev BasalithCheck) (release.Manifest, release.Components, bool) {
	if !release.Published(prev.Latest) {
		return release.Manifest{}, nil, false
	}
	raw, err := json.Marshal(release.Manifest{
		Version: prev.Latest, SecuritySince: prev.SecuritySince,
		Postgres: prev.Postgres, PgBouncer: prev.PgBouncer, Summary: prev.Summary,
	})
	if err != nil {
		return release.Manifest{}, nil, false
	}
	m, err := release.ParseManifest(raw, prev.Latest)
	if err != nil || m.Version != prev.Latest {
		return release.Manifest{}, nil, false
	}
	return m, prev.Components.Clean(), true
}

// Available says whether the latest known version is newer than the one in
// place.
func (b BasalithCheck) Available() bool { return newer(b.Latest, b.Installed) }

// WithInstalled returns the check reviewed for binary v: the state file
// carries that of the last check, which an update may have
// replaced since. Security is recomputed; "ok" and "warning" follow
// it, the other statuses stay. Empty or unchanged v: b as is.
func (b BasalithCheck) WithInstalled(v string) BasalithCheck {
	if v == "" || v == b.Installed {
		return b
	}
	b.Installed = v
	b.Security = b.Available() && release.NeedsSecurity(v, release.Manifest{Version: b.Latest, SecuritySince: b.SecuritySince})
	if b.Status == StatusOK || b.Status == StatusAttention {
		b.Status = StatusOK
		if b.Security {
			b.Status = StatusAttention
		}
	}
	return b
}

// newer says whether a is strictly more recent than b (false if either is not
// comparable).
func newer(a, b string) bool {
	c, err := release.CompareVersions(a, b)
	return err == nil && c > 0
}

func checkPostgres(ctx context.Context, d CheckDeps, b BasalithCheck, now time.Time) PostgresCheck {
	prev := d.Previous.Postgres
	p := PostgresCheck{Embedded: d.Embedded}
	if p.Embedded == "" {
		p.Embedded = pgsetup.Version()
	}
	if !d.Network {
		p.Status = StatusOff
		return p
	}
	major, _, ok := splitPG(p.Embedded)
	if !ok {
		p.Status = StatusError
		p.Detail = "embedded Postgres version unreadable"
		return p
	}
	if d.PGVersions == nil {
		p.Status = StatusError
		p.Detail = "no source of Postgres versions"
		return p
	}
	failed := func() PostgresCheck {
		p.Status = StatusError
		p.Detail = "unable to read the Postgres versions on postgresql.org"
		p.BehindSince = prev.BehindSince // the delay is not lifted for all that
		return p
	}
	raw, err := d.PGVersions(ctx)
	if err != nil {
		return failed()
	}
	latest, eol, err := ParsePGVersions(raw, major)
	if err != nil {
		return failed()
	}
	p.Upstream, p.EOL = latest, eol
	return p.judge(b, prev.BehindSince, now)
}

// judge returns the status and detail of p from Embedded, Upstream and EOL
// (already read): delay behind upstream (BehindSince carried from prevBehind as
// long as it lasts) and end of support nearing. The delay message says
// to install the latest Basalith version if it ships it (Carries).
func (p PostgresCheck) judge(b BasalithCheck, prevBehind, now time.Time) PostgresCheck {
	major, embMinor, _ := splitPG(p.Embedded)
	_, upMinor, _ := splitPG(p.Upstream)
	p.Status, p.BehindSince = StatusOK, time.Time{}
	var details []string
	if upMinor > embMinor {
		p.Status = StatusAttention
		p.BehindSince = now
		if !prevBehind.IsZero() {
			p.BehindSince = prevBehind
		}
		msg := fmt.Sprintf("Postgres %s is out, Basalith ships %s: ", p.Upstream, p.Embedded)
		if b.Carries(p.Upstream) {
			msg += fmt.Sprintf("install %s (sudo basalith upgrade).", b.Latest)
		} else {
			msg += "waiting for a Basalith version."
		}
		details = append(details, msg)
	}
	if p.EOL.Sub(now) < eolWarning {
		p.Status = StatusAttention
		verb := "reaches end of support on"
		if !p.EOL.After(now) {
			verb = "has been out of support since"
		}
		details = append(details, fmt.Sprintf("Postgres %d %s %s.", major, verb, p.EOL.Format("Jan 2, 2006")))
	}
	p.Detail = strings.Join(details, " ")
	return p
}

// Carries says whether the latest Basalith version, more recent than the one in
// place, ships at least the upstream version of Postgres.
func (b BasalithCheck) Carries(upstream string) bool {
	if b.Latest == "" || !newer(b.Latest, b.Installed) {
		return false
	}
	bm, bn, ok1 := splitPG(b.Postgres)
	um, un, ok2 := splitPG(upstream)
	return ok1 && ok2 && bm == um && bn >= un
}

// ForBinary returns the state reviewed for the binary in place (version installed,
// Postgres version embedded): the file carries those of the last
// check, which an update may have replaced since. Basalith goes
// through WithInstalled; Postgres, if it was read (ok or warning), is judged again
// at the date of the check. Empty fields change nothing.
func (s State) ForBinary(installed, embedded string) State {
	s.Basalith = s.Basalith.WithInstalled(installed)
	p := s.Postgres
	if p.Status != StatusOK && p.Status != StatusAttention {
		return s
	}
	if _, _, ok := splitPG(p.Upstream); !ok {
		return s
	}
	if embedded != "" {
		if _, _, ok := splitPG(embedded); ok {
			p.Embedded = embedded
		}
	}
	if _, _, ok := splitPG(p.Embedded); !ok {
		return s
	}
	s.Postgres = p.judge(s.Basalith, p.BehindSince, s.CheckedAt)
	return s
}

// splitPG reads "18.6".
func splitPG(v string) (major, minor int, ok bool) {
	a, c, found := strings.Cut(v, ".")
	if !found {
		return 0, 0, false
	}
	major, err1 := strconv.Atoi(a)
	minor, err2 := strconv.Atoi(c)
	return major, minor, err1 == nil && err2 == nil && major > 0 && minor >= 0
}

// cleanText removes control and invisible characters (replaced by
// a space) and bounds the length in runes.
func cleanText(s string, max int) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return ' '
		}
		return r
	}, s)
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > max {
		s = string(r[:max-1]) + "…"
	}
	return s
}

// Newer says whether version a is strictly more recent than b (false if
// either is not a version).
func Newer(a, b string) bool { return newer(a, b) }

// ValidPGVersion says whether v is a Postgres "major.minor" version
// ("18.6").
func ValidPGVersion(v string) bool {
	_, _, ok := splitPG(v)
	return ok
}
