package install

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"
)

// Basalith never advises a command that removes or stops something it does
// not know it installed: an account, a package, the user's images, files, a
// service. The texts the user reads (fixes, causes, the uninstall summary)
// are the string literals of every package, and the console table.
var adviceRoots = []string{"..", "../../cmd"}

// destructive: the commands that remove or stop something.
var destructive = []string{
	"userdel", "deluser", "groupdel",
	"apt-get purge", "apt-get remove", "apt-get autoremove", "apt purge", "apt remove", "apt autoremove",
	"docker image prune", "docker system prune", "docker rmi", "docker volume rm", "docker network rm",
	"rm -r", "sudo rm", "systemctl disable", "systemctl stop",
	// In plain words: the program on a port Basalith wants is the user's.
	"stop it", "stop that program", "stop this program",
}

// destructiveAllowed: the only literals (or runs of literals) that may hold one
// of them, each with why it removes or stops only what Basalith installed.
var destructiveAllowed = map[string]string{
	"userdel": "the name of the command Basalith runs on its own accounts (units.RemoveUsers), never shown as advice",
	"Basalith installed Docker. To remove it: sudo apt-get purge ": "uninstall summary, written only when install-state.json lists Installed.DockerPackages, followed by exactly those packages",
	": installed by Basalith. To remove: sudo apt-get purge ":      "uninstall summary (packagesLeft), written only when install-state.json lists Installed.Packages, preceded and followed by exactly those packages",
	"DELUSER":                           "a Valkey ACL command Basalith sends to its own cache (cache.Admin), for a cache user the console created, not a system account",
	"Run sudo systemctl disable --now ": "removeUnitsError (install/steps.go): followed by a Basalith unit of a module being disabled",
	"Warning: %s %s; run sudo systemctl disable --now %s.\n":                                                                  "upgrade rollback (stopOnRollback): the units of StoppedOnRollback, all Basalith's",
	"Too many explorer queries are running on this project (%d at most). Wait for one to finish, or stop it, then try again.": "explorer.ErrBusy: the query to stop is one the user started in the console explorer, not a program",
}

// adviceFiles: every non-test Go file under internal/ and cmd/.
func adviceFiles(t *testing.T) []string {
	t.Helper()
	var files []string
	for _, root := range adviceRoots {
		err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() && (d.Name() == "testdata" || d.Name() == "node_modules") {
				return filepath.SkipDir
			}
			if !d.IsDir() && strings.HasSuffix(p, ".go") && !strings.HasSuffix(p, "_test.go") {
				files = append(files, p)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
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
	if !slices.Contains(files, "../uninstall/uninstall.go") || !slices.Contains(files, "../install/health.go") {
		t.Fatalf("the sources were not found: %d files", len(files))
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
var d = "Run sudo ss -ltnp to find it, then Stop " + "That Program."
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
	if strings.Join(found, ",") != "docker image prune,stop that program,sudo rm" {
		t.Errorf("found %v", found)
	}
}
