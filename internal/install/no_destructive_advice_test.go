package install

import (
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"
)

// Basalith never advises a command that removes something it does not know it
// installed: an account, a package, the user's images, files. The texts the
// user reads (fixes, causes, the uninstall summary) are the string literals of
// these packages, and the console table.
var adviceSources = []string{
	".", "../uninstall", "../hostcheck", "../units", "../guard", "../cli",
	"../cachesetup", "../poolersetup", "../engine",
}

// destructive: the commands that remove something.
var destructive = []string{
	"userdel", "apt-get purge", "apt-get remove", "docker image prune",
	"docker system prune", "rm -rf", "sudo rm",
}

// destructiveAllowed: the only literals (or runs of literals) that may hold one
// of them, each with why it removes only what Basalith installed.
var destructiveAllowed = map[string]string{
	"userdel": "the name of the command Basalith runs on its own accounts (units.RemoveUsers), never shown as advice",
	"Basalith installed Docker. To remove it: sudo apt-get purge ": "uninstall summary, written only when install-state.json lists Installed.DockerPackages, followed by exactly those packages",
}

func adviceFiles(t *testing.T) []string {
	t.Helper()
	var files []string
	for _, dir := range adviceSources {
		names, err := filepath.Glob(filepath.Join(dir, "*.go"))
		if err != nil {
			t.Fatal(err)
		}
		for _, n := range names {
			if !strings.HasSuffix(n, "_test.go") {
				files = append(files, n)
			}
		}
	}
	sort.Strings(files)
	return files
}

func destructiveIn(s string) string {
	l := strings.ToLower(s)
	for _, d := range destructive {
		if strings.Contains(l, d) {
			return d
		}
	}
	return ""
}

func TestNoDestructiveAdvice(t *testing.T) {
	files := adviceFiles(t)
	if len(files) < len(adviceSources) {
		t.Fatalf("only %d source files found: %v", len(files), files)
	}
	_, chunks := goStrings(t, files)
	used := map[string]bool{}
	for _, c := range chunks {
		d := destructiveIn(c)
		if d == "" {
			continue
		}
		if _, ok := destructiveAllowed[c]; ok {
			used[c] = true
			continue
		}
		t.Errorf("the text %q advises %q: name only what Basalith installed (a Basalith command, an exact path it owns), "+
			"or list it in destructiveAllowed with the reason", c, d)
	}
	for _, e := range loadFixTable(t) {
		if d := destructiveIn(e.Fix); d != "" {
			t.Errorf("fix-commands.json: %q advises %q", e.Fix, d)
		}
		for _, c := range e.Commands {
			if d := destructiveIn(c); d != "" {
				t.Errorf("fix-commands.json: the command %q of %q is %q", c, e.Fix, d)
			}
		}
	}
	// A stale entry would allow a text nobody checks any more.
	for k := range destructiveAllowed {
		if !used[k] {
			t.Errorf("destructiveAllowed: %q is not written by the sources any more: remove it", k)
		}
	}
}

// The guard reads real sentences: it finds a destructive command in a fix
// built from pieces, and in a format string.
func TestNoDestructiveAdvice_FindsBuiltTexts(t *testing.T) {
	dir := t.TempDir()
	src := `package x

import "fmt"

var a = "Look at it, remove it (sudo " + "rm " + p + "), then try again."
var b = fmt.Sprintf("Run sudo docker image prune on %s", p)
var c = "nothing to see"
`
	f := filepath.Join(dir, "x.go")
	if err := os.WriteFile(f, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	_, chunks := goStrings(t, []string{f})
	var found []string
	for _, c := range chunks {
		if d := destructiveIn(c); d != "" {
			found = append(found, d)
		}
	}
	sort.Strings(found)
	found = slices.Compact(found)
	if strings.Join(found, ",") != "docker image prune,sudo rm" {
		t.Errorf("found %v", found)
	}
}
