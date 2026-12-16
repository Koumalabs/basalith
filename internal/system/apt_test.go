package system_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/system/systemtest"
)

const (
	aptI = "apt-get -o DPkg::Lock::Timeout=120 install -y --no-install-recommends fail2ban python3-systemd"
	aptU = "apt-get -o DPkg::Lock::Timeout=120 update"
)

func TestAptInstall_FirstTry(t *testing.T) {
	fk := systemtest.New(t).On(aptI, system.Result{}, nil)
	require.NoError(t, system.AptInstall(context.Background(), fk, "fail2ban", "python3-systemd"))
	assert.Equal(t, []string{aptI}, fk.Lines())
	assert.Contains(t, fk.Calls()[0].Cmd.Env, "DEBIAN_FRONTEND=noninteractive")
}

func TestAptInstall_FailsTwice(t *testing.T) {
	for name, c := range map[string]struct {
		stderr string
		busy   bool
	}{
		"lock":  {"E: Could not get lock /var/lib/dpkg/lock-frontend", true},
		"other": {"E: Unable to locate package SECRET-LEAK", false},
	} {
		t.Run(name, func(t *testing.T) {
			fk := systemtest.New(t).On(aptU, system.Result{}, nil).
				On(aptI, system.Result{}, &system.ExitError{Code: 100, Stderr: c.stderr})
			err := system.AptInstall(context.Background(), fk, "fail2ban", "python3-systemd")
			var ae *system.AptError
			require.True(t, errors.As(err, &ae))
			assert.Equal(t, c.busy, ae.Busy)
			assert.NotContains(t, err.Error(), "SECRET-LEAK")
			assert.Equal(t, []string{aptI, aptU, aptI}, fk.Lines())
		})
	}
}

// failFirst fails on the first install only.
type failFirst struct {
	*systemtest.Fake
	n int
}

func (f *failFirst) Run(ctx context.Context, c system.Cmd) (system.Result, error) {
	res, err := f.Fake.Run(ctx, c)
	if c.Name == "apt-get" && c.Args[2] == "install" {
		f.n++
		if f.n == 1 {
			return res, &system.ExitError{Code: 100, Stderr: "E: Failed to fetch"}
		}
	}
	return res, err
}

func TestAptInstall_RetriesAfterUpdate(t *testing.T) {
	fk := systemtest.New(t).On(aptU, system.Result{}, nil).On(aptI, system.Result{}, nil)
	require.NoError(t, system.AptInstall(context.Background(), &failFirst{Fake: fk}, "fail2ban", "python3-systemd"))
	assert.Equal(t, []string{aptI, aptU, aptI}, fk.Lines())
}

// dpkg's status (second letter of db:Status-Abbrev) decides: a held package
// ("hi") is installed; removed with its configuration ("rc"), not installed
// ("un") or unlisted are absent; half-installed ("iF") is neither.
func TestQueryPackages_Status(t *testing.T) {
	const q = "dpkg-query -W -f=${Package} ${db:Status-Abbrev}\n a b c d e f"
	fk := systemtest.New(t).On(q, system.Result{Stdout: []byte("a ii \nb hi \nc rc \nd un \ne iF \n")}, &system.ExitError{Code: 1})
	p, err := system.QueryPackages(context.Background(), fk, []string{"a", "b", "c", "d", "e", "f"})
	require.NoError(t, err)
	assert.True(t, p.Known)
	for name, want := range map[string][2]bool{"a": {true, false}, "b": {true, false}, "c": {false, true}, "d": {false, true}, "e": {false, false}, "f": {false, true}} {
		assert.Equal(t, want[0], p.Installed(name), "installed %s", name)
		assert.Equal(t, want[1], p.Absent(name), "absent %s", name)
	}
}

// A failure other than "exit 1" (dpkg-query cannot run, broken database):
// nothing is known, nothing is absent.
func TestQueryPackages_FailureIsUnknown(t *testing.T) {
	for _, err := range []error{errors.New("exec: dpkg-query: not found"), &system.ExitError{Code: 2, Stderr: "database broken"}} {
		fk := systemtest.New(t).On("dpkg-query", system.Result{}, err)
		p, qerr := system.QueryPackages(context.Background(), fk, []string{"a"})
		require.NoError(t, qerr)
		assert.False(t, p.Known)
		assert.False(t, p.Installed("a"))
		assert.False(t, p.Absent("a"))
	}
}
