package cli

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/modules"
	"github.com/basalith/basalith/internal/upgrade"
)

// fakeReboot plays the installer for "updates auto-reboot".
type fakeReboot struct {
	on      bool
	getErr  error
	setErr  error
	sets    []bool
	locked  *bool
	lockSet []bool
}

func (f *fakeReboot) Get(context.Context) (bool, error) { return f.on, f.getErr }
func (f *fakeReboot) Set(_ context.Context, on bool) error {
	if f.locked != nil {
		f.lockSet = append(f.lockSet, *f.locked)
	}
	if f.setErr != nil {
		return f.setErr
	}
	f.on = on
	f.sets = append(f.sets, on)
	return nil
}

func runAutoReboot(t *testing.T, deps Deps, args ...string) moduleRun {
	t.Helper()
	var out, errOut bytes.Buffer
	deps.Out, deps.Err, deps.In = &out, &errOut, strings.NewReader("")
	if deps.IsRoot == nil {
		deps.IsRoot = func() bool { return true }
	}
	root := NewRootCommand(deps)
	root.SetArgs(append([]string{"updates", "auto-reboot"}, args...))
	code := Run(context.Background(), root)
	return moduleRun{out: out.String(), err: errOut.String(), code: code}
}

func rebootDeps(f *fakeReboot) Deps {
	return Deps{UpdatesReboot: func() (UpdatesRebootService, func(), error) { return f, func() {}, nil }}
}

func TestUpdatesAutoReboot(t *testing.T) {
	const onMsg = "Automatic restart: on. The server restarts at night, after the security updates, when Ubuntu asks for it."
	const offMsg = "Automatic restart: off. Basalith tells you when Ubuntu asks for a restart."

	t.Run("not root", func(t *testing.T) {
		f := &fakeReboot{}
		d := rebootDeps(f)
		d.IsRoot = func() bool { return false }
		r := runAutoReboot(t, d, "on")
		assert.Equal(t, 1, r.code)
		assert.Contains(t, r.err, "Run it with sudo: sudo basalith updates auto-reboot")
		assert.Empty(t, f.sets)
	})
	t.Run("no argument shows the state and changes nothing", func(t *testing.T) {
		for _, on := range []bool{false, true} {
			f := &fakeReboot{on: on}
			r := runAutoReboot(t, rebootDeps(f))
			assert.Equal(t, 0, r.code, r.err)
			want := "Automatic restart: off"
			if on {
				want = "Automatic restart: on"
			}
			assert.Equal(t, want+"\n", r.out)
			assert.Empty(t, f.sets)
		}
	})
	t.Run("on", func(t *testing.T) {
		f := &fakeReboot{}
		r := runAutoReboot(t, rebootDeps(f), "on")
		assert.Equal(t, 0, r.code, r.err)
		assert.Equal(t, onMsg+"\n", r.out)
		assert.Equal(t, []bool{true}, f.sets)
	})
	t.Run("on with the updates module off: says nothing restarts", func(t *testing.T) {
		f := &fakeReboot{}
		d := rebootDeps(f)
		d.ModuleView = func() (modules.View, bool, error) {
			return modules.View{Modules: map[modules.Name]bool{modules.Updates: false}}, false, nil
		}
		r := runAutoReboot(t, d, "on")
		assert.Equal(t, 0, r.code, r.err)
		assert.Equal(t, onMsg+"\nThe updates module is off: nothing restarts until sudo basalith module enable updates.\n", r.out)
		assert.Equal(t, []bool{true}, f.sets)
	})
	t.Run("on with the updates module on, or unreadable: no extra line", func(t *testing.T) {
		for _, view := range []func() (modules.View, bool, error){
			func() (modules.View, bool, error) {
				return modules.View{Modules: map[modules.Name]bool{modules.Updates: true}}, false, nil
			},
			func() (modules.View, bool, error) { return modules.View{}, false, errors.New("unreadable") },
		} {
			d := rebootDeps(&fakeReboot{})
			d.ModuleView = view
			r := runAutoReboot(t, d, "on")
			assert.Equal(t, 0, r.code, r.err)
			assert.Equal(t, onMsg+"\n", r.out)
		}
	})
	t.Run("off with the updates module off: no extra line", func(t *testing.T) {
		d := rebootDeps(&fakeReboot{on: true})
		d.ModuleView = func() (modules.View, bool, error) {
			return modules.View{Modules: map[modules.Name]bool{modules.Updates: false}}, false, nil
		}
		r := runAutoReboot(t, d, "off")
		assert.Equal(t, offMsg+"\n", r.out)
	})
	t.Run("off", func(t *testing.T) {
		f := &fakeReboot{on: true}
		r := runAutoReboot(t, rebootDeps(f), "off")
		assert.Equal(t, 0, r.code, r.err)
		assert.Equal(t, offMsg+"\n", r.out)
		assert.Equal(t, []bool{false}, f.sets)
	})
	t.Run("another value", func(t *testing.T) {
		f := &fakeReboot{}
		r := runAutoReboot(t, rebootDeps(f), "maybe")
		assert.Equal(t, 1, r.code)
		assert.Contains(t, r.err, "Use on or off.")
		assert.Empty(t, f.sets)
	})
	t.Run("two arguments", func(t *testing.T) {
		f := &fakeReboot{}
		r := runAutoReboot(t, rebootDeps(f), "on", "off")
		assert.Equal(t, 1, r.code)
		assert.Contains(t, r.err, "Use on or off.")
		assert.Empty(t, f.sets)
	})
	t.Run("the lock is held while writing", func(t *testing.T) {
		held := false
		f := &fakeReboot{locked: &held}
		d := rebootDeps(f)
		d.Lock = func(context.Context, time.Duration) (func(), error) {
			held = true
			return func() { held = false }, nil
		}
		r := runAutoReboot(t, d, "on")
		assert.Equal(t, 0, r.code, r.err)
		assert.Equal(t, []bool{true}, f.lockSet)
		assert.False(t, held)
	})
	t.Run("busy lock refuses", func(t *testing.T) {
		f := &fakeReboot{}
		d := rebootDeps(f)
		d.Lock = func(context.Context, time.Duration) (func(), error) { return nil, upgrade.ErrBusy }
		r := runAutoReboot(t, d, "on")
		assert.Equal(t, 1, r.code)
		assert.Contains(t, r.err, upgrade.ErrBusy.Error())
		assert.Empty(t, f.sets)
	})
	t.Run("write error", func(t *testing.T) {
		f := &fakeReboot{setErr: errors.New("disk full")}
		r := runAutoReboot(t, rebootDeps(f), "on")
		assert.Equal(t, 1, r.code)
		assert.Contains(t, r.err, "Error: disk full")
		assert.NotContains(t, r.out, "Automatic restart: on")
	})
	t.Run("hidden siblings stay hidden", func(t *testing.T) {
		root := NewRootCommand(Deps{})
		for _, n := range []string{"check", "apply"} {
			c, _, err := root.Find([]string{"updates", n})
			require.NoError(t, err)
			assert.True(t, c.Hidden, n)
		}
		u, _, err := root.Find([]string{"updates"})
		require.NoError(t, err)
		assert.False(t, u.Hidden)
		assert.Equal(t, "Automatic updates settings", u.Short)
	})
}
