package uninstall_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/cachesetup"
	"github.com/basalith/basalith/internal/install"
	"github.com/basalith/basalith/internal/pgsetup"
	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/uninstall"
	"github.com/basalith/basalith/internal/units"
	"github.com/basalith/basalith/internal/upgrade"
)

const domain = "db.exemple.com"

// machine is a fake machine: files under root, and a Runner that
// answers according to what "exists". Each command is noted, and at
// each call we check that the binary is still there (it must go last).
type machine struct {
	t     *testing.T
	root  string
	mu    sync.Mutex
	lines []string

	containers map[string]bool // containers present
	images     []string        // basalith/pgbouncer images present
	pgImage    bool
	valkeyImg  bool
	users      map[string]bool
	ufw        bool
	noSSHD     bool // sshd -T fails: the SSH ports are only a guess
	hadBinary  bool
	lenient    bool // a container may remain: do not check the order of the images
	// foreign: images held by a container that does not belong to Basalith
	// (image name -> true). `docker ps --filter ancestor=` sees it, and
	// `docker rmi` refuse.
	foreign map[string]bool
	// hidden: like foreign, but `docker ps` does not see it (only the
	// refusal of `docker rmi` reveals it).
	hidden map[string]bool
	// dpkg: the packages dpkg lists as installed ("ii").
	dpkg map[string]bool
}

func (m *machine) path(p string) string { return filepath.Join(m.root, p) }

func (m *machine) put(p, content string) {
	m.t.Helper()
	require.NoError(m.t, os.MkdirAll(filepath.Dir(m.path(p)), 0o755))
	require.NoError(m.t, os.WriteFile(m.path(p), []byte(content), 0o600))
}

func (m *machine) exists(p string) bool {
	_, err := os.Lstat(m.path(p))
	return err == nil
}

// ufwNumbered: the SSH rule and the port 80 one belong to the user.
const ufwNumbered = `Status: active

     To                         Action      From
     --                         ------      ----
[ 1] 22/tcp                     ALLOW IN    Anywhere
[ 2] 80/tcp                     ALLOW IN    Anywhere
[ 3] 6432/tcp                   ALLOW IN    Anywhere                   # basalith
[ 4] 22/tcp (v6)                ALLOW IN    Anywhere (v6)
[ 5] 80/tcp (v6)                ALLOW IN    Anywhere (v6)
[ 6] 6432/tcp (v6)              ALLOW IN    Anywhere (v6)              # basalith
`

func noSuch(what string) error {
	return &system.ExitError{Code: 1, Stderr: "Error: No such " + what}
}

func (m *machine) Run(_ context.Context, c system.Cmd) (system.Result, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	line := c.Name + " " + strings.Join(c.Args, " ")
	m.lines = append(m.lines, line)
	// The binary goes last: as long as commands are run, it is there.
	if m.hadBinary && !m.exists("/usr/local/bin/basalith") {
		m.t.Errorf("the binary was removed before %q", line)
	}
	ok := system.Result{}
	switch {
	case c.Name == "systemctl", c.Name == "fail2ban-client":
		return ok, nil
	case c.Name == "ufw":
		if !m.ufw {
			return ok, fmt.Errorf("not found: %w", exec.ErrNotFound)
		}
		if line == "ufw status numbered" {
			return system.Result{Stdout: []byte(ufwNumbered)}, nil
		}
		return system.Result{Stdout: []byte("Status: active\n")}, nil
	case c.Name == "ss":
		return ok, nil
	case c.Name == "sshd":
		if m.noSSHD {
			return ok, &system.ExitError{Code: 255}
		}
		return system.Result{Stdout: []byte("port 22\n")}, nil
	case c.Name == "nft":
		if m.exists("/etc/basalith/firewall.nft") {
			return ok, nil
		}
		return ok, &system.ExitError{Code: 1, Stderr: "Error: No such file or directory"}
	case c.Name == "id":
		if m.users[c.Args[1]] {
			return system.Result{Stdout: []byte("999\n")}, nil
		}
		return ok, &system.ExitError{Code: 1, Stderr: "no such user"}
	case c.Name == "usermod":
		return ok, nil
	case c.Name == "userdel":
		delete(m.users, c.Args[0])
		return ok, nil
	case c.Name == "docker":
		return m.docker(c.Args)
	case c.Name == "dpkg-query":
		var b strings.Builder
		missing := false
		for _, a := range c.Args {
			if strings.HasPrefix(a, "-") {
				continue
			}
			if m.dpkg[a] {
				b.WriteString(a + " ii \n")
			} else {
				missing = true
			}
		}
		if missing {
			return system.Result{Stdout: []byte(b.String())}, &system.ExitError{Code: 1}
		}
		return system.Result{Stdout: []byte(b.String())}, nil
	}
	m.t.Errorf("unexpected command: %s", line)
	return ok, nil
}

func (m *machine) docker(a []string) (system.Result, error) {
	switch {
	case a[0] == "inspect": // docker inspect -f … <container>
		if m.containers[a[len(a)-1]] {
			return system.Result{Stdout: []byte("running\n")}, nil
		}
		return system.Result{}, noSuch("object")
	case a[0] == "stop":
		return system.Result{}, nil
	case a[0] == "rm":
		delete(m.containers, a[len(a)-1])
		return system.Result{}, nil
	case a[0] == "image" && a[1] == "ls":
		return system.Result{Stdout: []byte(strings.Join(m.images, "\n") + "\n")}, nil
	case a[0] == "image" && a[1] == "inspect":
		if a[2] == pgsetup.ImageDigest && m.pgImage || a[2] == cachesetup.Image && m.valkeyImg {
			return system.Result{}, nil
		}
		return system.Result{}, noSuch("image")
	case a[0] == "ps": // docker ps -a -q --filter ancestor=<image>
		img := strings.TrimPrefix(a[len(a)-1], "ancestor=")
		if m.foreign[img] {
			return system.Result{Stdout: []byte("c0ffee\n")}, nil
		}
		return system.Result{}, nil
	case a[0] == "rmi":
		if m.foreign[a[1]] || m.hidden[a[1]] {
			return system.Result{}, &system.ExitError{Code: 1, Stderr: "Error response from daemon: conflict: unable to remove repository reference " + a[1] + " (must force) - container c0ffee is using its referenced image 9f1c: image is being used by running container c0ffee"}
		}
		for _, c := range []string{"basalith-pgbouncer", "basalith-postgres", "basalith-valkey"} {
			if m.containers[c] && !m.lenient {
				m.t.Errorf("image removed while the container %s still exists", c)
			}
		}
		return system.Result{}, nil
	}
	m.t.Errorf("unexpected docker command: %v", a)
	return system.Result{}, nil
}

func (m *machine) has(prefix string) int {
	for i, l := range m.lines {
		if strings.HasPrefix(l, prefix) {
			return i
		}
	}
	return -1
}

// full: a complete installation, with data.
func full(t *testing.T) *machine {
	m := &machine{t: t, root: t.TempDir(),
		containers: map[string]bool{"basalith-pgbouncer": true, "basalith-postgres": true},
		images:     []string{"basalith/pgbouncer:1.0.0", "basalith/pgbouncer:<none>"},
		pgImage:    true,
		users:      map[string]bool{"basalith": true, "basalith-pgbouncer": true, "basalith-logs": true, "basalith-postgres": true},
	}
	m.hadBinary = true
	m.put("/usr/local/bin/basalith", "bin")
	m.put(upgrade.PreviousPath, "old")
	m.put(upgrade.StatePath, "{}")
	m.put(upgrade.LockPath, "")
	m.put("/etc/basalith/basalith.conf", "BASALITH_POOLER_PORT=6432\nBASALITH_POSTGRES_PASSWORD=secret\n")
	m.put("/etc/basalith/firewall.nft", "x")
	m.put("/var/log/basalith/install.log", "x")
	m.put("/var/lib/basalith-pooler-log/pooler.cursor", "x")
	m.put("/var/lib/basalith/install-state.json",
		`{"version":1,"inputs":{"domain":"`+domain+`"},"done":{}}`)
	m.put("/var/lib/basalith/postgres/18/docker/PG_VERSION", "18")
	m.put("/var/lib/basalith/postgres/logs/pg.log", "x")
	m.put("/var/lib/basalith/backups/basalith/2026.dump", strings.Repeat("d", 2048))
	m.put("/var/lib/basalith/logs/pgbouncer.log", "x")
	for _, u := range units.Names() {
		m.put(units.UnitDir+"/"+u, "[Unit]")
	}
	m.put("/etc/fail2ban/jail.d/basalith.conf", "x")
	m.put("/etc/fail2ban/filter.d/basalith-pgbouncer.conf", "x")
	m.put("/etc/fail2ban/filter.d/basalith-valkey.conf", "x")
	return m
}

func run(m *machine, in string, interactive bool, o uninstall.Options) (string, error) {
	var out bytes.Buffer
	err := uninstall.Run(context.Background(), uninstall.Deps{
		Runner: m, Files: system.Files{Root: m.root}, Out: &out,
		In: strings.NewReader(in), Interactive: interactive,
	}, o)
	return out.String(), err
}

func TestUninstall_KeepData(t *testing.T) {
	m := full(t)
	out, err := run(m, "", false, uninstall.Options{KeepData: true, Yes: true})
	require.NoError(t, err, out)

	assert.True(t, m.exists("/var/lib/basalith/postgres/18/docker/PG_VERSION"))
	assert.True(t, m.exists("/var/lib/basalith/backups/basalith/2026.dump"))
	for _, gone := range []string{"/var/lib/basalith/postgres/logs", "/var/lib/basalith/logs",
		"/var/lib/basalith/install-state.json", upgrade.LockPath, upgrade.StatePath, upgrade.PreviousPath,
		"/etc/basalith", "/var/log/basalith", "/var/lib/basalith-pooler-log", "/usr/local/bin/basalith"} {
		assert.False(t, m.exists(gone), gone)
	}

	// The configuration is kept next to the data (0600), for the reinstallation.
	b, err := os.ReadFile(m.path(install.ConfKeptPath))
	require.NoError(t, err)
	assert.Contains(t, string(b), "BASALITH_POSTGRES_PASSWORD=secret")
	st, err := os.Stat(m.path(install.ConfKeptPath))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), st.Mode().Perm())

	// The accounts that own the kept data stay, locked.
	assert.Equal(t, map[string]bool{"basalith": true, "basalith-postgres": true}, m.users)
	assert.GreaterOrEqual(t, m.has("usermod -L -s /usr/sbin/nologin basalith-postgres"), 0)
	assert.Contains(t, out, "basalith-postgres (uid 999, gid 999)")
	// Clean stop of Postgres before its removal.
	stop, rm := m.has("docker stop -t 60 basalith-postgres"), m.has("docker rm -f basalith-postgres")
	assert.GreaterOrEqual(t, stop, 0)
	assert.Less(t, stop, rm)

	assert.Contains(t, out, "/var/lib/basalith/postgres/18")
	assert.Contains(t, out, "/var/lib/basalith/backups")
	assert.Contains(t, out, "2.0 Kio")
	assert.Contains(t, out, "sudo basalith install")
	assert.Contains(t, out, "Docker stays installed")
	assert.Contains(t, out, "remove it with your package manager")
}

func TestUninstall_BackupDirInsideDataRoot(t *testing.T) {
	for _, keep := range []bool{true, false} {
		m := full(t)
		m.put("/etc/basalith/basalith.conf", "BASALITH_BACKUP_DIR=/var/lib/basalith/dumps\n")
		m.put("/var/lib/basalith/dumps/db/a.dump", "dump")
		out, err := run(m, "", false, uninstall.Options{KeepData: keep, DeleteData: !keep, Yes: true})
		require.NoError(t, err, out)
		assert.Equal(t, keep, m.exists("/var/lib/basalith/dumps/db/a.dump"), "keep=%v", keep)
		assert.Equal(t, keep, m.exists("/var/lib/basalith/postgres/18/docker/PG_VERSION"))
		if keep {
			assert.Contains(t, out, "/var/lib/basalith/dumps")
			// The default folder is no longer kept: it is no longer the backups one.
			assert.False(t, m.exists("/var/lib/basalith/backups"))
		}
	}
}

func TestUninstall_BackupDirOutsideDataRoot(t *testing.T) {
	for _, keep := range []bool{true, false} {
		m := full(t)
		m.put("/etc/basalith/basalith.conf", "BASALITH_BACKUP_DIR=/srv/dumps\n")
		m.put("/srv/dumps/db/a.dump", "dump")
		out, err := run(m, "", false, uninstall.Options{KeepData: keep, DeleteData: !keep, Yes: true})
		require.NoError(t, err, out)
		assert.True(t, m.exists("/srv/dumps/db/a.dump"), "never touched (keep=%v)", keep)
		assert.Contains(t, out, "/srv/dumps")
		assert.Contains(t, out, "outside /var/lib/basalith")
	}
}

func TestUninstall_DeleteData(t *testing.T) {
	m := full(t)
	out, err := run(m, "", false, uninstall.Options{DeleteData: true, Yes: true})
	require.NoError(t, err, out)
	assert.False(t, m.exists("/var/lib/basalith"))
	assert.False(t, m.exists("/usr/local/bin/basalith"))
	assert.Empty(t, m.users)
	assert.Equal(t, -1, m.has("usermod"))
	assert.Equal(t, -1, m.has("docker stop"))
	assert.NotContains(t, out, "kept")
	assert.Contains(t, out, "Docker stays installed")
}

func TestUninstall_PartialInstall(t *testing.T) {
	// Installation stopped after step 4: no PgBouncer, no firewall, no
	// fail2ban, no update, no units.
	m := &machine{t: t, root: t.TempDir(), containers: map[string]bool{},
		users: map[string]bool{"basalith": true}}
	m.put("/etc/basalith/basalith.conf", "x")
	m.put("/var/lib/basalith/postgres/18/docker/PG_VERSION", "18")

	out, err := run(m, "", false, uninstall.Options{DeleteData: true, Yes: true})
	require.NoError(t, err, out)
	assert.GreaterOrEqual(t, strings.Count(out, "absent, nothing to remove"), 9, out)
	assert.False(t, m.exists("/etc/basalith"))
	assert.False(t, m.exists("/var/lib/basalith"))
	assert.GreaterOrEqual(t, m.has("userdel basalith"), 0)
	assert.NotContains(t, strings.Join(m.lines, "\n"), "docker rm")
	assert.NotContains(t, strings.Join(m.lines, "\n"), "docker rmi")
}

func TestUninstall_NeedsChoiceWithoutTTY(t *testing.T) {
	m := full(t)
	out, err := run(m, "", false, uninstall.Options{Yes: true})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--keep-data")
	assert.Contains(t, err.Error(), "--delete-data")
	assert.Empty(t, m.lines)
	assert.True(t, m.exists("/usr/local/bin/basalith"))
	assert.Empty(t, out)

	// Both flags together: refused too.
	_, err = run(m, "", false, uninstall.Options{KeepData: true, DeleteData: true, Yes: true})
	require.Error(t, err)
	assert.Empty(t, m.lines)

	// A flag but neither a terminal nor --yes: no confirmation possible.
	_, err = run(m, "", false, uninstall.Options{DeleteData: true})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--yes")
	assert.Empty(t, m.lines)
}

func TestUninstall_WrongDomainAborts(t *testing.T) {
	m := full(t)
	out, err := run(m, "other.exemple.com\n", true, uninstall.Options{DeleteData: true})
	require.Error(t, err)
	assert.Contains(t, out, domain)
	assert.Empty(t, m.lines)
	assert.True(t, m.exists("/usr/local/bin/basalith"))
	assert.True(t, m.exists("/var/lib/basalith/postgres/18/docker/PG_VERSION"))
	assert.NotContains(t, out, "removed")
}

func TestUninstall_RightDomainProceeds(t *testing.T) {
	m := full(t)
	out, err := run(m, domain+"\n", true, uninstall.Options{KeepData: true})
	require.NoError(t, err, out)
	assert.False(t, m.exists("/usr/local/bin/basalith"))
	assert.True(t, m.exists("/var/lib/basalith/backups/basalith/2026.dump"))
}

func TestUninstall_AsksChoiceWhenInteractive(t *testing.T) {
	m := full(t)
	out, err := run(m, "keep\n"+domain+"\n", true, uninstall.Options{})
	require.NoError(t, err, out)
	assert.True(t, m.exists("/var/lib/basalith/backups/basalith/2026.dump"))
}

func TestUninstall_Order(t *testing.T) {
	m := full(t)
	out, err := run(m, "", false, uninstall.Options{DeleteData: true, Yes: true})
	require.NoError(t, err, out)

	idx := func(prefix string) int {
		i := m.has(prefix)
		require.GreaterOrEqual(t, i, 0, prefix)
		return i
	}
	// Units, then containers (PgBouncer before Postgres), then images, then
	// firewall, then fail2ban, then accounts. The binary goes last: the
	// machine checks it at each command, and it has no line of its own.
	order := []int{
		idx("systemctl disable --now basalith-console.service"),
		idx("docker rm -f basalith-pgbouncer"),
		idx("docker rm -f basalith-postgres"),
		idx("docker rmi basalith/pgbouncer:1.0.0"),
		idx("docker rmi " + pgsetup.ImageDigest),
		idx("nft delete table inet basalith"),
		idx("fail2ban-client reload"),
		idx("userdel basalith-logs"),
	}
	assert.IsIncreasing(t, order)
	assert.NotContains(t, strings.Join(m.lines, "\n"), "<none>")

	lines := strings.Split(strings.TrimSpace(out), "\n")
	var binLine int
	for i, l := range lines {
		if strings.Contains(l, "/usr/local/bin/basalith") {
			binLine = i
		}
	}
	userLine := -1
	for i, l := range lines {
		if strings.Contains(l, "System accounts") {
			userLine = i
		}
	}
	assert.Greater(t, binLine, userLine)
	assert.False(t, m.exists("/usr/local/bin/basalith"))
}

func TestUninstall_ErrorsDoNotStopTheRest(t *testing.T) {
	m := full(t)
	m.lenient = true
	failing := &failOn{machine: m, prefix: "docker rm -f basalith-pgbouncer"}
	var out bytes.Buffer
	err := uninstall.Run(context.Background(), uninstall.Deps{
		Runner: failing, Files: system.Files{Root: m.root}, Out: &out, In: strings.NewReader(""),
	}, uninstall.Options{DeleteData: true, Yes: true})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "basalith-pgbouncer")
	assert.False(t, m.exists("/var/lib/basalith"), "the rest is done despite the error")
	assert.False(t, m.exists("/usr/local/bin/basalith"))
	assert.Empty(t, m.users)
}

type failOn struct {
	*machine
	prefix string
}

func (f *failOn) Run(ctx context.Context, c system.Cmd) (system.Result, error) {
	line := c.Name + " " + strings.Join(c.Args, " ")
	if strings.HasPrefix(line, f.prefix) {
		return system.Result{}, &system.ExitError{Code: 1, Stderr: "Cannot connect to the Docker daemon"}
	}
	return f.machine.Run(ctx, c)
}

func TestUninstall_FirewallSummary(t *testing.T) {
	// UFW: the removed rules are named, with what is needed to reopen port 80.
	m := full(t)
	m.ufw = true
	out, err := run(m, "", false, uninstall.Options{DeleteData: true, Yes: true})
	require.NoError(t, err, out)
	assert.Contains(t, out, "Basalith UFW rules removed: 6432/tcp.")
	assert.Contains(t, out, "Your own UFW rules were not touched.")
	assert.Contains(t, m.lines, "ufw --force delete 6")
	assert.Contains(t, m.lines, "ufw --force delete 3")
	for _, l := range m.lines {
		assert.NotRegexp(t, `^ufw (--force )?delete [1245]$`, l, "user rule")
	}

	// nftables: the server is no longer filtered, and we suggest ufw.
	m = full(t)
	out, err = run(m, "", false, uninstall.Options{DeleteData: true, Yes: true})
	require.NoError(t, err, out)
	assert.Contains(t, out, "no longer filters incoming traffic")
	assert.Contains(t, out, "ufw")
}

func TestUninstall_RefusesWhenUpgradeLockHeld(t *testing.T) {
	m := full(t)
	var out bytes.Buffer
	err := uninstall.Run(context.Background(), uninstall.Deps{
		Runner: m, Files: system.Files{Root: m.root}, Out: &out, In: strings.NewReader(""),
		Lock: func() (func(), error) { return nil, upgrade.ErrBusy },
	}, uninstall.Options{DeleteData: true, Yes: true})
	require.ErrorIs(t, err, upgrade.ErrBusy)
	assert.Empty(t, m.lines)
	assert.True(t, m.exists("/usr/local/bin/basalith"))

	// Lock taken: released at the end.
	released := false
	m2 := full(t)
	err = uninstall.Run(context.Background(), uninstall.Deps{
		Runner: m2, Files: system.Files{Root: m2.root}, Out: &out, In: strings.NewReader(""),
		Lock: func() (func(), error) { return func() { released = true }, nil },
	}, uninstall.Options{DeleteData: true, Yes: true})
	require.NoError(t, err)
	assert.True(t, released)
}

func TestUninstall_LockErrors(t *testing.T) {
	// Folder absent: we uninstall anyway.
	m := full(t)
	var out bytes.Buffer
	err := uninstall.Run(context.Background(), uninstall.Deps{
		Runner: m, Files: system.Files{Root: m.root}, Out: &out, In: strings.NewReader(""),
		Lock: func() (func(), error) { return nil, fmt.Errorf("lock: %w", fs.ErrNotExist) },
	}, uninstall.Options{DeleteData: true, Yes: true})
	require.NoError(t, err)

	// Any other lock error refuses, nothing is removed.
	m = full(t)
	err = uninstall.Run(context.Background(), uninstall.Deps{
		Runner: m, Files: system.Files{Root: m.root}, Out: &out, In: strings.NewReader(""),
		Lock: func() (func(), error) { return nil, errors.New("lock refused: not root") },
	}, uninstall.Options{DeleteData: true, Yes: true})
	require.Error(t, err)
	assert.Empty(t, m.lines)
	assert.True(t, m.exists("/usr/local/bin/basalith"))
}

func TestUninstall_LockFileKeptWhileHeld(t *testing.T) {
	for _, keep := range []bool{true, false} {
		m := full(t)
		var out bytes.Buffer
		heldOK := false
		err := uninstall.Run(context.Background(), uninstall.Deps{
			Runner: m, Files: system.Files{Root: m.root}, Out: &out, In: strings.NewReader(""),
			Lock: func() (func(), error) {
				return func() { heldOK = m.exists(upgrade.LockPath) }, nil
			},
		}, uninstall.Options{KeepData: keep, DeleteData: !keep, Yes: true})
		require.NoError(t, err)
		assert.True(t, heldOK, "the lock file still exists when the lock is released (keep=%v)", keep)
		assert.False(t, m.exists(upgrade.LockPath), "then it is deleted (keep=%v)", keep)
	}
}

func TestUninstall_BackupDirIsDataRootOrAncestor(t *testing.T) {
	for _, dir := range []string{"/var/lib/basalith", "/var/lib"} {
		m := full(t)
		m.put("/etc/basalith/basalith.conf", "BASALITH_BACKUP_DIR="+dir+"\n")
		m.put("/var/lib/basalith/dumps/a.dump", "dump")
		out, err := run(m, "", false, uninstall.Options{KeepData: true, Yes: true})
		require.NoError(t, err, out)
		// Everything under the backups folder is kept.
		assert.True(t, m.exists("/var/lib/basalith/dumps/a.dump"), dir)
		assert.True(t, m.exists("/var/lib/basalith/postgres/18/docker/PG_VERSION"), dir)
		assert.True(t, m.exists("/var/lib/basalith/logs/pgbouncer.log"), dir)
		assert.NotContains(t, out, "outside /var/lib/basalith", dir)
		assert.Contains(t, out, "/var/lib/basalith (", dir)
		assert.False(t, m.exists(upgrade.LockPath))
	}
}

func TestUninstall_KeepConfOnlyWithPostgresData(t *testing.T) {
	// Without Postgres data: no copy of the configuration.
	m := full(t)
	require.NoError(t, os.RemoveAll(m.path("/var/lib/basalith/postgres")))
	out, err := run(m, "", false, uninstall.Options{KeepData: true, Yes: true})
	require.NoError(t, err, out)
	assert.False(t, m.exists(install.ConfKeptPath))
	assert.Contains(t, out, "configuration not kept")

	// /var/lib/basalith absent: we say so, without failing.
	m = full(t)
	require.NoError(t, os.RemoveAll(m.path("/var/lib/basalith")))
	out, err = run(m, "", false, uninstall.Options{KeepData: true, Yes: true})
	require.NoError(t, err, out)
	assert.Contains(t, out, "configuration not kept")
	assert.False(t, m.exists("/etc/basalith"))
}

func TestUninstall_ConfirmDomainFromConf(t *testing.T) {
	m := full(t)
	// basalith.conf is authoritative; the state no longer has kept choices.
	m.put("/etc/basalith/basalith.conf", "BASALITH_PUBLIC_HOST=\"base.exemple.com\"\nBASALITH_POSTGRES_PASSWORD=secret\n")
	m.put("/var/lib/basalith/install-state.json", `{"version":1,"done":{}}`)
	out, err := run(m, domain+"\n", true, uninstall.Options{KeepData: true})
	require.Error(t, err)
	assert.Contains(t, out, "type base.exemple.com")
	assert.Empty(t, m.lines)

	m = full(t)
	m.put("/etc/basalith/basalith.conf", "BASALITH_PUBLIC_HOST=\"base.exemple.com\"\nBASALITH_POSTGRES_PASSWORD=secret\n")
	m.put("/var/lib/basalith/install-state.json", `{"version":1,"done":{}}`)
	out, err = run(m, "base.exemple.com\n", true, uninstall.Options{KeepData: true})
	require.NoError(t, err, out)
	assert.False(t, m.exists("/usr/local/bin/basalith"))
}

func TestUninstall_UFWWithoutSSHPortsDeletesNothing(t *testing.T) {
	for name, find := range map[string]func(context.Context) ([]int, error){
		"error": func(context.Context) ([]int, error) { return nil, errors.New("ss absent") },
		"empty": func(context.Context) ([]int, error) { return nil, nil },
	} {
		t.Run(name, func(t *testing.T) {
			m := full(t)
			m.ufw = true
			var out bytes.Buffer
			_ = uninstall.Run(context.Background(), uninstall.Deps{
				Runner: m, Files: system.Files{Root: m.root}, Out: &out, In: strings.NewReader(""),
				SSHPorts: find,
			}, uninstall.Options{DeleteData: true, Yes: true})
			for _, l := range m.lines {
				assert.False(t, strings.HasPrefix(l, "ufw --force delete"), l)
			}
			assert.Contains(t, out.String(), "no UFW rule was removed")
			assert.Contains(t, out.String(), "# basalith")
			assert.Contains(t, out.String(), "sudo ufw status numbered")
		})
	}
}

func TestUninstall_UFWWithoutConfStillFindsSSHPorts(t *testing.T) {
	// /etc/basalith has already disappeared: the Basalith UFW rules are still
	// removed, and the SSH ports still searched.
	m := full(t)
	m.ufw = true
	require.NoError(t, os.RemoveAll(m.path("/etc/basalith")))
	asked := false
	var out bytes.Buffer
	_ = uninstall.Run(context.Background(), uninstall.Deps{
		Runner: m, Files: system.Files{Root: m.root}, Out: &out, In: strings.NewReader(""),
		SSHPorts: func(context.Context) ([]int, error) { asked = true; return []int{22}, nil },
	}, uninstall.Options{DeleteData: true, Yes: true})
	assert.True(t, asked)
	assert.Contains(t, m.lines, "ufw --force delete 6")
	assert.Contains(t, out.String(), "Basalith UFW rules removed: 6432/tcp.")
}

func TestUninstall_UFWGuessedSSHPortsDeletesNothing(t *testing.T) {
	// The real finder (hostcheck) finds nothing and guesses 22: it is a
	// guess, no UFW rule is removed.
	m := full(t)
	m.ufw = true
	m.noSSHD = true
	out, _ := run(m, "", false, uninstall.Options{DeleteData: true, Yes: true})
	for _, l := range m.lines {
		assert.False(t, strings.HasPrefix(l, "ufw --force delete"), l)
	}
	assert.Contains(t, m.lines, "sshd -T")
	assert.Contains(t, out, "no UFW rule was removed")
}

// TestUninstall_KeepsProvidedCert: the provided certificate (certificate module
// disabled) is never touched, and the final message says so.
func TestUninstall_KeepsProvidedCert(t *testing.T) {
	const cert = "/etc/letsencrypt/live/" + domain + "/fullchain.pem"
	const key = "/etc/letsencrypt/live/" + domain + "/privkey.pem"
	for _, moduleKey := range []string{"BASALITH_MODULE_CERTIFICATE"} {
		for _, keep := range []bool{true, false} {
			m := full(t)
			m.put("/etc/basalith/basalith.conf", moduleKey+"=off\nBASALITH_TLS_CERT_FILE="+cert+"\nBASALITH_TLS_KEY_FILE="+key+"\n")
			m.put(cert, "certificate")
			m.put(key, "key")
			out, err := run(m, "", false, uninstall.Options{KeepData: keep, DeleteData: !keep, Yes: true})
			require.NoError(t, err, out)
			assert.True(t, m.exists(cert), moduleKey)
			assert.True(t, m.exists(key), moduleKey)
			assert.Contains(t, out, "Your certificate ("+cert+") was not touched.", moduleKey)
			assert.False(t, m.exists("/etc/basalith/basalith.conf"))
		}
	}
}

// TestUninstall_KeepsProvidedCertInsideBasalithDirs: even stored under a
// folder that the uninstall removes, the provided certificate stays.
func TestUninstall_KeepsProvidedCertInsideBasalithDirs(t *testing.T) {
	const cert = "/etc/basalith/custom/fullchain.pem"
	const key = "/var/lib/basalith/custom/privkey.pem"
	for _, keep := range []bool{true, false} {
		m := full(t)
		m.put("/etc/basalith/basalith.conf", "BASALITH_MODULE_CERTIFICATE=off\nBASALITH_TLS_CERT_FILE="+cert+"\nBASALITH_TLS_KEY_FILE="+key+"\n")
		m.put(cert, "certificate")
		m.put(key, "key")
		out, err := run(m, "", false, uninstall.Options{KeepData: keep, DeleteData: !keep, Yes: true})
		require.NoError(t, err, out)
		assert.Equal(t, "certificate", readFile(t, m, cert))
		assert.Equal(t, "key", readFile(t, m, key))
		assert.False(t, m.exists("/etc/basalith/basalith.conf"))
		assert.False(t, m.exists("/var/lib/basalith/install-state.json"))
		assert.Contains(t, out, "Your certificate ("+cert+") was not touched.")
		assert.NotContains(t, out, "custom/privkey.pem (", "the key is not listed among the kept data")
	}
}

func readFile(t *testing.T, m *machine, p string) string {
	t.Helper()
	b, err := os.ReadFile(m.path(p))
	require.NoError(t, err)
	return string(b)
}

// TestUninstall_UFWUserRulesKept: only the UFW rules commented
// "basalith" go; those of the user stay.
func TestUninstall_UFWUserRulesKept(t *testing.T) {
	m := full(t)
	m.ufw = true
	out, err := run(m, "", false, uninstall.Options{DeleteData: true, Yes: true})
	require.NoError(t, err, out)
	var deleted []string
	for _, l := range m.lines {
		if strings.HasPrefix(l, "ufw --force delete") {
			deleted = append(deleted, l)
		}
	}
	assert.ElementsMatch(t, []string{"ufw --force delete 6", "ufw --force delete 3"}, deleted)
	assert.Contains(t, out, "Your own UFW rules were not touched.")
}

// TestUninstall_RemovesCollectorAndAlertUnits: the collector, the alert
// units and those of the inventory go with the others.
func TestUninstall_RemovesCollectorAndAlertUnits(t *testing.T) {
	m := full(t)
	m.put("/etc/basalith/alerts.conf", "BASALITH_TELEGRAM_TOKEN=x\n")
	m.put("/etc/basalith/modules.json", "{}")
	m.put("/var/lib/basalith/alerts-state.json", "{}")
	out, err := run(m, "", false, uninstall.Options{KeepData: true, Yes: true})
	require.NoError(t, err, out)
	for _, u := range []string{units.CollectorService, units.AlertsService, units.AlertsTimer, units.InventoryService, units.InventoryTimer} {
		assert.False(t, m.exists(units.UnitDir+"/"+u), u)
		assert.GreaterOrEqual(t, m.has("systemctl disable --now "+u), 0, u)
	}
	for _, p := range []string{"/etc/basalith/alerts.conf", "/etc/basalith/modules.json", "/var/lib/basalith/alerts-state.json"} {
		assert.False(t, m.exists(p), p)
	}
}

// TestUninstall_RemovesFirewallUnits: the SSH watch and the nftables unit
// go with the boot unit.
func TestUninstall_RemovesFirewallUnits(t *testing.T) {
	m := full(t)
	names := []string{"basalith-firewall.service", "basalith-firewall-nftables.service",
		"basalith-firewall-ssh.path", "basalith-firewall-ssh.service"}
	for _, u := range names {
		m.put(units.UnitDir+"/"+u, "[Unit]")
	}
	out, err := run(m, "", false, uninstall.Options{KeepData: true, Yes: true})
	require.NoError(t, err, out)
	for _, u := range names {
		assert.False(t, m.exists(units.UnitDir+"/"+u), u)
		assert.GreaterOrEqual(t, m.has("systemctl disable --now "+u), 0, u)
	}
}

// TestUninstall_ForeignContainersUntouched: a container that is not
// "basalith-*" is neither stopped nor deleted.
func TestUninstall_ForeignContainersUntouched(t *testing.T) {
	for _, keep := range []bool{true, false} {
		m := full(t)
		m.containers["other-app"] = true
		out, err := run(m, "", false, uninstall.Options{KeepData: keep, DeleteData: !keep, Yes: true})
		require.NoError(t, err, out)
		assert.True(t, m.containers["other-app"])
		for _, l := range m.lines {
			if strings.HasPrefix(l, "docker ") {
				assert.NotContains(t, l, "other-app")
			}
		}
	}
}

// link creates the symbolic link p (under root) to target (under root).
func (m *machine) link(p, target string) {
	m.t.Helper()
	require.NoError(m.t, os.MkdirAll(filepath.Dir(m.path(p)), 0o755))
	require.NoError(m.t, os.Symlink(m.path(target), m.path(p)))
}

func providedConf(cert, key string) string {
	return "BASALITH_MODULE_CERTIFICATE=off\nBASALITH_TLS_CERT_FILE=" + cert + "\nBASALITH_TLS_KEY_FILE=" + key + "\n"
}

// TestUninstall_CertDirLinkNotFollowed: /etc/basalith/certs is a link to
// the user's Let's Encrypt folder; nothing is deleted there.
func TestUninstall_CertDirLinkNotFollowed(t *testing.T) {
	const live = "/etc/letsencrypt/live/" + domain
	for _, base := range []string{"/etc/basalith/certs", "/var/lib/basalith/certs"} {
		for _, keep := range []bool{true, false} {
			m := full(t)
			for _, f := range []string{"fullchain.pem", "privkey.pem", "chain.pem", "cert.pem", "README"} {
				m.put(live+"/"+f, f)
			}
			m.link(base, live)
			m.put("/etc/basalith/basalith.conf", providedConf(base+"/fullchain.pem", base+"/privkey.pem"))
			out, err := run(m, "", false, uninstall.Options{KeepData: keep, DeleteData: !keep, Yes: true})
			require.NoError(t, err, out)
			for _, f := range []string{"fullchain.pem", "privkey.pem", "chain.pem", "cert.pem", "README"} {
				assert.Equal(t, f, readFile(t, m, live+"/"+f), base+" "+f)
			}
			assert.False(t, m.exists("/etc/basalith/basalith.conf"))
			assert.False(t, m.exists("/var/lib/basalith/install-state.json"))
		}
	}
}

// TestUninstall_LinkOutsideRemovedAsLink: a link under a Basalith folder
// to a user folder goes as a link, without its target.
func TestUninstall_LinkOutsideRemovedAsLink(t *testing.T) {
	const cert = "/etc/basalith/custom/fullchain.pem"
	for _, keep := range []bool{true, false} {
		m := full(t)
		m.put("/home/me/notes/a.txt", "a")
		m.put("/home/me/journals/b.txt", "b")
		m.link("/etc/basalith/custom/notes", "/home/me/notes")
		m.link("/var/lib/basalith/logs/journals", "/home/me/journals")
		m.put(cert, "certificate")
		m.put("/etc/basalith/basalith.conf", providedConf(cert, "/var/lib/basalith/custom/privkey.pem"))
		m.put("/var/lib/basalith/custom/privkey.pem", "key")
		out, err := run(m, "", false, uninstall.Options{KeepData: keep, DeleteData: !keep, Yes: true})
		require.NoError(t, err, out)
		assert.Equal(t, "a", readFile(t, m, "/home/me/notes/a.txt"))
		assert.Equal(t, "b", readFile(t, m, "/home/me/journals/b.txt"))
		assert.False(t, m.exists("/etc/basalith/custom/notes"), "the link goes")
		assert.False(t, m.exists("/var/lib/basalith/logs/journals"), "the link goes")
		assert.Equal(t, "certificate", readFile(t, m, cert))
		assert.Equal(t, "key", readFile(t, m, "/var/lib/basalith/custom/privkey.pem"))
	}
}

// TestUninstall_ProtectedPathIsLink: the given path is itself a link;
// the link stays, and its target too, even stored under a Basalith folder.
func TestUninstall_ProtectedPathIsLink(t *testing.T) {
	for _, keep := range []bool{true, false} {
		m := full(t)
		m.put("/etc/letsencrypt/live/"+domain+"/fullchain.pem", "certificate")
		m.put("/var/lib/basalith/real/privkey.pem", "key")
		m.put("/var/lib/basalith/real/other", "x")
		m.link("/etc/basalith/fullchain.pem", "/etc/letsencrypt/live/"+domain+"/fullchain.pem")
		m.link("/etc/basalith/privkey.pem", "/var/lib/basalith/real/privkey.pem")
		m.put("/etc/basalith/basalith.conf", providedConf("/etc/basalith/fullchain.pem", "/etc/basalith/privkey.pem"))
		out, err := run(m, "", false, uninstall.Options{KeepData: keep, DeleteData: !keep, Yes: true})
		require.NoError(t, err, out)
		assert.Equal(t, "certificate", readFile(t, m, "/etc/basalith/fullchain.pem"), "link kept")
		assert.Equal(t, "key", readFile(t, m, "/etc/basalith/privkey.pem"), "link kept, target under /var/lib/basalith kept")
		assert.False(t, m.exists("/var/lib/basalith/real/other"))
		assert.False(t, m.exists("/etc/basalith/basalith.conf"))
	}
}

// TestUninstall_CertCoveringBasalithDirKeepsIt: a certificate path
// equal to a Basalith folder, or a parent of one of them, keeps that folder
// whole, and the uninstall says so.
func TestUninstall_CertCoveringBasalithDirKeepsIt(t *testing.T) {
	m := full(t)
	m.put("/etc/basalith/basalith.conf", providedConf("/etc", "/var/log/basalith"))
	out, err := run(m, "", false, uninstall.Options{DeleteData: true, Yes: true})
	require.NoError(t, err, out)
	assert.True(t, m.exists("/etc/basalith/basalith.conf"))
	assert.True(t, m.exists("/var/log/basalith/install.log"))
	assert.Contains(t, out, "/etc/basalith: kept")
	assert.Contains(t, out, "/var/log/basalith: kept")
	assert.False(t, m.exists("/var/lib/basalith/install-state.json"))
}

// TestUninstall_CertMessageOnlyWhenModuleOff: the earlier certificate, left
// in basalith.conf while the module is active, is not announced.
func TestUninstall_CertMessageOnlyWhenModuleOff(t *testing.T) {
	m := full(t)
	m.put("/etc/basalith/basalith.conf", "BASALITH_MODULE_CERTIFICATE=on\nBASALITH_TLS_CERT_FILE=/etc/letsencrypt/live/x/fullchain.pem\n")
	out, err := run(m, "", false, uninstall.Options{DeleteData: true, Yes: true})
	require.NoError(t, err, out)
	assert.NotContains(t, out, "Your certificate (")
}

// moveBehindLink moves the folder p to target and puts a link in its place.
func (m *machine) moveBehindLink(p, target string) {
	m.t.Helper()
	require.NoError(m.t, os.MkdirAll(filepath.Dir(m.path(target)), 0o755))
	require.NoError(m.t, os.Rename(m.path(p), m.path(target)))
	m.link(p, target)
}

// TestUninstall_RootIsLinkCertByRealPath: /var/lib/basalith or /etc/basalith
// is a link, and the certificate is given by its real path, under the target.
// The target contains a user file: it is not walked,
// nothing is deleted there (not even the files next to the certificate), and the
// end says what remains.
func TestUninstall_RootIsLinkCertByRealPath(t *testing.T) {
	for _, tc := range []struct{ root, target string }{
		{"/var/lib/basalith", "/srv/basalith"},
		{"/etc/basalith", "/srv/conf-basalith"},
	} {
		for _, keep := range []bool{true, false} {
			m := full(t)
			cert, key := tc.target+"/certs/fullchain.pem", tc.target+"/certs/privkey.pem"
			m.put("/etc/basalith/basalith.conf", providedConf(cert, key))
			m.put(tc.root+"/certs/fullchain.pem", "certificate")
			m.put(tc.root+"/certs/privkey.pem", "key")
			m.put(tc.root+"/certs/other", "x")
			m.moveBehindLink(tc.root, tc.target)

			out, err := run(m, "", false, uninstall.Options{KeepData: keep, DeleteData: !keep, Yes: true})
			require.NoError(t, err, out)
			name := fmt.Sprintf("%s keep=%v", tc.root, keep)
			assert.Equal(t, "certificate", readFile(t, m, cert), name)
			assert.Equal(t, "key", readFile(t, m, key), name)
			assert.True(t, m.exists(tc.target+"/certs/other"), name+": neighbor of the certificate kept")
			assert.Contains(t, out, "Your certificate ("+cert+") was not touched.", name)
			if tc.root == "/etc/basalith" {
				assert.True(t, m.exists("/srv/conf-basalith/basalith.conf"), name+": not walked")
				assert.False(t, m.exists("/var/lib/basalith/install-state.json"), name)
				assert.False(t, m.exists(tc.root), name+": the link goes")
				assert.Contains(t, out, tc.root+" is a link to "+tc.target+", which contains your certificate or key: nothing was deleted there.", name)
				continue
			}
			assert.True(t, m.exists("/srv/basalith/install-state.json"), name+": not walked")
			assert.True(t, m.exists("/srv/basalith/postgres/18/docker/PG_VERSION"), name)
			assert.False(t, m.exists("/etc/basalith/basalith.conf"), name)
			if keep {
				assert.True(t, m.exists(tc.root), name+": the data goes through the link")
				assert.Contains(t, out, tc.root+" is a link to "+tc.target+", which contains your certificate or key: kept, with your data.", name)
			} else {
				assert.False(t, m.exists(tc.root), name+": the link goes")
				assert.Contains(t, out, "Postgres 18 (/var/lib/basalith/postgres/18) stays under /srv/basalith/postgres/18 (link not followed)", name)
			}
		}
	}
}

var topDirs = []string{"/etc/basalith", "/var/log/basalith", "/var/lib/basalith", "/var/lib/basalith-pooler-log"}

// TestUninstall_TopDirLinkToSharedDir: a Basalith folder that is a link to a
// shared folder (/srv): only the link goes, nothing is deleted in /srv,
// and the end says so.
func TestUninstall_TopDirLinkToSharedDir(t *testing.T) {
	for _, dir := range topDirs {
		for _, keep := range []bool{true, false} {
			m := full(t)
			m.put("/etc/basalith/basalith.conf", providedConf("/srv/certs/fullchain.pem", "/srv/certs/privkey.pem"))
			m.put(dir+"/certs/fullchain.pem", "certificate")
			m.put(dir+"/certs/privkey.pem", "key")
			m.moveBehindLink(dir, "/srv")
			m.put("/srv/www/index.html", "site")
			var before []string
			require.NoError(t, filepath.Walk(m.path("/srv"), func(p string, _ os.FileInfo, err error) error {
				before = append(before, p)
				return err
			}))

			out, err := run(m, "", false, uninstall.Options{KeepData: keep, DeleteData: !keep, Yes: true})
			require.NoError(t, err, out)
			name := fmt.Sprintf("%s keep=%v", dir, keep)
			assert.Equal(t, "site", readFile(t, m, "/srv/www/index.html"), name)
			assert.Equal(t, "certificate", readFile(t, m, "/srv/certs/fullchain.pem"), name)
			for _, p := range before {
				if dir == "/etc/basalith" && strings.HasSuffix(p, "/firewall.nft") {
					continue // file named by Basalith, removed by the firewall
				}
				_, serr := os.Lstat(p)
				assert.NoError(t, serr, name+": "+p)
			}
			if dir == "/var/lib/basalith" && keep {
				// The kept data is under the link: it stays, with it.
				assert.True(t, m.exists(dir), name+": the link stays")
				assert.Contains(t, out, dir+" is a link to /srv: kept, with your data. Nothing else was deleted there.", name)
				assert.Contains(t, out, "/var/lib/basalith/postgres/18 (", name)
				assert.NotContains(t, out, "Delete what belongs to Basalith yourself.", name)
				continue
			}
			assert.False(t, m.exists(dir), name+": the link goes")
			assert.Contains(t, out, dir+" is a link to /srv: nothing was deleted there. Delete what belongs to Basalith yourself.", name)
		}
	}
}

// TestUninstall_TopDirLinkToDataRoot: /etc/basalith, /var/log/basalith or
// /var/lib/basalith-pooler-log is a link to /var/lib/basalith, with the
// certificate under /var/lib/basalith/certs. This link is never walked:
// with --keep-data, Postgres and basalith.conf.kept stay.
func TestUninstall_TopDirLinkToDataRoot(t *testing.T) {
	for _, dir := range []string{"/etc/basalith", "/var/log/basalith", "/var/lib/basalith-pooler-log"} {
		for _, keep := range []bool{true, false} {
			m := full(t)
			conf := providedConf("/var/lib/basalith/certs/fullchain.pem", "/var/lib/basalith/certs/privkey.pem") +
				"BASALITH_POSTGRES_PASSWORD=secret\n"
			require.NoError(t, os.RemoveAll(m.path(dir)))
			m.link(dir, "/var/lib/basalith")
			m.put("/etc/basalith/basalith.conf", conf) // through the link if there is one
			m.put("/var/lib/basalith/certs/fullchain.pem", "certificate")
			m.put("/var/lib/basalith/certs/privkey.pem", "key")
			out, err := run(m, "", false, uninstall.Options{KeepData: keep, DeleteData: !keep, Yes: true})
			require.NoError(t, err, out)
			name := fmt.Sprintf("%s keep=%v", dir, keep)
			assert.Equal(t, "certificate", readFile(t, m, "/var/lib/basalith/certs/fullchain.pem"), name)
			assert.Equal(t, "key", readFile(t, m, "/var/lib/basalith/certs/privkey.pem"), name)
			assert.Equal(t, keep, m.exists("/var/lib/basalith/postgres/18/docker/PG_VERSION"), name)
			assert.Equal(t, keep, m.exists(install.ConfKeptPath), name)
			if keep {
				assert.Contains(t, readFile(t, m, install.ConfKeptPath), "BASALITH_POSTGRES_PASSWORD=secret", name)
			}
			assert.False(t, m.exists("/var/lib/basalith/install-state.json"), name)
			assert.False(t, m.exists(dir), name+": the link goes")
			assert.Contains(t, out, dir+" is a link to /var/lib/basalith, another Basalith folder: only the link was removed.", name)
		}
	}
}

// TestUninstall_KeepDataDataRootLinkedDedicated: --keep-data with
// /var/lib/basalith → /srv/basalith (reserved target): the target is
// walked, the link stays with the data, which is listed.
func TestUninstall_KeepDataDataRootLinkedDedicated(t *testing.T) {
	m := full(t)
	m.moveBehindLink("/var/lib/basalith", "/srv/basalith")
	out, err := run(m, "", false, uninstall.Options{KeepData: true, Yes: true})
	require.NoError(t, err, out)
	assert.True(t, m.exists("/var/lib/basalith"), "the link stays")
	assert.True(t, m.exists("/srv/basalith/postgres/18/docker/PG_VERSION"))
	assert.True(t, m.exists("/srv/basalith/backups/basalith/2026.dump"))
	assert.True(t, m.exists("/srv/basalith/basalith.conf.kept"))
	for _, gone := range []string{"/srv/basalith/install-state.json", "/srv/basalith/logs",
		"/srv/basalith/postgres/logs", "/srv/basalith/upgrade.lock", "/srv/basalith/upgrade-state.json"} {
		assert.False(t, m.exists(gone), gone)
	}
	assert.Contains(t, out, "/var/lib/basalith/postgres/18 (")
	assert.Contains(t, out, "/var/lib/basalith/backups (")
	assert.NotContains(t, out, "Delete what belongs to Basalith yourself.")
}

// TestUninstall_BackupDirByRealPathUnderLinkedDataRoot: BASALITH_BACKUP_DIR
// is given by its real path under the target of the link /var/lib/basalith:
// with --keep-data, the backups stay; without, they go and the end
// does not say them left in place.
func TestUninstall_BackupDirByRealPathUnderLinkedDataRoot(t *testing.T) {
	for _, keep := range []bool{true, false} {
		m := full(t)
		m.put("/etc/basalith/basalith.conf", "BASALITH_BACKUP_DIR=/srv/basalith/dumps\n")
		m.put("/var/lib/basalith/dumps/db/a.dump", "dump")
		m.moveBehindLink("/var/lib/basalith", "/srv/basalith")
		out, err := run(m, "", false, uninstall.Options{KeepData: keep, DeleteData: !keep, Yes: true})
		require.NoError(t, err, out)
		name := fmt.Sprintf("keep=%v", keep)
		assert.Equal(t, keep, m.exists("/srv/basalith/dumps/db/a.dump"), name)
		assert.Equal(t, keep, m.exists("/srv/basalith/postgres/18/docker/PG_VERSION"), name)
		assert.NotContains(t, out, "outside /var/lib/basalith", name)
		if keep {
			assert.Contains(t, out, "/srv/basalith/dumps (", name)
		}
	}
}

// TestUninstall_TopDirLinkToRoot: a link to / is never walked.
func TestUninstall_TopDirLinkToRoot(t *testing.T) {
	for _, dir := range topDirs {
		for _, keep := range []bool{true, false} {
			m := full(t)
			require.NoError(t, os.RemoveAll(m.path(dir)))
			m.link(dir, "/")
			m.put("/srv/www/index.html", "site")
			m.put("/home/me/a.txt", "a")
			out, err := run(m, "", false, uninstall.Options{KeepData: keep, DeleteData: !keep, Yes: true})
			require.NoError(t, err, out)
			name := fmt.Sprintf("%s keep=%v", dir, keep)
			assert.Equal(t, "site", readFile(t, m, "/srv/www/index.html"), name)
			assert.Equal(t, "a", readFile(t, m, "/home/me/a.txt"), name)
			assert.False(t, m.exists(dir), name+": the link goes")
			assert.Contains(t, out, dir+" is a link to /: nothing was deleted there.", name)
		}
	}
}

// TestUninstall_TopDirLinkToDedicatedDir: a target reserved for Basalith, without
// a user file, is walked and emptied; the certificate, stored
// elsewhere, stays.
func TestUninstall_TopDirLinkToDedicatedDir(t *testing.T) {
	const target = "/mnt/disk/basalith-data"
	const live = "/etc/letsencrypt/live/" + domain
	for _, dir := range topDirs {
		for _, keep := range []bool{true, false} {
			m := full(t)
			m.put("/etc/basalith/basalith.conf", providedConf(live+"/fullchain.pem", live+"/privkey.pem"))
			m.put(live+"/fullchain.pem", "certificate")
			m.put(live+"/privkey.pem", "key")
			m.put(dir+"/other/x", "x")
			m.moveBehindLink(dir, target)
			out, err := run(m, "", false, uninstall.Options{KeepData: keep, DeleteData: !keep, Yes: true})
			require.NoError(t, err, out)
			name := fmt.Sprintf("%s keep=%v", dir, keep)
			assert.Equal(t, "certificate", readFile(t, m, live+"/fullchain.pem"), name)
			assert.Equal(t, "key", readFile(t, m, live+"/privkey.pem"), name)
			assert.False(t, m.exists(target+"/other"), name+": walked")
			assert.NotContains(t, out, "is a link to", name)
		}
	}
}

// TestUninstall_LinkedRootHoldingCertNotWalked: a link folder whose
// target (even with "basalith" in its name) contains the certificate is never
// walked: the files next to the certificate stay, only the link goes.
func TestUninstall_LinkedRootHoldingCertNotWalked(t *testing.T) {
	const live = "/etc/letsencrypt/live/db.basalith.io"
	m := full(t)
	for _, f := range []string{"fullchain.pem", "privkey.pem", "chain.pem", "README", "install.log"} {
		m.put(live+"/"+f, f)
	}
	m.put("/etc/basalith/basalith.conf", providedConf(live+"/fullchain.pem", live+"/privkey.pem"))
	require.NoError(t, os.RemoveAll(m.path("/var/log/basalith")))
	m.link("/var/log/basalith", live)
	out, err := run(m, "", false, uninstall.Options{DeleteData: true, Yes: true})
	require.NoError(t, err, out)
	for _, f := range []string{"fullchain.pem", "privkey.pem", "chain.pem", "README", "install.log"} {
		assert.Equal(t, f, readFile(t, m, live+"/"+f), f)
	}
	assert.False(t, m.exists("/var/log/basalith"), "the link goes")
	assert.Contains(t, out, "/var/log/basalith is a link to "+live+", which contains your certificate or key: nothing was deleted there.")
}

// TestUninstall_InnerLinkOnCertPathKept: the certificate is given outside the
// Basalith folders, but its resolution goes through a link stored under
// /etc/basalith: this link stays, and the given path still leads to the certificate.
func TestUninstall_InnerLinkOnCertPathKept(t *testing.T) {
	m := full(t)
	m.put("/etc/letsencrypt/live/x/c.pem", "c")
	m.put("/etc/letsencrypt/live/x/k.pem", "k")
	m.link("/etc/basalith/le", "/etc/letsencrypt/live/x")
	m.link("/opt/c.pem", "/etc/basalith/le/c.pem")
	m.link("/opt/k.pem", "/etc/basalith/le/k.pem")
	m.put("/etc/basalith/basalith.conf", providedConf("/opt/c.pem", "/opt/k.pem"))
	out, err := run(m, "", false, uninstall.Options{DeleteData: true, Yes: true})
	require.NoError(t, err, out)
	assert.Equal(t, "c", readFile(t, m, "/opt/c.pem"), "the given path still leads to the certificate")
	assert.Equal(t, "k", readFile(t, m, "/opt/k.pem"))
	assert.False(t, m.exists("/etc/basalith/basalith.conf"))
	assert.Contains(t, out, "Your certificate (/opt/c.pem) was not touched.")
	assert.Contains(t, out, "/etc/basalith: kept")
}

// TestUninstall_DeleteDataLeftOnUnwalkedLink: with --delete-data, data
// left on the target of a link not followed are named at the end.
func TestUninstall_DeleteDataLeftOnUnwalkedLink(t *testing.T) {
	t.Run("data and logs linked into each other", func(t *testing.T) {
		m := full(t)
		m.moveBehindLink("/var/lib/basalith", "/srv/basalith")
		m.moveBehindLink("/var/log/basalith", "/srv/basalith/logsdir")
		out, err := run(m, "", false, uninstall.Options{DeleteData: true, Yes: true})
		require.NoError(t, err, out)
		assert.True(t, m.exists("/srv/basalith/postgres/18/docker/PG_VERSION"), "nothing is walked")
		assert.Contains(t, out, "Postgres 18 (/var/lib/basalith/postgres/18) stays under /srv/basalith/postgres/18 (link not followed): delete it yourself if you no longer want it.")
		assert.Contains(t, out, "/var/lib/basalith is a link to /srv/basalith, which also contains /var/log/basalith: nothing was deleted there.")
		assert.NotContains(t, out, "/var/lib/basalith is a link to /srv/basalith, another Basalith folder")
		assert.Contains(t, out, "/var/log/basalith is a link to /srv/basalith/logsdir: nothing was deleted there.")
	})
	t.Run("backups linked to another disk", func(t *testing.T) {
		m := full(t)
		m.moveBehindLink("/var/lib/basalith/backups", "/mnt/nas/backups")
		m.put("/mnt/nas/other", "user")
		out, err := run(m, "", false, uninstall.Options{DeleteData: true, Yes: true})
		require.NoError(t, err, out)
		assert.Equal(t, "user", readFile(t, m, "/mnt/nas/other"))
		assert.True(t, m.exists("/mnt/nas/backups/basalith/2026.dump"))
		assert.Contains(t, out, "The backups (/var/lib/basalith/backups) stay under /mnt/nas/backups (link not followed): delete them yourself if you no longer want them.")
	})
	t.Run("postgres linked to another disk", func(t *testing.T) {
		m := full(t)
		m.moveBehindLink("/var/lib/basalith/postgres", "/data/pg")
		out, err := run(m, "", false, uninstall.Options{DeleteData: true, Yes: true})
		require.NoError(t, err, out)
		assert.True(t, m.exists("/data/pg/18/docker/PG_VERSION"))
		assert.Contains(t, out, "Postgres 18 (/var/lib/basalith/postgres/18) stays under /data/pg/18 (link not followed)")
	})
}

// TestUninstall_LinkedRootKeptSaysKept: a reserved link folder whose link
// stays (it holds the kept backups) is said "kept", not "removed".
func TestUninstall_LinkedRootKeptSaysKept(t *testing.T) {
	m := full(t)
	m.moveBehindLink("/var/lib/basalith-pooler-log", "/srv/basalith-pooler")
	m.put("/srv/basalith-pooler/dumps/a.dump", "d")
	m.put("/etc/basalith/basalith.conf", "BASALITH_BACKUP_DIR=/srv/basalith-pooler/dumps\nBASALITH_POSTGRES_PASSWORD=s\n")
	out, err := run(m, "", false, uninstall.Options{KeepData: true, Yes: true})
	require.NoError(t, err, out)
	assert.True(t, m.exists("/srv/basalith-pooler/dumps/a.dump"))
	assert.False(t, m.exists("/srv/basalith-pooler/pooler.cursor"))
	assert.Contains(t, out, "/var/lib/basalith-pooler-log: kept: it contains the kept backups folder (/srv/basalith-pooler/dumps)")
	assert.NotContains(t, out, "/var/lib/basalith-pooler-log: removed")
}

// Another Docker container of the user still holds the image: it is
// kept, a line says so, the command succeeds and the container is not touched.
func TestUninstall_ImageUsedByForeignContainer(t *testing.T) {
	for name, set := range map[string]func(*machine, string){
		"seen by docker ps":           func(m *machine, img string) { m.foreign = map[string]bool{img: true} },
		"revealed by the rmi refusal": func(m *machine, img string) { m.hidden = map[string]bool{img: true} },
	} {
		t.Run(name, func(t *testing.T) {
			m := full(t)
			set(m, pgsetup.ImageDigest)
			out, err := run(m, "", false, uninstall.Options{DeleteData: true, Yes: true})
			require.NoError(t, err, out)
			assert.Contains(t, out, "image "+pgsetup.Image+" kept: another container uses it")
			assert.NotContains(t, out, "error")
			assert.Equal(t, -1, m.has("docker rm -f c0ffee"))
			assert.Equal(t, -1, m.has("docker stop c0ffee"))
			assert.GreaterOrEqual(t, m.has("docker rmi basalith/pgbouncer:1.0.0"), 0, "the other image is removed")
			assert.False(t, m.exists("/usr/local/bin/basalith"), "the rest is done")
		})
	}
}

func TestUninstall_PoolerImageUsedByForeignContainer(t *testing.T) {
	m := full(t)
	m.foreign = map[string]bool{"basalith/pgbouncer:1.0.0": true}
	out, err := run(m, "", false, uninstall.Options{DeleteData: true, Yes: true})
	require.NoError(t, err, out)
	assert.Contains(t, out, "image basalith/pgbouncer:1.0.0 kept: another container uses it")
	assert.Equal(t, -1, m.has("docker rmi basalith/pgbouncer:1.0.0"))
}

// TestUninstall_RemovesPoolSpoolDir: the same for the pool, whose folder
// is under /run/basalith.
func TestUninstall_RemovesPoolSpoolDir(t *testing.T) {
	m := full(t)
	m.put(units.SpoolTmpfilesPath, string(units.SpoolTmpfiles()))
	m.put(units.PoolSpoolDir+"/0123456789abcdef0123456789abcdef.json", "{}")
	m.put(units.PoolDropDir+"/.en-cours.tmp", "{")
	out, err := run(m, "", false, uninstall.Options{DeleteData: true, Yes: true})
	require.NoError(t, err, out)
	for _, u := range []string{units.PoolRequestPath, units.PoolRequestService} {
		assert.False(t, m.exists(units.UnitDir+"/"+u), u)
		assert.GreaterOrEqual(t, m.has("systemctl disable --now "+u), 0, u)
	}
	for _, p := range []string{units.PoolDropDir, units.PoolSpoolDir, units.SpoolTmpfilesPath} {
		assert.False(t, m.exists(p), p)
	}
}

// TestUninstall_RemovesDomainSpoolDir: the same for the domain requests.
func TestUninstall_RemovesDomainSpoolDir(t *testing.T) {
	m := full(t)
	m.put(units.SpoolTmpfilesPath, string(units.SpoolTmpfiles()))
	m.put(units.DomainSpoolDir+"/0123456789abcdef0123456789abcdef.json", "{}")
	m.put(units.DomainDropDir+"/.pending.tmp", "{")
	out, err := run(m, "", false, uninstall.Options{DeleteData: true, Yes: true})
	require.NoError(t, err, out)
	for _, u := range []string{units.DomainRequestPath, units.DomainRequestService} {
		assert.False(t, m.exists(units.UnitDir+"/"+u), u)
		assert.GreaterOrEqual(t, m.has("systemctl disable --now "+u), 0, u)
	}
	for _, p := range []string{units.DomainDropDir, units.DomainSpoolDir, units.SpoolTmpfilesPath} {
		assert.False(t, m.exists(p), p)
	}
}

// TestUninstall_RemovesUpdatesSpoolDir: the same for the updates requests,
// whose service is never stopped (see units.RemoveUnits).
func TestUninstall_RemovesUpdatesSpoolDir(t *testing.T) {
	m := full(t)
	m.put(units.SpoolTmpfilesPath, string(units.SpoolTmpfiles()))
	m.put(units.UpdatesSpoolDir+"/0123456789abcdef0123456789abcdef.json", "{}")
	out, err := run(m, "", false, uninstall.Options{DeleteData: true, Yes: true})
	require.NoError(t, err, out)
	assert.GreaterOrEqual(t, m.has("systemctl disable --now "+units.UpdatesRequestPath), 0)
	assert.GreaterOrEqual(t, m.has("systemctl disable "+units.UpdatesRequestService), 0)
	for _, p := range []string{units.UnitDir + "/" + units.UpdatesRequestPath, units.UnitDir + "/" + units.UpdatesRequestService, units.UpdatesDropDir} {
		assert.False(t, m.exists(p), p)
	}
}

// TestUninstall_RemovesSpoolDir: the console request units
// go with the others, then the tmpfiles rule (otherwise the folder
// would come back at startup, with the group of a removed account) and the folder
// itself, with what it still contains.
func TestUninstall_RemovesSpoolDir(t *testing.T) {
	for _, keep := range []bool{true, false} {
		m := full(t)
		m.put(units.SpoolTmpfilesPath, string(units.SpoolTmpfiles()))
		m.put(units.AlertsSpoolDir+"/0123456789abcdef0123456789abcdef", "{}")
		m.put(units.AlertsDropDir+"/.en-cours.tmp", "{")
		out, err := run(m, "", false, uninstall.Options{KeepData: keep, DeleteData: !keep, Yes: true})
		require.NoError(t, err, out)
		for _, u := range []string{units.AlertsRequestPath, units.AlertsRequestService} {
			assert.False(t, m.exists(units.UnitDir+"/"+u), u)
			assert.GreaterOrEqual(t, m.has("systemctl disable --now "+u), 0, u)
		}
		for _, p := range []string{units.SpoolTmpfilesPath, "/run/basalith"} {
			assert.False(t, m.exists(p), "keep=%v: %s", keep, p)
			assert.Contains(t, out, p)
		}
	}
}

// TestUninstall_IgnoresFrenchUnits: the uninstall knows the English names
// only. An old French unit or tmpfiles rule is not removed nor named, and
// systemctl is never called for it.
func TestUninstall_IgnoresFrenchUnits(t *testing.T) {
	m := full(t)
	const unit = units.UnitDir + "/basalith-alertes.timer"
	const rule = "/etc/tmpfiles.d/basalith-alertes.conf"
	m.put(unit, "x")
	m.put(rule, "x")
	out, err := run(m, "", false, uninstall.Options{DeleteData: true, Yes: true})
	require.NoError(t, err, out)
	assert.True(t, m.exists(unit))
	assert.True(t, m.exists(rule))
	assert.NotContains(t, out, "basalith-alertes")
	assert.Less(t, m.has("systemctl disable --now basalith-alertes.timer"), 0)
}

// Without a domain anywhere, the word to type is "uninstall".
func TestUninstall_ConfirmWordWithoutDomain(t *testing.T) {
	m := full(t)
	m.put("/var/lib/basalith/install-state.json", `{"version":1,"done":{}}`)
	out, err := run(m, "uninstall\n", true, uninstall.Options{DeleteData: true})
	require.NoError(t, err, out)
	assert.Contains(t, out, "To confirm, type uninstall: ")
	assert.False(t, m.exists("/usr/local/bin/basalith"))

	m = full(t)
	m.put("/var/lib/basalith/install-state.json", `{"version":1,"done":{}}`)
	_, err = run(m, "remove\n", true, uninstall.Options{DeleteData: true})
	require.Error(t, err)
	assert.True(t, m.exists("/usr/local/bin/basalith"))
}

// The Docker line names only what Basalith installed: the exact packages it
// recorded, nothing when Docker was already there, and no command at all when
// the state is from an earlier version (unknown).
func TestUninstall_DockerAdviceFromInstalledState(t *testing.T) {
	cases := []struct {
		name, installed, want string
	}{
		{"installed by Basalith", `,"installed":{"dockerChecked":true,"dockerPackages":["docker-ce","docker-ce-cli","containerd.io"]}`,
			"Basalith installed Docker. To remove it: sudo apt-get purge docker-ce docker-ce-cli containerd.io"},
		{"already there", `,"installed":{"dockerChecked":true,"packages":["fail2ban"]}`,
			"Docker was already there before Basalith: left as is."},
		// Installed created by MemoryBase or fail2ban on a v0.2.0 server:
		// step 1 never checked Docker, so nothing is known about it.
		{"record without Docker check", `,"installed":{"memoryBase":1024,"packages":["fail2ban"]}`,
			"Docker stays installed. If you installed it only for Basalith, you can remove it with your package manager."},
		{"unknown", "",
			"Docker stays installed. If you installed it only for Basalith, you can remove it with your package manager."},
	}
	for _, c := range cases {
		for _, keep := range []bool{true, false} {
			m := full(t)
			m.put("/var/lib/basalith/install-state.json",
				`{"version":1,"inputs":{"domain":"`+domain+`"},"done":{}`+c.installed+`}`)
			out, err := run(m, "", false, uninstall.Options{KeepData: keep, DeleteData: !keep, Yes: true})
			require.NoError(t, err, out)
			assert.Contains(t, out, c.want+"\n", "%s keep=%v", c.name, keep)
			if !strings.Contains(c.installed, "dockerPackages") {
				assert.NotContains(t, out, "purge docker", "%s keep=%v", c.name, keep)
			}
		}
	}
}

// leftList returns the lines of the "Left on this server" list.
func leftList(t *testing.T, out string) []string {
	t.Helper()
	_, after, ok := strings.Cut(out, "Left on this server:\n")
	require.True(t, ok, out)
	var lines []string
	for _, l := range strings.Split(after, "\n") {
		if !strings.HasPrefix(l, "  ") {
			break
		}
		lines = append(lines, strings.TrimPrefix(l, "  "))
	}
	return lines
}

const (
	dockerSource = "/etc/apt/sources.list.d/docker.sources"
	dockerKey    = "/etc/apt/keyrings/docker.asc"
	purgeGuard   = "fail2ban, python3-systemd: installed by Basalith. To remove: sudo apt-get purge fail2ban python3-systemd"
	sourceKept   = "Docker apt source and key (" + dockerSource + ", " + dockerKey + "): kept: Docker needs them for its updates."
)

// Uninstall ends with what stays on the server, one line each: Docker, its
// apt source and key (never removed while Docker stays), the packages
// Basalith installed with the command to remove exactly those, and the kept
// data.
func TestUninstall_LeftOnThisServer_Recorded(t *testing.T) {
	m := full(t)
	m.dpkg = map[string]bool{"fail2ban": true, "python3-systemd": true, "nftables": true}
	m.put(dockerSource, "Types: deb\n")
	m.put(dockerKey, "key")
	m.put("/var/lib/basalith/install-state.json", `{"version":1,"inputs":{"domain":"`+domain+`"},"done":{},`+
		`"installed":{"dockerChecked":true,"dockerPackages":["docker-ce"],"dockerSource":true,"dockerKey":true,`+
		`"packages":["fail2ban","python3-systemd"],"packagesChecked":true}}`)
	out, err := run(m, "", false, uninstall.Options{DeleteData: true, Yes: true})
	require.NoError(t, err, out)
	assert.Equal(t, []string{
		"Basalith installed Docker. To remove it: sudo apt-get purge docker-ce",
		sourceKept,
		purgeGuard,
	}, leftList(t, out))
	assert.True(t, m.exists(dockerSource), "never removed while Docker stays")
	assert.True(t, m.exists(dockerKey))
	assert.NotContains(t, strings.Join(leftList(t, out), "\n"), "nftables", "already there before Basalith: not Basalith's")
}

// A recorded package the user has removed since is not offered for removal
// again; a recorded package still there is.
func TestUninstall_LeftOnThisServer_RecordedSinceRemoved(t *testing.T) {
	m := full(t)
	m.dpkg = map[string]bool{"python3-systemd": true}
	m.put("/var/lib/basalith/install-state.json", `{"version":1,"inputs":{"domain":"`+domain+`"},"done":{},`+
		`"installed":{"dockerChecked":true,"packages":["fail2ban","python3-systemd"],"packagesChecked":true}}`)
	out, err := run(m, "", false, uninstall.Options{DeleteData: true, Yes: true})
	require.NoError(t, err, out)
	assert.Contains(t, leftList(t, out), "python3-systemd: installed by Basalith. To remove: sudo apt-get purge python3-systemd")
	assert.NotContains(t, out, "purge fail2ban")

	m = full(t)
	m.put("/var/lib/basalith/install-state.json", `{"version":1,"inputs":{"domain":"`+domain+`"},"done":{},`+
		`"installed":{"dockerChecked":true,"packages":["fail2ban"],"packagesChecked":true}}`)
	out, err = run(m, "", false, uninstall.Options{DeleteData: true, Yes: true})
	require.NoError(t, err, out)
	assert.Equal(t, []string{"Docker was already there before Basalith: left as is."}, leftList(t, out))
}

// State from an earlier version: the packages are named without any
// command, and only those that are installed.
func TestUninstall_LeftOnThisServer_Unknown(t *testing.T) {
	m := full(t)
	m.dpkg = map[string]bool{"fail2ban": true, "nftables": true}
	m.put(dockerSource, "Types: deb\n")
	m.put(dockerKey, "key")
	out, err := run(m, "", false, uninstall.Options{DeleteData: true, Yes: true})
	require.NoError(t, err, out)
	assert.Equal(t, []string{
		"Docker stays installed. If you installed it only for Basalith, you can remove it with your package manager.",
		sourceKept,
		"fail2ban, nftables: left installed. Basalith cannot tell whether it installed them.",
	}, leftList(t, out))
	assert.NotContains(t, out, "purge")
	assert.NotContains(t, out, "python3-systemd")
}

// Docker, its source and the packages were already there: they are the
// user's, the list names only the Docker line.
func TestUninstall_LeftOnThisServer_AlreadyThere(t *testing.T) {
	m := full(t)
	m.dpkg = map[string]bool{"fail2ban": true, "python3-systemd": true, "nftables": true}
	m.put(dockerSource, "Types: deb\n")
	m.put("/var/lib/basalith/install-state.json", `{"version":1,"inputs":{"domain":"`+domain+`"},"done":{},`+
		`"installed":{"dockerChecked":true,"packagesChecked":true}}`)
	out, err := run(m, "", false, uninstall.Options{DeleteData: true, Yes: true})
	require.NoError(t, err, out)
	assert.Equal(t, []string{"Docker was already there before Basalith: left as is."}, leftList(t, out))
	assert.NotContains(t, out, "purge")
}

// Only one of the two written by Basalith is still there.
func TestUninstall_LeftOnThisServer_KeyOnly(t *testing.T) {
	m := full(t)
	m.put(dockerKey, "key")
	m.put("/var/lib/basalith/install-state.json", `{"version":1,"inputs":{"domain":"`+domain+`"},"done":{},`+
		`"installed":{"dockerChecked":true,"dockerPackages":["docker-ce"],"dockerSource":true,"dockerKey":true,"packagesChecked":true}}`)
	out, err := run(m, "", false, uninstall.Options{DeleteData: true, Yes: true})
	require.NoError(t, err, out)
	assert.Contains(t, leftList(t, out), "Docker apt key ("+dockerKey+"): kept: Docker needs it for its updates.")
}

// --keep-data: the kept data and the locked accounts are in the list.
func TestUninstall_LeftOnThisServer_KeepData(t *testing.T) {
	m := full(t)
	out, err := run(m, "", false, uninstall.Options{KeepData: true, Yes: true})
	require.NoError(t, err, out)
	left := leftList(t, out)
	require.GreaterOrEqual(t, len(left), 3, out)
	assert.True(t, strings.HasPrefix(left[0], "Data kept, with its configuration: /var/lib/basalith/postgres/18 ("), left[0])
	assert.Contains(t, left[0], "/var/lib/basalith/backups (2.0 Kio)")
	assert.True(t, strings.HasSuffix(left[0], ". sudo basalith install will pick them up as they are."), left[0])
	assert.True(t, strings.HasPrefix(left[1], "Accounts kept, locked and without a shell (they own the kept files): "), left[1])
	assert.Contains(t, left[1], "basalith-postgres (uid 999, gid 999)")
	assert.Contains(t, left, "Docker stays installed. If you installed it only for Basalith, you can remove it with your package manager.")
}
