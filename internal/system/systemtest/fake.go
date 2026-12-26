// Package systemtest provides a fake Runner for the installer tests.
package systemtest

import (
	"context"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"

	"github.com/basalith/basalith/internal/system"
)

// Call is a command received by the Fake.
type Call struct {
	Cmd system.Cmd // Stdin is nil: its content is in StdinData.
	// Line is "Name Args..." separated by spaces.
	Line      string
	StdinData string
}

type rule struct {
	prefix string
	do     func()
	res    system.Result
	err    error
}

// Fake is a system.Runner that records the commands and answers according to
// rules. It is safe for concurrent use.
type Fake struct {
	t     testing.TB
	mu    sync.Mutex
	rules []rule
	calls []Call
}

var _ system.Runner = (*Fake)(nil)

// New creates a Fake tied to the test t.
func New(t testing.TB) *Fake { return &Fake{t: t} }

// On answers res, err to any command whose "Name Args..." starts with
// prefix. The last rule added wins.
func (f *Fake) On(prefix string, res system.Result, err error) *Fake {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rules = append(f.rules, rule{prefix: prefix, res: res, err: err})
	return f
}

// Do runs do at each command the last On(prefix) answers.
func (f *Fake) Do(prefix string, do func()) *Fake {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := len(f.rules) - 1; i >= 0; i-- {
		if f.rules[i].prefix == prefix {
			f.rules[i].do = do
			break
		}
	}
	return f
}

// Calls returns a copy of the received commands, in order.
func (f *Fake) Calls() []Call {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]Call(nil), f.calls...)
}

// Lines returns the "Name Args..." lines received, in order.
func (f *Fake) Lines() []string {
	var out []string
	for _, c := range f.Calls() {
		out = append(out, c.Line)
	}
	return out
}

func (f *Fake) Run(_ context.Context, c system.Cmd) (system.Result, error) {
	line := strings.Join(append([]string{c.Name}, c.Args...), " ")
	var stdin string
	if c.Stdin != nil {
		b, _ := io.ReadAll(c.Stdin)
		stdin = string(b)
	}
	rec := c
	rec.Stdin = nil
	rec.Stdout = nil

	f.mu.Lock()
	f.calls = append(f.calls, Call{Cmd: rec, Line: line, StdinData: stdin})
	var found *rule
	for i := len(f.rules) - 1; i >= 0; i-- {
		if strings.HasPrefix(line, f.rules[i].prefix) {
			found = &f.rules[i]
			break
		}
	}
	f.mu.Unlock()

	if found == nil {
		msg := system.Redact(line, c.Secrets)
		f.t.Errorf("command with no rule in the Fake: %s", msg)
		return system.Result{}, fmt.Errorf("unexpected command: %s", msg)
	}
	if found.do != nil {
		found.do()
	}
	res := found.res
	if c.Stdout != nil {
		_, _ = c.Stdout.Write(res.Stdout)
		res.Stdout = nil
	}
	return res, found.err
}
