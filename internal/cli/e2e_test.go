package cli

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/engine"
	"github.com/basalith/basalith/internal/testenv"
)

func TestCLI_EndToEnd(t *testing.T) {
	s := testenv.StartStack(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	exec := func(in string, args ...string) (string, string, int) {
		var out, errb bytes.Buffer
		root := NewRootCommand(Deps{
			Out: &out, Err: &errb, In: strings.NewReader(in),
			Projects: func(ctx context.Context) (ProjectService, func(), error) {
				p := engine.NewPgBouncerPooler(s.ProjectsFile, s.PoolerAdminDSN, s.BackendHost, s.BackendPort)
				e, err := engine.Open(ctx, s.AdminDSN, engine.Secrets{AuthPassword: s.AuthPassword, ExplorerPassword: s.ExplorerPassword}, p, engine.Settings{
					PublicHost: s.PoolerHost, PoolerPort: s.PoolerPort, SSLMode: "disable",
					ICULocale: "en-US", BackendHost: s.BackendHost, BackendPort: s.BackendPort,
				})
				if err != nil {
					return nil, nil, err
				}
				return e, e.Close, nil
			},
		})
		root.SetArgs(args)
		code := Run(ctx, root)
		return out.String(), errb.String(), code
	}

	out, errs, code := exec("", "project", "create", "e2e")
	require.Equal(t, 0, code, errs)
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	require.Len(t, lines, 2)
	assert.True(t, strings.HasPrefix(lines[0], "DATABASE_URL=postgresql://e2e:"))
	assert.True(t, strings.HasPrefix(lines[1], "DIRECT_URL=postgresql://e2e:"))

	out, errs, code = exec("", "project", "list")
	require.Equal(t, 0, code, errs)
	assert.Contains(t, out, "e2e")

	_, errs, code = exec("", "project", "delete", "e2e", "--confirm", "e2e")
	require.Equal(t, 0, code, errs)

	out, errs, code = exec("", "project", "list")
	require.Equal(t, 0, code, errs)
	assert.NotContains(t, out, "e2e")
}
