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
