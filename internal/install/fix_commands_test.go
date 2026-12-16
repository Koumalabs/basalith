package install

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// The console copies the commands out of the fixes written by the checks:
// web/src/pages/server/fix.ts (fixCommands) reads the sentences, because a fix
// is plain text. This table is shared with web/src/pages/server/fix.test.ts:
// each entry is a fix sentence as the Go code writes it (runtime values replaced
// by real defaults, listed in "vars") and the commands the console must
// extract from it.
//
// Rewording a fix here fails this test; fix the table, then fix.ts and
// web/src/pages/server/fix.test.ts together. A new fix with "sudo " in it must
// be added to the table.
type fixEntry struct {
	Fix       string   `json:"fix"`
	Commands  []string `json:"commands"`
	Vars      []string `json:"vars"`
	DoctorFix bool     `json:"doctorFix"` // goes through doctorFix: "press Enter" becomes "run sudo basalith doctor again"
}

// Files whose string literals are the fixes the Server page can show: the
// checks of HealthWith (health.go, updates.go for checkUpdates and the Ubuntu
// fixes) and the packages they take a fix from (firewall.Mode, certfile.Check,
// the DNS check through doctorFix). Not here: the installer preflight
// (install/checks.go, hostcheck/conflicts.go, hostcheck/os.go), which Health
// never calls.
var fixSources = []string{
	"health.go",
	"updates.go",
	"../firewall/apply.go",
	"../certfile/certfile.go",
	"../hostcheck/dns.go",
}

// Literals with "sudo " that are not a fix, with the reason.
var notAFix = map[string]string{
	"The automatic firewall rollback could not be scheduled: the Basalith rules were removed and the server is not filtered until sudo basalith install has succeeded.": "a cause (detail), not a fix",
	" available (sudo basalith upgrade)": "the detail of a successful check (an info), not a fix",
	": they would be loaded at the next boot without a check. Run sudo basalith install again before any reboot.": "appended to the cause of a failed firewall load when its files cannot be put back; the Fix stays the load's own",
}

// goStrings returns the string literals of the files, and the runs of
// adjacent literals joined by "+" (a fix built from pieces and runtime values
// gives one run per piece).
func goStrings(t *testing.T, files []string) (lits, chunks []string) {
	t.Helper()
	fset := token.NewFileSet()
	for _, f := range files {
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		file, err := parser.ParseFile(fset, f, src, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.BasicLit:
				if x.Kind == token.STRING {
					s, err := strconv.Unquote(x.Value)
					if err == nil {
						lits = append(lits, s)
						chunks = append(chunks, s)
					}
				}
			case *ast.BinaryExpr:
				if x.Op != token.ADD {
					return true
				}
				var run string
				var flat func(e ast.Expr)
				flush := func() {
					if run != "" {
						chunks = append(chunks, run)
					}
					run = ""
				}
				flat = func(e ast.Expr) {
					switch y := e.(type) {
					case *ast.BinaryExpr:
						if y.Op == token.ADD {
							flat(y.X)
							flat(y.Y)
							return
						}
					case *ast.BasicLit:
						if y.Kind == token.STRING {
							if s, err := strconv.Unquote(y.Value); err == nil {
								run += s
								return
							}
						}
					case *ast.ParenExpr:
						flat(y.X)
						return
					}
					flush()
				}
				flat(x)
				flush()
			}
			return true
		})
	}
	return lits, chunks
}

// minFragment: shorter fragments are not matched against the sources.
const minFragment = 8

func anyContains(haystacks []string, s string) bool {
	for _, h := range haystacks {
		if strings.Contains(h, s) {
			return true
		}
	}
	return false
}

// written says whether f is in one literal (or run of literals), or is two
// literals appended one after the other (fix += "..."): the end of one, then
// the start of the next.
func written(chunks []string, f string) bool {
	if anyContains(chunks, f) {
		return true
	}
	for i := 1; i < len(f); i++ {
		var tail, head bool
		for _, c := range chunks {
			tail = tail || strings.HasSuffix(c, f[:i])
			head = head || strings.HasPrefix(c, f[i:])
		}
		if tail && head {
			return true
		}
	}
	return false
}

func loadFixTable(t *testing.T) []fixEntry {
	t.Helper()
	raw, err := os.ReadFile("testdata/fix-commands.json")
	if err != nil {
		t.Fatal(err)
	}
	var table []fixEntry
	if err := json.Unmarshal(raw, &table); err != nil {
		t.Fatal(err)
	}
	return table
}

func TestFixCommands_TableMatchesSource(t *testing.T) {
	table := loadFixTable(t)
	lits, chunks := goStrings(t, fixSources)

	// Every sentence of the table is written by the Go code: each fragment
	// between runtime values is a literal (or a run of literals) of the sources.
	for _, e := range table {
		fix := e.Fix
		if e.DoctorFix {
			fix = strings.ReplaceAll(fix, "run sudo basalith doctor again", "press Enter")
		}
		vars := append([]string(nil), e.Vars...)
		sort.Slice(vars, func(i, j int) bool { return len(vars[i]) > len(vars[j]) })
		frags := []string{fix}
		for _, v := range vars {
			var next []string
			for _, f := range frags {
				next = append(next, strings.Split(f, v)...)
			}
			frags = next
		}
		for _, f := range frags {
			// A short fragment (", then ", ".") sits between two variables and
			// would match the end or start of any unrelated literal: it
			// proves nothing. The coverage half below guards the commands.
			if len(f) < minFragment {
				continue
			}
			if !written(chunks, f) {
				t.Errorf("fix %q: the fragment %q is not written by the Go sources %v any more. "+
					"Update internal/install/testdata/fix-commands.json, then web/src/pages/server/fix.ts (fixCommands) and its test", e.Fix, f, fixSources)
			}
		}
	}

	// Every literal with a command is covered by the table.
	var fixes []string
	for _, e := range table {
		fixes = append(fixes, e.Fix)
	}
	verb := regexp.MustCompile(`%[a-z]`)
	for _, l := range lits {
		if !strings.Contains(l, "sudo ") {
			continue
		}
		if _, ok := notAFix[l]; ok {
			continue
		}
		for _, piece := range verb.Split(l, -1) {
			if piece != "" && !anyContains(fixes, piece) {
				t.Errorf("the literal %q has a sudo command and is not in internal/install/testdata/fix-commands.json: "+
					"add its fix (and the commands the console must copy) to the table, or list it in notAFix with the reason", l)
				break
			}
		}
	}
}
