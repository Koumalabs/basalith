package system

import (
	"encoding/base64"
	"net/url"
	"regexp"
	"sort"
	"strings"
)

// minSecretLen is the minimum length of a secret taken into account: below
// that, masking would erase ordinary substrings.
const minSecretLen = 4

// Possible values after a keyword: between apostrophes or quotes
// (escapes ” and \\x), dollar-quoted, or unterminated (up to the end of
// the line).
const maskQuotedValue = `(?:[EeUu]&?)?'(?:[^'\\]|''|\\.)*'|"(?:[^"\\]|\\.)*"|(?:[EeUu]&?)?['"].*$`

const maskKeyword = `(?i)(\w*(?:password|passwd|pwd|secret|token|api[_-]?key)\w*)(["']?)`

var (
	// scheme://user:password@host: the user goes up to the last
	// "@" before the host (a raw "@" in the password does not leak).
	maskURLRe = regexp.MustCompile(`([A-Za-z][A-Za-z0-9+.-]*)://[^/\s?#]*@`)
	// Keyword, "=" or ":", then the value (bare up to whitespace, a
	// quote, "&", ";" or ",", or quoted).
	// Keyword then opening of a dollar-quoted string ($$ or $tag$).
	maskKeyDollarRe = regexp.MustCompile(maskKeyword + `(\s*[:=]\s*|\s+)(\$(?:[A-Za-z_]\w*)?\$)`)
	maskKeyValueRe  = regexp.MustCompile(maskKeyword + `(\s*[:=]\s*)(?:` + maskQuotedValue + `|[^\s'"&;,]+)`)
	// SQL form: PASSWORD 'value' or PASSWORD $$value$$ (quoted value only).
	maskKeyQuotedRe = regexp.MustCompile(maskKeyword + `(\s+)(?:` + maskQuotedValue + `)`)
	// SQL literal between apostrophes ('' is an escaped apostrophe), possibly
	// unterminated.
	maskLiteralRe = regexp.MustCompile(`'(?:[^']|'')*(?:'|$)`)
	// Values of "Key (columns)=(values)": up to the last closing
	// parenthesis, or the end of the line if it is missing.
	maskKeyDetailRe     = regexp.MustCompile(`(Key \(.*?\)=)\(.*\)`)
	maskKeyDetailOpenRe = regexp.MustCompile(`(Key \(.*?\)=)\([^)]*$`)
	// Failing row of a constraint and parameters of a query.
	maskFailingRowRe = regexp.MustCompile(`(Failing row contains )\(.*\)`)
	maskParamsRe     = regexp.MustCompile(`(?i)(parameters: ).*$`)
	// Postgres detail lines, wherever they appear in the line.
	maskDropLineRe = regexp.MustCompile(`\b(?:DETAIL|STATEMENT|CONTEXT):`)
	maskPercentRe  = regexp.MustCompile(`%[0-9A-F]{2}`)
)

// Masker removes the secrets of a text before it is written to disk.
type Masker struct {
	// variants: each secret under its forms (raw, URL, base64), the longest
	// first so that one form does not eat into another.
	variants []string
}

// NewMasker prepares a masker for these exact secrets. Empty values and those
// shorter than 4 characters are ignored.
func NewMasker(secrets []string) *Masker {
	seen := map[string]bool{}
	var vs []string
	add := func(v string) {
		if len(v) >= minSecretLen && !seen[v] {
			seen[v] = true
			vs = append(vs, v)
		}
	}
	lower := func(e string) string {
		return maskPercentRe.ReplaceAllStringFunc(e, strings.ToLower)
	}
	for _, s := range secrets {
		s = strings.TrimSpace(s)
		if len(s) < minSecretLen {
			continue
		}
		add(s)
		q, p := url.QueryEscape(s), url.PathEscape(s)
		add(q)
		add(lower(q))
		add(p)
		add(lower(p))
		b := []byte(s)
		add(base64.StdEncoding.EncodeToString(b))
		add(base64.URLEncoding.EncodeToString(b))
		add(base64.RawStdEncoding.EncodeToString(b))
		add(base64.RawURLEncoding.EncodeToString(b))
	}
	sort.SliceStable(vs, func(i, j int) bool { return len(vs[i]) > len(vs[j]) })
	return &Masker{variants: vs}
}

// Mask replaces the exact secrets (and their encoded forms), the
// URL credentials and the values that follow password, secret, token...
// Callers must truncate AFTER masking, never before: a cut
// in the middle of a secret would make it escape the mask.
func (m *Masker) Mask(s string) string {
	for _, v := range m.variants {
		s = strings.ReplaceAll(s, v, "***")
	}
	s = maskURLRe.ReplaceAllStringFunc(s, func(u string) string {
		scheme := u[:strings.Index(u, "://")]
		if l := strings.ToLower(scheme); l == "postgres" || l == "postgresql" {
			scheme = "postgresql"
		}
		return scheme + "://***@"
	})
	s = maskDollar(s)
	s = maskKeyValueRe.ReplaceAllString(s, "${1}${2}${3}***")
	s = maskKeyQuotedRe.ReplaceAllString(s, "${1}${2}${3}***")
	return s
}

// MaskDBLog masks a log line of a Postgres or pooler container:
// on top of Mask, the literals between apostrophes, the values of "Key
// (...)=(...)", "Failing row contains (...)" and "parameters: ..." are emptied.
// keep is false for the DETAIL, STATEMENT and CONTEXT lines and for the
// continuation lines (starting with whitespace), to remove entirely.
// Callers must truncate AFTER masking.
//
// Here Postgres logs in jsonlog through the collector (internal/pgsetup/
// tune.go, prefix %m [%p] %q%u@%d ): "docker logs basalith-postgres"
// mostly carries the startup messages. These filters are a
// depth.
func (m *Masker) MaskDBLog(s string) (line string, keep bool) {
	if s != "" && (s[0] == ' ' || s[0] == '\t') || maskDropLineRe.MatchString(s) {
		return "", false
	}
	s = m.Mask(s)
	s = maskKeyDetailRe.ReplaceAllString(s, "${1}(…)")
	s = maskKeyDetailOpenRe.ReplaceAllString(s, "${1}(…)")
	s = maskFailingRowRe.ReplaceAllString(s, "${1}(…)")
	s = maskParamsRe.ReplaceAllString(s, "${1}…")
	s = maskLiteralRe.ReplaceAllStringFunc(s, func(l string) string {
		if len(l) >= 2 && strings.HasSuffix(l, "'") {
			return "'…'"
		}
		return "'…"
	})
	return s, true
}

// maskDollar masks the dollar-quoted values after a keyword: up to the
// same closing tag, or up to the end of the line if it is missing.
func maskDollar(s string) string {
	var out strings.Builder
	for {
		loc := maskKeyDollarRe.FindStringSubmatchIndex(s)
		if loc == nil {
			out.WriteString(s)
			return out.String()
		}
		out.WriteString(s[:loc[8]])
		out.WriteString("***")
		rest := s[loc[9]:]
		if i := strings.Index(rest, s[loc[8]:loc[9]]); i >= 0 {
			s = rest[i+loc[9]-loc[8]:]
		} else if i := strings.IndexByte(rest, '\n'); i >= 0 {
			s = rest[i:]
		} else {
			return out.String()
		}
	}
}
