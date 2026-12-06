package units_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/units"
)

// On the VM of task 16 (Ubuntu 24.04), "useradd --system" gave uid
// 999 to the console account: it is the uid of postgres in the image
// postgres:18.7, so the console owned the database files
// (/var/lib/basalith/postgres/18/docker). Uid 999 must be reserved first.
func TestEnsureUsers_ReservesPostgresUIDFirst(t *testing.T) {
	missing := &system.ExitError{Code: 2}
	var lines []string
	reserved := false
	r := funcRunner(func(c system.Cmd) (system.Result, error) {
		line := c.Name + " " + join(c.Args)
		lines = append(lines, line)
		switch {
		case line == "getent passwd 999":
			if !reserved {
				return system.Result{}, missing
			}
			return ok("basalith-postgres:x:999:985::/nonexistent:/usr/sbin/nologin\n"), nil
		case line == "useradd --system --uid 999 --user-group --no-create-home --home-dir /nonexistent --shell /usr/sbin/nologin basalith-postgres":
			reserved = true
			return system.Result{}, nil
		case line == "id -u basalith":
			return ok("998\n"), nil
		case line == "id -u basalith-pgbouncer":
			return ok("997\n"), nil
		case line == "id -u basalith-logs":
			return ok("996\n"), nil
		case line == "id -u basalith-valkey":
			return ok("995\n"), nil
		case strings.HasPrefix(line, "getent group "):
			return ok(c.Args[1] + ":x:990:\n"), nil
		}
		t.Errorf("unexpected command: %s", line)
		return system.Result{}, errors.New("x")
	})
	_, _, _, err := units.EnsureUsers(context.Background(), r)
	require.NoError(t, err)
	require.True(t, reserved)
	assert.Equal(t, "getent passwd 999", lines[0], "the reservation comes before any useradd")
}

// A foreign account that has uid 999 would own the database files.
// hostcheck.Conflicts refuses it before the install; EnsureUsers refuses too,
// for what the checks do not see (I1 of the final review).
func TestEnsureUsers_RefusesForeignAccountOnPostgresUID(t *testing.T) {
	r := funcRunner(func(c system.Cmd) (system.Result, error) {
		line := c.Name + " " + join(c.Args)
		if line == "getent passwd 999" {
			return ok("ollama:x:999:999::/usr/share/ollama:/bin/false\n"), nil
		}
		t.Errorf("nothing else must be run: %s", line)
		return system.Result{}, errors.New("x")
	})
	_, _, _, err := units.EnsureUsers(context.Background(), r)
	var ue *units.Error
	require.True(t, errors.As(err, &ue), "%v", err)
	assert.Contains(t, ue.Cause, "ollama")
	assert.Contains(t, ue.Cause, "999")
	assert.Contains(t, ue.Fix, "userdel ollama")
}

func TestEnsureUsers_KeepsOwnPostgresAccount(t *testing.T) {
	r := funcRunner(func(c system.Cmd) (system.Result, error) {
		line := c.Name + " " + join(c.Args)
		switch {
		case line == "getent passwd 999":
			return ok("basalith-postgres:x:999:985::/nonexistent:/usr/sbin/nologin\n"), nil
		case strings.HasPrefix(line, "useradd --system --uid"):
			t.Errorf("basalith-postgres already exists: %s", line)
		case strings.HasPrefix(line, "getent group "):
			return ok(c.Args[1] + ":x:990:\n"), nil
		}
		return ok("990\n"), nil
	})
	_, _, _, err := units.EnsureUsers(context.Background(), r)
	require.NoError(t, err)
}

func TestEnsureUsers_RefusesOwnAccountOnPostgresUID(t *testing.T) {
	for _, name := range []string{"basalith", "basalith-pgbouncer"} {
		t.Run(name, func(t *testing.T) {
			r := funcRunner(func(c system.Cmd) (system.Result, error) {
				if c.Name+" "+join(c.Args) == "getent passwd 999" {
					return ok(name + ":x:999:987::/nonexistent:/usr/sbin/nologin\n"), nil
				}
				t.Errorf("nothing else must be run: %s %s", c.Name, join(c.Args))
				return system.Result{}, errors.New("x")
			})
			_, _, _, err := units.EnsureUsers(context.Background(), r)
			var ue *units.Error
			require.True(t, errors.As(err, &ue), "%v", err)
			assert.Contains(t, ue.Cause, name)
			assert.Contains(t, ue.Cause, "999")
			assert.Contains(t, ue.Fix, "userdel "+name)
		})
	}
}
