package frenchguard

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"unicode/utf8"
)

// The two rules, shared with web/src/frenchGuard.test.ts (keep them equal):
// a French accented letter anywhere in the line, or one of these French
// words as a whole word, in any case. The words are matched anywhere in the
// line, code included: none of them is an identifier or an English word of
// this repository, and "test", "rest", "pass", "unexpected" or "surface"
// contain them only inside a longer word, which is not a whole word.
// A word glued to a path or a name is not prose either: "des.go",
// "/var/des/", "--pas", "$est", "user@sur" are let through (see codeGlued).
var (
	accentRe = regexp.MustCompile(`[éèêàùçîôûëïÉÈÊÀÙÇÎÔÛËÏ]`)
	wordRe   = regexp.MustCompile(`(?i)\b(les|des|une|pour|avec|est|dans|sur|pas)\b`)
)

// codeGlued says whether the word at line[start:end] touches a path or
// name character: '.', '/', '-', '$' or '@' before it, '/', '-' or '@'
// after it, or a '.' followed by a letter or digit (a file extension or a
// field). French prose has a space or a punctuation mark there.
func codeGlued(line string, start, end int) bool {
	if start > 0 && strings.ContainsRune("./-$@", rune(line[start-1])) {
		return true
	}
	if end < len(line) {
		c := line[end]
		if strings.ContainsRune("/-@", rune(c)) {
			return true
		}
		if c == '.' && end+1 < len(line) && isAlnum(line[end+1]) {
			return true
		}
	}
	return false
}

func isAlnum(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
}

// webOwned: the files the web guard (web/src/frenchGuard.test.ts) reads,
// with the same exception file: web/index.html and the .ts, .tsx and .css
// files of web/src (its import.meta.glob). Any other file of web/src
// (.json, .svg, .md ...) is read here, so each file has exactly one guard.
func webOwned(p string) bool {
	if p == "web/index.html" {
		return true
	}
	switch path.Ext(p) {
	case ".ts", ".tsx", ".css":
		return strings.HasPrefix(p, "web/src/")
	}
	return false
}

// frenchScope says whether the guard reads a tracked file: every text
// source outside tests, test data, archives, lock files and binaries.
func frenchScope(p string) bool {
	base := path.Base(p)
	switch {
	case archived(p),
		strings.HasSuffix(p, "_test.go"),
		strings.HasSuffix(p, ".test.ts"), strings.HasSuffix(p, ".test.tsx"),
		strings.HasPrefix(p, "testdata/"), strings.Contains(p, "/testdata/"),
		strings.HasPrefix(p, "web/src/testkit/"),
		base == "go.sum", base == "package-lock.json",
		base == "LICENSE",   // the GPL text, verbatim
		p == exceptionsFile: // quotes the French it lets through
		return false
	}
	switch path.Ext(p) {
	case ".png", ".ico", ".woff", ".woff2": // binary; SVG is text and is read
		return false
	}
	return true
}

// exception lets one line (or, for File only, a whole file) through. Line
// is the exact line, without leading and trailing spaces; Pattern a regular
// expression matched against the line. Reason is required.
type exception struct {
	File      string `json:"file"`
	WholeFile bool   `json:"wholeFile,omitempty"`
	Line      string `json:"line,omitempty"`
	Pattern   string `json:"pattern,omitempty"`
	Reason    string `json:"reason"`

	re   *regexp.Regexp
	used bool
}

func (e *exception) matches(file, line string) bool {
	if e.File != file {
		return false
	}
	switch {
	case e.WholeFile:
		return true
	case e.Line != "":
		return strings.TrimSpace(line) == e.Line
	default:
		return e.re.MatchString(line)
	}
}

// exceptionsFile is shared with the web guard.
const exceptionsFile = "internal/frenchguard/exceptions.json"

func loadExceptions(t *testing.T, root string) []*exception {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, exceptionsFile))
	if err != nil {
		t.Fatal(err)
	}
	var list []*exception
	if err := json.Unmarshal(data, &list); err != nil {
		t.Fatalf("exceptions.json: %v", err)
	}
	for i, e := range list {
		kinds := 0
		for _, set := range []bool{e.WholeFile, e.Line != "", e.Pattern != ""} {
			if set {
				kinds++
			}
		}
		if e.File == "" || e.Reason == "" || kinds != 1 {
			t.Fatalf("exceptions.json entry %d: needs file, reason and exactly one of wholeFile, line, pattern", i)
		}
		if e.Pattern != "" {
			if e.re, err = regexp.Compile(e.Pattern); err != nil {
				t.Fatalf("exceptions.json entry %d: %v", i, err)
			}
		}
	}
	return list
}

// frenchHits returns the French found in a line: accented letters and
// words, in order.
func frenchHits(line string) []string {
	var hits []string
	hits = append(hits, accentRe.FindAllString(line, -1)...)
	for _, m := range wordRe.FindAllStringIndex(line, -1) {
		if !codeGlued(line, m[0], m[1]) {
			hits = append(hits, line[m[0]:m[1]])
		}
	}
	return hits
}

func TestNoFrenchInSources(t *testing.T) {
	root := repoRoot(t)
	excs := loadExceptions(t, root)
	read := 0
	for _, p := range trackedFiles(t, root) {
		if !frenchScope(p) || webOwned(p) {
			continue
		}
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(p)))
		if err != nil {
			t.Errorf("%s: %v", p, err)
			continue
		}
		if bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data) {
			continue // binary
		}
		read++
		for i, line := range strings.Split(string(data), "\n") {
			hits := frenchHits(line)
			if len(hits) == 0 {
				continue
			}
			excused := false
			for _, e := range excs {
				if e.matches(p, line) {
					e.used, excused = true, true
				}
			}
			if !excused {
				t.Errorf("%s:%d: French %q in: %s\n\ttranslate it, or add a narrow entry with a reason to internal/frenchguard/exceptions.json", p, i+1, strings.Join(hits, " "), strings.TrimSpace(line))
			}
		}
	}
	if read < 100 {
		t.Fatalf("only %d files read: the scope is wrong", read)
	}
	for _, e := range excs {
		if !e.used && !webOwned(e.File) {
			t.Errorf("exceptions.json: unused entry for %s (%s): remove it", e.File, describe(e))
		}
	}
}

func describe(e *exception) string {
	switch {
	case e.WholeFile:
		return "whole file"
	case e.Line != "":
		return fmt.Sprintf("line %q", e.Line)
	default:
		return fmt.Sprintf("pattern %q", e.Pattern)
	}
}

func TestWebOwned(t *testing.T) {
	for p, want := range map[string]bool{
		"web/index.html":         true,
		"web/src/main.tsx":       true,
		"web/src/format.ts":      true,
		"web/src/index.css":      true,
		"web/src/data.json":      false,
		"web/src/icon.svg":       false,
		"web/src/notes.md":       false,
		"web/vite.config.ts":     false,
		"web/public/logo.svg":    false,
		"internal/api/routes.go": false,
	} {
		if got := webOwned(p); got != want {
			t.Errorf("webOwned(%q) = %v, want %v", p, got, want)
		}
	}
}

// TestFrenchRules pins the matching rule on the cases that could go wrong.
func TestFrenchRules(t *testing.T) {
	for _, c := range []struct {
		line string
		want bool
	}{
		{"// à corriger", true},
		{`msg := "Échec"`, true},
		{`"pour"`, true},
		{"Les sauvegardes", true},
		{"ceci EST faux", true},
		{"func TestRestBest(t *testing.T) { pass := unexpected }", false},
		{"des.go surface pastes nested une_x", false},
		{"/var/des/x --pas $est user@sur sur-x", false},
		{"il ne faut pas.", true},
		{"(pour) [dans] « avec »", true},
		{"Origin ≠ Host · 5 min … ⚙", false},
	} {
		if got := len(frenchHits(c.line)) > 0; got != c.want {
			t.Errorf("frenchHits(%q) = %v, want %v", c.line, got, c.want)
		}
	}
}
