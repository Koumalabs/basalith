package frenchguard

import (
	"fmt"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"unicode"
)

var (
	fenceRe   = regexp.MustCompile("^\\s*(```|~~~)")
	codeRe    = regexp.MustCompile("`+[^`]*`+")
	inlineRe  = regexp.MustCompile(`!?\[[^\]]*\]\(\s*<?([^)\s>]+)>?(?:\s+"[^"]*")?\s*\)`)
	refDefRe  = regexp.MustCompile(`^\s{0,3}\[[^\]]+\]:\s*<?(\S+?)>?(?:\s+"[^"]*")?\s*$`)
	htmlRe    = regexp.MustCompile(`\b(?:href|src|srcset)="([^"]+)"`)
	atxRe     = regexp.MustCompile(`^\s{0,3}#{1,6}\s+(.*?)\s*#*\s*$`)
	setextRe  = regexp.MustCompile(`^\s{0,3}(=+|-+)\s*$`)
	schemeRe  = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*:`)
	mdLinkRe  = regexp.MustCompile(`!?\[([^\]]*)\]\([^)]*\)`)
	htmlTagRe = regexp.MustCompile(`<[^>]+>`)
)

// mdLine is a Markdown line outside fenced code blocks.
type mdLine struct {
	num  int
	text string
}

func proseLines(data string) []mdLine {
	var out []mdLine
	inFence := false
	for i, l := range strings.Split(data, "\n") {
		if fenceRe.MatchString(l) {
			inFence = !inFence
			continue
		}
		if !inFence {
			out = append(out, mdLine{i + 1, l})
		}
	}
	return out
}

// slug follows GitHub: the heading's text, lowercase, without the
// characters that are not letters, digits, spaces, hyphens or
// underscores, spaces turned into hyphens.
func slug(heading string) string {
	t := mdLinkRe.ReplaceAllString(heading, "$1")
	t = htmlTagRe.ReplaceAllString(t, "")
	var b strings.Builder
	for _, r := range strings.ToLower(t) {
		switch {
		case r == ' ':
			b.WriteRune('-')
		case r == '-' || r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.Is(unicode.Mn, r):
			b.WriteRune(r)
		}
	}
	return b.String()
}

// anchors returns the heading anchors of a Markdown file, with GitHub's
// suffixes for duplicates (-1, -2, ...).
func anchors(data string) map[string]bool {
	out := map[string]bool{}
	seen := map[string]int{}
	add := func(h string) {
		s := slug(h)
		if n, ok := seen[s]; ok {
			seen[s] = n + 1
			s = fmt.Sprintf("%s-%d", s, n+1)
		} else {
			seen[s] = 0
		}
		out[s] = true
	}
	lines := proseLines(data)
	for i, l := range lines {
		if m := atxRe.FindStringSubmatch(l.text); m != nil {
			add(m[1])
			continue
		}
		// Setext: a paragraph line directly above === or ---.
		if i > 0 && setextRe.MatchString(l.text) && lines[i-1].num == l.num-1 {
			prev := strings.TrimSpace(lines[i-1].text)
			if prev != "" && !atxRe.MatchString(lines[i-1].text) && !strings.HasPrefix(prev, "-") && !strings.HasPrefix(prev, "|") {
				add(prev)
			}
		}
	}
	return out
}

// linkTargets returns the link and image targets of a line, code spans
// left out.
func linkTargets(line string) []string {
	line = codeRe.ReplaceAllString(line, "")
	var out []string
	for _, m := range inlineRe.FindAllStringSubmatch(line, -1) {
		out = append(out, m[1])
	}
	if m := refDefRe.FindStringSubmatch(line); m != nil {
		out = append(out, m[1])
	}
	for _, m := range htmlRe.FindAllStringSubmatch(line, -1) {
		for _, c := range strings.Split(m[1], ",") { // srcset: "a.png 1x, b.png 2x"
			if f := strings.Fields(c); len(f) > 0 {
				out = append(out, f[0])
			}
		}
	}
	return out
}

func TestMarkdownLinksResolve(t *testing.T) {
	root := repoRoot(t)
	files := trackedFiles(t, root)
	tracked := map[string]bool{}
	dirs := map[string]bool{"": true}
	for _, f := range files {
		tracked[f] = true
		for d := path.Dir(f); d != "."; d = path.Dir(d) {
			dirs[d] = true
		}
	}
	cache := map[string]map[string]bool{}
	anchorsOf := func(p string) map[string]bool {
		if a, ok := cache[p]; ok {
			return a
		}
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(p)))
		if err != nil {
			t.Fatal(err)
		}
		cache[p] = anchors(string(data))
		return cache[p]
	}

	checked, anchored := 0, 0
	for _, f := range files {
		// The documentation site's pages link to site URLs, which
		// starlight-links-validator checks when the site is built.
		if !strings.HasSuffix(f, ".md") || archived(f) || strings.HasPrefix(f, "site/src/content/") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(f)))
		if err != nil {
			t.Fatal(err)
		}
		for _, l := range proseLines(string(data)) {
			for _, target := range linkTargets(l.text) {
				if schemeRe.MatchString(target) || strings.HasPrefix(target, "//") {
					continue // http:, https:, mailto: ...
				}
				checked++
				where := fmt.Sprintf("%s:%d: link %q", f, l.num, target)
				file, frag, _ := strings.Cut(target, "#")
				file, err := url.PathUnescape(file)
				if err != nil {
					t.Errorf("%s: %v", where, err)
					continue
				}
				dest := f
				if file != "" {
					if strings.HasPrefix(file, "/") {
						dest = path.Clean(strings.TrimPrefix(file, "/"))
					} else {
						dest = path.Join(path.Dir(f), file)
					}
				}
				if !tracked[dest] && !dirs[strings.TrimSuffix(dest, "/")] {
					t.Errorf("%s: %s is not a tracked file or folder", where, dest)
					continue
				}
				if frag == "" || !strings.HasSuffix(dest, ".md") || !tracked[dest] {
					continue
				}
				anchored++
				if frag, err = url.PathUnescape(frag); err != nil || !anchorsOf(dest)[strings.ToLower(frag)] {
					t.Errorf("%s: no heading of %s has the anchor #%s", where, dest, frag)
				}
			}
		}
	}
	t.Logf("%d relative links checked, %d of them with an anchor", checked, anchored)
	// Anchored links lived mostly in the guides, now on the site; the
	// anchor parsing keeps its own test (TestSlug).
	if checked < 15 {
		t.Fatalf("only %d relative links (%d with an anchor) checked: the parser is wrong", checked, anchored)
	}
}

func TestSlug(t *testing.T) {
	for in, want := range map[string]string{
		"6. Alongside other services":           "6-alongside-other-services",
		"`basalith upgrade` (the **binary**)":   "basalith-upgrade-the-binary",
		"Ports, Postgres & PgBouncer: what?":    "ports-postgres--pgbouncer-what",
		"See [the guide](docs/installation.md)": "see-the-guide",
		"snake_case stays":                      "snake_case-stays",
	} {
		if got := slug(in); got != want {
			t.Errorf("slug(%q) = %q, want %q", in, got, want)
		}
	}
	a := anchors("# Notes\n\n## Notes\n\n## Notes\n\n```\n# not a heading\n```\n")
	for _, want := range []string{"notes", "notes-1", "notes-2"} {
		if !a[want] {
			t.Errorf("anchors: %q missing in %v", want, a)
		}
	}
	if a["not-a-heading"] {
		t.Error("a line in a code block counted as a heading")
	}
}
