package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestInventory_RequiresRoot(t *testing.T) {
	called := false
	var out, errOut bytes.Buffer
	root := NewRootCommand(Deps{Out: &out, Err: &errOut, IsRoot: func() bool { return false },
		Inventory: func(context.Context) error { called = true; return nil }})
	root.SetArgs([]string{"inventory"})
	var ee *ExitError
	require.ErrorAs(t, root.Execute(), &ee)
	assert.Equal(t, 1, ee.Code)
	assert.Equal(t, "Run it with sudo: sudo basalith inventory", ee.Msg)
	assert.False(t, called)

	cmd, _, err := root.Find([]string{"inventory"})
	require.NoError(t, err)
	assert.True(t, cmd.Hidden)
}

// Run every minute: nothing on the output when all is well, otherwise the
// unit log would grow by a line per minute for nothing.
func TestInventory_CallsDeps(t *testing.T) {
	called := 0
	var out, errOut bytes.Buffer
	root := NewRootCommand(Deps{Out: &out, Err: &errOut, IsRoot: func() bool { return true },
		Inventory: func(ctx context.Context) error {
			called++
			assert.NotNil(t, ctx)
			return nil
		}})
	root.SetArgs([]string{"inventory"})
	assert.Equal(t, 0, Run(context.Background(), root))
	assert.Equal(t, 1, called)
	assert.Empty(t, out.String())
	assert.Empty(t, errOut.String())
}

// A failure gives one line: the step and its short cause, never the text of
// the error, which may carry a secret or a log line.
func TestInventory_FailurePrintsStepOnly(t *testing.T) {
	cases := map[string]struct {
		err  error
		want string
	}{
		"step": {
			err:  fmt.Errorf("wrapper password=hunter2: %w", &InventoryError{Step: "write", Cause: "no space left on device"}),
			want: "Inventory failed: step write (no space left on device)\n",
		},
		"unknown": {
			err:  errors.New("postgresql://u:hunter2@host log line"),
			want: "Inventory failed: unknown step\n",
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			var out, errOut bytes.Buffer
			root := NewRootCommand(Deps{Out: &out, Err: &errOut, IsRoot: func() bool { return true },
				Inventory: func(context.Context) error { return c.err }})
			root.SetArgs([]string{"inventory"})
			assert.Equal(t, 1, Run(context.Background(), root))
			assert.Empty(t, out.String())
			assert.Equal(t, c.want, errOut.String())
			assert.NotContains(t, errOut.String(), "hunter2")
		})
	}
}

func TestInventory_Unavailable(t *testing.T) {
	var errOut bytes.Buffer
	root := NewRootCommand(Deps{Out: &bytes.Buffer{}, Err: &errOut, IsRoot: func() bool { return true }})
	root.SetArgs([]string{"inventory"})
	assert.Equal(t, 1, Run(context.Background(), root))
	assert.Equal(t, "Inventory is not available\n", errOut.String())
}
