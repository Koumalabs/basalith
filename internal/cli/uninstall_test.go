package cli

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/system/systemtest"
	"github.com/basalith/basalith/internal/uninstall"
)

func runUninstall(t *testing.T, root bool, args ...string) (string, error, *systemtest.Fake) {
	t.Helper()
	fk := systemtest.New(t)
	var out bytes.Buffer
	cmd := NewRootCommand(Deps{
		Out: &out, Err: &out, In: strings.NewReader(""),
		IsRoot: func() bool { return root },
		Uninstall: func() (uninstall.Deps, error) {
			return uninstall.Deps{Runner: fk, Files: system.Files{Root: t.TempDir()}}, nil
		},
	})
	cmd.SetArgs(append([]string{"uninstall"}, args...))
	err := cmd.ExecuteContext(context.Background())
	return out.String(), err, fk
}

func TestUninstall_RequiresRoot(t *testing.T) {
	_, err, fk := runUninstall(t, false, "--keep-data", "--yes")
	var ee *ExitError
	require.ErrorAs(t, err, &ee)
	assert.Equal(t, rootMsg("uninstall"), ee.Msg)
	assert.Empty(t, fk.Lines())
}

func TestUninstall_NeedsChoiceWithoutTTY(t *testing.T) {
	_, err, fk := runUninstall(t, true, "--yes")
	var ee *ExitError
	require.ErrorAs(t, err, &ee)
	assert.Equal(t, 1, ee.Code)
	assert.Contains(t, ee.Msg, "--keep-data")
	assert.Empty(t, fk.Lines())
}
