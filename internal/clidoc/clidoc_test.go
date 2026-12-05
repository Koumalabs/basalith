package clidoc

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/cli"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs("../..")
	require.NoError(t, err)
	return root
}

// The committed reference matches the command tree. To rewrite it:
// UPDATE_CLI_DOC=1 go test ./internal/clidoc/
func TestReferenceUpToDate(t *testing.T) {
	path := filepath.Join(repoRoot(t), Path)
	want := Markdown(cli.NewRootCommand(cli.Deps{}))
	if os.Getenv("UPDATE_CLI_DOC") == "1" {
		require.NoError(t, os.WriteFile(path, []byte(want), 0o644))
	}
	got, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, want, string(got), "the CLI reference is out of date: UPDATE_CLI_DOC=1 go test ./internal/clidoc/")
}

var (
	fence      = regexp.MustCompile("(?s)```([a-z]*)[^\\n]*\\n(.*?)```")
	inlineCode = regexp.MustCompile("`([^`\\n]+)`")
	invocation = regexp.MustCompile(`(?:^|[\s;&|(])(?:sudo\s+)?basalith((?:\s+[^\s#;&|)]+)*)`)
)

// invocations returns each `basalith ...` written in a code block or an
// inline code span of a documentation page.
func invocations(text string) []string {
	var spans []string
	for _, m := range fence.FindAllStringSubmatch(text, -1) {
		if m[1] == "text" { // program output, not commands
			continue
		}
		spans = append(spans, strings.Split(m[2], "\n")...)
	}
	for _, m := range inlineCode.FindAllStringSubmatch(fence.ReplaceAllString(text, ""), -1) {
		spans = append(spans, m[1])
	}
	var out []string
	for _, line := range spans {
		if i := strings.Index(line, " #"); i >= 0 {
			line = line[:i]
		}
		for _, m := range invocation.FindAllStringSubmatch(line, -1) {
			out = append(out, strings.TrimSpace(m[1]))
		}
	}
	return out
}

// checkInvocation returns what is wrong with `basalith <args>`, or "".
func checkInvocation(root *cobra.Command, args string) string {
	words := strings.Fields(strings.TrimRight(args, ".,;:"))
	var path []string
	for _, w := range words {
		if strings.HasPrefix(w, "-") || strings.ContainsAny(w, "<>[]=./:@'\"$") {
			break
		}
		path = append(path, w)
	}
	cmd, rest, err := root.Find(path)
	if err != nil {
		return err.Error()
	}
	if !Documented(cmd) && cmd != root {
		return "`" + cmd.CommandPath() + "` is internal (hidden)"
	}
	if len(rest) > 0 && cmd.HasSubCommands() {
		return "`" + cmd.CommandPath() + "` has no subcommand `" + rest[0] + "`"
	}
	for _, w := range words {
		if !strings.HasPrefix(w, "-") || w == "-" || w == "--" {
			continue
		}
		name := strings.TrimLeft(strings.SplitN(w, "=", 2)[0], "-")
		var known bool
		if strings.HasPrefix(w, "--") {
			known = cmd.Flags().Lookup(name) != nil || cmd.InheritedFlags().Lookup(name) != nil || name == "help"
		} else {
			known = len(name) == 1 && (cmd.Flags().ShorthandLookup(name) != nil || name == "h")
		}
		if !known {
			return "`" + cmd.CommandPath() + "` has no option `" + w + "`"
		}
	}
	return ""
}

// Every `basalith ...` the documentation shows is a real, public command
// with real options.
func TestDocumentedCommandsExist(t *testing.T) {
	root := cli.NewRootCommand(cli.Deps{})
	dir := filepath.Join(repoRoot(t), "site/src/content/docs")
	var problems []string
	err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || !(strings.HasSuffix(path, ".md") || strings.HasSuffix(path, ".mdx")) {
			return err
		}
		text, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, path)
		for _, inv := range invocations(string(text)) {
			if msg := checkInvocation(root, inv); msg != "" {
				problems = append(problems, rel+": basalith "+inv+": "+msg)
			}
		}
		return nil
	})
	require.NoError(t, err)
	require.Empty(t, problems)
}

func TestCheckInvocation(t *testing.T) {
	root := cli.NewRootCommand(cli.Deps{})
	for args, bad := range map[string]bool{
		"upgrade":                     false,
		"uninstall --keep-data":       false,
		"domain set db.example.com":   false,
		"install --without firewall":  false,
		"upgrad":                      true,
		"uninstall --keep-everything": true,
		"domain sett":                 true,
		"logs":                        true,
	} {
		require.Equal(t, bad, checkInvocation(root, args) != "", args)
	}
	require.ElementsMatch(t, []string{"upgrade", "domain set <domain>", "uninstall --keep-data"},
		invocations("Run `sudo basalith upgrade`.\n\n```sh\nsudo basalith domain set <domain>  # later\nbasalith uninstall --keep-data\n```\n"))
}
