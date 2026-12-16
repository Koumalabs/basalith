package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLogsTrimCommand(t *testing.T) {
	var out bytes.Buffer
	root := NewRootCommand(Deps{Out: &out, Err: io.Discard, IsRoot: func() bool { return true },
		TrimLogs: func(context.Context) ([]string, error) { return []string{"Log emptied: postgresql-Mon-14.json"}, nil }})
	root.SetArgs([]string{"logs", "trim"})
	require.NoError(t, root.Execute())
	assert.Equal(t, "Log emptied: postgresql-Mon-14.json\n", out.String())

	g, _, err := root.Find([]string{"logs"})
	require.NoError(t, err)
	assert.True(t, g.Hidden)
}

func TestLogsTrimCommand_NotRootAndError(t *testing.T) {
	called := false
	root := NewRootCommand(Deps{Out: io.Discard, Err: io.Discard, IsRoot: func() bool { return false },
		TrimLogs: func(context.Context) ([]string, error) { called = true; return nil, nil }})
	root.SetArgs([]string{"logs", "trim"})
	var ee *ExitError
	require.ErrorAs(t, root.Execute(), &ee)
	assert.Equal(t, rootMsg("logs trim"), ee.Msg)
	assert.False(t, called)

	root = NewRootCommand(Deps{Out: io.Discard, Err: io.Discard,
		TrimLogs: func(context.Context) ([]string, error) { return nil, errors.New("boom") }})
	root.SetArgs([]string{"logs", "trim"})
	require.ErrorAs(t, root.Execute(), &ee)
	assert.Contains(t, ee.Msg, "boom")
}
