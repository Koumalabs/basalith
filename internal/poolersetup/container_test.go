package poolersetup_test

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/poolersetup"
	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/system/systemtest"
)

const (
	authPw  = "Auth-pa55-secret"
	adminPw = "Adm1n-pa55-secret"
)

type runnerFunc func(context.Context, system.Cmd) (system.Result, error)

func (f runnerFunc) Run(ctx context.Context, c system.Cmd) (system.Result, error) { return f(ctx, c) }

func ok(out string) system.Result { return system.Result{Stdout: []byte(out)} }

func noSuch() error {
	return &system.ExitError{Cmd: "docker", Code: 1, Stderr: "Error: No such object: basalith-pgbouncer"}
}

// fast shortens the wait and neutralizes the TLS check (the test's local port
// does not speak it); the TLS tests restore it.
func fast(t *testing.T) {
	t.Cleanup(poolersetup.SetReadyTiming(80*time.Millisecond, time.Millisecond))
	t.Cleanup(poolersetup.SetTLSCheck(func(context.Context, int) error { return nil }))
	t.Cleanup(poolersetup.SetResume(func(context.Context, string) error { return nil }))
}

// listen opens a local port: it plays the role of a ready PgBouncer.
func listen(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			_ = c.Close()
		}
	}()
	return l.Addr().(*net.TCPAddr).Port
}

func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	p := l.Addr().(*net.TCPAddr).Port
	require.NoError(t, l.Close())
	return p
}

func cfg(port int) poolersetup.Config { return poolersetup.DefaultConfig(port) }

func ensure(ctx context.Context, r system.Runner, f system.Files, port int) error {
	return ensureErr(ctx, r, f, cfg(port), authPw, adminPw, 998, 997)
}

// ensureErr calls Ensure without caring about the Result.
func ensureErr(ctx context.Context, r system.Runner, f system.Files, c poolersetup.Config, auth, admin string, uid, gid int) error {
	_, err := poolersetup.Ensure(ctx, r, f, c, auth, admin, uid, gid)
	return err
}

// currentImage: the image of the existing container, the one this binary builds.
var currentImage = poolersetup.ImageTag() + "\n"

func read(t *testing.T, root, p string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, p))
	require.NoError(t, err)
	return string(b)
}

func lines(fk *systemtest.Fake) string { return strings.Join(fk.Lines(), "\n") }

func TestBuildImage_SkipsWhenPresent(t *testing.T) {
	fk := systemtest.New(t).On("docker image inspect", ok("[]"), nil)
	require.NoError(t, poolersetup.BuildImage(context.Background(), fk, "basalith/pgbouncer:1"))
	assert.Equal(t, []string{"docker image inspect basalith/pgbouncer:1"}, fk.Lines())
}

func TestBuildImage_ExtractsEmbeddedAndCleansUp(t *testing.T) {
	var dir string
	r := runnerFunc(func(_ context.Context, c system.Cmd) (system.Result, error) {
		switch c.Args[0] {
		case "image":
			return system.Result{}, &system.ExitError{Cmd: "docker", Code: 1, Stderr: "No such image"}
		case "build":
			require.Equal(t, []string{"build", "-t", "basalith/pgbouncer:1", c.Args[3]}, c.Args)
			dir = c.Args[3]
			for _, n := range []string{"Dockerfile", "entrypoint.sh", "pgbouncer.ini"} {
				_, err := os.Stat(filepath.Join(dir, n))
				require.NoError(t, err, n)
			}
			st, _ := os.Stat(filepath.Join(dir, "entrypoint.sh"))
			assert.Equal(t, os.FileMode(0o755), st.Mode().Perm())
			return system.Result{}, nil
		}
		t.Errorf("unexpected command %v", c.Args)
		return system.Result{}, nil
	})
	require.NoError(t, poolersetup.BuildImage(context.Background(), r, "basalith/pgbouncer:1"))
	require.NotEmpty(t, dir)
	_, err := os.Stat(dir)
	assert.True(t, os.IsNotExist(err), "temporary folder removed")
}

func TestBuildImage_FailureRemovesDir(t *testing.T) {
	var dir string
	r := runnerFunc(func(_ context.Context, c system.Cmd) (system.Result, error) {
		if c.Args[0] == "build" {
			dir = c.Args[3]
			return system.Result{}, &system.ExitError{Cmd: "docker build", Code: 1, Stderr: "boom"}
		}
		return system.Result{}, &system.ExitError{Cmd: "docker", Code: 1}
	})
	err := poolersetup.BuildImage(context.Background(), r, "t")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "boom")
	_, serr := os.Stat(dir)
	assert.True(t, os.IsNotExist(serr))
}

func TestEnsure_CreatesContainerAndFiles(t *testing.T) {
	fast(t)
	port := listen(t)
	root := t.TempDir()
	fk := systemtest.New(t).
		On("docker image inspect", ok("[]"), nil).
		On("docker inspect", system.Result{}, noSuch()).
		On("docker run", ok("id"), nil)
	require.NoError(t, ensure(context.Background(), fk, system.Files{Root: root}, port))

	assert.Equal(t, string(cfg(port).Ini()), read(t, root, poolersetup.IniPath))
	assert.Equal(t, string(poolersetup.HBA()), read(t, root, poolersetup.HBAPath))
	assert.Equal(t, "\"pgbouncer_auth\" \""+authPw+"\"\n\"pgbouncer_admin\" \""+adminPw+"\"\n", read(t, root, poolersetup.UserlistPath))
	assert.Equal(t, "; aliases generated by basalith\n", read(t, root, poolersetup.ProjectsPath))

	mode := func(p string) os.FileMode {
		st, err := os.Stat(filepath.Join(root, p))
		require.NoError(t, err)
		return st.Mode()
	}
	assert.Equal(t, os.FileMode(0o644), mode(poolersetup.IniPath).Perm())
	assert.Equal(t, os.FileMode(0o644), mode(poolersetup.HBAPath).Perm())
	assert.Equal(t, os.FileMode(0o640), mode(poolersetup.UserlistPath).Perm())
	assert.Equal(t, os.FileMode(0o664), mode(poolersetup.ProjectsPath).Perm())
	assert.Equal(t, os.FileMode(0o755), mode(poolersetup.ConfDir).Perm())
	am := mode(poolersetup.AliasDir)
	assert.Equal(t, os.FileMode(0o775), am.Perm())
	assert.NotZero(t, am&os.ModeSetgid, "aliases/ is setgid")

	var run []string
	for _, c := range fk.Calls() {
		for _, a := range c.Cmd.Args {
			assert.NotContains(t, a, authPw)
			assert.NotContains(t, a, adminPw)
		}
		if c.Cmd.Args[0] == "run" {
			run = c.Cmd.Args
		}
	}
	assert.Equal(t, poolersetup.RunArgs(poolersetup.ImageTag(), 998, 997, poolersetup.ConfDir, poolersetup.TLSDir), run)
}

func TestEnsure_NeverOverwritesProjectsIni(t *testing.T) {
	fast(t)
	port := listen(t)
	root := t.TempDir()
	defer poolersetup.SetReload(func(context.Context, string) error { return nil })()
	p := filepath.Join(root, poolersetup.ProjectsPath)
	require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
	require.NoError(t, os.WriteFile(p, []byte("shop_migrate = host=x\n"), 0o664))
	// N-2: a lock left as 0660 by a previous version goes back to 0600.
	lock := filepath.Join(filepath.Dir(p), ".projects.lock")
	require.NoError(t, os.WriteFile(lock, nil, 0o660))
	require.NoError(t, os.Chmod(lock, 0o660))
	fk := systemtest.New(t).
		On("docker image inspect", ok("[]"), nil).
		On("docker inspect", ok("running\n"), nil).
		On("docker inspect -f {{.Config.Image}}", ok(currentImage), nil)
	require.NoError(t, ensure(context.Background(), fk, system.Files{Root: root}, port))
	assert.Equal(t, "shop_migrate = host=x\n", read(t, root, poolersetup.ProjectsPath))
	fi, err := os.Stat(lock)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), fi.Mode().Perm())
}

func TestEnsure_RunningAlwaysReloadsNeverRestarts(t *testing.T) {
	fast(t)
	port := listen(t)
	root := t.TempDir()
	reloads := 0
	defer poolersetup.SetReload(func(context.Context, string) error { reloads++; return nil })()
	fk := systemtest.New(t).
		On("docker image inspect", ok("[]"), nil).
		On("docker inspect", ok("running\n"), nil).
		On("docker inspect -f {{.Config.Image}}", ok(currentImage), nil)
	f := system.Files{Root: root}
	require.NoError(t, ensure(context.Background(), fk, f, port))
	assert.Equal(t, 1, reloads)
	// Identical files: RELOAD anyway (a previous pass may have been
	// interrupted between the write and the RELOAD).
	require.NoError(t, ensure(context.Background(), fk, f, port))
	assert.Equal(t, 2, reloads)
	for _, l := range fk.Lines() {
		assert.False(t, strings.HasPrefix(l, "docker restart") || strings.HasPrefix(l, "docker run") || strings.HasPrefix(l, "docker start"), l)
	}
}

func TestEnsure_ConfigChangeReloadsThroughLocalAdmin(t *testing.T) {
	fast(t)
	port := listen(t)
	root := t.TempDir()
	var dsn string
	defer poolersetup.SetReload(func(_ context.Context, d string) error { dsn = d; return nil })()
	fk := systemtest.New(t).
		On("docker image inspect", ok("[]"), nil).
		On("docker inspect", ok("running\n"), nil).
		On("docker inspect -f {{.Config.Image}}", ok(currentImage), nil)
	f := system.Files{Root: root}
	require.NoError(t, ensure(context.Background(), fk, f, port))
	dsn = ""
	c := cfg(port)
	c.DefaultPoolSize = 20
	require.NoError(t, ensureErr(context.Background(), fk, f, c, authPw, adminPw, 998, 997))
	assert.Equal(t, fmt.Sprintf("postgres://pgbouncer_admin:%s@127.0.0.1:%d/pgbouncer?sslmode=disable", adminPw, port), dsn)
	assert.Contains(t, read(t, root, poolersetup.IniPath), "default_pool_size = 20\n")
	assert.NotContains(t, lines(fk), "docker restart")
}

func TestEnsure_ReloadFailureScrubsPasswords(t *testing.T) {
	fast(t)
	port := listen(t)
	fk := systemtest.New(t).
		On("docker image inspect", ok("[]"), nil).
		On("docker inspect", ok("running\n"), nil).
		On("docker inspect -f {{.Config.Image}}", ok(currentImage), nil).
		On("docker exec basalith-pgbouncer sh -c kill -HUP 1", ok(""), nil)
	defer poolersetup.SetReload(func(_ context.Context, dsn string) error {
		return errors.New("failure with " + adminPw + " in " + dsn)
	})()
	err := ensure(context.Background(), fk, system.Files{Root: t.TempDir()}, port)
	require.Error(t, err)
	assert.NotContains(t, err.Error(), adminPw)
	assert.Contains(t, err.Error(), system.Masque)
}

func TestEnsure_PausedUnpausesThenReloads(t *testing.T) {
	fast(t)
	port := listen(t)
	var order []string
	defer poolersetup.SetReload(func(context.Context, string) error { order = append(order, "reload"); return nil })()
	fk := systemtest.New(t).
		On("docker image inspect", ok("[]"), nil).
		On("docker inspect", ok("paused\n"), nil).
		On("docker inspect -f {{.Config.Image}}", ok(currentImage), nil).
		On("docker unpause", ok(""), nil)
	r := runnerFunc(func(ctx context.Context, c system.Cmd) (system.Result, error) {
		if c.Args[0] == "unpause" {
			order = append(order, "unpause")
		}
		return fk.Run(ctx, c)
	})
	require.NoError(t, ensure(context.Background(), r, system.Files{Root: t.TempDir()}, port))
	assert.Equal(t, []string{"unpause", "reload"}, order)
}

func TestEnsure_AdminRotationReloadsWithOldPasswordFirst(t *testing.T) {
	fast(t)
	port := listen(t)
	f := system.Files{Root: t.TempDir()}
	fk := systemtest.New(t).
		On("docker image inspect", ok("[]"), nil).
		On("docker inspect", ok("running\n"), nil).
		On("docker inspect -f {{.Config.Image}}", ok(currentImage), nil)
	var dsns []string
	defer poolersetup.SetReload(func(_ context.Context, d string) error { dsns = append(dsns, d); return nil })()
	require.NoError(t, ensure(context.Background(), fk, f, port))
	dsns = nil

	const newPw = "N3w-adm1n-secret"
	require.NoError(t, ensureErr(context.Background(), fk, f, cfg(port), authPw, newPw, 998, 997))
	require.Len(t, dsns, 1)
	assert.Contains(t, dsns[0], ":"+adminPw+"@", "the old password authenticates the RELOAD")
	assert.Contains(t, read(t, f.Root, poolersetup.UserlistPath), newPw)
}

func TestEnsure_AdminRotationFallsBackToNewPassword(t *testing.T) {
	fast(t)
	port := listen(t)
	f := system.Files{Root: t.TempDir()}
	fk := systemtest.New(t).
		On("docker image inspect", ok("[]"), nil).
		On("docker inspect", ok("running\n"), nil).
		On("docker inspect -f {{.Config.Image}}", ok(currentImage), nil)
	restore := poolersetup.SetReload(func(context.Context, string) error { return nil })
	require.NoError(t, ensure(context.Background(), fk, f, port))
	restore()

	const newPw = "N3w-adm1n-secret"
	var dsns []string
	defer poolersetup.SetReload(func(_ context.Context, d string) error {
		dsns = append(dsns, d)
		if strings.Contains(d, ":"+adminPw+"@") {
			return errors.New("password authentication failed for " + adminPw)
		}
		return nil
	})()
	require.NoError(t, ensureErr(context.Background(), fk, f, cfg(port), authPw, newPw, 998, 997))
	require.Len(t, dsns, 2)
	assert.Contains(t, dsns[1], ":"+newPw+"@")
}

// A command killed between userlist.txt and its RELOAD leaves a PgBouncer whose
// password is in no file any more: SIGHUP, sent from inside the container, needs
// none, and cuts nobody.
func TestEnsure_AdminPasswordKnownToNobody(t *testing.T) {
	fast(t)
	port := listen(t)
	f := system.Files{Root: t.TempDir()}
	fk := systemtest.New(t).
		On("docker image inspect", ok("[]"), nil).
		On("docker inspect", ok("running\n"), nil).
		On("docker inspect -f {{.Config.Image}}", ok(currentImage), nil).
		On("docker exec basalith-pgbouncer sh -c kill -HUP 1", ok(""), nil)
	restore := poolersetup.SetReload(func(context.Context, string) error { return nil })
	require.NoError(t, ensure(context.Background(), fk, f, port))
	restore()

	const newPw = "N3w-adm1n-secret"
	afterHUP := 0
	defer poolersetup.SetReload(func(_ context.Context, d string) error {
		if slices.Contains(fk.Lines(), "docker exec basalith-pgbouncer sh -c kill -HUP 1") && strings.Contains(d, ":"+newPw+"@") {
			// The signal is handled a moment later.
			if afterHUP++; afterHUP > 1 {
				return nil
			}
		}
		return errors.New("SASL authentication failed")
	})()
	require.NoError(t, ensureErr(context.Background(), fk, f, cfg(port), authPw, newPw, 998, 997))
	assert.Equal(t, 2, afterHUP)
	for _, l := range fk.Lines() {
		assert.NotContains(t, l, "docker restart")
		assert.NotContains(t, l, "docker kill", "it would turn the restart policy off")
	}
}

// A PgBouncer that does not answer gets no signal: only a refused password is
// worth one.
func TestReloadAs_NoSignalWithoutARefusal(t *testing.T) {
	fk := systemtest.New(t)
	f := system.Files{Root: t.TempDir()}
	const dsn = "postgres://pgbouncer_admin:new-pw@127.0.0.1:6432/pgbouncer?sslmode=disable"
	err := poolersetup.ReloadAs(context.Background(), fk, f, dsn, func(_ context.Context, d string) error {
		assert.Equal(t, dsn, d, "no userlist.txt: the password of basalith.conf")
		return errors.New("connection refused")
	})
	require.ErrorContains(t, err, "connection refused")
	assert.Empty(t, fk.Lines())
}

// Nothing works, the signal included: the error says so, without a password.
func TestEnsure_ReloadRefusedToTheEnd(t *testing.T) {
	fast(t)
	port := listen(t)
	f := system.Files{Root: t.TempDir()}
	fk := systemtest.New(t).
		On("docker image inspect", ok("[]"), nil).
		On("docker inspect", ok("running\n"), nil).
		On("docker inspect -f {{.Config.Image}}", ok(currentImage), nil).
		On("docker exec basalith-pgbouncer sh -c kill -HUP 1", ok(""), nil)
	defer poolersetup.SetReload(func(context.Context, string) error {
		return errors.New("SASL authentication failed for " + adminPw)
	})()
	err := ensure(context.Background(), fk, f, port)
	require.ErrorContains(t, err, "PgBouncer did not reread its configuration: SASL authentication failed")
	assert.NotContains(t, err.Error(), adminPw)
}

// tlsServer plays a minimal PgBouncer: SSLRequest, then "S" (and TLS) or "N".
func tlsServer(t *testing.T, answer byte) int {
	t.Helper()
	dir := t.TempDir()
	p := newCA(t)
	p.issue(t, dir, 1)
	cert, err := tls.LoadX509KeyPair(filepath.Join(dir, "fullchain.pem"), filepath.Join(dir, "privkey.pem"))
	require.NoError(t, err)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				_ = c.SetDeadline(time.Now().Add(5 * time.Second))
				buf := make([]byte, 8)
				if _, err := io.ReadFull(c, buf); err != nil {
					return
				}
				_, _ = c.Write([]byte{answer})
				if answer == 'S' {
					_ = tls.Server(c, &tls.Config{Certificates: []tls.Certificate{cert}}).Handshake()
				}
			}()
		}
	}()
	return l.Addr().(*net.TCPAddr).Port
}

func TestEnsure_ChecksTLSAfterReload(t *testing.T) {
	for answer, wantErr := range map[byte]bool{'S': false, 'N': true} {
		t.Run(string(answer), func(t *testing.T) {
			t.Cleanup(poolersetup.SetReadyTiming(2*time.Second, time.Millisecond))
			port := tlsServer(t, answer)
			defer poolersetup.SetReload(func(context.Context, string) error { return nil })()
			fk := systemtest.New(t).
				On("docker image inspect", ok("[]"), nil).
				On("docker inspect", ok("running\n"), nil).
				On("docker inspect -f {{.Config.Image}}", ok(currentImage), nil)
			err := ensure(context.Background(), fk, system.Files{Root: t.TempDir()}, port)
			if !wantErr {
				require.NoError(t, err)
				return
			}
			var se *poolersetup.StartError
			require.ErrorAs(t, err, &se)
			assert.Contains(t, se.Cause, "TLS")
		})
	}
}

func TestEnsure_PlainPortFailsTLSCheck(t *testing.T) {
	t.Cleanup(poolersetup.SetReadyTiming(time.Second, time.Millisecond))
	port := listen(t) // accepts then closes: does not speak TLS
	defer poolersetup.SetReload(func(context.Context, string) error { return nil })()
	fk := systemtest.New(t).
		On("docker image inspect", ok("[]"), nil).
		On("docker inspect", ok("running\n"), nil).
		On("docker inspect -f {{.Config.Image}}", ok(currentImage), nil)
	err := ensure(context.Background(), fk, system.Files{Root: t.TempDir()}, port)
	var se *poolersetup.StartError
	require.ErrorAs(t, err, &se)
}

func TestEnsure_InspectFailureOtherThanMissingIsAnError(t *testing.T) {
	fk := systemtest.New(t).
		On("docker image inspect", ok("[]"), nil).
		On("docker inspect", system.Result{}, &system.ExitError{Cmd: "docker", Code: 1, Stderr: "Cannot connect to the Docker daemon"})
	err := ensure(context.Background(), fk, system.Files{Root: t.TempDir()}, 6432)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Docker is not responding")
	assert.NotContains(t, lines(fk), "docker run")
}

func TestEnsure_NotReadyIsStartErrorWithoutRawLogs(t *testing.T) {
	fast(t)
	port := freePort(t)
	fk := systemtest.New(t).
		On("docker image inspect", ok("[]"), nil).
		On("docker inspect -f", system.Result{}, noSuch()).
		On("docker run", ok("id"), nil).
		On("docker logs", system.Result{Stderr: []byte("FATAL password=hunter2 something odd")}, nil)
	err := ensure(context.Background(), fk, system.Files{Root: t.TempDir()}, port)
	var se *poolersetup.StartError
	require.ErrorAs(t, err, &se)
	assert.NotContains(t, se.Cause+se.Fix, "hunter2")
	assert.Contains(t, se.Fix, "docker logs basalith-pgbouncer")
}

func TestEnsure_StartErrorClassification(t *testing.T) {
	cases := map[string]string{
		"bind: Address already in use":             "already used",
		"FATAL TLS setup failed":                   "TLS certificate",
		"write: No space left on device":           "the disk is full",
		"open /etc/pgbouncer/x: Permission denied": "read permission",
	}
	for logs, want := range cases {
		t.Run(want, func(t *testing.T) {
			fast(t)
			fk := systemtest.New(t).
				On("docker image inspect", ok("[]"), nil).
				On("docker inspect -f", system.Result{}, noSuch()).
				On("docker run", system.Result{}, &system.ExitError{Cmd: "docker run", Code: 125, Stderr: "x"}).
				On("docker logs", system.Result{Stderr: []byte(logs)}, nil)
			err := ensure(context.Background(), fk, system.Files{Root: t.TempDir()}, freePort(t))
			var se *poolersetup.StartError
			require.ErrorAs(t, err, &se)
			assert.Contains(t, se.Cause, want)
			assert.NotContains(t, se.Cause+se.Fix, logs)
		})
	}
}

func TestEnsure_ContainerExitedStopsWaiting(t *testing.T) {
	t.Cleanup(poolersetup.SetReadyTiming(10*time.Second, time.Millisecond))
	n := 0
	fk := systemtest.New(t).
		On("docker image inspect", ok("[]"), nil).
		On("docker run", ok("id"), nil).
		On("docker logs", system.Result{}, nil)
	r := runnerFunc(func(ctx context.Context, c system.Cmd) (system.Result, error) {
		if len(c.Args) > 0 && c.Args[0] == "inspect" {
			n++
			if n == 1 {
				return system.Result{}, noSuch()
			}
			return ok("exited\n"), nil
		}
		return fk.Run(ctx, c)
	})
	start := time.Now()
	err := ensure(context.Background(), r, system.Files{Root: t.TempDir()}, freePort(t))
	var se *poolersetup.StartError
	require.ErrorAs(t, err, &se)
	assert.Less(t, time.Since(start), 3*time.Second)
}

func TestEnsure_ContextCancelDuringWait(t *testing.T) {
	t.Cleanup(poolersetup.SetReadyTiming(10*time.Second, 5*time.Millisecond))
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	fk := systemtest.New(t).
		On("docker image inspect", ok("[]"), nil).
		On("docker inspect", ok("running\n"), nil).
		On("docker inspect -f {{.Config.Image}}", ok(currentImage), nil)
	defer poolersetup.SetReload(func(context.Context, string) error { return nil })()
	err := ensure(ctx, fk, system.Files{Root: t.TempDir()}, freePort(t))
	assert.ErrorIs(t, err, context.DeadlineExceeded)
}

func TestFSFailure_DiskFullIsStartError(t *testing.T) {
	err := poolersetup.FSFailure(&os.PathError{Op: "write", Path: "/x", Err: syscall.ENOSPC})
	var se *poolersetup.StartError
	require.ErrorAs(t, err, &se)
	assert.Contains(t, se.Cause, "the disk is full")
	other := poolersetup.FSFailure(&os.PathError{Op: "open", Path: "/etc/x", Err: syscall.EACCES})
	assert.NotErrorAs(t, other, &se)
	assert.Contains(t, other.Error(), "/etc/x")
}

func TestEnsure_RejectsBadInput(t *testing.T) {
	fk := systemtest.New(t) // no command expected
	f := system.Files{Root: t.TempDir()}
	ctx := context.Background()
	err := ensureErr(ctx, fk, f, cfg(6432), "bad\"pw", adminPw, 998, 997)
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "bad\"pw")
	assert.Error(t, ensureErr(ctx, fk, f, cfg(6432), authPw, adminPw, 0, 997))
	assert.Error(t, poolersetup.FSFailure(errors.New("x")))
	assert.Error(t, ensureErr(ctx, fk, f, cfg(0), authPw, adminPw, 998, 997))
	assert.Empty(t, fk.Lines())
}

// Ensure runs as root and aliases/ belongs to the console: a link or a
// FIFO placed in place of projects.ini is refused, without being read or blocking
// the install (I2 of the final review).
func TestEnsure_RefusesNonRegularProjectsIni(t *testing.T) {
	for _, kind := range []string{"link", "fifo"} {
		t.Run(kind, func(t *testing.T) {
			fast(t)
			port := listen(t)
			root := t.TempDir()
			defer poolersetup.SetReload(func(context.Context, string) error { return nil })()
			p := filepath.Join(root, poolersetup.ProjectsPath)
			require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
			if kind == "link" {
				secret := filepath.Join(t.TempDir(), "secret")
				require.NoError(t, os.WriteFile(secret, []byte("x"), 0o600))
				require.NoError(t, os.Symlink(secret, p))
			} else {
				require.NoError(t, syscall.Mkfifo(p, 0o664))
			}
			fk := systemtest.New(t).
				On("docker image inspect", ok("[]"), nil).
				On("docker inspect", ok("running\n"), nil)
			done := make(chan error, 1)
			go func() { done <- ensure(context.Background(), fk, system.Files{Root: root}, port) }()
			select {
			case err := <-done:
				var se *poolersetup.StartError
				require.True(t, errors.As(err, &se), "%v", err)
				assert.Contains(t, se.Cause, "regular file")
				assert.Contains(t, se.Fix, poolersetup.ProjectsPath)
			case <-time.After(5 * time.Second):
				t.Fatal("special projects.ini: Ensure stays blocked")
			}
			st, err := os.Lstat(p)
			require.NoError(t, err)
			assert.False(t, st.Mode().IsRegular(), "nothing is written in its place")
		})
	}
}

func TestEnsure_SameImageNeverRecreates(t *testing.T) {
	fast(t)
	port := listen(t)
	defer poolersetup.SetReload(func(context.Context, string) error { return nil })()
	fk := systemtest.New(t).
		On("docker image inspect", ok("[]"), nil).
		On("docker inspect", ok("running\n"), nil).
		On("docker inspect -f {{.Config.Image}}", ok(currentImage), nil)
	res, err := poolersetup.Ensure(context.Background(), fk, system.Files{Root: t.TempDir()}, cfg(port), authPw, adminPw, 998, 997)
	require.NoError(t, err)
	assert.False(t, res.Recreated)
	assert.Zero(t, res.Downtime, "no outage")
	for _, l := range fk.Lines() {
		assert.False(t, strings.HasPrefix(l, "docker stop") || strings.HasPrefix(l, "docker rm") || strings.HasPrefix(l, "docker run"), l)
	}
}

func TestEnsure_SameTagNoRecreate(t *testing.T) {
	fast(t)
	port := listen(t)
	reloads := 0
	defer poolersetup.SetReload(func(context.Context, string) error { reloads++; return nil })()
	fk := systemtest.New(t).
		On("docker image inspect", ok("[]"), nil).
		On("docker inspect", ok("running\n"), nil).
		On("docker inspect -f {{.Config.Image}}", ok(currentImage), nil)
	res, err := poolersetup.Ensure(context.Background(), fk, system.Files{Root: t.TempDir()}, cfg(port), authPw, adminPw, 998, 997)
	require.NoError(t, err)
	assert.False(t, res.Recreated)
	assert.False(t, res.Restarted)
	assert.Equal(t, 1, reloads)
	for _, l := range fk.Lines() {
		for _, verb := range []string{"docker stop", "docker rm", "docker run", "docker restart"} {
			assert.False(t, strings.HasPrefix(l, verb), l)
		}
	}
}

// An image tagged by an older Basalith version, but built from the same
// files: same layers and configuration, the container stays.
func TestEnsure_OldTagSameContentNoRecreate(t *testing.T) {
	fast(t)
	port := listen(t)
	reloads := 0
	defer poolersetup.SetReload(func(context.Context, string) error { reloads++; return nil })()
	// Two builds of the same files: other image IDs (containerd store),
	// same layers and configuration.
	const shape = `["sha256:aa","sha256:bb"] {"User":"pgbouncer"}` + "\n"
	fk := systemtest.New(t).
		On("docker image inspect", ok("[]"), nil).
		On("docker image inspect -f "+poolersetup.ImageShape+" sha256:old", ok(shape), nil).
		On("docker image inspect -f "+poolersetup.ImageShape+" "+poolersetup.ImageTag(), ok(shape), nil).
		On("docker inspect", ok("running\n"), nil).
		On("docker inspect -f {{.Config.Image}}", ok("basalith/pgbouncer:a48a090\n"), nil).
		On("docker inspect -f {{.Image}} basalith-pgbouncer", ok("sha256:old\n"), nil)
	res, err := poolersetup.Ensure(context.Background(), fk, system.Files{Root: t.TempDir()}, cfg(port), authPw, adminPw, 998, 997)
	require.NoError(t, err)
	assert.False(t, res.Recreated)
	assert.Zero(t, res.Downtime)
	assert.Equal(t, 1, reloads)
	for _, l := range fk.Lines() {
		for _, verb := range []string{"docker stop", "docker rm", "docker run", "docker restart", "docker rmi"} {
			assert.False(t, strings.HasPrefix(l, verb), l)
		}
	}
}

func TestEnsure_OldTagOtherContentRecreates(t *testing.T) {
	fast(t)
	port := listen(t)
	defer poolersetup.SetReload(func(context.Context, string) error { return nil })()
	fk := systemtest.New(t).
		On("docker image inspect", ok("[]"), nil).
		On("docker image inspect -f "+poolersetup.ImageShape+" sha256:old", ok(`["sha256:aa","sha256:bb"] {}`+"\n"), nil).
		On("docker image inspect -f "+poolersetup.ImageShape+" "+poolersetup.ImageTag(), ok(`["sha256:aa","sha256:cc"] {}`+"\n"), nil).
		On("docker inspect", ok("running\n"), nil).
		On("docker inspect -f {{.Config.Image}}", ok("basalith/pgbouncer:a48a090\n"), nil).
		On("docker inspect -f {{.Image}} basalith-pgbouncer", ok("sha256:old\n"), nil).
		On("docker stop", ok(""), nil).
		On("docker rm", ok(""), nil).
		On("docker run", ok("id"), nil).
		On("docker image ls", ok(poolersetup.ImageTag()+"\nbasalith/pgbouncer:a48a090\nbasalith/pgbouncer:3d810dc\n"), nil).
		On("docker rmi", ok(""), nil)
	res, err := poolersetup.Ensure(context.Background(), fk, system.Files{Root: t.TempDir()}, cfg(port), authPw, adminPw, 998, 997)
	require.NoError(t, err)
	assert.True(t, res.Recreated)
	var removed []string
	for _, l := range fk.Lines() {
		if strings.HasPrefix(l, "docker rmi") {
			removed = append(removed, l)
		}
	}
	assert.Equal(t, []string{"docker rmi basalith/pgbouncer:3d810dc"}, removed, "the new and the previous image are kept")
}

func TestEnsure_OtherImageRecreatesOnce(t *testing.T) {
	fast(t)
	for _, status := range []string{"running\n", "paused\n", "exited\n"} {
		t.Run(strings.TrimSpace(status), func(t *testing.T) {
			port := listen(t)
			root := t.TempDir()
			defer poolersetup.SetReload(func(context.Context, string) error { return nil })()
			fk := systemtest.New(t).
				On("docker image inspect", ok("[]"), nil).
				On("docker inspect", ok(status), nil).
				On("docker inspect -f {{.Config.Image}}", ok("basalith/pgbouncer:0.9.0\n"), nil).
				On("docker stop", ok(""), nil).
				On("docker rm", ok(""), nil).
				On("docker run", ok("id"), nil).
				On("docker image ls", ok(poolersetup.ImageTag()+"\nbasalith/pgbouncer:0.9.0\nbasalith/pgbouncer:0.8.0\nbasalith/pgbouncer:0.7.0\nbasalith/pgbouncer:<none>\n"), nil).
				On("docker rmi", ok(""), nil)
			res, err := poolersetup.Ensure(context.Background(), fk, system.Files{Root: root}, cfg(port), authPw, adminPw, 998, 997)
			require.NoError(t, err)
			assert.True(t, res.Recreated)
			assert.Positive(t, res.Downtime, "outage measured, from the stop to listening")

			lines := fk.Lines()
			idx := func(prefix string) []int {
				var out []int
				for i, l := range lines {
					if strings.HasPrefix(l, prefix) {
						out = append(out, i)
					}
				}
				return out
			}
			stop, rm, run := idx("docker stop"), idx("docker rm basalith-pgbouncer"), idx("docker run")
			require.Len(t, stop, 1, "%v", lines)
			require.Len(t, rm, 1)
			require.Len(t, run, 1)
			assert.True(t, stop[0] < rm[0] && rm[0] < run[0], "stop, rm, run in order: %v", lines)
			// The container of an older version declares neither: it would wait
			// 10 s for its clients to leave.
			assert.Equal(t, "docker stop --signal SIGINT -t 3 basalith-pgbouncer", lines[stop[0]])
			assert.Empty(t, idx("docker unpause"))
			assert.Empty(t, idx("docker start"))
			// The old images go, except the current and the previous one.
			var removed []string
			for _, i := range idx("docker rmi") {
				removed = append(removed, lines[i])
				assert.Greater(t, i, run[0], "after the successful start")
			}
			assert.ElementsMatch(t, []string{"docker rmi basalith/pgbouncer:0.8.0", "docker rmi basalith/pgbouncer:0.7.0"}, removed)
		})
	}
}

func TestEnsure_RecreateFailureKeepsOldImages(t *testing.T) {
	fast(t)
	port := listen(t)
	fk := systemtest.New(t).
		On("docker image inspect", ok("[]"), nil).
		On("docker inspect", ok("running\n"), nil).
		On("docker inspect -f {{.Config.Image}}", ok("basalith/pgbouncer:0.9.0\n"), nil).
		On("docker stop", ok(""), nil).
		On("docker rm", ok(""), nil).
		On("docker run", system.Result{}, &system.ExitError{Cmd: "docker run", Code: 125, Stderr: "x"}).
		On("docker logs", system.Result{}, nil)
	_, err := poolersetup.Ensure(context.Background(), fk, system.Files{Root: t.TempDir()}, cfg(port), authPw, adminPw, 998, 997)
	require.Error(t, err)
	assert.NotContains(t, lines(fk), "docker rmi")
}

// writeOldIni sets up the pgbouncer.ini of a previous pass, on oldPort.
func writeOldIni(t *testing.T, root string, oldPort int) {
	t.Helper()
	p := filepath.Join(root, poolersetup.IniPath)
	require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
	require.NoError(t, os.WriteFile(p, cfg(oldPort).Ini(), 0o644))
}

func TestListenPortOf(t *testing.T) {
	assert.Equal(t, 7000, poolersetup.ListenPortOf(cfg(7000).Ini()))
	assert.Equal(t, 0, poolersetup.ListenPortOf(nil))
	assert.Equal(t, 0, poolersetup.ListenPortOf([]byte("[pgbouncer]\nlisten_port = x\n")))
	assert.Equal(t, 6432, poolersetup.ListenPortOf([]byte("[pgbouncer]\n  listen_port=6432  \n")))
}

func TestEnsure_ListenPortChangeRestartsOnNewPort(t *testing.T) {
	for _, status := range []string{"running", "paused"} {
		t.Run(status, func(t *testing.T) {
			fast(t)
			newPort := listen(t)
			root := t.TempDir()
			writeOldIni(t, root, freePort(t))
			reloads := 0
			defer poolersetup.SetReload(func(context.Context, string) error { reloads++; return nil })()
			fk := systemtest.New(t).
				On("docker image inspect", ok("[]"), nil).
				On("docker inspect", ok(status+"\n"), nil).
				On("docker inspect -f {{.Config.Image}}", ok(currentImage), nil).
				On("docker unpause", ok(""), nil).
				On("docker restart", ok(""), nil)
			res, err := poolersetup.Ensure(context.Background(), fk, system.Files{Root: root}, cfg(newPort), authPw, adminPw, 998, 997)
			require.NoError(t, err)
			assert.True(t, res.Restarted)
			assert.Positive(t, res.Downtime, "outage measured, from the restart to listening")
			assert.Zero(t, reloads, "RELOAD does not move the listener: restart instead")
			n := 0
			for _, l := range fk.Lines() {
				if l == "docker restart "+poolersetup.Container {
					n++
				}
				assert.False(t, strings.HasPrefix(l, "docker run") || strings.HasPrefix(l, "docker rm"), l)
			}
			assert.Equal(t, 1, n)
			assert.Contains(t, read(t, root, poolersetup.IniPath), fmt.Sprintf("listen_port = %d\n", newPort))
		})
	}
}

func TestEnsure_ListenPortChangeWaitsForNewPort(t *testing.T) {
	fast(t)
	root := t.TempDir()
	old := listen(t) // the old port still answers; the new one, never
	writeOldIni(t, root, old)
	defer poolersetup.SetReload(func(context.Context, string) error { return nil })()
	fk := systemtest.New(t).
		On("docker image inspect", ok("[]"), nil).
		On("docker inspect", ok("running\n"), nil).
		On("docker inspect -f {{.Config.Image}}", ok(currentImage), nil).
		On("docker restart", ok(""), nil).
		On("docker logs", ok(""), nil)
	err := ensure(context.Background(), fk, system.Files{Root: root}, freePort(t))
	require.Error(t, err)
}

func TestEnsure_SameListenPortReloadsWithoutRestart(t *testing.T) {
	fast(t)
	port := listen(t)
	root := t.TempDir()
	c := cfg(port)
	c.DefaultPoolSize = 20 // other setting changed, same port
	writeOldIni(t, root, port)
	reloads := 0
	defer poolersetup.SetReload(func(context.Context, string) error { reloads++; return nil })()
	fk := systemtest.New(t).
		On("docker image inspect", ok("[]"), nil).
		On("docker inspect", ok("running\n"), nil).
		On("docker inspect -f {{.Config.Image}}", ok(currentImage), nil)
	res, err := poolersetup.Ensure(context.Background(), fk, system.Files{Root: root}, c, authPw, adminPw, 998, 997)
	require.NoError(t, err)
	assert.False(t, res.Restarted)
	assert.Equal(t, 1, reloads)
}

// A previous pass wrote the new port then stopped before the
// restart: the file already says the new port, but PgBouncer still listens
// on the old one. Nothing answers on the wanted port: restart.
func TestEnsure_InterruptedPortChangeRestarts(t *testing.T) {
	fast(t)
	root := t.TempDir()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	port := l.Addr().(*net.TCPAddr).Port
	require.NoError(t, l.Close())
	writeOldIni(t, root, port)
	reloads := 0
	defer poolersetup.SetReload(func(context.Context, string) error { reloads++; return errors.New("connection refused") })()
	fk := systemtest.New(t).
		On("docker image inspect", ok("[]"), nil).
		On("docker inspect", ok("running\n"), nil).
		On("docker inspect -f {{.Config.Image}}", ok(currentImage), nil).
		On("docker restart", ok(""), nil)
	restarted := false
	r := runnerFunc(func(ctx context.Context, c system.Cmd) (system.Result, error) {
		if c.Name == "docker" && len(c.Args) > 0 && c.Args[0] == "restart" && !restarted {
			restarted = true
			nl, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
			require.NoError(t, err)
			t.Cleanup(func() { _ = nl.Close() })
			go func() {
				for {
					c, err := nl.Accept()
					if err != nil {
						return
					}
					_ = c.Close()
				}
			}()
		}
		return fk.Run(ctx, c)
	})
	res, err := poolersetup.Ensure(context.Background(), r, system.Files{Root: root}, cfg(port), authPw, adminPw, 998, 997)
	require.NoError(t, err)
	assert.True(t, res.Restarted)
	assert.Zero(t, reloads)
}

// RunningPorts reads the port where PgBouncer really listens: ss, filtered on the
// container PID. pgbouncer.ini is not authoritative: Ensure writes it before
// restarting PgBouncer.
func TestRunningPorts(t *testing.T) {
	ss := "LISTEN 0 128 0.0.0.0:6432 0.0.0.0:* users:((\"pgbouncer\",pid=4242,fd=6))\n" +
		"LISTEN 0 128 [::]:6432 [::]:* users:((\"pgbouncer\",pid=4242,fd=7))\n" +
		"LISTEN 0 128 0.0.0.0:6500 0.0.0.0:* users:((\"pgbouncer\",pid=77,fd=6))\n"
	pid := "docker inspect -f {{.State.Pid}} basalith-pgbouncer"
	cases := []struct {
		name string
		fk   func(*systemtest.Fake)
		want []int
	}{
		{"running container", func(f *systemtest.Fake) { f.On(pid, ok("4242\n"), nil) }, []int{6432}},
		{"missing container (first install)", func(f *systemtest.Fake) {
			f.On(pid, system.Result{}, &system.ExitError{Code: 1, Stderr: "Error: No such object: basalith-pgbouncer"})
		}, nil},
		{"stopped container", func(f *systemtest.Fake) { f.On(pid, ok("0\n"), nil) }, nil},
		{"Docker is not responding", func(f *systemtest.Fake) { f.On(pid, system.Result{}, errors.New("docker absent")) }, nil},
		{"ss failing", func(f *systemtest.Fake) {
			f.On(pid, ok("4242\n"), nil)
			f.On("ss -ltnpH", system.Result{}, &system.ExitError{Code: 1})
		}, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := systemtest.New(t).On("ss -ltnpH", ok(ss), nil)
			tc.fk(f)
			assert.Equal(t, tc.want, poolersetup.RunningPorts(context.Background(), f))
		})
	}
}

// RunningAdminDSN replaces the DSN port with the one where PgBouncer listens, if it
// is known and unique; otherwise the DSN stays as is.
func TestRunningAdminDSN(t *testing.T) {
	const dsn = "postgres://pgbouncer_admin:secret@127.0.0.1:6433/pgbouncer?sslmode=disable"
	pid := "docker inspect -f {{.State.Pid}} basalith-pgbouncer"
	line := func(port int) string {
		return fmt.Sprintf("LISTEN 0 128 0.0.0.0:%d 0.0.0.0:* users:((\"pgbouncer\",pid=4242,fd=6))\n", port)
	}
	t.Run("old port still in service", func(t *testing.T) {
		f := systemtest.New(t).On(pid, ok("4242\n"), nil).On("ss -ltnpH", ok(line(6432)), nil)
		assert.Equal(t, "postgres://pgbouncer_admin:secret@127.0.0.1:6432/pgbouncer?sslmode=disable",
			poolersetup.RunningAdminDSN(context.Background(), f, dsn))
	})
	t.Run("already on the DSN port", func(t *testing.T) {
		f := systemtest.New(t).On(pid, ok("4242\n"), nil).On("ss -ltnpH", ok(line(6433)), nil)
		assert.Equal(t, dsn, poolersetup.RunningAdminDSN(context.Background(), f, dsn))
	})
	t.Run("nothing listens (first install)", func(t *testing.T) {
		f := systemtest.New(t).On(pid, system.Result{}, &system.ExitError{Code: 1, Stderr: "Error: No such object: basalith-pgbouncer"})
		assert.Equal(t, dsn, poolersetup.RunningAdminDSN(context.Background(), f, dsn))
	})
	t.Run("two ports: doubtful, DSN kept", func(t *testing.T) {
		f := systemtest.New(t).On(pid, ok("4242\n"), nil).On("ss -ltnpH", ok(line(6432)+line(6500)), nil)
		assert.Equal(t, dsn, poolersetup.RunningAdminDSN(context.Background(), f, dsn))
	})
}

// An unknown pool mode is refused before any command.
func TestEnsure_RefusesUnknownMode(t *testing.T) {
	fk := systemtest.New(t)
	c := cfg(6432)
	c.Mode = "statement"
	err := ensureErr(context.Background(), fk, system.Files{Root: t.TempDir()}, c, authPw, adminPw, 998, 997)
	require.EqualError(t, err, "invalid pool mode")
	assert.Empty(t, fk.Lines())
}

// A pass killed between PAUSE and RESUME (SIGKILL) left PgBouncer paused:
// the next pass that finds it running resumes it, after the RELOAD.
func TestEnsure_RunningResumesLeftoverPause(t *testing.T) {
	for _, status := range []string{"running\n", "paused\n"} {
		t.Run(strings.TrimSpace(status), func(t *testing.T) {
			fast(t)
			port := listen(t)
			var order []string
			defer poolersetup.SetReload(func(context.Context, string) error { order = append(order, "reload"); return nil })()
			defer poolersetup.SetResume(func(_ context.Context, dsn string) error {
				assert.Contains(t, dsn, adminPw, "with the password PgBouncer has after the RELOAD")
				order = append(order, "resume")
				return nil
			})()
			fk := systemtest.New(t).
				On("docker image inspect", ok("[]"), nil).
				On("docker inspect", ok(status), nil).
				On("docker inspect -f {{.Config.Image}}", ok(currentImage), nil).
				On("docker unpause", ok(""), nil)
			require.NoError(t, ensure(context.Background(), fk, system.Files{Root: t.TempDir()}, port))
			assert.Equal(t, []string{"reload", "resume"}, order)
		})
	}
}

func TestEnsure_ResumeFailureIsError(t *testing.T) {
	fast(t)
	port := listen(t)
	defer poolersetup.SetReload(func(context.Context, string) error { return nil })()
	defer poolersetup.SetResume(func(context.Context, string) error { return errors.New("RESUME: boom " + adminPw) })()
	fk := systemtest.New(t).
		On("docker image inspect", ok("[]"), nil).
		On("docker inspect", ok("running\n"), nil).
		On("docker inspect -f {{.Config.Image}}", ok(currentImage), nil)
	err := ensure(context.Background(), fk, system.Files{Root: t.TempDir()}, port)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "paused")
	assert.NotContains(t, err.Error(), adminPw)
}

// TestMain: the unit tests have no PgBouncer console; the RESUME sent after
// each RELOAD does nothing unless a test replaces it.
func TestMain(m *testing.M) {
	restore := poolersetup.SetResume(func(context.Context, string) error { return nil })
	code := m.Run()
	restore()
	os.Exit(code)
}
