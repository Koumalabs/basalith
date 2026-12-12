package units_test

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/units"
)

const (
	pgUseradd999  = "useradd --system --uid 999 --user-group --no-create-home --home-dir /nonexistent --shell /usr/sbin/nologin basalith-postgres"
	pgUseraddFree = "useradd --system --user-group --no-create-home --home-dir /nonexistent --shell /usr/sbin/nologin basalith-postgres"
)

// pgHost simulates the accounts of a host for basalith-postgres: holder999
// is the account that has uid 999 ("" none); existing is the uid of an
// existing basalith-postgres (0: none); freeUID is what useradd --system
// picks when no uid is given. The other Basalith accounts exist.
type pgHost struct {
	t         *testing.T
	holder999 string
	existing  int
	freeUID   int
	lines     []string
}

func (h *pgHost) run(c system.Cmd) (system.Result, error) {
	line := c.Name + " " + join(c.Args)
	h.lines = append(h.lines, line)
	missing := &system.ExitError{Code: 1}
	switch {
	case line == "id -u basalith-postgres", line == "id -g basalith-postgres":
		if h.existing == 0 {
			return system.Result{}, missing
		}
		return ok(strconv.Itoa(h.existing) + "\n"), nil
	case line == "getent passwd 999":
		if h.holder999 == "" {
			return system.Result{}, &system.ExitError{Code: 2}
		}
		return ok(h.holder999 + ":x:999:999::/nonexistent:/usr/sbin/nologin\n"), nil
	case line == pgUseradd999:
		if h.holder999 != "" {
			h.t.Errorf("uid 999 is held by %s: it must not be asked for", h.holder999)
			return system.Result{}, &system.ExitError{Code: 4}
		}
		h.existing, h.holder999 = 999, "basalith-postgres"
		return system.Result{}, nil
	case line == pgUseraddFree:
		h.existing = h.freeUID
		return system.Result{}, nil
	case strings.HasPrefix(line, "id -u "):
		return ok("990\n"), nil
	case strings.HasPrefix(line, "getent group "):
		return ok(c.Args[1] + ":x:990:\n"), nil
	}
	h.t.Errorf("unexpected command: %s", line)
	return system.Result{}, errors.New("x")
}

func (h *pgHost) noUserdel() {
	for _, l := range h.lines {
		assert.NotContains(h.t, l, "userdel")
	}
}

// Uid 999 free: basalith-postgres takes it, as on every server installed
// so far (their containers keep the same arguments).
func TestPostgresAccountUID_Free999(t *testing.T) {
	h := &pgHost{t: t}
	uid, gid, err := units.PostgresAccountUID(context.Background(), funcRunner(h.run))
	require.NoError(t, err)
	assert.Equal(t, 999, uid)
	assert.Equal(t, 999, gid)
	assert.Contains(t, h.lines, pgUseradd999)
	assert.NotContains(t, h.lines, pgUseraddFree)
}

// Ubuntu with docker.io: dnsmasq has uid 999. Basalith never refuses and never
// suggests deleting it: basalith-postgres gets a uid that the system chooses.
func TestPostgresAccountUID_999HeldByAnotherAccount(t *testing.T) {
	for _, holder := range []string{"dnsmasq", "basalith", "basalith-pgbouncer"} {
		t.Run(holder, func(t *testing.T) {
			h := &pgHost{t: t, holder999: holder, freeUID: 998}
			uid, gid, err := units.PostgresAccountUID(context.Background(), funcRunner(h.run))
			require.NoError(t, err)
			assert.Equal(t, 998, uid)
			assert.Equal(t, 998, gid)
			assert.Contains(t, h.lines, pgUseraddFree)
			h.noUserdel()
		})
	}
}

// Reinstall after "uninstall --keep-data": the kept account gives the uid
// that owns the kept data, whatever holds 999 now.
func TestPostgresAccountUID_KeptAccountReused(t *testing.T) {
	h := &pgHost{t: t, existing: 997, holder999: "dnsmasq"}
	uid, gid, err := units.PostgresAccountUID(context.Background(), funcRunner(h.run))
	require.NoError(t, err)
	assert.Equal(t, 997, uid)
	assert.Equal(t, 997, gid)
	for _, l := range h.lines {
		assert.False(t, strings.HasPrefix(l, "useradd"), l)
		assert.NotEqual(t, "getent passwd 999", l)
	}
}

func TestPostgresAccountUID_UseraddFails(t *testing.T) {
	r := funcRunner(func(c system.Cmd) (system.Result, error) {
		switch c.Name + " " + join(c.Args) {
		case "id -u basalith-postgres":
			return system.Result{}, &system.ExitError{Code: 1}
		case "getent passwd 999":
			return ok("dnsmasq:x:999:999::/:/usr/sbin/nologin\n"), nil
		}
		return system.Result{}, &system.ExitError{Code: 9, Stderr: "no free uid"}
	})
	_, _, err := units.PostgresAccountUID(context.Background(), r)
	var ue *units.Error
	require.ErrorAs(t, err, &ue)
	assert.Contains(t, ue.Cause, "basalith-postgres")
	assert.NotContains(t, ue.Fix, "userdel")
}

// On the VM of task 16 (Ubuntu 24.04), "useradd --system" gave uid
// 999 to the console account: it is the uid of postgres in the image
// postgres:18.7. Uid 999 is still reserved first when it is free.
func TestEnsureUsers_ReservesPostgresUIDFirst(t *testing.T) {
	h := &pgHost{t: t}
	var order []string
	r := funcRunner(func(c system.Cmd) (system.Result, error) {
		line := c.Name + " " + join(c.Args)
		if strings.HasPrefix(line, "useradd") {
			order = append(order, line)
		}
		return h.run(c)
	})
	_, _, _, pgUID, pgGID, err := units.EnsureUsers(context.Background(), r)
	require.NoError(t, err)
	assert.Equal(t, [2]int{999, 999}, [2]int{pgUID, pgGID})
	require.NotEmpty(t, order)
	assert.Equal(t, pgUseradd999, order[0], "the reservation comes before any other useradd")
}

func TestEnsureUsers_ReturnsPostgresIDsWhen999Held(t *testing.T) {
	h := &pgHost{t: t, holder999: "dnsmasq", freeUID: 998}
	_, _, _, pgUID, pgGID, err := units.EnsureUsers(context.Background(), funcRunner(h.run))
	require.NoError(t, err)
	assert.Equal(t, [2]int{998, 998}, [2]int{pgUID, pgGID})
	h.noUserdel()
}
