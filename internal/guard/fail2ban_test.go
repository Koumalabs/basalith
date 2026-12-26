package guard_test

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/guard"
	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/system/systemtest"
	"github.com/basalith/basalith/internal/units"
)

// hostPattern replaces <HOST> in the tests: IPv4 or IPv6 address only
// (hexadecimal, ":" and "."). "\S+" would swallow the "]" of IPv6 addresses
// in brackets.
const hostPattern = `(?P<host>[0-9A-Fa-f:.]+)`

func compiled(t *testing.T) []*regexp.Regexp {
	t.Helper()
	var out []*regexp.Regexp
	for _, fr := range guard.FailRegex {
		require.Contains(t, fr, "<HOST>")
		out = append(out, regexp.MustCompile(strings.ReplaceAll(fr, "<HOST>", hostPattern)))
	}
	return out
}

// hosts returns the addresses captured by the regexes on line.
func hosts(t *testing.T, line string) []string {
	t.Helper()
	var out []string
	for _, re := range compiled(t) {
		if m := re.FindStringSubmatch(line); m != nil {
			out = append(out, m[re.SubexpIndex("host")])
		}
	}
	return out
}

// forgedDB is a database name that imitates a refusal message.
const forgedDB = " WARNING C-0x1: a/b@203.0.113.250:1 pooler error: no such user"

const ts = "2026-11-11 13:06:09.908 UTC [1] "

func TestFailRegex_NoUserControlledHost(t *testing.T) {
	cases := map[string]struct {
		line string
		want []string
	}{
		"control":               {ts + "WARNING C-0xaaaa: app/app@192.168.65.1:40560 pooler error: SASL authentication failed", []string{"192.168.65.1"}},
		"user x@ip":             {ts + "WARNING C-0xaaaa: db/x@1.2.3.4:5@192.168.65.1:40560 pooler error: no such user", nil},
		"database x@ip":         {ts + "WARNING C-0xaaaa: x@1.2.3.4:5/app@192.168.65.1:40560 pooler error: no such user", nil},
		"user and reason":       {ts + "WARNING C-0xaaaa: db/x@1.2.3.4:5 pooler error: no such user@192.168.65.1:40560 pooler error: no such user", nil},
		"fake line in the name": {ts + "WARNING C-0xaaaa: db/" + ts + "WARNING C-0xbbbb: u@1.2.3.4:5 pooler error: no such user@192.168.65.1:40560 pooler error: login rejected", nil},
		"IPv6 in brackets":      {ts + "WARNING C-0xaaaa: app/app@[::1]:51702 pooler error: SASL authentication failed", []string{"::1"}},
		"full IPv6":             {ts + "WARNING C-0xaaaa: app/app@[2001:db8::5]:51702 pooler error: no such user", []string{"2001:db8::5"}},
		"IPv6 without brackets": {ts + "WARNING C-0xaaaa: app/app@2001:db8::5:51702 pooler error: no such user", []string{"2001:db8::5"}},
		"journald prefix":       {"vps 3f4e5a6b7c8d[1]: " + ts + "WARNING C-0xaaaa: app/app@10.0.0.9:1 pooler error: login rejected", []string{"10.0.0.9"}},
		"fake WARNING in the database name of a LOG line": {"vps 3f4e5a6b7c8d[1]: " + ts + "LOG C-0x55d0: " + forgedDB + "/(nouser)@198.51.100.7:40000 login failed: db=" + forgedDB, nil},
		"same without journald prefix":                    {ts + "LOG C-0x55d0: x/(nouser)@198.51.100.7:40000 login failed: db=" + forgedDB, nil},
		"fake host name in the database":                  {ts + "LOG C-0x55d0: x/(nouser)@198.51.100.7:40000 login failed: db= WARNING C-0x1: a/b@owner.example:1 pooler error: login rejected", nil},
		"fake host name, real WARNING":                    {ts + "WARNING C-0xaaaa: a/b@owner.example:1 pooler error: login rejected", nil},
		"without TLS: not counted":                        {ts + "WARNING C-0xaaaa: app/app@192.168.65.1:34516 pooler error: no authentication method is found", nil},
		"invented prefix before the timestamp":            {"x " + ts + "WARNING C-0xaaaa: a/b@203.0.113.250:1 pooler error: login rejected", nil},
		// Database or user that is not a [a-z0-9_]{1,64} token: never counted.
		"database with space":            {ts + "WARNING C-0xaaaa: my db/app@192.168.65.1:1 pooler error: no such user", nil},
		"database with fake end of line": {ts + "WARNING C-0xaaaa: a/u@6.6.6.6:1 pooler error: no such user/app@192.168.65.1:1 pooler error: no such user", nil},
		"database /u@ip pooler error":    {ts + "WARNING C-0xaaaa: x/u@6.6.6.6:1 pooler error: no such user/(nouser)@192.168.65.1:1 pooler error: no such user", nil},
		"user with @":                    {ts + "WARNING C-0xaaaa: app/u@6.6.6.6:1@192.168.65.1:1 pooler error: login rejected", nil},
		"uppercase":                      {ts + "WARNING C-0xaaaa: App/app@192.168.65.1:1 pooler error: no such user", nil},
		"65-character name":              {ts + "WARNING C-0xaaaa: " + strings.Repeat("a", 65) + "/app@192.168.65.1:1 pooler error: no such user", nil},
		"suffix: startup parameter":      {ts + "WARNING C-0xaaaa: app/app@192.168.65.1:1 pooler error: unsupported startup parameter: x/u@6.6.6.6:1 pooler error: no such user", nil},
		"suffix: fake end over 3 tokens": {ts + "WARNING C-0xaaaa: app/app@192.168.65.1:1 pooler error: x: a/b@6.6.6.6:1 pooler error: login rejected", nil},
		// The PgBouncer tokens for an unknown database or role.
		"(nodb)/(nouser)":    {ts + "WARNING C-0xaaaa: (nodb)/(nouser)@192.168.65.1:1 pooler error: no such user", []string{"192.168.65.1"}},
		"(nodb) with role":   {ts + "WARNING C-0xaaaa: (nodb)/nobody@192.168.65.1:1 pooler error: SASL authentication failed", []string{"192.168.65.1"}},
		"postgres superuser": {ts + "WARNING C-0xaaaa: postgres/(nouser)@192.168.65.1:1 pooler error: no such user", []string{"192.168.65.1"}},
		"internal role":      {ts + "WARNING C-0xaaaa: app/pgbouncer_auth@192.168.65.1:1 pooler error: login rejected", []string{"192.168.65.1"}},
		"administrator":      {ts + "WARNING C-0xaaaa: app/pgbouncer_admin@192.168.65.1:1 pooler error: login rejected", []string{"192.168.65.1"}},
		// PgBouncer writes a line break in a database name as "\n\t": the fake
		// line starts with a tab (measured, see the report).
		"fake line from a line break": {"\t" + ts + "WARNING C-0x1: a/b@6.6.6.6:1 pooler error: no such user", nil},
		"same with journald prefix":   {"vps 3f4e5a6b7c8d[1]: \t" + ts + "WARNING C-0x1: a/b@6.6.6.6:1 pooler error: no such user", nil},
		// The message ends with text coming from the client: never counted.
		"nonexistent database":           {ts + `WARNING C-0xaaaa: x/app@192.168.65.1:1 pooler error: database "d@1.2.3.4:5 pooler error: no such user" does not exist`, nil},
		"database without auto-database": {ts + "WARNING C-0xaaaa: (nodb)/(nouser)@192.168.65.1:1 pooler error: no such database: d@1.2.3.4:5 x", nil},
		"spoofed end of line":            {ts + "WARNING C-0xaaaa: app/app@192.168.65.1:1 pooler error: no such user trailing", nil},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			got := hosts(t, c.line)
			assert.Equal(t, c.want, got)
			assert.NotContains(t, got, "1.2.3.4")
		})
	}
}

func TestFailRegex_IgnoresNormalLines(t *testing.T) {
	for _, line := range []string{
		ts + "LOG C-0xaaaa: app/app@192.168.65.1:52629 login attempt: db=app user=app tls=TLSv1.3/TLS_AES_256_GCM_SHA384 replication=no",
		ts + "LOG C-0xaaaa: app/app@192.168.65.1:52629 closing because: client close request (age=0s)",
		ts + "LOG C-0xaaaa: postgres/(nouser)@192.168.65.1:27086 closing because: no such user (age=0s)",
		ts + "LOG C-0xaaaa: postgres/(nouser)@192.168.65.1:27086 login failed: db=app",
		ts + "ERROR C-0xaaaa: app/app@192.168.65.1:40560 password authentication failed",
		ts + "WARNING C-0xaaaa: app/app@192.168.65.1:40560 pooler error: server conn crashed?",
		ts + "WARNING S-0xaaaa: app/app@172.20.0.2:5432 pooler error: no such user",
		ts + "LOG S-0xaaaa: app/app@172.20.0.2:5432 new connection to server (from 172.20.0.3:60956)",
	} {
		assert.Empty(t, hosts(t, line), line)
	}
}

func TestFailRegex_CountsEveryRefusal(t *testing.T) {
	for _, reason := range []string{"SASL authentication failed", "password authentication failed",
		"no such user", "login rejected"} {
		line := ts + "WARNING C-0xaaaa: d/u@203.0.113.7:4242 pooler error: " + reason
		assert.Equal(t, []string{"203.0.113.7"}, hosts(t, line), reason)
	}
}

func TestFilter_Exact(t *testing.T) {
	want := "# Managed by Basalith. Do not edit: the file is rewritten at every install.\n" +
		"[Definition]\n" +
		"failregex = " + guard.FailRegex[0] + "\n" +
		"journalmatch = CONTAINER_NAME=basalith-pgbouncer\n"
	assert.Equal(t, want, string(guard.Filter()))
	assert.Len(t, guard.FailRegex, 1)
}

func TestJail_Exact(t *testing.T) {
	want := `# Managed by Basalith. Do not edit: the file is rewritten at every install.
[basalith-pgbouncer]
enabled = true
backend = systemd
filter = basalith-pgbouncer
port = 6432
maxretry = 5
findtime = 10m
bantime = 1h
bantime.increment = true
bantime.maxtime = 1w
banaction = nftables-multiport
usedns = no
ignoreself = true
`
	assert.Equal(t, want, string(guard.Jail(guard.Ports{Pooler: 6432})))
	assert.Contains(t, string(guard.Jail(guard.Ports{Pooler: 7000})), "port = 7000\n")
}

const (
	aptI    = "apt-get -o DPkg::Lock::Timeout=120 install -y --no-install-recommends fail2ban python3-systemd nftables"
	aptU    = "apt-get -o DPkg::Lock::Timeout=120 update"
	active  = "systemctl is-active fail2ban"
	enable  = "systemctl enable --now fail2ban"
	reload  = "fail2ban-client reload"
	dpkg    = "dpkg-query -W -f=${Package} ${db:Status-Abbrev}\n fail2ban python3-systemd nftables"
	status  = "fail2ban-client status basalith-pgbouncer"
	filterP = "etc/fail2ban/filter.d/basalith-pgbouncer.conf"
	jailP   = "etc/fail2ban/jail.d/basalith.conf"
)

// ensureErr: Ensure when only its error matters.
func ensureErr(ctx context.Context, r system.Runner, f system.Files, port int) error {
	_, err := guard.Ensure(ctx, r, f, guard.Ports{Pooler: port})
	return err
}

// Ensure returns the packages it installed: only those dpkg did not list as
// installed ("ii") before, never one already there or half removed ("rc").
func TestEnsure_ReturnsOnlyThePackagesItInstalled(t *testing.T) {
	cases := []struct {
		name, dpkg string
		want       []string
	}{
		{"none there", "", []string{"fail2ban", "python3-systemd", "nftables"}},
		{"nftables there", "nftables ii \n", []string{"fail2ban", "python3-systemd"}},
		{"fail2ban removed, config left", "fail2ban rc \nnftables ii \n", []string{"fail2ban", "python3-systemd"}},
		{"fail2ban held by the user", "fail2ban hi \nnftables un \n", []string{"python3-systemd", "nftables"}},
		{"all there", "fail2ban ii \npython3-systemd ii \nnftables ii \n", nil},
	}
	for _, c := range cases {
		fk := ensureFake(t).On("dpkg-query", system.Result{Stdout: []byte(c.dpkg)}, &system.ExitError{Code: 1})
		if strings.Count(c.dpkg, " ii ") == 3 {
			fk = ensureFake(t).On("dpkg-query", system.Result{Stdout: []byte(c.dpkg)}, nil)
		}
		got, err := guard.Ensure(context.Background(), fk, system.Files{Root: t.TempDir()}, guard.Ports{Pooler: 6432})
		require.NoError(t, err, c.name)
		assert.Equal(t, c.want, got, c.name)
	}
	// dpkg-query cannot tell (broken database): installed as before, but
	// nothing is claimed.
	fk0 := ensureFake(t).On("dpkg-query", system.Result{}, &system.ExitError{Code: 2, Stderr: "dpkg: error: database broken"})
	got0, err0 := guard.Ensure(context.Background(), fk0, system.Files{Root: t.TempDir()}, guard.Ports{Pooler: 6432})
	require.NoError(t, err0)
	assert.Empty(t, got0)
	assert.Contains(t, fk0.Lines(), aptI)

	// apt fails: nothing is reported as installed.
	fk := ensureFake(t).On(aptU, system.Result{}, nil).On(aptI, system.Result{}, &system.ExitError{Code: 100, Stderr: "E: broken"})
	got, err := guard.Ensure(context.Background(), fk, system.Files{Root: t.TempDir()}, guard.Ports{Pooler: 6432})
	require.Error(t, err)
	assert.Empty(t, got)
}

func ensureFake(t *testing.T) *systemtest.Fake {
	return systemtest.New(t).On("apt-get", system.Result{}, nil).
		On("dpkg-query", system.Result{}, &system.ExitError{Code: 1}).
		On("sh -c journalctl", system.Result{}, &system.ExitError{Code: 1}).On("systemctl", system.Result{}, nil).
		On("fail2ban-client", system.Result{}, nil)
}

func TestEnsure_ActiveReloads(t *testing.T) {
	root := t.TempDir()
	fk := ensureFake(t)
	require.NoError(t, ensureErr(context.Background(), fk, system.Files{Root: root}, 6432))
	assert.Equal(t, []string{dpkg, aptI, active, reload, status}, fk.Lines())
	assert.Contains(t, fk.Calls()[1].Cmd.Env, "DEBIAN_FRONTEND=noninteractive")

	for p, want := range map[string][]byte{filterP: guard.Filter(), jailP: guard.Jail(guard.Ports{Pooler: 6432})} {
		got, err := os.ReadFile(filepath.Join(root, p))
		require.NoError(t, err)
		assert.Equal(t, string(want), string(got))
		st, err := os.Stat(filepath.Join(root, p))
		require.NoError(t, err)
		assert.Equal(t, os.FileMode(0o644), st.Mode().Perm())
	}
}

func TestEnsure_InactiveEnables(t *testing.T) {
	fk := ensureFake(t).On(active, system.Result{}, &system.ExitError{Code: 3, Stderr: "inactive"})
	require.NoError(t, ensureErr(context.Background(), fk, system.Files{Root: t.TempDir()}, 6432))
	assert.Equal(t, []string{dpkg, aptI, active, enable, status}, fk.Lines())
}

func TestEnsure_Idempotent(t *testing.T) {
	root := t.TempDir()
	fk := ensureFake(t)
	for range 2 {
		require.NoError(t, ensureErr(context.Background(), fk, system.Files{Root: root}, 6432))
	}
	assert.Equal(t, []string{dpkg, aptI, active, reload, status, dpkg, aptI, active, reload, status}, fk.Lines())
	got, err := os.ReadFile(filepath.Join(root, jailP))
	require.NoError(t, err)
	assert.Equal(t, string(guard.Jail(guard.Ports{Pooler: 6432})), string(got))
}

func TestEnsure_SkipsAptWhenInstalled(t *testing.T) {
	ok := "fail2ban ii \npython3-systemd ii \nnftables ii \n"
	fk := ensureFake(t).On("dpkg-query", system.Result{Stdout: []byte(ok)}, nil)
	require.NoError(t, ensureErr(context.Background(), fk, system.Files{Root: t.TempDir()}, 6432))
	assert.Equal(t, []string{dpkg, active, reload, status}, fk.Lines())

	// Only one package is missing: we install.
	part := "fail2ban ii \npython3-systemd ii \n"
	fk = ensureFake(t).On("dpkg-query", system.Result{Stdout: []byte(part)}, nil)
	require.NoError(t, ensureErr(context.Background(), fk, system.Files{Root: t.TempDir()}, 6432))
	assert.Equal(t, []string{dpkg, aptI, active, reload, status}, fk.Lines())
}

func TestEnsure_WaitsForJail(t *testing.T) {
	guard.SetPoll(t, time.Millisecond, 5*time.Second)
	fk := ensureFake(t)
	run := &failN{Fake: fk, prefix: status, n: 3}
	require.NoError(t, ensureErr(context.Background(), run, system.Files{Root: t.TempDir()}, 6432))
	assert.Equal(t, 4, run.calls)
}

type failN struct {
	*systemtest.Fake
	prefix   string
	n, calls int
}

func (f *failN) Run(ctx context.Context, c system.Cmd) (system.Result, error) {
	res, err := f.Fake.Run(ctx, c)
	if strings.HasPrefix(strings.Join(append([]string{c.Name}, c.Args...), " "), f.prefix) {
		f.calls++
		if f.calls <= f.n {
			return res, &system.ExitError{Code: 255, Stderr: "Sorry but the jail 'basalith-pgbouncer' does not exist"}
		}
	}
	return res, err
}

func TestEnsure_JailNeverAnswers(t *testing.T) {
	guard.SetPoll(t, time.Millisecond, 30*time.Millisecond)
	fk := ensureFake(t).On(status, system.Result{}, &system.ExitError{Code: 255, Stderr: "SECRET-LEAK"})
	err := ensureErr(context.Background(), fk, system.Files{Root: t.TempDir()}, 6432)
	var ge *guard.Error
	require.ErrorAs(t, err, &ge)
	assert.Equal(t, "fail2ban is not watching the pooler.", ge.Cause)
	assert.Equal(t, "Run \"sudo fail2ban-client status basalith-pgbouncer\" and \"sudo journalctl -u fail2ban -n 50\", then run sudo basalith install again.", ge.Fix)
	assert.NotContains(t, ge.Cause+ge.Fix+err.Error(), "SECRET-LEAK")
	// The fail2ban log goes into the install log, not into the error.
	assert.Contains(t, fk.Lines(), "sh -c journalctl -u fail2ban -n 20 --no-pager >&2; exit 1")
}

func TestEnsure_RespectsContext(t *testing.T) {
	guard.SetPoll(t, time.Hour, time.Hour)
	fk := ensureFake(t).On(status, system.Result{}, &system.ExitError{Code: 255})
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	err := ensureErr(ctx, fk, system.Files{Root: t.TempDir()}, 6432)
	require.Error(t, err)
	assert.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Less(t, time.Since(start), 5*time.Second)
}

func TestEnsure_RejectsBadPort(t *testing.T) {
	for _, p := range []int{0, -1, 65536} {
		fk := systemtest.New(t)
		err := ensureErr(context.Background(), fk, system.Files{Root: t.TempDir()}, p)
		var ge *guard.Error
		require.ErrorAs(t, err, &ge, p)
		assert.Empty(t, fk.Lines(), "nothing must be run")
	}
}

func TestEnsure_ErrorsCarryFixes(t *testing.T) {
	ctx := context.Background()
	asErr := func(t *testing.T, err error) *guard.Error {
		var ge *guard.Error
		require.ErrorAs(t, err, &ge)
		assert.NotEmpty(t, ge.Cause)
		assert.Contains(t, ge.Fix, "sudo ")
		assert.NotContains(t, ge.Cause+ge.Fix, "SECRET-LEAK")
		return ge
	}
	t.Run("apt busy", func(t *testing.T) {
		fk := systemtest.New(t).On("dpkg-query", system.Result{}, &system.ExitError{Code: 1}).On(aptU, system.Result{}, nil).
			On(aptI, system.Result{}, &system.ExitError{Code: 100, Stderr: "Could not get lock SECRET-LEAK"})
		ge := asErr(t, ensureErr(ctx, fk, system.Files{Root: t.TempDir()}, 6432))
		assert.Contains(t, ge.Fix, "Wait a few minutes")
	})
	t.Run("apt fails", func(t *testing.T) {
		fk := systemtest.New(t).On("dpkg-query", system.Result{}, &system.ExitError{Code: 1}).On(aptU, system.Result{}, nil).
			On(aptI, system.Result{}, &system.ExitError{Code: 100, Stderr: "E: SECRET-LEAK"})
		ge := asErr(t, ensureErr(ctx, fk, system.Files{Root: t.TempDir()}, 6432))
		assert.Contains(t, ge.Fix, "sudo apt-get install fail2ban python3-systemd nftables")
	})
	t.Run("write failed", func(t *testing.T) {
		root := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(root, "etc"), nil, 0o644)) // "etc" is a file
		asErr(t, ensureErr(ctx, ensureFake(t), system.Files{Root: root}, 6432))
	})
	t.Run("systemctl absent", func(t *testing.T) {
		fk := ensureFake(t).On(active, system.Result{}, fmt.Errorf("launch: %w", exec.ErrNotFound))
		asErr(t, ensureErr(ctx, fk, system.Files{Root: t.TempDir()}, 6432))
	})
	t.Run("enable fails", func(t *testing.T) {
		fk := ensureFake(t).On(active, system.Result{}, &system.ExitError{Code: 3}).
			On(enable, system.Result{}, &system.ExitError{Code: 1, Stderr: "SECRET-LEAK"})
		ge := asErr(t, ensureErr(ctx, fk, system.Files{Root: t.TempDir()}, 6432))
		assert.Contains(t, ge.Fix, "systemctl status fail2ban")
	})
	t.Run("reload fails", func(t *testing.T) {
		fk := ensureFake(t).On(reload, system.Result{}, &system.ExitError{Code: 255, Stderr: "SECRET-LEAK"})
		ge := asErr(t, ensureErr(ctx, fk, system.Files{Root: t.TempDir()}, 6432))
		assert.Contains(t, ge.Fix, "fail2ban-client -t")
	})
	t.Run("canceled context is not masked", func(t *testing.T) {
		c, cancel := context.WithCancel(ctx)
		cancel()
		fk := ensureFake(t).On(aptI, system.Result{}, context.Canceled)
		err := ensureErr(c, fk, system.Files{Root: t.TempDir()}, 6432)
		require.Error(t, err)
		assert.True(t, errors.Is(err, context.Canceled))
	})
}

func TestGuardRemove_Idempotent(t *testing.T) {
	root := t.TempDir()
	f := system.Files{Root: root}
	ctx := context.Background()
	require.NoError(t, f.MkdirAll("/etc/fail2ban/filter.d", 0o755, "", ""))
	require.NoError(t, f.MkdirAll("/etc/fail2ban/jail.d", 0o755, "", ""))
	require.NoError(t, f.Write(guard.FilterPath, guard.Filter(), 0o644, "", ""))
	require.NoError(t, f.Write(guard.JailPath, guard.Jail(guard.Ports{Pooler: 6432}), 0o644, "", ""))

	fk := systemtest.New(t).
		On("systemctl is-active fail2ban", system.Result{}, nil).
		On("fail2ban-client reload", system.Result{}, nil)
	require.NoError(t, guard.Remove(ctx, fk, f))
	assert.Equal(t, []string{"systemctl is-active fail2ban", "fail2ban-client reload"}, fk.Lines())
	for _, p := range []string{guard.FilterPath, guard.JailPath} {
		_, err := os.Stat(filepath.Join(root, p))
		assert.True(t, os.IsNotExist(err), p)
	}

	// Second time: nothing is present, nothing is reloaded, no error.
	fk = systemtest.New(t)
	require.NoError(t, guard.Remove(ctx, fk, f))
	assert.Empty(t, fk.Lines())

	// fail2ban stopped: files removed, no reload.
	require.NoError(t, f.Write(guard.JailPath, guard.Jail(guard.Ports{Pooler: 6432}), 0o644, "", ""))
	fk = systemtest.New(t).On("systemctl is-active fail2ban", system.Result{}, &system.ExitError{Code: 3})
	require.NoError(t, guard.Remove(ctx, fk, f))
	assert.Equal(t, []string{"systemctl is-active fail2ban"}, fk.Lines())
}

var bothPorts = guard.Ports{Pooler: 6432, Cache: 6380}

const (
	cacheStatus  = "fail2ban-client status basalith-valkey"
	cacheFilterP = "etc/fail2ban/filter.d/basalith-valkey.conf"
)

func TestJail_WithCache(t *testing.T) {
	want := string(guard.Jail(guard.Ports{Pooler: 6432})) + `
[basalith-valkey]
enabled = true
backend = systemd
filter = basalith-valkey
port = 6380
maxretry = 5
findtime = 10m
bantime = 1h
bantime.increment = true
bantime.maxtime = 1w
banaction = nftables-multiport
usedns = no
ignoreself = true
`
	assert.Equal(t, want, string(guard.Jail(bothPorts)))
}

func TestCacheFilter_Exact(t *testing.T) {
	assert.Equal(t, "# Managed by Basalith. Do not edit: the file is rewritten at every install.\n"+
		"[Definition]\n"+
		"failregex = "+guard.CacheFailRegex+"\n"+
		"journalmatch = _SYSTEMD_UNIT="+units.CollectorService+"\n", string(guard.CacheFilter()))
}

func TestCacheFailRegex(t *testing.T) {
	re := regexp.MustCompile(strings.ReplaceAll(guard.CacheFailRegex, "<HOST>", hostPattern))
	host := func(line string) string {
		if m := re.FindStringSubmatch(line); m != nil {
			return m[re.SubexpIndex("host")]
		}
		return ""
	}
	const prefix = "vps basalith[1234]: "
	for _, ip := range []string{"203.0.113.7", "2001:db8::5"} {
		line := strings.TrimSuffix(guard.CacheRefusalLine(netip.MustParseAddr(ip)), "\n")
		assert.Equal(t, ip, host(prefix+line))
		assert.Equal(t, ip, host(line))
	}
	// The other lines of the same journal, whatever they quote.
	var log strings.Builder
	slog.New(slog.NewTextHandler(&log, nil)).Warn("cache login refused: client=6.6.6.6",
		"cause", "x\ncache login refused: client=6.6.6.6")
	for _, line := range append(strings.Split(log.String(), "\n"),
		"cache login refused: client=6.6.6.6 and more",
		"x: y cache login refused: client=6.6.6.6",
		"\tcache login refused: client=6.6.6.6",
		"cache login refused: client=owner.example",
	) {
		assert.Empty(t, host(prefix+line), line)
	}
}

func TestEnsure_WithCache(t *testing.T) {
	root := t.TempDir()
	fk := ensureFake(t)
	_, err := guard.Ensure(context.Background(), fk, system.Files{Root: root}, bothPorts)
	require.NoError(t, err)
	assert.Equal(t, []string{dpkg, aptI, active, reload, status, cacheStatus}, fk.Lines())
	for p, want := range map[string][]byte{filterP: guard.Filter(), cacheFilterP: guard.CacheFilter(), jailP: guard.Jail(bothPorts)} {
		got, err := os.ReadFile(filepath.Join(root, p))
		require.NoError(t, err)
		assert.Equal(t, string(want), string(got))
	}

	// Without the cache: its jail and its filter go, the pooler's stay.
	fk = ensureFake(t)
	require.NoError(t, ensureErr(context.Background(), fk, system.Files{Root: root}, 6432))
	assert.Equal(t, []string{dpkg, aptI, active, reload, status}, fk.Lines())
	_, err = os.Stat(filepath.Join(root, cacheFilterP))
	assert.True(t, os.IsNotExist(err))
	got, err := os.ReadFile(filepath.Join(root, jailP))
	require.NoError(t, err)
	assert.Equal(t, string(guard.Jail(guard.Ports{Pooler: 6432})), string(got))
}

func TestEnsure_CacheJailNeverAnswers(t *testing.T) {
	guard.SetPoll(t, time.Millisecond, 30*time.Millisecond)
	fk := ensureFake(t).On(cacheStatus, system.Result{}, &system.ExitError{Code: 255})
	_, err := guard.Ensure(context.Background(), fk, system.Files{Root: t.TempDir()}, bothPorts)
	var ge *guard.Error
	require.ErrorAs(t, err, &ge)
	assert.Equal(t, "fail2ban is not watching the cache.", ge.Cause)
	assert.Contains(t, ge.Fix, "sudo fail2ban-client status basalith-valkey")
}

func TestEnsure_RejectsBadCachePort(t *testing.T) {
	for _, port := range []int{-1, 65536} {
		_, err := guard.Ensure(context.Background(), systemtest.New(t), system.Files{Root: t.TempDir()}, guard.Ports{Pooler: 6432, Cache: port})
		var ge *guard.Error
		require.ErrorAs(t, err, &ge)
		assert.Contains(t, ge.Cause, "The cache port")
	}
}

func TestGuardRemove_Cache(t *testing.T) {
	root := t.TempDir()
	f := system.Files{Root: root}
	_, err := guard.Ensure(context.Background(), ensureFake(t), f, bothPorts)
	require.NoError(t, err)
	require.NoError(t, guard.Remove(context.Background(), ensureFake(t), f))
	for _, p := range []string{jailP, filterP, cacheFilterP} {
		_, err := os.Stat(filepath.Join(root, p))
		assert.True(t, os.IsNotExist(err), p)
	}
}

// fail2ban keeps the firewall rule of a jail that has banned on the port it
// was created with: a plain reload would leave the new port unprotected.
func TestEnsure_PortChangeRestartsTheJail(t *testing.T) {
	const restart = "fail2ban-client reload --restart "
	ctx := context.Background()
	root := t.TempDir()
	f := system.Files{Root: root}
	_, err := guard.Ensure(ctx, ensureFake(t), f, bothPorts)
	require.NoError(t, err)

	fk := ensureFake(t)
	_, err = guard.Ensure(ctx, fk, f, bothPorts)
	require.NoError(t, err)
	assert.NotContains(t, strings.Join(fk.Lines(), "\n"), "--restart", "same ports")

	fk = ensureFake(t)
	_, err = guard.Ensure(ctx, fk, f, guard.Ports{Pooler: 6432, Cache: 6400})
	require.NoError(t, err)
	assert.Equal(t, []string{dpkg, aptI, active, reload, restart + "basalith-valkey", status, cacheStatus}, fk.Lines())

	fk = ensureFake(t)
	_, err = guard.Ensure(ctx, fk, f, guard.Ports{Pooler: 7000, Cache: 6400})
	require.NoError(t, err)
	assert.Equal(t, []string{dpkg, aptI, active, reload, restart + "basalith-pgbouncer", status, cacheStatus}, fk.Lines())

	// fail2ban that was stopped starts with the new ports: nothing to restart.
	fk = ensureFake(t).On(active, system.Result{}, &system.ExitError{Code: 3})
	_, err = guard.Ensure(ctx, fk, f, bothPorts)
	require.NoError(t, err)
	assert.Equal(t, []string{dpkg, aptI, active, enable, status, cacheStatus}, fk.Lines())
}

// A failure leaves the previous file: the next run still sees the change.
func TestEnsure_PortChangeFailureIsRetried(t *testing.T) {
	ctx := context.Background()
	for name, failing := range map[string]string{"reload": reload, "restart": "fail2ban-client reload --restart"} {
		t.Run(name, func(t *testing.T) {
			f := system.Files{Root: t.TempDir()}
			_, err := guard.Ensure(ctx, ensureFake(t), f, bothPorts)
			require.NoError(t, err)
			moved := guard.Ports{Pooler: 6432, Cache: 6400}
			_, err = guard.Ensure(ctx, ensureFake(t).On(failing, system.Result{}, &system.ExitError{Code: 255}), f, moved)
			var ge *guard.Error
			require.ErrorAs(t, err, &ge)

			fk := ensureFake(t)
			_, err = guard.Ensure(ctx, fk, f, moved)
			require.NoError(t, err)
			assert.Contains(t, fk.Lines(), "fail2ban-client reload --restart basalith-valkey")
		})
	}
}

// Whatever fails, every jail in the file has its filter: fail2ban would
// otherwise refuse the file, the pooler's jail with it.
func TestEnsure_FailureKeepsJailsAndFiltersTogether(t *testing.T) {
	ctx := context.Background()
	for name, next := range map[string]guard.Ports{
		"cache off":               {Pooler: 6432},
		"cache off, pooler moved": {Pooler: 7000},
		"cache moved":             {Pooler: 6432, Cache: 6400},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			f := system.Files{Root: root}
			_, err := guard.Ensure(ctx, ensureFake(t), f, bothPorts)
			require.NoError(t, err)
			_, err = guard.Ensure(ctx, ensureFake(t).On(reload, system.Result{}, &system.ExitError{Code: 255}), f, next)
			require.Error(t, err)
			got, err := os.ReadFile(filepath.Join(root, jailP))
			require.NoError(t, err)
			for _, m := range regexp.MustCompile(`(?m)^filter = (\S+)$`).FindAllStringSubmatch(string(got), -1) {
				assert.FileExists(t, filepath.Join(root, "etc/fail2ban/filter.d", m[1]+".conf"))
			}

			// Once fail2ban works again, the change goes through.
			_, err = guard.Ensure(ctx, ensureFake(t), f, next)
			require.NoError(t, err)
			got, err = os.ReadFile(filepath.Join(root, jailP))
			require.NoError(t, err)
			assert.Equal(t, string(guard.Jail(next)), string(got))
			if next.Cache == 0 {
				assert.NoFileExists(t, filepath.Join(root, cacheFilterP))
			}
		})
	}
}
