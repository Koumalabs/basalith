package system

import (
	"context"
	"errors"
	"strings"
)

// AptError is returned when the package install fails twice.
// Its text never copies the apt-get output.
type AptError struct {
	// Busy is true when dpkg or apt is locked by another process
	// (automatic updates): waiting is enough.
	Busy bool
}

func (e *AptError) Error() string {
	if e.Busy {
		return "the package manager is busy (automatic updates)"
	}
	return "the package install failed"
}

// AptInstall installs pkgs non-interactively. A first failure triggers an
// "apt-get update" then a second attempt. The dpkg lock is waited for
// up to two minutes.
func AptInstall(ctx context.Context, r Runner, pkgs ...string) error {
	env := []string{"DEBIAN_FRONTEND=noninteractive"}
	install := func() error {
		args := append([]string{"-o", "DPkg::Lock::Timeout=120", "install", "-y", "--no-install-recommends"}, pkgs...)
		_, err := r.Run(ctx, Cmd{Name: "apt-get", Env: env, Args: args})
		return err
	}
	err := install()
	if err == nil {
		return nil
	}
	_, _ = r.Run(ctx, Cmd{Name: "apt-get", Env: env, Args: []string{"-o", "DPkg::Lock::Timeout=120", "update"}})
	if err = install(); err == nil {
		return nil
	}
	var ee *ExitError
	return &AptError{Busy: errors.As(err, &ee) && strings.Contains(strings.ToLower(ee.Stderr), "lock")}
}
