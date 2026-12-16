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

// Packages is what dpkg says about some packages (QueryPackages).
type Packages struct {
	// Known: dpkg-query answered. False: it could not run or its database
	// is broken; nothing is then installed nor absent.
	Known  bool
	status map[string]byte // second letter of ${db:Status-Abbrev}
}

// Installed: dpkg lists the package as installed, whatever its wanted state
// (held "hi" included).
func (p Packages) Installed(name string) bool { return p.status[name] == 'i' }

// Absent: no trace of the package but its configuration files: not listed,
// not installed ("un") or removed ("rc"). Half-installed or unpacked is not
// absent, and nothing is absent when dpkg could not tell.
func (p Packages) Absent(name string) bool {
	if !p.Known {
		return false
	}
	s := p.status[name]
	return s == 0 || s == 'n' || s == 'c'
}

// QueryPackages asks dpkg about pkgs. dpkg-query exits 1 when one is
// unknown and prints the others: that answer is known. Any other failure
// gives an unknown answer; only a canceled ctx is an error.
func QueryPackages(ctx context.Context, r Runner, pkgs []string) (Packages, error) {
	p := Packages{status: map[string]byte{}}
	res, err := r.Run(ctx, Cmd{Name: "dpkg-query", Args: append([]string{"-W", "-f=${Package} ${db:Status-Abbrev}\n"}, pkgs...)})
	if cerr := ctx.Err(); cerr != nil {
		return p, cerr
	}
	var ee *ExitError
	if err != nil && !(errors.As(err, &ee) && ee.Code == 1) {
		return p, nil
	}
	p.Known = true
	for _, l := range strings.Split(string(res.Stdout), "\n") {
		if f := strings.Fields(l); len(f) >= 2 && len(f[1]) >= 2 {
			p.status[f[0]] = f[1][1]
		}
	}
	return p, nil
}
