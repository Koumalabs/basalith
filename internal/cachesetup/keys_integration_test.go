package cachesetup_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/cachesetup"
	"github.com/basalith/basalith/internal/system"
)

// realValkey runs the docker commands of Ensure for real, on a container of
// its own: another name, the folders under root, no host network. Its admin
// goes through docker exec, since macOS does not see the socket.
type realValkey struct {
	t          *testing.T
	name, root string
	// before is told each docker command, before it runs.
	before func(args []string)
}

func (v *realValkey) Run(ctx context.Context, c system.Cmd) (system.Result, error) {
	if c.Name == "df" {
		return system.Result{Stdout: []byte("Avail\n107374182400\n")}, nil
	}
	if v.before != nil {
		v.before(c.Args)
	}
	run := c.Args[0] == "run"
	args := make([]string, 0, len(c.Args))
	for i, a := range c.Args {
		switch prev := c.Args[max(i-1, 0)]; {
		case a == cachesetup.Container:
			a = v.name
		case run && a == "host":
			a = "bridge"
		case run && a == "journald":
			a = "json-file"
		case run && strings.HasPrefix(a, cachesetup.SocketDir+":"):
			a = v.name + "-sock:" + cachesetup.SocketDir
		case run && prev == "-v":
			a = v.root + a
		}
		args = append(args, a)
	}
	c.Args = args
	return system.NewExecRunner(nil).Run(ctx, c)
}

func (v *realValkey) cli(args ...string) (string, error) {
	cmd := exec.Command("docker", append([]string{"exec", "-e", "VALKEYCLI_AUTH", v.name, "valkey-cli",
		"-s", cachesetup.Socket, "--user", "basalith-admin"}, args...)...)
	cmd.Env = append(os.Environ(), "VALKEYCLI_AUTH="+adminPw)
	out, err := cmd.CombinedOutput()
	s := strings.TrimSpace(string(out))
	if err == nil && slices.ContainsFunc([]string{"LOADING", "ERR", "WRONGPASS", "NOAUTH", "NOPERM"}, func(p string) bool { return strings.HasPrefix(s, p) }) {
		err = errors.New(s)
	}
	return s, err
}

func (v *realValkey) must(args ...string) string {
	v.t.Helper()
	s, err := v.cli(args...)
	require.NoError(v.t, err, s)
	return s
}

func (v *realValkey) CheckSafe(context.Context) error            { return nil }
func (v *realValkey) Repair(context.Context, string) error       { return nil }
func (v *realValkey) OnlyPassword(context.Context, string) error { return nil }
func (v *realValkey) UpdateRules(context.Context) error          { return nil }
func (v *realValkey) Close()                                     {}
func (v *realValkey) Setting(_ context.Context, key string) (string, error) {
	s, err := v.cli("CONFIG", "GET", key)
	_, val, _ := strings.Cut(s, "\n")
	return val, err
}
func (v *realValkey) SetConfig(_ context.Context, key, val string) error {
	_, err := v.cli("CONFIG", "SET", key, val)
	return err
}
func (v *realValkey) Size(context.Context) (int64, int64, error) {
	s, err := v.cli("DBSIZE")
	if err != nil {
		return 0, 0, err
	}
	n, err := strconv.ParseInt(s, 10, 64)
	return n, 10 << 20, err
}
func (v *realValkey) PauseWrites(_ context.Context, d time.Duration) error {
	_, err := v.cli("CLIENT", "PAUSE", strconv.FormatInt(d.Milliseconds(), 10), "WRITE")
	return err
}
func (v *realValkey) ResumeWrites(context.Context) error {
	_, err := v.cli("CLIENT", "UNPAUSE")
	return err
}

// startRealValkey runs Ensure on nothing, then fills the cache with n keys
// that live an hour.
func startRealValkey(t *testing.T, n int) (*realValkey, func(cachesetup.Config) cachesetup.Result) {
	t.Helper()
	if testing.Short() {
		t.Skip("integration test: skipped with -short")
	}
	if err := exec.Command("docker", "info").Run(); err != nil {
		t.Skip("docker unreachable")
	}
	v := &realValkey{t: t, name: fmt.Sprintf("basalith-valkey-keys-test-%d", time.Now().UnixNano()), root: t.TempDir()}
	sock := v.name + "-sock"
	// The socket folder is a volume that this user can write, as tmpfiles does.
	out, err := exec.Command("docker", "run", "--rm", "-v", sock+":/s", cachesetup.Image, "chmod", "0777", "/s").CombinedOutput()
	require.NoError(t, err, string(out))
	t.Cleanup(func() {
		_ = exec.Command("docker", "rm", "-f", v.name).Run()
		_ = exec.Command("docker", "volume", "rm", sock).Run()
	})
	tls := filepath.Join(v.root, cachesetup.TLSDir)
	require.NoError(t, os.MkdirAll(tls, 0o755))
	cert, key, _ := serialCert(t, 1)
	writeCert(t, tls, cert, key)
	require.NoError(t, os.Chmod(filepath.Join(v.root, cachesetup.KeyFile), 0o644))

	t.Cleanup(cachesetup.SetLookup(func(string, string) (int, int, error) { return max(os.Getuid(), 1), max(os.Getgid(), 1), nil }))
	t.Cleanup(cachesetup.SetDial(func(context.Context, string, string) (cachesetup.Admin, error) {
		if s, err := v.cli("PING"); err != nil || s != "PONG" {
			return nil, fmt.Errorf("ping: %s: %w", s, errors.Join(err, errors.New("no answer")))
		}
		return v, nil
	}))
	ensure := func(c cachesetup.Config) cachesetup.Result {
		t.Helper()
		res, err := cachesetup.Ensure(context.Background(), v, system.Files{Root: v.root}, c, adminPw)
		require.NoError(t, err)
		for _, p := range []string{cachesetup.KeysFile, cachesetup.KeysDir} {
			_, err := os.Lstat(filepath.Join(v.root, p))
			require.ErrorIs(t, err, os.ErrNotExist)
		}
		return res
	}
	ensure(testConfig())
	v.must("EVAL", "for i=1,tonumber(ARGV[1]) do server.call('SET','shop:'..i,string.rep('x',100),'EX',3600) end return 1", "0", strconv.Itoa(n))
	return v, ensure
}

// A real Valkey, restarted for another port: every key is there after, with
// its lifetime, and a client reads all along the copy.
func TestKeys_RealValkeyKeepsThem(t *testing.T) {
	const n = 50_000
	v, ensure := startRealValkey(t, n)
	var copying, stopped atomic.Bool
	var perm string
	v.before = func(args []string) {
		switch {
		case args[0] == "exec":
			copying.Store(true)
		case args[0] == "restart":
			fi, err := os.Stat(filepath.Join(v.root, cachesetup.KeysFile))
			if err == nil {
				perm = fi.Mode().Perm().String()
			}
			stopped.Store(true)
		}
	}
	reads, failed := make(chan int), ""
	go func() {
		done := 0
		for !stopped.Load() {
			s, err := v.cli("STRLEN", "shop:1")
			if stopped.Load() {
				break
			}
			if err != nil || s != "100" {
				failed = s
			}
			if copying.Load() {
				done++
			}
		}
		reads <- done
	}()
	c := testConfig()
	c.Port = 6390
	res := ensure(c)
	assert.Positive(t, <-reads, "the reads go on during the copy")
	assert.Empty(t, failed)
	assert.Equal(t, cachesetup.KeysKept, res.Keys, res.Why)
	assert.Equal(t, "-rw-------", perm)
	assert.Equal(t, strconv.Itoa(n), v.must("DBSIZE"))
	ttl, err := strconv.Atoi(v.must("TTL", "shop:"+strconv.Itoa(n)))
	require.NoError(t, err)
	assert.InDelta(t, 3600, ttl, 60)
	assert.Equal(t, "OK", v.must("SET", "shop:new", "1"), "the writes are back")
	t.Logf("down for %s", res.Downtime.Round(time.Millisecond))
}

// A copy that this Valkey cannot read, as after a rollback to an older one: it
// stops at every start, then comes back empty.
func TestKeys_RealValkeyRefusesTheCopy(t *testing.T) {
	v, ensure := startRealValkey(t, 100)
	v.before = func(args []string) {
		if p := filepath.Join(v.root, cachesetup.KeysFile); args[0] == "restart" {
			if _, err := os.Stat(p); err == nil {
				require.NoError(t, os.WriteFile(p, []byte("VALKEY999 made by a later version"), 0o600))
			}
		}
	}
	c := testConfig()
	c.Port = 6390
	res := ensure(c)
	assert.Equal(t, cachesetup.KeysEmptied, res.Keys)
	assert.Equal(t, "Valkey could not load the copy of its keys", res.Why)
	assert.Equal(t, "0", v.must("DBSIZE"))
	assert.Equal(t, "OK", v.must("SET", "shop:new", "1"))
}

// The command is stopped during the copy: docker exec ends, but what it started
// goes on inside the container. It must not leave the keys on the disk.
func TestKeys_RealValkeyOrphanCopyLeavesNothing(t *testing.T) {
	v, _ := startRealValkey(t, 100)
	ctx, cancel := context.WithCancel(context.Background())
	v.before = func(args []string) {
		if args[0] == "exec" {
			v.must("CONFIG", "SET", "repl-diskless-sync-delay", "2") // a copy that lasts
			time.AfterFunc(time.Second, cancel)
		}
	}
	c := testConfig()
	c.Port = 6390
	_, err := cachesetup.Ensure(ctx, v, system.Files{Root: v.root}, c, adminPw)
	require.ErrorIs(t, err, context.Canceled)
	require.Contains(t, v.must("CLIENT", "LIST"), "cmd=sync", "the copy goes on without docker exec")
	assert.Equal(t, "OK", v.must("SET", "shop:new", "1"), "the writes are back")
	require.Eventually(t, func() bool { s, err := v.cli("CLIENT", "LIST"); return err == nil && !strings.Contains(s, "cmd=sync") },
		10*time.Second, 200*time.Millisecond)
	names, err := os.ReadDir(filepath.Join(v.root, cachesetup.ACLDir))
	require.NoError(t, err)
	for _, n := range names {
		assert.NotContains(t, n.Name(), "cache-keys")
	}
}

// valkey-cli stops after 30 s inside the container, with the code Ensure reads.
func TestKeys_TimeoutCode(t *testing.T) {
	v, _ := startRealValkey(t, 1)
	_, err := v.Run(context.Background(), system.Cmd{Name: "docker", Args: []string{"exec", cachesetup.Container, "timeout", "1", "sleep", "5"}})
	var ee *system.ExitError
	require.ErrorAs(t, err, &ee)
	assert.Equal(t, 124, ee.Code)
}
