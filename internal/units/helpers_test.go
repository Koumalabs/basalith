package units_test

import (
	"context"
	"strings"

	"github.com/basalith/basalith/internal/system"
)

// funcRunner is a Runner whose answer depends on a state that the test holds.
type funcRunner func(c system.Cmd) (system.Result, error)

func (f funcRunner) Run(_ context.Context, c system.Cmd) (system.Result, error) { return f(c) }

func join(a []string) string { return strings.Join(a, " ") }
