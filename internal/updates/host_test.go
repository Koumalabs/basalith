package updates_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/updates"
)

func TestCheck_Reboot(t *testing.T) {
	t.Run("absent", func(t *testing.T) {
		e := newEnv(t)
		e.deps.Previous.Reboot = updates.RebootCheck{Required: true, Since: now.Add(-time.Hour), Packages: []string{"linux-image"}}
		r := e.check().Reboot
		assert.False(t, r.Required)
		assert.True(t, r.Since.IsZero())
		assert.Empty(t, r.Packages)
	})

	t.Run("present", func(t *testing.T) {
		e := newEnv(t)
		e.writeFile(t, "/var/run/reboot-required", "*** System restart required ***\n")
		e.writeFile(t, "/var/run/reboot-required.pkgs", "linux-image-6.8.0-49-generic\nlibc6\nlinux-image-6.8.0-49-generic\n\ninvalid name;rm\n")
		date := time.Date(2026, 11, 14, 6, 25, 0, 0, time.UTC)
		require.NoError(t, os.Chtimes(filepath.Join(e.root, "/var/run/reboot-required"), date, date))
		r := e.check().Reboot
		assert.True(t, r.Required)
		assert.True(t, date.Equal(r.Since), "Since = date of the file, not %s", r.Since)
		assert.Equal(t, []string{"linux-image-6.8.0-49-generic", "libc6"}, r.Packages)
	})

	t.Run("without a package list", func(t *testing.T) {
		e := newEnv(t)
		e.writeFile(t, "/var/run/reboot-required", "")
		r := e.check().Reboot
		assert.True(t, r.Required)
		assert.Empty(t, r.Packages)
	})

	t.Run("oldest Since kept as long as the request lasts", func(t *testing.T) {
		e := newEnv(t)
		e.writeFile(t, "/var/run/reboot-required", "")
		earlier := now.Add(-72 * time.Hour)
		e.deps.Previous.Reboot = updates.RebootCheck{Required: true, Since: earlier}
		assert.True(t, earlier.Equal(e.check().Reboot.Since))
	})
}

func TestCheck_Ubuntu(t *testing.T) {
	t.Run("all is well", func(t *testing.T) {
		u := newEnv(t).check().Ubuntu
		assert.Equal(t, updates.StatusOK, u.Status)
		assert.True(t, u.Unattended)
		assert.Equal(t, 0, u.SecurityPending)
		assert.True(t, u.PendingSince.IsZero())
	})

	t.Run("unattended turned off (apt-config)", func(t *testing.T) {
		e := newEnv(t)
		e.runner.On("apt-config shell UU", system.Result{Stdout: []byte("UU='0'\n")}, nil)
		u := e.check().Ubuntu
		assert.Equal(t, updates.StatusAttention, u.Status)
		assert.False(t, u.Unattended)
	})

	t.Run("apt-config preferred to files", func(t *testing.T) {
		e := newEnv(t)
		e.writeFile(t, "/etc/apt/apt.conf.d/99local", "APT::Periodic::Unattended-Upgrade \"0\";\n")
		assert.True(t, e.check().Ubuntu.Unattended, "apt-config says 1, it is authoritative")
	})

	t.Run("setting missing for apt-config: off", func(t *testing.T) {
		e := newEnv(t)
		e.runner.On("apt-config shell UU", system.Result{}, nil)
		assert.False(t, e.check().Ubuntu.Unattended)
	})

	t.Run("apt-config output unreadable: off", func(t *testing.T) {
		e := newEnv(t)
		e.runner.On("apt-config shell UU", system.Result{Stdout: []byte("UU=1; rm -rf /\n")}, nil)
		assert.False(t, e.check().Ubuntu.Unattended)
	})

	noAptConfig := func(e *env) {
		e.runner.On("apt-config", system.Result{}, fmt.Errorf("unable to run \"apt-config\": %w", exec.ErrNotFound))
	}

	t.Run("without apt-config: APT::Periodic read from the files", func(t *testing.T) {
		e := newEnv(t)
		noAptConfig(e)
		assert.True(t, e.check().Ubuntu.Unattended)
		e.writeFile(t, "/etc/apt/apt.conf.d/99local", "// Turned off by hand\nAPT::Periodic::Unattended-Upgrade \"0\";\n")
		u := e.check().Ubuntu
		assert.Equal(t, updates.StatusAttention, u.Status)
		assert.False(t, u.Unattended)
	})

	t.Run("without apt-config: commented setting ignored", func(t *testing.T) {
		e := newEnv(t)
		noAptConfig(e)
		e.writeFile(t, "/etc/apt/apt.conf.d/99local", "// APT::Periodic::Unattended-Upgrade \"0\";\n# APT::Periodic::Unattended-Upgrade \"0\";\n")
		assert.True(t, e.check().Ubuntu.Unattended)
	})

	t.Run("without apt-config: file ignored by apt (extension)", func(t *testing.T) {
		e := newEnv(t)
		noAptConfig(e)
		e.writeFile(t, "/etc/apt/apt.conf.d/99local.bak", "APT::Periodic::Unattended-Upgrade \"0\";\n")
		assert.True(t, e.check().Ubuntu.Unattended)
	})

	t.Run("without apt-config: setting missing = off (apt's default)", func(t *testing.T) {
		e := newEnv(t)
		noAptConfig(e)
		require.NoError(t, os.Remove(filepath.Join(e.root, "/etc/apt/apt.conf.d/20auto-upgrades")))
		u := e.check().Ubuntu
		assert.False(t, u.Unattended)
		assert.Equal(t, updates.StatusAttention, u.Status)
	})

	t.Run("apt-daily-upgrade timer turned off", func(t *testing.T) {
		e := newEnv(t)
		e.runner.On("systemctl is-enabled apt-daily-upgrade.timer", system.Result{Stdout: []byte("disabled\n"), ExitCode: 1},
			&system.ExitError{Cmd: "systemctl", Code: 1})
		u := e.check().Ubuntu
		assert.False(t, u.Unattended)
		assert.Equal(t, updates.StatusAttention, u.Status)
	})

	t.Run("service turned off", func(t *testing.T) {
		e := newEnv(t)
		e.runner.On("systemctl is-enabled unattended-upgrades", system.Result{Stdout: []byte("disabled\n"), ExitCode: 1},
			&system.ExitError{Cmd: "systemctl", Code: 1})
		u := e.check().Ubuntu
		assert.False(t, u.Unattended)
		assert.Equal(t, updates.StatusAttention, u.Status)
	})

	sim := "Inst libssl3 [3.0.13-0ubuntu3.4] (3.0.13-0ubuntu3.5 Ubuntu:24.04/noble-updates, Ubuntu:24.04/noble-security [amd64])\n" +
		"Inst openssl [3.0.13-0ubuntu3.4] (3.0.13-0ubuntu3.5 Ubuntu:24.04/noble-security [amd64])\n" +
		"Inst libexpat1 [2.6.1-2build1] (2.6.1-2ubuntu0.1 Ubuntu:24.04/noble-security [amd64])\n" +
		"Inst tzdata [2024a-2ubuntu1] (2024b-0ubuntu0.24.04 Ubuntu:24.04/noble-updates [all])\n" +
		"Conf openssl (3.0.13-0ubuntu3.5 Ubuntu:24.04/noble-security [amd64])\n"

	t.Run("3 fixes for 3 days: warning", func(t *testing.T) {
		e := newEnv(t)
		e.runner.On("apt-get -s -o Debug::NoLocking=1 upgrade", system.Result{Stdout: []byte(sim)}, nil)
		e.deps.Previous.Ubuntu = updates.UbuntuCheck{SecurityPending: 2, PendingSince: now.Add(-72 * time.Hour)}
		u := e.check().Ubuntu
		assert.Equal(t, 3, u.SecurityPending)
		assert.Equal(t, now.Add(-72*time.Hour), u.PendingSince)
		assert.Equal(t, updates.StatusAttention, u.Status)
	})

	t.Run("3 fixes for 1 day: ok", func(t *testing.T) {
		e := newEnv(t)
		e.runner.On("apt-get -s -o Debug::NoLocking=1 upgrade", system.Result{Stdout: []byte(sim)}, nil)
		e.deps.Previous.Ubuntu = updates.UbuntuCheck{SecurityPending: 3, PendingSince: now.Add(-24 * time.Hour)}
		u := e.check().Ubuntu
		assert.Equal(t, 3, u.SecurityPending)
		assert.Equal(t, updates.StatusOK, u.Status)
	})

	t.Run("first fixes: PendingSince = now", func(t *testing.T) {
		e := newEnv(t)
		e.runner.On("apt-get -s -o Debug::NoLocking=1 upgrade", system.Result{Stdout: []byte(sim)}, nil)
		e.deps.Previous.Ubuntu = updates.UbuntuCheck{PendingSince: now.Add(-72 * time.Hour)} // 0 pending: old date is irrelevant
		u := e.check().Ubuntu
		assert.Equal(t, now, u.PendingSince)
		assert.Equal(t, updates.StatusOK, u.Status)
	})

	t.Run("nothing pending anymore: PendingSince reset to zero", func(t *testing.T) {
		e := newEnv(t)
		e.deps.Previous.Ubuntu = updates.UbuntuCheck{SecurityPending: 3, PendingSince: now.Add(-72 * time.Hour)}
		u := e.check().Ubuntu
		assert.True(t, u.PendingSince.IsZero())
		assert.Equal(t, updates.StatusOK, u.Status)
	})

	t.Run("apt-check preferred when it exists", func(t *testing.T) {
		e := newEnv(t)
		e.writeFile(t, "/usr/lib/update-notifier/apt-check", "#!/usr/bin/python3\n")
		e.runner.On("/usr/lib/update-notifier/apt-check", system.Result{Stderr: []byte("12;4")}, nil)
		u := e.check().Ubuntu
		assert.Equal(t, 4, u.SecurityPending)
		for _, l := range e.runner.Lines() {
			assert.NotContains(t, l, "apt-get", "apt-get is not run when apt-check exists")
		}
	})

	t.Run("real apt-check output, without a line break", func(t *testing.T) {
		e := newEnv(t)
		e.writeFile(t, "/usr/lib/update-notifier/apt-check", "#!/usr/bin/python3\n")
		e.runner.On("/usr/lib/update-notifier/apt-check", system.Result{Stderr: []byte("3;0")}, nil)
		u := e.check().Ubuntu
		assert.Equal(t, updates.StatusOK, u.Status)
		assert.Equal(t, 0, u.SecurityPending)
	})

	t.Run("apt-check output unreadable: error, PendingSince kept", func(t *testing.T) {
		e := newEnv(t)
		e.writeFile(t, "/usr/lib/update-notifier/apt-check", "#!/usr/bin/python3\n")
		e.runner.On("/usr/lib/update-notifier/apt-check", system.Result{Stderr: []byte("Traceback ...")}, nil)
		e.deps.Previous.Ubuntu = updates.UbuntuCheck{SecurityPending: 2, PendingSince: now.Add(-time.Hour)}
		u := e.check().Ubuntu
		assert.Equal(t, updates.StatusError, u.Status)
		assert.Equal(t, now.Add(-time.Hour), u.PendingSince)
		assert.Equal(t, 2, u.SecurityPending)
	})

	t.Run("apt-get failing: error", func(t *testing.T) {
		e := newEnv(t)
		e.runner.On("apt-get -s -o Debug::NoLocking=1 upgrade", system.Result{ExitCode: 100}, &system.ExitError{Cmd: "apt-get", Code: 100})
		assert.Equal(t, updates.StatusError, e.check().Ubuntu.Status)
	})

	t.Run("network off: local checks active", func(t *testing.T) {
		e := newEnv(t)
		e.deps.Network = false
		e.writeFile(t, "/var/run/reboot-required", "")
		s := e.check()
		assert.True(t, s.Reboot.Required)
		assert.Equal(t, updates.StatusOK, s.Ubuntu.Status)
	})

	t.Run("apt-get run without a lock, in C", func(t *testing.T) {
		e := newEnv(t)
		e.check()
		var found bool
		for _, c := range e.runner.Calls() {
			if c.Cmd.Name == "apt-get" {
				found = true
				assert.Contains(t, c.Cmd.Env, "LC_ALL=C")
			}
		}
		assert.True(t, found)
	})
}
