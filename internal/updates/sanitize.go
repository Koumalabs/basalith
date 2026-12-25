package updates

import (
	"regexp"

	"github.com/basalith/basalith/internal/release"
)

// maxTextRunes bounds a free text of the state read back (error, summary,
// detail): the signed summary makes it 280 at most.
const maxTextRunes = 300

var pgBouncerRe = regexp.MustCompile(`^[0-9]{1,4}(\.[0-9]{1,4}){1,3}$`)

// Sanitized returns the state read back without what it carries that is invalid, before it
// reaches a text (alert, console): the file could have been modified by
// hand. Basalith versions (release.Published), Postgres and
// PgBouncer, known statuses, packages (Debian names), positive numbers, texts
// with no control or invisible character, and bounded. Security is reviewed (false
// without a valid available version).
func (s State) Sanitized() State {
	b := &s.Basalith
	b.Status = knownStatus(b.Status)
	b.Installed, b.Latest = published(b.Installed), published(b.Latest)
	b.SecuritySince = published(b.SecuritySince)
	if !ValidPGVersion(b.Postgres) {
		b.Postgres = ""
	}
	if !pgBouncerRe.MatchString(b.PgBouncer) {
		b.PgBouncer = ""
	}
	b.Components = b.Components.Clean()
	if b.Latest == "" {
		b.Components = nil
	}
	b.Security = b.Security && b.Available()
	b.Error = cleanText(b.Error, maxTextRunes)
	b.Summary = cleanText(b.Summary, maxTextRunes)

	p := &s.Postgres
	p.Status = knownStatus(p.Status)
	for _, v := range []*string{&p.Embedded, &p.Upstream} {
		if !ValidPGVersion(*v) {
			*v = ""
		}
	}
	p.Detail = cleanText(p.Detail, maxTextRunes)

	var pk []string
	for _, n := range s.Reboot.Packages {
		if pkgNameRe.MatchString(n) && len(pk) < maxRebootPkgs {
			pk = append(pk, n)
		}
	}
	s.Reboot.Packages = pk

	u := &s.Ubuntu
	u.Status = knownStatus(u.Status)
	if u.SecurityPending < 0 {
		u.SecurityPending = 0
	}
	return s
}

// published returns v if it is a published version, otherwise nothing.
func published(v string) string {
	if release.Published(v) {
		return v
	}
	return ""
}

func knownStatus(st Status) Status {
	switch st {
	case StatusOK, StatusAttention, StatusError, StatusNotConfigured, StatusOff:
		return st
	}
	return ""
}
