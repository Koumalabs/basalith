package install

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/acme"
	"github.com/basalith/basalith/internal/config"
	"github.com/basalith/basalith/internal/engine"
	"github.com/basalith/basalith/internal/hostcheck"
	"github.com/basalith/basalith/internal/pgsetup"
	"github.com/basalith/basalith/internal/poolersetup"
	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/system/systemtest"
)

const (
	testDomain   = "db.exemple.com"
	testEmail    = "toi@exemple.com"
	testPassword = "mot-de-passe-admin-tres-long"
	testPublicIP = "203.0.113.10"
	testTSIP     = "100.64.0.10"
	testTSName   = "vps.tail1234.ts.net"
	testRAM      = uint64(8375186227) // 7,8 Go
)

// syncBuffer is a log safe for concurrent use.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

type fakeResolver struct{ a []net.IP }

func (r fakeResolver) LookupIP(_ context.Context, network, _ string) ([]net.IP, error) {
	if network == "ip4" && len(r.a) > 0 {
		return r.a, nil
	}
	return nil, &net.DNSError{Err: "no such host", IsNotFound: true}
}

// poolerCall keeps the arguments received by the fake pooler installation.
type poolerCall struct {
	port, backendPort int
	auth, admin       string
	uid, gid          int
}

type fixture struct {
	t      *testing.T
	pauser pgsetup.Pauser
	root   string
	fake   *systemtest.Fake
	inst   *Installer
	events chan Event
	log    *syncBuffer

	mu          sync.Mutex
	obtained    int
	reachable   int
	bootstraps  []engine.Secrets
	poolerCalls []poolerCall
	// poolerCfgs: the full configuration received by each call.
	poolerCfgs   []poolersetup.Config
	adminCreated []string
	createAdmin  func(email, pw string) error
	// noAdmin: the console database has no account (hasAdmin returns false).
	noAdmin    bool
	poolerHook func(ctx context.Context) error
	// repoints: the Postgres port seen by each call to repoint.
	repoints []int
	// poolerResult is what the fake pooler installation returns.
	poolerResult poolersetup.Result
}

func notFound(name string) error {
	return &exec.Error{Name: name, Err: exec.ErrNotFound}
}

func exitErr(code int, stderr string) error {
	return &system.ExitError{Cmd: "x", Code: code, Stderr: stderr}
}

func out(s string) system.Result { return system.Result{Stdout: []byte(s)} }

// newFixture prepares a blank Ubuntu 24.04 machine (Docker already present),
// a fake runner that answers all the commands of the steps, and
// replacements for what touches the network.
func newFixture(t *testing.T) *fixture {
	t.Helper()
	root := t.TempDir()
	for _, d := range []string{"/etc/systemd/system", "/proc", "/usr/local/bin"} {
		require.NoError(t, os.MkdirAll(filepath.Join(root, d), 0o755))
	}
	require.NoError(t, os.WriteFile(filepath.Join(root, "/etc/os-release"),
		[]byte("NAME=\"Ubuntu\"\nID=ubuntu\nVERSION_ID=\"24.04\"\nVERSION_CODENAME=noble\n"), 0o644))

	fake := systemtest.New(t)
	// General rule first: the last matching rule wins.
	fake.On("systemctl", out(""), nil)
	// Checks (read only).
	fake.On("ss", out(""), nil)
	fake.On("dpkg-query", out(""), nil)
	fake.On("systemctl is-active", out("inactive\n"), exitErr(3, ""))
	fake.On("docker --version", out("Docker version 27.3.1, build ce12230\n"), nil)
	fake.On("docker ps", out(""), nil)
	fake.On("tailscale status", system.Result{}, notFound("tailscale"))
	// Ports SSH.
	fake.On("systemctl show", out(""), nil)
	fake.On("systemctl is-enabled", out("disabled\n"), exitErr(1, ""))
	fake.On("sshd -T", out("port 22\n"), nil)
	// Step 1.
	fake.On("docker version", out("27.3.1\n"), nil)
	fake.On("getent passwd 999", out("basalith-postgres:x:999:985::/nonexistent:/usr/sbin/nologin\n"), nil)
	fake.On("id -u basalith", out("998\n"), nil)
	fake.On("id -u basalith-pgbouncer", out("997\n"), nil)
	// basalith-postgres on uid 999 (free at install time): no --user.
	fake.On("id -u basalith-postgres", out("999\n"), nil)
	fake.On("id -g basalith-postgres", out("985\n"), nil)
	fake.On("getent group basalith", out("basalith:x:998:\n"), nil)
	fake.On("getent group basalith-pgbouncer", out("basalith-pgbouncer:x:997:\n"), nil)
	fake.On("systemd-tmpfiles", out(""), nil)
	// Step 2.
	fake.On("ufw", system.Result{}, notFound("ufw"))
	fake.On("nft", out(""), nil)
	fake.On("systemd-run", out(""), nil)
	// Step 4.
	fake.On("docker inspect -f {{.State.Status}} basalith-postgres", system.Result{}, exitErr(1, "Error: No such object: basalith-postgres"))
	fake.On("docker run", out("0123456789ab\n"), nil)
	// PgBouncer does not exist before step 5.
	fake.On("docker inspect -f {{.State.Status}} basalith-pgbouncer", system.Result{}, exitErr(1, "Error: No such object: basalith-pgbouncer"))
	fake.On("docker inspect -f {{.State.Pid}} basalith-pgbouncer", system.Result{}, exitErr(1, "Error: No such object: basalith-pgbouncer"))
	// The port of a container already there (installation done): the default one.
	fake.On("docker inspect -f {{range .Config.Env}}{{println .}}{{end}} basalith-postgres", out("PGPORT=5432\n"), nil)
	fake.On("docker exec basalith-postgres pg_isready", out("accepting connections\n"), nil)
	// Step 6.
	fake.On(guardDpkg, out("fail2ban ii \npython3-systemd ii \nnftables ii \n"), nil)
	fake.On("systemctl is-active fail2ban", out("active\n"), nil)
	fake.On("fail2ban-client", out(""), nil)

	fx := &fixture{t: t, root: root, fake: fake, events: make(chan Event, 1000), log: &syncBuffer{}}
	files := system.Files{Root: root}
	fx.inst = &Installer{
		Runner: fake,
		Files:  files,
		Host: hostcheck.Host{
			Runner:   fake,
			Files:    files,
			Resolver: fakeResolver{a: []net.IP{net.ParseIP(testPublicIP)}},
			Interfaces: func() ([]net.Addr, error) {
				return []net.Addr{
					&net.IPNet{IP: net.ParseIP("127.0.0.1"), Mask: net.CIDRMask(8, 32)},
					&net.IPNet{IP: net.ParseIP(testPublicIP), Mask: net.CIDRMask(24, 32)},
				}, nil
			},
			Resources: func() (int, uint64, uint64, string, error) {
				return 4, testRAM, 76 << 30, "amd64", nil
			},
			// A dedicated machine: almost all its memory is free.
			MemAvailable: func() (uint64, error) { return testRAM - 200<<20, nil },
		},
		Version: "1.0.0-test",
		Events:  fx.events,
		Log:     fx.log,
	}
	fx.inst.hooks = hooks{
		// No real PgBouncer console in these tests: fx.pauser (nil: none).
		pauser: func(system.Runner, system.Files) pgsetup.Pauser { return fx.pauser },
		obtain: func(_ context.Context, o acme.Options, domain string) ([]byte, []byte, time.Time, error) {
			fx.mu.Lock()
			fx.obtained++
			fx.mu.Unlock()
			return selfSigned(t, domain, time.Now().Add(90*24*time.Hour))
		},
		reachable: func(context.Context, acme.Options, string) error {
			fx.mu.Lock()
			fx.reachable++
			fx.mu.Unlock()
			return nil
		},
		sshProbe: func(int) func(context.Context) error {
			return func(context.Context) error { return nil }
		},
		bootstrap: func(_ context.Context, dsn string, secrets engine.Secrets) error {
			fx.mu.Lock()
			defer fx.mu.Unlock()
			fx.bootstraps = append(fx.bootstraps, secrets)
			return nil
		},
		pooler: func(ctx context.Context, _ system.Runner, _ system.Files, c poolersetup.Config, auth, admin string, uid, gid int) (poolersetup.Result, error) {
			fx.mu.Lock()
			fx.poolerCalls = append(fx.poolerCalls, poolerCall{c.Port, c.BackendPort, auth, admin, uid, gid})
			fx.poolerCfgs = append(fx.poolerCfgs, c)
			hook, res := fx.poolerHook, fx.poolerResult
			fx.mu.Unlock()
			if hook != nil {
				return res, hook(ctx)
			}
			return res, nil
		},
		repoint: func(_ context.Context, cfg config.Config) (int, error) {
			fx.mu.Lock()
			defer fx.mu.Unlock()
			fx.repoints = append(fx.repoints, cfg.BackendPort)
			return 0, nil
		},
		createAdmin: func(_ context.Context, dsn, email, pw string) error {
			fx.mu.Lock()
			fx.adminCreated = append(fx.adminCreated, email)
			hook := fx.createAdmin
			fx.mu.Unlock()
			if hook != nil {
				return hook(email, pw)
			}
			return nil
		},
		hasAdmin: func(context.Context, string) (bool, error) {
			fx.mu.Lock()
			defer fx.mu.Unlock()
			return !fx.noAdmin, nil
		},
		selfBinary: func() ([]byte, error) { return []byte("#!test binary\n"), nil },
		login:      func(context.Context, string) error { return nil },
		getenv: func(k string) string {
			if k == "SUDO_USER" {
				return "admin"
			}
			return ""
		},
	}
	return fx
}

func (fx *fixture) inputs() Inputs {
	return Inputs{Domain: testDomain, Email: testEmail, AdminPassword: testPassword, PoolerPort: 6432}
}

// withTailscale makes Tailscale answer.
func (fx *fixture) withTailscale() {
	fx.fake.On("tailscale status", out(`{"BackendState":"Running","Self":{"DNSName":"`+testTSName+`.","TailscaleIPs":["`+testTSIP+`","fd7a:115c:a1e0::1"]}}`), nil)
}

// markDone writes a state where the given steps are done, as a
// previous version would have left it (choices kept in "inputs"), with
// the settings digest of fx.inputs(): a resume without change skips
// the done steps.
func (fx *fixture) markDone(steps ...int) {
	fx.t.Helper()
	done := map[string]string{}
	for _, n := range steps {
		done[strconv.Itoa(n)] = time.Now().UTC().Format(time.RFC3339)
	}
	fx.writeState(map[string]any{
		"version":        1,
		"inputs":         map[string]any{"domain": testDomain, "email": testEmail, "adminEmail": testEmail, "poolerPort": 6432, "useTailscale": false},
		"done":           done,
		"settingsDigest": fx.settings().Digest(),
	})
}

// writeState writes install-state.json as is.
func (fx *fixture) writeState(v map[string]any) {
	fx.t.Helper()
	data, err := json.Marshal(v)
	require.NoError(fx.t, err)
	require.NoError(fx.t, os.MkdirAll(filepath.Join(fx.root, "/var/lib/basalith"), 0o711))
	require.NoError(fx.t, os.WriteFile(filepath.Join(fx.root, StatePath), data, 0o600))
}

// settings are the settings that fx.inputs() gives on a blank machine.
func (fx *fixture) settings() config.Settings {
	s := config.DefaultSettings()
	s.PublicHost, s.ACMEEmail, s.AdminEmail = testDomain, testEmail, testEmail
	return s
}

// confWith returns a complete basalith.conf: the known secrets, the given
// settings and the extra values.
func confWith(s config.Settings, extra map[string]string) map[string]string {
	vals := map[string]string{}
	for k, v := range knownSecrets {
		vals[k] = v
	}
	s.Put(vals)
	for k, v := range extra {
		vals[k] = v
	}
	return vals
}

// knownSecrets are the secrets of a first run, written by writeConf.
var knownSecrets = map[string]string{
	"BASALITH_POSTGRES_PASSWORD":     "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA",
	"BASALITH_AUTH_PASSWORD":         "BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB",
	"BASALITH_POOLER_ADMIN_PASSWORD": "CCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCC",
	"BASALITH_EXPLORER_PASSWORD":     "DDDDDDDDDDDDDDDDDDDDDDDDDDDDDDDD",
}

// writeConf writes a basalith.conf that contains only these values.
func (fx *fixture) writeConf(values map[string]string) {
	fx.t.Helper()
	data, err := config.FormatFile(values)
	require.NoError(fx.t, err)
	require.NoError(fx.t, os.MkdirAll(filepath.Join(fx.root, "/etc/basalith"), 0o755))
	require.NoError(fx.t, os.WriteFile(filepath.Join(fx.root, config.DefaultFile), data, 0o600))
}

// drain returns the events received so far.
func (fx *fixture) drain() []Event {
	var evs []Event
	for {
		select {
		case e := <-fx.events:
			evs = append(evs, e)
		default:
			return evs
		}
	}
}

func (fx *fixture) conf() map[string]string {
	fx.t.Helper()
	f, err := os.Open(filepath.Join(fx.root, config.DefaultFile))
	require.NoError(fx.t, err)
	defer f.Close()
	m, err := config.ParseFile(f)
	require.NoError(fx.t, err)
	return m
}

func (fx *fixture) state() State {
	fx.t.Helper()
	s, err := Load(fx.inst.Files, StatePath)
	require.NoError(fx.t, err)
	return s
}

func ofKind(evs []Event, k EventKind) []Event {
	var outEv []Event
	for _, e := range evs {
		if e.Kind == k {
			outEv = append(outEv, e)
		}
	}
	return outEv
}

func selfSigned(t *testing.T, domain string, notAfter time.Time) ([]byte, []byte, time.Time, error) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	tpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: domain},
		DNSNames:     []string{domain},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     notAfter,
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	require.NoError(t, err)
	kder, err := x509.MarshalECPrivateKey(key)
	require.NoError(t, err)
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kder}),
		notAfter.UTC().Truncate(time.Second), nil
}
