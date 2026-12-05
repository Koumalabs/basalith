// Package frenchguard holds repository-wide checks that run with go test:
// no French in the sources (frenchguard_test.go) and no broken relative
// link in the Markdown files (links_test.go). It has no code outside tests.
package frenchguard

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// repoRoot walks up from the test's working directory (the package
// folder) to the folder that holds go.mod.
func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("go.mod not found above the working directory")
		}
		dir = parent
	}
}

// trackedFiles returns the files git tracks, as slash paths relative to
// root: untracked files and node_modules are never read.
func trackedFiles(t *testing.T, root string) []string {
	t.Helper()
	cmd := exec.Command("git", "ls-files", "-z")
	cmd.Dir = root
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git ls-files: %v", err)
	}
	var files []string
	for _, f := range bytes.Split(out, []byte{0}) {
		if len(f) > 0 {
			files = append(files, string(f))
		}
	}
	if len(files) == 0 {
		t.Fatal("git ls-files returned no file")
	}
	return files
}

// archived reports the folders that keep their language: French design
// mockups, plans and specs, and docs/design/_old (superseded versions of
// the logo, kept as a record). Out of every check here.
func archived(path string) bool {
	return strings.HasPrefix(path, "docs/superpowers/") ||
		strings.HasPrefix(path, "docs/design/maquettes/") ||
		strings.HasPrefix(path, "docs/design/_old/")
}
