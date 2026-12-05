package poolersetup_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/pgsetup"
	"github.com/basalith/basalith/internal/poolersetup"
	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/system/systemtest"
)

// Without a running PgBouncer whose console can be reached, nothing is
// paused and nothing is attempted: Postgres restarts as before.
func TestNewPauser_NoPoolerIsNoop(t *testing.T) {
	writeConf := func(t *testing.T, root string, userlist string) {
		t.Helper()
		require.NoError(t, os.MkdirAll(filepath.Join(root, poolersetup.ConfDir), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(root, poolersetup.IniPath), cfg(6432).Ini(), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(root, poolersetup.UserlistPath), []byte(userlist), 0o640))
	}
	list, err := poolersetup.Userlist(authPw, adminPw)
	require.NoError(t, err)
	cases := []struct {
		name     string
		inspect  func(*systemtest.Fake) *systemtest.Fake
		userlist string
	}{
		{"container missing", func(f *systemtest.Fake) *systemtest.Fake { return f.On("docker inspect", system.Result{}, noSuch()) }, string(list)},
		{"container exited", func(f *systemtest.Fake) *systemtest.Fake { return f.On("docker inspect", ok("exited\n"), nil) }, string(list)},
		{"no admin password", func(f *systemtest.Fake) *systemtest.Fake { return f.On("docker inspect", ok("running\n"), nil) }, `"pgbouncer_auth" "x"` + "\n"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			writeConf(t, root, c.userlist)
			called := false
			defer poolersetup.SetPauseAt(func(context.Context, string) (func(context.Context) error, error) {
				called = true
				return nil, nil
			})()
			fk := c.inspect(systemtest.New(t))
			resume, err := poolersetup.NewPauser(fk, system.Files{Root: root}).Pause(context.Background())
			require.NoError(t, err)
			assert.Nil(t, resume)
			assert.False(t, called, "no console connection")
		})
	}
}

func TestPauseBlocked_Message(t *testing.T) {
	since := time.Date(2026, 11, 19, 18, 40, 18, 0, time.UTC)
	e := &poolersetup.PauseBlocked{Clients: []poolersetup.BusyClient{
		{User: "app", Database: "duckar", Addr: "10.0.0.5", Since: since},
		{User: "migrate", Database: "duckar", Addr: "10.0.0.6", Since: since},
	}}
	msg := e.Error()
	assert.Contains(t, msg, "app@duckar from 10.0.0.5 since 2026-11-19 18:40:18 UTC")
	assert.Contains(t, msg, "migrate@duckar from 10.0.0.6")
	assert.NotContains(t, msg, adminPw)
	assert.True(t, strings.HasPrefix(msg, "busy connections:"), msg)
	assert.Contains(t, (&poolersetup.PauseBlocked{}).Error(), "no busy connection")
}

// In session mode, PAUSE waits for every client to disconnect, which the
// pools of the applications never do: no pause, Postgres restarts as before.
func TestNewPauser_SessionModeIsNoop(t *testing.T) {
	root := t.TempDir()
	c := cfg(6432)
	c.Mode = "session"
	require.NoError(t, os.MkdirAll(filepath.Join(root, poolersetup.ConfDir), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(root, poolersetup.IniPath), c.Ini(), 0o644))
	list, err := poolersetup.Userlist(authPw, adminPw)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(root, poolersetup.UserlistPath), list, 0o640))
	called := false
	defer poolersetup.SetPauseAt(func(context.Context, string) (func(context.Context) error, error) {
		called = true
		return nil, nil
	})()
	fk := systemtest.New(t).On("docker inspect", ok("running\n"), nil)
	resume, err := poolersetup.NewPauser(fk, system.Files{Root: root}).Pause(context.Background())
	require.NoError(t, err)
	assert.Nil(t, resume)
	assert.False(t, called)
}

// The errors of the pause tell pgsetup what happened, without it knowing
// this package.
func TestPauseErrors_AreClassified(t *testing.T) {
	assert.ErrorIs(t, &poolersetup.PauseBlocked{}, pgsetup.ErrPauseBlocked)
	assert.NotErrorIs(t, &poolersetup.PauseBlocked{}, pgsetup.ErrStillPaused)
}
