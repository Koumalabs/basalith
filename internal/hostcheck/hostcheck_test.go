package hostcheck_test

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/basalith/basalith/internal/hostcheck"
	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/system/systemtest"
)

const GiB = 1 << 30

const ram78 uint64 = 8375186227

func out(s string) system.Result { return system.Result{Stdout: []byte(s)} }

var errExit = &system.ExitError{Code: 1}

func osRoot(t *testing.T, fixture string) system.Files {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", fixture))
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	f := system.Files{Root: root}
	if err := f.MkdirAll("/etc", 0o755, "", ""); err != nil {
		t.Fatal(err)
	}
	if err := f.Write("/etc/os-release", b, 0o644, "", ""); err != nil {
		t.Fatal(err)
	}
	return f
}

func res(cores int, ram, free uint64, arch string) func() (int, uint64, uint64, string, error) {
	return func() (int, uint64, uint64, string, error) { return cores, ram, free, arch, nil }
}

func TestSystem_Supported(t *testing.T) {
	for fixture, want := range map[string]string{
		"os-release-ubuntu-24.04": "Ubuntu 24.04 · 4 cores · 7.8 GB RAM · 76 GB free",
		"os-release-ubuntu-26.04": "Ubuntu 26.04 · 4 cores · 7.8 GB RAM · 76 GB free",
		"os-release-debian-12":    "Debian 12 · 4 cores · 7.8 GB RAM · 76 GB free",
		"os-release-debian-13":    "Debian 13 · 4 cores · 7.8 GB RAM · 76 GB free",
	} {
		h := hostcheck.Host{Files: osRoot(t, fixture), Resources: res(4, ram78, 76*GiB, "arm64")}
		r := h.System(context.Background())
		if r.Status != hostcheck.OK || r.Blocking || r.Title != "System" || r.Detail != want {
			t.Errorf("%s: %+v", fixture, r)
		}
	}
	for fixture, want := range map[string]string{
		"os-release-debian-11": "Debian 11 is not supported (Ubuntu 24.04, 26.04, Debian 12, 13)",
		"os-release-centos":    "CentOS Linux 7 is not supported (Ubuntu 24.04, 26.04, Debian 12, 13)",
	} {
		h := hostcheck.Host{Files: osRoot(t, fixture), Resources: res(4, 8*GiB, 76*GiB, "amd64")}
		r := h.System(context.Background())
		if r.Status != hostcheck.Failed || !r.Blocking || r.Detail != want {
			t.Errorf("%s: %+v", fixture, r)
		}
	}
}

func TestSystem_UnreadableOSRelease(t *testing.T) {
	h := hostcheck.Host{Files: system.Files{Root: t.TempDir()}, Resources: res(4, 8*GiB, 76*GiB, "amd64")}
	if r := h.System(context.Background()); r.Status != hostcheck.Failed || !r.Blocking {
		t.Errorf("%+v", r)
	}
}

func TestSystem_Arch(t *testing.T) {
	h := hostcheck.Host{Files: osRoot(t, "os-release-debian-12"), Resources: res(4, 8*GiB, 76*GiB, "riscv64")}
	if r := h.System(context.Background()); r.Status != hostcheck.Failed || !r.Blocking || !strings.Contains(r.Detail, "riscv64") {
		t.Errorf("%+v", r)
	}
}

func TestSystem_Thresholds(t *testing.T) {
	files := osRoot(t, "os-release-ubuntu-24.04")
	cases := []struct {
		name         string
		cores        int
		ram, free    uint64
		blocking     bool
		warn         bool
		detailSubstr string
	}{
		{"ram 768 MiB", 4, 768 << 20, 76 * GiB, true, false, "1 GB of RAM"},
		{"ram 1.5 GiB", 4, 1610612736, 76 * GiB, false, true, "1.5 GB RAM"},
		{"disk 8.99 GiB", 4, 8 * GiB, 9*GiB - 10<<20, true, false, "8.9 GB detected"},
		{"disk 9 GiB (tolerance)", 4, 8 * GiB, 9 * GiB, false, false, "9.0 GB free"},
		{"ram 0.95 GiB (1 GB VPS)", 4, 1020054732, 76 * GiB, false, true, "0.9 GB RAM"},
		{"ram 0.89 GiB", 4, 955630223, 76 * GiB, true, false, "0.8 GB detected"},
		{"0 core", 0, 8 * GiB, 76 * GiB, true, false, "1 core"},
		{"1 core", 1, 8 * GiB, 10 * GiB, false, false, "1 core ·"},
	}
	for _, c := range cases {
		h := hostcheck.Host{Files: files, Resources: res(c.cores, c.ram, c.free, "amd64")}
		r := h.System(context.Background())
		if r.Blocking != c.blocking || (r.Status == hostcheck.Failed) != c.blocking {
			t.Errorf("%s: %+v", c.name, r)
		}
		if got := strings.Contains(r.Detail, "warning"); got != c.warn {
			t.Errorf("%s: warning = %v: %q", c.name, got, r.Detail)
		}
		if !strings.Contains(r.Detail, c.detailSubstr) {
			t.Errorf("%s: %q does not contain %q", c.name, r.Detail, c.detailSubstr)
		}
	}
}

const ssNginx = `LISTEN 0 511 0.0.0.0:80 0.0.0.0:* users:(("nginx",pid=1,fd=6))
LISTEN 0 128 0.0.0.0:22 0.0.0.0:* users:(("sshd",pid=2,fd=3))
LISTEN 0 128 0.0.0.0:2222 0.0.0.0:* users:(("sshd",pid=2,fd=4))
`

func quietHost(t *testing.T) (hostcheck.Host, *systemtest.Fake) {
	t.Helper()
	f := systemtest.New(t)
	f.On("ss -ltnpH", out(""), nil)
	f.On("dpkg-query", system.Result{ExitCode: 1}, errExit)
	f.On("systemctl is-active postgresql", out("inactive\n"), errExit)
	f.On("systemctl is-enabled postgresql", out("disabled\n"), errExit)
	f.On("docker --version", out("Docker version 27.3.1, build ce12230\n"), nil)
	f.On("docker ps", out(""), nil)
	return hostcheck.Host{Runner: f, Files: system.Files{Root: t.TempDir()}}, f
}

// ports: those that Basalith wants, default modules.
var ports = []hostcheck.PortUse{
	{Port: 80, What: hostcheck.WhatLetsEncrypt},
	{Port: 5432, What: hostcheck.WhatPostgres, Owner: "postgres"},
	{Port: 6432, What: hostcheck.WhatPooler, Owner: "pgbouncer"},
	{Port: 7400, What: hostcheck.WhatConsole, Owner: "basalith"},
}

func TestConflicts_OK(t *testing.T) {
	h, _ := quietHost(t)
	r := h.Conflicts(context.Background(), ports, false)
	if r.Status != hostcheck.OK || r.ID != "conflicts" || r.Title != "Ports and Postgres" || r.Detail != "no Postgres, no service on 80, 5432, 6432, 7400" {
		t.Errorf("%+v", r)
	}
}

func TestConflicts_PortBusy(t *testing.T) {
	h, f := quietHost(t)
	f.On("ss -ltnpH", out(ssNginx), nil)
	r := h.Conflicts(context.Background(), ports, false)
	if r.Status != hostcheck.Failed || !r.Blocking {
		t.Fatalf("%+v", r)
	}
	if r.Detail != "nginx is listening on 80, wanted by Let's Encrypt (certificate module)" {
		t.Errorf("detail = %q", r.Detail)
	}
	// Never "stop it": the user's site stays; Basalith moves out of its way.
	if r.Fix != genericLEFix {
		t.Errorf("fix = %q", r.Fix)
	}
	// A configurable port: the fix gives the option that changes it.
	f.On("ss -ltnpH", out(`LISTEN 0 511 0.0.0.0:6432 0.0.0.0:* users:(("nginx",pid=1,fd=6))
`), nil)
	r = h.Conflicts(context.Background(), ports, false)
	if r.Detail != "nginx is listening on 6432, wanted by the pooler" ||
		r.Fix != "Find the program with sudo ss -ltnup. To keep it, choose another port for the pooler (--pooler-port)." {
		t.Errorf("%+v", r)
	}
}

func TestConflicts_OnlyWantedPorts(t *testing.T) {
	h, f := quietHost(t)
	f.On("ss -ltnpH", out(`LISTEN 0 511 0.0.0.0:80 0.0.0.0:* users:(("nginx",pid=1,fd=6))
LISTEN 0 511 *:443 *:* users:(("nginx",pid=1,fd=7))
`), nil)
	if r := h.Conflicts(context.Background(), ports[1:], false); r.Status != hostcheck.OK ||
		r.Detail != "no Postgres, no service on 5432, 6432, 7400" {
		t.Errorf("without 80: %+v", r)
	}
	if r := h.Conflicts(context.Background(), ports, false); r.Status != hostcheck.Failed || !strings.Contains(r.Detail, "nginx is listening on 80") ||
		strings.Contains(r.Detail, "443") {
		t.Errorf("with 80: %+v", r)
	}
}

// ss from Ubuntu 26.04 (iproute2 6.x) pads each line with spaces
// up to the width of the process column (taken from the plan 5 VM).
func TestConflicts_ResumedOwnPortsOK_PaddedSS(t *testing.T) {
	h, f := quietHost(t)
	cgroup(t, h, 10, dockerCgroup)
	f.On("ss -ltnpH", out("LISTEN 0      200        127.0.0.1:5432  0.0.0.0:* users:((\"postgres\",pid=10,fd=7))                    \n"+
		"LISTEN 0      128          0.0.0.0:6432  0.0.0.0:* users:((\"pgbouncer\",pid=11,fd=6))                   \n"+
		"LISTEN 0      4096       127.0.0.1:7400  0.0.0.0:* users:((\"basalith\",pid=12,fd=8))                    \n"), nil)
	if r := h.Conflicts(context.Background(), ports, true); r.Status != hostcheck.OK {
		t.Errorf("resume, lines padded with spaces: %+v", r)
	}
	if r := h.Conflicts(context.Background(), ports, false); !strings.Contains(r.Detail, "Port 5432 is used by postgres.") {
		t.Errorf("the process name must be read despite the spaces: %+v", r)
	}
}

func TestConflicts_ResumedOwnPortsOK(t *testing.T) {
	h, f := quietHost(t)
	cgroup(t, h, 10, dockerCgroup)
	f.On("ss -ltnpH", out(`LISTEN 0 244 127.0.0.1:5432 0.0.0.0:* users:(("postgres",pid=10,fd=3))
LISTEN 0 128 0.0.0.0:6432 0.0.0.0:* users:(("pgbouncer",pid=11,fd=3))
LISTEN 0 128 127.0.0.1:7400 0.0.0.0:* users:(("basalith",pid=12,fd=3))
`), nil)
	if r := h.Conflicts(context.Background(), ports, true); r.Status != hostcheck.OK ||
		r.Detail != "no other Postgres; 80, 5432, 6432, 7400 free or already Basalith's" {
		t.Errorf("resume: %+v", r)
	}
	// Outside resume, the same processes are conflicts.
	if r := h.Conflicts(context.Background(), ports, false); r.Status != hostcheck.Failed || !strings.Contains(r.Detail, "Port 5432 is used by postgres.") {
		t.Errorf("outside resume: %+v", r)
	}
	// On resume, another program on the Postgres port remains a conflict.
	f.On("ss -ltnpH", out(`LISTEN 0 244 127.0.0.1:5432 0.0.0.0:* users:(("nginx",pid=10,fd=3))
`), nil)
	if r := h.Conflicts(context.Background(), ports, true); r.Status != hostcheck.Failed || !strings.Contains(r.Detail, "Port 5432 is used by nginx.") {
		t.Errorf("nginx on resume: %+v", r)
	}
	// Port 80 belongs to no Basalith process.
	f.On("ss -ltnpH", out(`LISTEN 0 244 0.0.0.0:80 0.0.0.0:* users:(("basalith",pid=10,fd=3))
`), nil)
	if r := h.Conflicts(context.Background(), ports, true); r.Status != hostcheck.Failed {
		t.Errorf("80 on resume: %+v", r)
	}
}

func TestConflicts_ForeignContainersIgnored(t *testing.T) {
	h, f := quietHost(t)
	f.On("docker ps", out("other-app\nredis\n"), nil)
	if r := h.Conflicts(context.Background(), ports, false); r.Status != hostcheck.OK {
		t.Errorf("%+v", r)
	}
	for _, l := range f.Lines() {
		if strings.HasPrefix(l, "docker") {
			t.Errorf("Docker command run: %s", l)
		}
	}
}

func TestConflicts_SSHIsNotAConflict(t *testing.T) {
	h, f := quietHost(t)
	f.On("ss -ltnpH", out(`LISTEN 0 128 0.0.0.0:22 0.0.0.0:* users:(("sshd",pid=2,fd=3))
LISTEN 0 128 [::]:2222 [::]:* users:(("sshd",pid=2,fd=4))
`), nil)
	if r := h.Conflicts(context.Background(), ports, false); r.Status != hostcheck.OK {
		t.Errorf("%+v", r)
	}
}

// An apt Postgres is no reason to refuse: Basalith lives next to it on
// another port, and says so.
func TestConflicts_AptPostgresLivesAlongside(t *testing.T) {
	ports5433 := withPostgresPort(5433)
	// Package installed, its Postgres on 127.0.0.1:5432; Basalith set to 5433.
	h, f := quietHost(t)
	f.On("dpkg-query", out("ii  postgresql-client-16\nii  postgresql-16\nii  postgresql-common\n"), nil)
	f.On("ss -ltnpH", out(`LISTEN 0 244 127.0.0.1:5432 0.0.0.0:* users:(("postgres",pid=10,fd=3))
LISTEN 0 244 [::1]:5432 [::]:* users:(("postgres",pid=10,fd=4))
`), nil)
	r := h.Conflicts(context.Background(), ports5433, false)
	if r.Status != hostcheck.OK || r.PostgresPortTaken != nil {
		t.Fatalf("package, other port: %+v", r)
	}
	if !strings.Contains(r.Detail, "A Postgres installed with apt is on port 5432: Basalith uses port 5433.") {
		t.Errorf("info line: %q", r.Detail)
	}
	// Service active, or a non-empty folder: the same information.
	h, f = quietHost(t)
	f.On("systemctl is-active postgresql", out("active\n"), nil)
	if r := h.Conflicts(context.Background(), ports5433, false); r.Status != hostcheck.OK ||
		!strings.Contains(r.Detail, "A Postgres installed with apt is on port 5432: Basalith uses port 5433.") {
		t.Errorf("service: %+v", r)
	}
	h, _ = quietHost(t)
	if err := os.MkdirAll(filepath.Join(h.Files.Root, "var/lib/postgresql/16"), 0o755); err != nil {
		t.Fatal(err)
	}
	if r := h.Conflicts(context.Background(), ports5433, false); r.Status != hostcheck.OK ||
		!strings.Contains(r.Detail, "A Postgres installed with apt is on port 5432: Basalith uses port 5433.") {
		t.Errorf("folder: %+v", r)
	}
	// The port of the apt cluster is read from its configuration.
	h, f = quietHost(t)
	f.On("dpkg-query", out("ii  postgresql-16\n"), nil)
	conf := filepath.Join(h.Files.Root, "etc/postgresql/16/main")
	if err := os.MkdirAll(conf, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(conf, "postgresql.conf"), []byte("listen_addresses = 'localhost'\nport = 5434\t\t# (change requires restart)\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if r := h.Conflicts(context.Background(), ports, false); r.Status != hostcheck.OK ||
		!strings.Contains(r.Detail, "A Postgres installed with apt is on port 5434: Basalith uses port 5432.") {
		t.Errorf("configured port: %+v", r)
	}
	// Without an apt Postgres, no such line.
	h, _ = quietHost(t)
	if r := h.Conflicts(context.Background(), ports, false); strings.Contains(r.Detail, "apt") {
		t.Errorf("no apt Postgres: %+v", r)
	}
}

// A stopped apt Postgres set to Basalith's port, its unit disabled, is not a
// refusal, but the user is told it could no longer start.
func TestConflicts_StoppedAptPostgresOnSamePortWarns(t *testing.T) {
	h, f := quietHost(t)
	f.On("dpkg-query", out("ii  postgresql-16\n"), nil)
	r := h.Conflicts(context.Background(), ports, false)
	if r.Status != hostcheck.OK {
		t.Fatalf("%+v", r)
	}
	want := "A Postgres installed with apt is set to port 5432, the port Basalith uses: it cannot start while Basalith runs. To keep both, choose another port: sudo basalith install --postgres-port 5433"
	if !strings.Contains(r.Detail, want) {
		t.Errorf("detail = %q", r.Detail)
	}
}

// A stopped apt Postgres set to Basalith's port whose unit starts at boot
// would race Basalith's for the port after a restart: the port is taken, as
// when it runs (another port is asked, refused with --yes). On a resume, the
// information line only: Basalith already lives on that port.
func TestConflicts_StoppedAptPostgresEnabledTakesPort(t *testing.T) {
	h, f := quietHost(t)
	f.On("dpkg-query", out("ii  postgresql-16\n"), nil)
	f.On("systemctl is-enabled postgresql", out("enabled\n"), nil)
	r := h.Conflicts(context.Background(), ports, false)
	if r.Status != hostcheck.Failed || !r.Blocking {
		t.Fatalf("%+v", r)
	}
	if r.Detail != "The Postgres installed with apt is configured on port 5432 and starts at boot." {
		t.Errorf("detail = %q", r.Detail)
	}
	if r.Fix != "Choose another port: sudo basalith install --postgres-port 5433" {
		t.Errorf("fix = %q", r.Fix)
	}
	want := &hostcheck.TakenPort{Port: 5432, Program: "the Postgres installed with apt", Free: 5433, Configured: true}
	if !reflect.DeepEqual(r.PostgresPortTaken, want) {
		t.Errorf("taken = %+v", r.PostgresPortTaken)
	}
	if q := hostcheck.PostgresPortQuestion(*r.PostgresPortTaken); q != "The Postgres installed with apt is configured on port 5432 and starts at boot. Postgres port for Basalith [5433]:" {
		t.Errorf("question = %q", q)
	}
	if r := h.Conflicts(context.Background(), ports, true); r.Status != hostcheck.OK ||
		!strings.Contains(r.Detail, "A Postgres installed with apt is set to port 5432, the port Basalith uses") {
		t.Errorf("resumed: %+v", r)
	}
}

// Basalith's Postgres port taken on 127.0.0.1 or on all addresses: refusal
// with the exact texts, and the next free port to suggest.
func TestConflicts_PostgresPortTaken(t *testing.T) {
	for _, addr := range []string{"127.0.0.1:5432", "0.0.0.0:5432", "*:5432"} {
		h, f := quietHost(t)
		f.On("dpkg-query", out("ii  postgresql-16\n"), nil)
		f.On("ss -ltnpH", out(`LISTEN 0 244 `+addr+` 0.0.0.0:* users:(("postgres",pid=10,fd=3))
`), nil)
		r := h.Conflicts(context.Background(), ports, false)
		if r.Status != hostcheck.Failed || !r.Blocking {
			t.Fatalf("%s: %+v", addr, r)
		}
		if r.Detail != "Port 5432 is used by postgres." {
			t.Errorf("%s: detail = %q", addr, r.Detail)
		}
		if r.Fix != "Choose another port: sudo basalith install --postgres-port 5433" {
			t.Errorf("%s: fix = %q", addr, r.Fix)
		}
		if !reflect.DeepEqual(r.PostgresPortTaken, &hostcheck.TakenPort{Port: 5432, Program: "postgres", Free: 5433}) {
			t.Errorf("%s: taken = %+v", addr, r.PostgresPortTaken)
		}
	}
	// The suggestion skips the busy ports and the other ports of Basalith.
	h, f := quietHost(t)
	f.On("ss -ltnpH", out(`LISTEN 0 244 127.0.0.1:6431 0.0.0.0:* users:(("postgres",pid=10,fd=3))
LISTEN 0 244 [::1]:6433 [::]:* users:(("other",pid=11,fd=3))
`), nil)
	own := []hostcheck.PortUse{
		{Port: 6431, What: hostcheck.WhatPostgres, Owner: "postgres"},
		{Port: 6432, What: hostcheck.WhatPooler, Owner: "pgbouncer"},
	}
	r := h.Conflicts(context.Background(), own, false)
	if r.PostgresPortTaken == nil || r.PostgresPortTaken.Free != 6434 ||
		r.Fix != "Choose another port: sudo basalith install --postgres-port 6434" {
		t.Errorf("suggestion: %+v", r)
	}
	// Unknown program.
	h, f = quietHost(t)
	f.On("ss -ltnpH", out("LISTEN 0 244 127.0.0.1:5432 0.0.0.0:*\n"), nil)
	if r := h.Conflicts(context.Background(), ports, false); r.Detail != "Port 5432 is used by a program." {
		t.Errorf("unknown program: %+v", r)
	}
	// Another address does not prevent Basalith from binding 127.0.0.1.
	h, f = quietHost(t)
	f.On("ss -ltnpH", out(`LISTEN 0 244 192.168.1.5:5432 0.0.0.0:* users:(("postgres",pid=10,fd=3))
LISTEN 0 244 [::1]:5432 [::]:* users:(("postgres",pid=10,fd=4))
`), nil)
	if r := h.Conflicts(context.Background(), ports, false); r.Status != hostcheck.OK || r.PostgresPortTaken != nil {
		t.Errorf("other addresses: %+v", r)
	}
}

// No text of the check asks to remove a package.
func TestConflicts_NeverAdvisesPurge(t *testing.T) {
	h, f := quietHost(t)
	f.On("dpkg-query", out("ii  postgresql-16\n"), nil)
	f.On("systemctl is-active postgresql", out("active\n"), nil)
	f.On("ss -ltnpH", out(`LISTEN 0 244 127.0.0.1:5432 0.0.0.0:* users:(("postgres",pid=10,fd=3))
`), nil)
	for _, p := range [][]hostcheck.PortUse{ports, withPostgresPort(5433)} {
		r := h.Conflicts(context.Background(), p, false)
		for _, s := range []string{r.Detail, r.Fix} {
			if strings.Contains(s, "purge") || strings.Contains(s, "apt-get") || strings.Contains(s, "remove") {
				t.Errorf("%q", s)
			}
		}
	}
}

// withPostgresPort returns ports with another Postgres port.
func withPostgresPort(n int) []hostcheck.PortUse {
	out := append([]hostcheck.PortUse(nil), ports...)
	for i := range out {
		if out[i].What == hostcheck.WhatPostgres {
			out[i].Port = n
		}
	}
	return out
}

func TestDocker(t *testing.T) {
	cases := []struct {
		name     string
		res      system.Result
		err      error
		status   hostcheck.Status
		blocking bool
		detail   string
	}{
		{"absent", system.Result{}, errors.New("exec: docker: not found"), hostcheck.OK, false, "Docker is not installed: I will install it"},
		{"127", system.Result{ExitCode: 127}, &system.ExitError{Code: 127}, hostcheck.OK, false, "Docker is not installed: I will install it"},
		{"27", out("Docker version 27.3.1, build ce12230\n"), nil, hostcheck.OK, false, "Docker 27.3.1 is installed"},
		{"24", out("Docker version 24.0.7, build afdd53b\n"), nil, hostcheck.OK, false, "Docker 24.0.7 is installed"},
		{"20", out("Docker version 20.10.24, build 297e128\n"), nil, hostcheck.Failed, true, "Docker 20.10.24 is installed; Basalith needs version 24 or later"},
	}
	for _, c := range cases {
		f := systemtest.New(t).On("docker --version", c.res, c.err)
		r := hostcheck.Host{Runner: f}.Docker(context.Background())
		if r.Status != c.status || r.Blocking != c.blocking || r.Detail != c.detail || r.Title != "Docker" {
			t.Errorf("%s: %+v", c.name, r)
		}
		if c.status == hostcheck.Failed && r.Fix != "Install Docker 24 or later from Docker's repository (https://docs.docker.com/engine/install/), then press Enter." {
			t.Errorf("%s: fix = %q", c.name, r.Fix)
		}
	}
}

type fakeResolver struct {
	a, aaaa []net.IP
	err     error
}

func (f fakeResolver) LookupIP(_ context.Context, network, host string) ([]net.IP, error) {
	var l []net.IP
	if network == "ip4" {
		l = f.a
	} else {
		l = f.aaaa
	}
	if len(l) == 0 {
		if f.err != nil {
			return nil, f.err
		}
		return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
	}
	return l, nil
}

func ifaces(cidrs ...string) func() ([]net.Addr, error) {
	return func() ([]net.Addr, error) {
		var out []net.Addr
		for _, c := range cidrs {
			ip, n, err := net.ParseCIDR(c)
			if err != nil {
				return nil, err
			}
			n.IP = ip
			out = append(out, n)
		}
		return out, nil
	}
}

func dnsHost(a, aaaa []net.IP) hostcheck.Host {
	return hostcheck.Host{
		Resolver:   fakeResolver{a: a, aaaa: aaaa},
		Interfaces: ifaces("127.0.0.1/8", "203.0.113.10/24", "10.0.0.5/24", "2001:db8::10/64"),
	}
}

func ips(s ...string) []net.IP {
	var out []net.IP
	for _, x := range s {
		out = append(out, net.ParseIP(x))
	}
	return out
}

func TestCheckDNS_OK(t *testing.T) {
	r := dnsHost(ips("203.0.113.10"), nil).DNS(context.Background(), "db.exemple.com")
	if r.Status != hostcheck.OK || r.Detail != "db.exemple.com → 203.0.113.10" {
		t.Errorf("%+v", r)
	}
	r = dnsHost(ips("203.0.113.10"), ips("2001:db8::10")).DNS(context.Background(), "db.exemple.com")
	if r.Status != hostcheck.OK {
		t.Errorf("A + AAAA: %+v", r)
	}
}

func TestCheckDNS_Missing(t *testing.T) {
	r := dnsHost(nil, nil).DNS(context.Background(), "db.exemple.com")
	if r.Status != hostcheck.Failed || !r.Blocking || !strings.Contains(r.Fix, "A  db.exemple.com → 203.0.113.10") {
		t.Errorf("%+v", r)
	}
	// AAAA alone: at least one A is needed.
	r = dnsHost(nil, ips("2001:db8::10")).DNS(context.Background(), "db.exemple.com")
	if r.Status != hostcheck.Failed {
		t.Errorf("AAAA alone: %+v", r)
	}
}

func TestCheckDNS_WrongIP(t *testing.T) {
	r := dnsHost(ips("198.51.100.7"), nil).DNS(context.Background(), "db.exemple.com")
	if r.Status != hostcheck.Failed || !strings.Contains(r.Detail, "198.51.100.7") || !strings.Contains(r.Detail, "203.0.113.10") {
		t.Errorf("%+v", r)
	}
	r = dnsHost(ips("203.0.113.10"), ips("2001:db8::99")).DNS(context.Background(), "db.exemple.com")
	if r.Status != hostcheck.Failed || !strings.Contains(r.Detail, "AAAA") {
		t.Errorf("AAAA: %+v", r)
	}
}

func TestCheckDNS_Cloudflare(t *testing.T) {
	r := dnsHost(ips("104.16.1.1"), nil).DNS(context.Background(), "db.exemple.com")
	if r.Status != hostcheck.Failed || !r.Blocking ||
		r.Detail != "db.exemple.com goes through the Cloudflare proxy (orange cloud)" ||
		r.Fix != "Switch the record to \"DNS only\" (grey cloud), then press Enter." {
		t.Errorf("%+v", r)
	}
	r = dnsHost(ips("203.0.113.10"), ips("2606:4700::1")).DNS(context.Background(), "db.exemple.com")
	if r.Status != hostcheck.Failed || !strings.Contains(r.Detail, "Cloudflare") {
		t.Errorf("IPv6: %+v", r)
	}
}

func TestCheckDNS_LookupErrorAndNoPublicIP(t *testing.T) {
	h := dnsHost(nil, nil)
	h.Resolver = fakeResolver{err: errors.New("timeout")}
	if r := h.DNS(context.Background(), "db.exemple.com"); r.Status != hostcheck.Failed || !strings.Contains(r.Detail, "timeout") {
		t.Errorf("%+v", r)
	}
	h = dnsHost(ips("203.0.113.10"), nil)
	h.Interfaces = ifaces("10.0.0.5/24")
	r := h.DNS(context.Background(), "db.exemple.com")
	if r.Status != hostcheck.OK || r.Blocking {
		t.Errorf("%+v", r)
	}
}

// The hard-coded ranges must stay identical to the copies in testdata/.
func TestCloudflareRangesMatchTestdata(t *testing.T) {
	src, err := os.ReadFile("dns.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"cloudflare-ips-v4.txt", "cloudflare-ips-v6.txt"} {
		b, err := os.ReadFile(filepath.Join("testdata", f))
		if err != nil {
			t.Fatal(err)
		}
		for _, l := range strings.Fields(string(b)) {
			if !strings.Contains(string(src), `"`+l+`"`) {
				t.Errorf("%s: %s missing from dns.go", f, l)
			}
		}
		if got, want := len(regexp.MustCompile(`"[0-9a-f:.]+/\d+"`).FindAllString(string(src), -1)), 22; got != want {
			t.Errorf("dns.go contains %d ranges, expected %d", got, want)
		}
	}
}

func TestPublicIPs_FiltersPrivate(t *testing.T) {
	addrs, _ := ifaces("127.0.0.1/8", "10.1.2.3/24", "172.16.0.4/12", "192.168.1.2/24", "100.64.0.9/10",
		"169.254.1.1/16", "203.0.113.10/24", "fe80::1/64", "fd7a:115c:a1e0::1/48", "fd00::1/64", "::1/128",
		"2001:db8::10/64")()
	addrs = append(addrs, &net.IPAddr{IP: net.ParseIP("198.51.100.1")})
	var got []string
	for _, ip := range hostcheck.PublicIPs(addrs) {
		got = append(got, ip.String())
	}
	want := []string{"203.0.113.10", "2001:db8::10", "198.51.100.1"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

// procs creates /proc/<pid>/exe links under Root.
func procs(t *testing.T, exes map[int]string) system.Files {
	t.Helper()
	root := t.TempDir()
	for pid, exe := range exes {
		dir := filepath.Join(root, "proc", strconv.Itoa(pid))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(exe, filepath.Join(dir, "exe")); err != nil {
			t.Fatal(err)
		}
	}
	return system.Files{Root: root}
}

// sshBase prepares a Fake: ss returns ssOut, ssh has MainPID mainPID (empty:
// unknown unit), ssh.socket is inactive and disabled, sshd -T fails.
// The tests then specify what changes (the last rule wins).
func sshBase(t *testing.T, ssOut, mainPID string) *systemtest.Fake {
	t.Helper()
	f := systemtest.New(t)
	f.On("ss -ltnpH", out(ssOut), nil)
	if mainPID == "" {
		f.On("systemctl show ssh -p MainPID", system.Result{}, errExit)
	} else {
		f.On("systemctl show ssh -p MainPID", out(mainPID+"\n"), nil)
	}
	f.On("systemctl show sshd -p MainPID", system.Result{}, errExit)
	f.On("systemctl is-active ssh.socket", out("inactive\n"), errExit)
	f.On("systemctl is-enabled ssh.socket", out("disabled\n"), errExit)
	f.On("sshd -T", system.Result{}, errExit)
	return f
}

func socketActive(f *systemtest.Fake, listen string) {
	f.On("systemctl is-active ssh.socket", out("active\n"), nil)
	if listen == "" {
		f.On("systemctl show ssh.socket", system.Result{}, errExit)
	} else {
		f.On("systemctl show ssh.socket", out(listen), nil)
	}
}

func sshPorts(t *testing.T, f *systemtest.Fake, files system.Files) []int {
	t.Helper()
	got, err := hostcheck.SSHPorts(context.Background(), f, files)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestSSHPorts_SocketActivated(t *testing.T) {
	f := sshBase(t, `LISTEN 0 4096 *:2222 *:* users:(("systemd",pid=1,fd=50))
LISTEN 0 4096 *:9999 *:* users:(("systemd",pid=1,fd=51))
LISTEN 0 511 0.0.0.0:80 0.0.0.0:* users:(("nginx",pid=3,fd=6))
`, "0")
	socketActive(f, "Listen=[::]:2222 (Stream)\nListen=0.0.0.0:2222 (Stream)\n")
	if got := sshPorts(t, f, procs(t, nil)); !reflect.DeepEqual(got, []int{2222}) {
		t.Errorf("got %v", got)
	}
}

func TestSSHPorts_SocketActivatedExeUnreadable(t *testing.T) {
	// ss sees an sshd (pid 812) on 2222, but /proc/812/exe is unreadable:
	// ssh.socket is enough, and sshd -T (which would say 22) is not consulted.
	f := sshBase(t, `LISTEN 0 128 *:2222 *:* users:(("sshd",pid=812,fd=3))
`, "812")
	socketActive(f, "Listen=[::]:2222 (Stream)\n")
	if got := sshPorts(t, f, procs(t, nil)); !reflect.DeepEqual(got, []int{2222}) {
		t.Errorf("got %v", got)
	}
	for _, l := range f.Lines() {
		if strings.HasPrefix(l, "sshd -T") {
			t.Error("sshd -T must not be consulted")
		}
	}
	// ssh.socket only enabled (not active).
	f = sshBase(t, "", "")
	f.On("systemctl is-enabled ssh.socket", out("enabled\n"), nil)
	f.On("systemctl show ssh.socket", out("Listen=[::]:2222 (Stream)\n"), nil)
	if got := sshPorts(t, f, procs(t, nil)); !reflect.DeepEqual(got, []int{2222}) {
		t.Errorf("enabled: %v", got)
	}
}

func TestSSHPorts_SocketListenFailsFallsToSshdT(t *testing.T) {
	f := sshBase(t, "", "")
	socketActive(f, "")
	f.On("sshd -T", out("port 2200\n"), nil)
	if got := sshPorts(t, f, procs(t, nil)); !reflect.DeepEqual(got, []int{2200}) {
		t.Errorf("got %v", got)
	}
}

func TestSSHPorts_CombinedSshdAndSystemdLine(t *testing.T) {
	f := sshBase(t, `LISTEN 0 128 *:2222 *:* users:(("sshd",pid=812,fd=3),("systemd",pid=1,fd=7))
`, "812")
	socketActive(f, "Listen=[::]:2222 (Stream)\n")
	if got := sshPorts(t, f, procs(t, map[int]string{812: "/usr/sbin/sshd"})); !reflect.DeepEqual(got, []int{2222}) {
		t.Errorf("got %v", got)
	}
	// Without the ssh.socket test, the line alone is trustworthy.
	f = sshBase(t, `LISTEN 0 128 *:2222 *:* users:(("sshd",pid=812,fd=3),("systemd",pid=1,fd=7))
`, "812")
	f.On("systemctl show ssh.socket", out("Listen=[::]:2222 (Stream)\n"), nil)
	if got := sshPorts(t, f, procs(t, map[int]string{812: "/usr/sbin/sshd"})); !reflect.DeepEqual(got, []int{2222}) {
		t.Errorf("combined line: %v", got)
	}
}

func TestSSHPorts_UnionKeepsPortOfUntrustedSocket(t *testing.T) {
	// Two sshd ports; pid 813 is transiently different from MainPID,
	// so the 2222 socket is not trusted. sshd -T lists both.
	f := sshBase(t, `LISTEN 0 128 0.0.0.0:22 0.0.0.0:* users:(("sshd",pid=812,fd=3))
LISTEN 0 128 0.0.0.0:2222 0.0.0.0:* users:(("sshd",pid=813,fd=4))
`, "812")
	f.On("sshd -T", out("port 22\nport 2222\n"), nil)
	if got := sshPorts(t, f, procs(t, map[int]string{812: "/usr/sbin/sshd"})); !reflect.DeepEqual(got, []int{22, 2222}) {
		t.Errorf("got %v", got)
	}
}

func TestSSHPorts_SshdAndFallbacks(t *testing.T) {
	f := sshBase(t, ssNginx, "2")
	f.On("systemctl show ssh.socket", out(""), nil)
	if got := sshPorts(t, f, procs(t, map[int]string{2: "/usr/sbin/sshd"})); !reflect.DeepEqual(got, []int{22, 2222}) {
		t.Errorf("sshd: %v", got)
	}

	f = sshBase(t, "", "")
	f.On("sshd -T", out("port 2200\nlistenaddress 0.0.0.0\n"), nil)
	if got := sshPorts(t, f, procs(t, nil)); !reflect.DeepEqual(got, []int{2200}) {
		t.Errorf("sshd -T: %v", got)
	}

	f = sshBase(t, "", "")
	f.On("ss -ltnpH", system.Result{}, errExit)
	if got := sshPorts(t, f, procs(t, nil)); !reflect.DeepEqual(got, []int{22}) {
		t.Errorf("default: %v", got)
	}
}

func TestTailscale_Parse(t *testing.T) {
	b, err := os.ReadFile("testdata/tailscale-status.json")
	if err != nil {
		t.Fatal(err)
	}
	f := systemtest.New(t).On("tailscale status --json", system.Result{Stdout: b}, nil)
	ip, name, ok := hostcheck.Tailscale(context.Background(), f)
	if !ok || ip != "100.101.102.103" || name != "vps-1.tail1234.ts.net" {
		t.Errorf("got %q %q %v", ip, name, ok)
	}
	f = systemtest.New(t).On("tailscale", system.Result{}, errors.New("not found"))
	if _, _, ok := hostcheck.Tailscale(context.Background(), f); ok {
		t.Error("absent: ok expected false")
	}
	f = systemtest.New(t).On("tailscale", out(`{"BackendState":"Stopped","Self":{}}`), nil)
	if _, _, ok := hostcheck.Tailscale(context.Background(), f); ok {
		t.Error("stopped: ok expected false")
	}
}

// All the checks are read-only: command allowlist.
func TestChecksAreReadOnly(t *testing.T) {
	f := systemtest.New(t)
	f.On("ss", out(ssNginx), nil)
	f.On("dpkg-query", out("postgresql-16\n"), nil)
	f.On("systemctl", out("active\n"), nil)
	f.On("docker", out("Docker version 27.0.0, build x\nredis\n"), nil)
	f.On("tailscale", out("{}"), nil)
	f.On("sshd", out("port 22\n"), nil)
	h := hostcheck.Host{Runner: f, Files: osRoot(t, "os-release-debian-12"), Resources: res(4, 8*GiB, 76*GiB, "amd64"),
		Resolver: fakeResolver{}, Interfaces: ifaces("203.0.113.10/24")}
	ctx := context.Background()
	h.System(ctx)
	h.Conflicts(ctx, ports, false)
	h.Docker(ctx)
	h.DNS(ctx, "db.exemple.com")
	_, _ = hostcheck.SSHPorts(ctx, f, system.Files{Root: t.TempDir()})
	hostcheck.Tailscale(ctx, f)

	allowed := []string{"ss -ltnpH", "dpkg-query -W", "systemctl is-active", "systemctl is-enabled", "systemctl show", "docker ps", "docker --version", "tailscale status", "sshd -T"}
	for _, l := range f.Lines() {
		okLine := false
		for _, a := range allowed {
			if strings.HasPrefix(l, a) {
				okLine = true
			}
		}
		if !okLine {
			t.Errorf("command outside the allowlist: %s", l)
		}
	}
}

func TestCheckDNS_NAT(t *testing.T) {
	nat := func(a []net.IP) hostcheck.Host {
		h := dnsHost(a, nil)
		h.Interfaces = ifaces("10.0.0.5/24", "100.64.1.2/10")
		return h
	}
	r := nat(ips("198.51.100.7")).DNS(context.Background(), "db.exemple.com")
	want := "db.exemple.com → 198.51.100.7 · public address not visible on this server (NAT): the port 80 test will confirm it"
	if r.Status != hostcheck.OK || r.Blocking || r.Detail != want {
		t.Errorf("%+v", r)
	}
	r = nat(nil).DNS(context.Background(), "db.exemple.com")
	if r.Status != hostcheck.Failed || !strings.Contains(r.Fix, "A  db.exemple.com → <public IP of your server>") {
		t.Errorf("without A: %+v", r)
	}
	if r = nat(ips("104.16.1.1")).DNS(context.Background(), "db.exemple.com"); r.Status != hostcheck.Failed || !strings.Contains(r.Detail, "Cloudflare") {
		t.Errorf("Cloudflare: %+v", r)
	}
	if r = nat(ips("10.9.9.9")).DNS(context.Background(), "db.exemple.com"); r.Status != hostcheck.Failed {
		t.Errorf("private A: %+v", r)
	}
}

// blockingRunner only returns when its context is done.
type blockingRunner struct{ block string }

func (b blockingRunner) Run(ctx context.Context, c system.Cmd) (system.Result, error) {
	if c.Name == b.block {
		<-ctx.Done()
		return system.Result{}, ctx.Err()
	}
	return system.Result{}, nil
}

type blockingResolver struct{}

func (blockingResolver) LookupIP(ctx context.Context, _, _ string) ([]net.IP, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestTimeouts(t *testing.T) {
	defer hostcheck.SetTimeouts(30*time.Millisecond, 30*time.Millisecond)()
	ctx := context.Background()

	r := hostcheck.Host{Runner: blockingRunner{"docker"}}.Docker(ctx)
	if r.Status != hostcheck.Failed || !r.Blocking || !strings.Contains(r.Detail, "docker is not responding") {
		t.Errorf("docker: %+v", r)
	}
	for _, cmd := range []string{"ss", "dpkg-query", "systemctl"} {
		r = hostcheck.Host{Runner: blockingRunner{cmd}, Files: system.Files{Root: t.TempDir()}}.Conflicts(ctx, ports, false)
		if r.Status != hostcheck.Failed || !r.Blocking || !strings.Contains(r.Detail, cmd+" is not responding") {
			t.Errorf("%s: %+v", cmd, r)
		}
	}
	h := hostcheck.Host{Resolver: blockingResolver{}, Interfaces: ifaces("203.0.113.10/24")}
	if r = h.DNS(ctx, "db.exemple.com"); r.Status != hostcheck.Failed || !strings.Contains(r.Detail, "is not responding") {
		t.Errorf("dns: %+v", r)
	}
	// SSHPorts and Tailscale do not stay hung.
	if got, _ := hostcheck.SSHPorts(ctx, blockingRunner{"ss"}, system.Files{Root: t.TempDir()}); !reflect.DeepEqual(got, []int{22}) {
		t.Errorf("ssh: %v", got)
	}
	if _, _, ok := hostcheck.Tailscale(ctx, blockingRunner{"tailscale"}); ok {
		t.Error("tailscale: ok expected false")
	}
}

func TestSSHPorts_DoesNotTrustProcessName(t *testing.T) {
	f := systemtest.New(t)
	f.On("ss -ltnpH", out(`LISTEN 0 128 0.0.0.0:22 0.0.0.0:* users:(("sshd",pid=100,fd=3))
LISTEN 0 128 0.0.0.0:8443 0.0.0.0:* users:(("sshd",pid=999,fd=3))
LISTEN 0 128 0.0.0.0:7777 0.0.0.0:* users:(("systemd",pid=555,fd=3))
`), nil)
	f.On("systemctl show ssh -p MainPID --value", out("100\n"), nil)
	f.On("systemctl show sshd -p MainPID --value", system.Result{}, errExit)
	f.On("systemctl show ssh.socket", out("Listen=[::]:2222 (Stream)\n"), nil)
	f.On("systemctl is-", out("inactive\n"), errExit)
	f.On("sshd -T", out("port 22\n"), nil)
	if got, _ := hostcheck.SSHPorts(context.Background(), f, procs(t, map[int]string{100: "/usr/sbin/sshd"})); !reflect.DeepEqual(got, []int{22}) {
		t.Errorf("got %v", got)
	}
	// No PID recognized: fall back on sshd -T, never on names.
	f = systemtest.New(t)
	f.On("ss -ltnpH", out(`LISTEN 0 128 0.0.0.0:8443 0.0.0.0:* users:(("sshd",pid=999,fd=3))
`), nil)
	f.On("systemctl show", out("0\n"), nil)
	f.On("systemctl is-", out("inactive\n"), errExit)
	f.On("sshd -T", out("port 2200\n"), nil)
	if got, _ := hostcheck.SSHPorts(context.Background(), f, procs(t, nil)); !reflect.DeepEqual(got, []int{2200}) {
		t.Errorf("fallback: %v", got)
	}
}

// The fix never carries the program name: an unsafe one cannot reach a command.
const genericLEFix = "Find the program with sudo ss -ltnup. Let's Encrypt needs port 80 for the certificate: to keep your program on it, install without a domain (leave out --domain), or without the certificate module (--without certificate) with your own certificate (--cert, --key)."

func TestConflicts_UnsafeNamesGetGenericFix(t *testing.T) {
	h, f := quietHost(t)
	f.On("ss -ltnpH", out(`LISTEN 0 1 0.0.0.0:80 0.0.0.0:* users:(("x;rm -rf $(id)",pid=1,fd=6))
`), nil)
	r := h.Conflicts(context.Background(), ports, false)
	if r.Status != hostcheck.Failed || r.Fix != genericLEFix {
		t.Errorf("%+v", r)
	}
}

func TestSSHPorts_ForgedProcessName(t *testing.T) {
	// Real sshd: pid 812, port 22. The following sockets belong to a
	// process 999 whose name imitates a tuple to pass for 812.
	// A: name `x",pid=812),("`. B: name `x",pid=812,fd=3),("`.
	forged := `LISTEN 0 128 0.0.0.0:22 0.0.0.0:* users:(("sshd",pid=812,fd=3))
LISTEN 0 128 0.0.0.0:9000 0.0.0.0:* users:(("x",pid=812),("",pid=999,fd=3))
LISTEN 0 128 0.0.0.0:9001 0.0.0.0:* users:(("x",pid=812,fd=3),("",pid=999,fd=3))
`
	mk := func() *systemtest.Fake {
		f := systemtest.New(t)
		f.On("ss -ltnpH", out(forged), nil)
		f.On("systemctl show ssh -p MainPID --value", out("812\n"), nil)
		f.On("systemctl show sshd -p MainPID --value", system.Result{}, errExit)
		f.On("systemctl show ssh.socket", out(""), nil)
		f.On("systemctl is-", out("inactive\n"), errExit)
		f.On("sshd -T", out("port 22\n"), nil)
		return f
	}
	exes := map[int]string{812: "/usr/sbin/sshd", 999: "/tmp/evil"}
	if got, _ := hostcheck.SSHPorts(context.Background(), mk(), procs(t, exes)); !reflect.DeepEqual(got, []int{22}) {
		t.Errorf("forged name: %v", got)
	}
	// The real pid matches, but /proc/812/exe is not sshd: no
	// trust, fall back on sshd -T.
	f := mk()
	f.On("sshd -T", out("port 2200\n"), nil)
	if got, _ := hostcheck.SSHPorts(context.Background(), f, procs(t, map[int]string{812: "/usr/bin/nc"})); !reflect.DeepEqual(got, []int{2200}) {
		t.Errorf("exe not sshd: %v", got)
	}
	// unreadable exe: no trust either.
	if got, _ := hostcheck.SSHPorts(context.Background(), f, procs(t, nil)); !reflect.DeepEqual(got, []int{2200}) {
		t.Errorf("unreadable exe: %v", got)
	}
}

func TestConflicts_ForgedLineStillCountsThePort(t *testing.T) {
	h, f := quietHost(t)
	f.On("ss -ltnpH", out(`LISTEN 0 1 0.0.0.0:80 0.0.0.0:* users:(("x",pid=1,fd=3),("(\"",pid=2,fd=3))
`), nil)
	if r := h.Conflicts(context.Background(), ports, false); r.Status != hostcheck.Failed {
		t.Errorf("%+v", r)
	}
}

func TestSafeNameStartsAlphanumeric(t *testing.T) {
	for _, name := range []string{"--user", "-f", ".hidden", "@x"} {
		h, f := quietHost(t)
		f.On("ss -ltnpH", out(`LISTEN 0 1 0.0.0.0:80 0.0.0.0:* users:(("`+name+`",pid=1,fd=6))
`), nil)
		r := h.Conflicts(context.Background(), ports, false)
		if r.Fix != genericLEFix {
			t.Errorf("%s: %q", name, r.Fix)
		}
	}
}

func TestConflicts_HeldPostgresPackage(t *testing.T) {
	h, f := quietHost(t)
	f.On("dpkg-query", out("hi  postgresql-16\n"), nil)
	if r := h.Conflicts(context.Background(), withPostgresPort(5433), false); r.Status != hostcheck.OK || !strings.Contains(r.Detail, "installed with apt") {
		t.Errorf("%+v", r)
	}
	f.On("dpkg-query", out("rc  postgresql-16\nii  postgresql-client-16\n"), nil)
	if r := h.Conflicts(context.Background(), ports, false); r.Status != hostcheck.OK || strings.Contains(r.Detail, "apt") {
		t.Errorf("removed/client: %+v", r)
	}
}

func TestCheckDNS_NATWithPublicIPv6(t *testing.T) {
	mk := func(aaaa []net.IP) hostcheck.Host {
		h := dnsHost(ips("198.51.100.7"), aaaa)
		h.Interfaces = ifaces("10.0.0.5/24", "2001:db8::10/64")
		return h
	}
	if r := mk(ips("2001:db8::10")).DNS(context.Background(), "db.exemple.com"); r.Status != hostcheck.OK || !strings.Contains(r.Detail, "NAT") {
		t.Errorf("correct AAAA: %+v", r)
	}
	r := mk(ips("2001:db8::99")).DNS(context.Background(), "db.exemple.com")
	if r.Status != hostcheck.Failed || !strings.Contains(r.Detail, "AAAA") {
		t.Errorf("wrong AAAA: %+v", r)
	}
}

func TestConflicts_SSErrorIsQuoted(t *testing.T) {
	h, f := quietHost(t)
	f.On("ss -ltnpH", system.Result{}, errors.New("boom\x1b[31m rouge"))
	r := h.Conflicts(context.Background(), ports, false)
	if r.Status != hostcheck.Failed || !r.Blocking || strings.ContainsRune(r.Detail, 0x1b) || !strings.Contains(r.Detail, `\x1b`) {
		t.Errorf("%+v", r)
	}
}

// An account that has uid 999 (dnsmasq of docker.io, ollama...) is not a
// conflict: basalith-postgres takes another uid (units.PostgresAccountUID).
// The check does not even look, and never suggests userdel.
func TestConflicts_PostgresUIDHeldIsNotAConflict(t *testing.T) {
	h, f := quietHost(t)
	f.On("getent passwd 999", out("dnsmasq:x:999:65534::/var/lib/misc:/usr/sbin/nologin\n"), nil)
	r := h.Conflicts(context.Background(), ports, false)
	if r.Status != hostcheck.OK {
		t.Fatalf("%+v", r)
	}
	for _, l := range f.Lines() {
		if strings.HasPrefix(l, "getent passwd") {
			t.Errorf("uid 999 is not checked any more: %s", l)
		}
	}
	if strings.Contains(r.Detail+r.Fix, "userdel") {
		t.Errorf("%+v", r)
	}
}

func TestDocker_AbsentAnnounced(t *testing.T) {
	f := systemtest.New(t).On("docker --version", system.Result{}, errors.New("exec: docker: not found"))
	r := hostcheck.Host{Runner: f}.Docker(context.Background())
	if r.Status != hostcheck.OK || r.Blocking || r.Detail != "Docker is not installed: I will install it" {
		t.Errorf("%+v", r)
	}
}

func TestExposed_PublicOnly(t *testing.T) {
	f := systemtest.New(t)
	f.On("ss -ltnpH", out(`LISTEN 0 4096 127.0.0.1:631 0.0.0.0:* users:(("cupsd",pid=5,fd=7))
LISTEN 0 4096 [::1]:631 [::]:* users:(("cupsd",pid=5,fd=8))
LISTEN 0 4096 127.0.0.53%lo:53 0.0.0.0:* users:(("systemd-resolve",pid=6,fd=14))
LISTEN 0 4096 10.0.0.5:9100 0.0.0.0:* users:(("node_exporter",pid=7,fd=3))
LISTEN 0 511 *:443 *:* users:(("nginx",pid=1,fd=7))
LISTEN 0 511 [::]:443 [::]:* users:(("nginx",pid=1,fd=8))
LISTEN 0 128 0.0.0.0:22 0.0.0.0:* users:(("sshd",pid=2,fd=3))
LISTEN 0 511 203.0.113.10:8080 0.0.0.0:* users:(("x$(id)",pid=3,fd=3))
LISTEN 0 511 0.0.0.0:3000 0.0.0.0:*
LISTEN 0 511 [2001:db8::10]:9000 [::]:* users:(("app",pid=4,fd=3))
`), nil)
	got, err := hostcheck.Host{Runner: f}.Exposed(context.Background(), []int{22})
	if err != nil {
		t.Fatal(err)
	}
	want := []hostcheck.Exposed{{Port: 443, Program: "nginx"}, {Port: 3000}, {Port: 8080, Program: `"x$(id)"`}, {Port: 9000, Program: "app"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v", got)
	}

	f.On("ss -ltnpH", system.Result{}, errExit)
	if _, err := (hostcheck.Host{Runner: f}).Exposed(context.Background(), nil); err == nil {
		t.Error("ss failing: error expected")
	}
}

func TestFindSSHPorts_GuessIsVisible(t *testing.T) {
	f := sshBase(t, "", "")
	f.On("ss -ltnpH", system.Result{}, errExit)
	ports, found, err := hostcheck.FindSSHPorts(context.Background(), f, procs(t, nil))
	if err != nil || found || !reflect.DeepEqual(ports, []int{22}) {
		t.Errorf("guess: %v %v %v", ports, found, err)
	}

	f = sshBase(t, "", "")
	f.On("sshd -T", out("port 2200\n"), nil)
	ports, found, err = hostcheck.FindSSHPorts(context.Background(), f, procs(t, nil))
	if err != nil || !found || !reflect.DeepEqual(ports, []int{2200}) {
		t.Errorf("found: %v %v %v", ports, found, err)
	}
}

func TestHolder_AnyAddress(t *testing.T) {
	f := systemtest.New(t)
	f.On("ss -ltnpH", out(`LISTEN 0 4096 127.0.0.1:80 0.0.0.0:* users:(("nginx",pid=5,fd=7))
LISTEN 0 511 0.0.0.0:8080 0.0.0.0:*
`), nil)
	h := hostcheck.Host{Runner: f}
	for _, c := range []struct {
		port    int
		program string
		busy    bool
	}{{80, "nginx", true}, {8080, "a program", true}, {443, "", false}} {
		program, busy, err := h.Holder(context.Background(), c.port)
		if err != nil || program != c.program || busy != c.busy {
			t.Errorf("port %d: %q %v %v", c.port, program, busy, err)
		}
	}
	f.On("ss -ltnpH", system.Result{}, errExit)
	if _, _, err := h.Holder(context.Background(), 80); err == nil {
		t.Error("ss failing: error expected")
	}
}

// ListenPorts returns the ports held by a single PID: all the lines
// padded with spaces included, without duplicates (IPv4 and IPv6), and without
// a socket for which another process also claims to be the holder (forged name).
func TestListenPorts(t *testing.T) {
	f := systemtest.New(t)
	f.On("ss -ltnpH", out("LISTEN 0 128 0.0.0.0:6432 0.0.0.0:* users:((\"pgbouncer\",pid=11,fd=6))                   \n"+
		"LISTEN 0 128 [::]:6432 [::]:* users:((\"pgbouncer\",pid=11,fd=7))\n"+
		"LISTEN 0 128 0.0.0.0:6500 0.0.0.0:* users:((\"pgbouncer\",pid=12,fd=6))\n"+
		"LISTEN 0 128 0.0.0.0:9999 0.0.0.0:* users:((\"x\",pid=11,fd=3),(\"y\",pid=99,fd=3))\n"+
		"LISTEN 0 128 0.0.0.0:7000 0.0.0.0:*\n"), nil)
	got, err := hostcheck.ListenPorts(context.Background(), f, 11)
	if err != nil || !reflect.DeepEqual(got, []int{6432}) {
		t.Errorf("ListenPorts(11) = %v, %v; expected [6432]", got, err)
	}
	got, err = hostcheck.ListenPorts(context.Background(), f, 5)
	if err != nil || len(got) != 0 {
		t.Errorf("ListenPorts(5) = %v, %v; expected no port", got, err)
	}
	f.On("ss -ltnpH", system.Result{}, errExit)
	if _, err := hostcheck.ListenPorts(context.Background(), f, 11); err == nil {
		t.Error("ss failing: error expected")
	}
}

func addressResult(t *testing.T, ip string, cidrs ...string) hostcheck.Result {
	t.Helper()
	h := hostcheck.Host{Interfaces: ifaces(cidrs...)}
	return h.Address(context.Background(), net.ParseIP(ip))
}

func TestAddress_OnInterface(t *testing.T) {
	r := addressResult(t, "203.0.113.5", "127.0.0.1/8", "203.0.113.5/24")
	if r.ID != "address" || r.Title != "Address" || r.Status != hostcheck.OK {
		t.Fatalf("got %+v", r)
	}
	if want := "203.0.113.5 is this server's public address"; r.Detail != want {
		t.Errorf("detail = %q, want %q", r.Detail, want)
	}
}

func TestAddress_BehindNAT(t *testing.T) {
	r := addressResult(t, "203.0.113.5", "127.0.0.1/8", "10.0.0.5/24")
	if r.Status != hostcheck.OK || r.Blocking {
		t.Fatalf("got %+v", r)
	}
	want := "203.0.113.5 is not on any network interface: normal behind NAT. Nothing here proves it reaches this server: test a connection after the installation"
	if r.Detail != want {
		t.Errorf("detail = %q, want %q", r.Detail, want)
	}
}

func TestAddress_IPv6OnInterface(t *testing.T) {
	r := addressResult(t, "2001:db8::10", "2001:db8::10/64")
	if r.Status != hostcheck.OK || r.Detail != "2001:db8::10 is this server's public address" {
		t.Fatalf("got %+v", r)
	}
}

func TestAddress_Private(t *testing.T) {
	r := addressResult(t, "10.0.0.5", "10.0.0.5/24")
	if r.Status != hostcheck.OK || r.Blocking ||
		r.Detail != "10.0.0.5 is a private address: only machines on the same local network or VPN can reach this server" {
		t.Fatalf("got %+v", r)
	}
}

func TestAddress_Unreachable(t *testing.T) {
	for _, ip := range []string{"127.0.0.1", "fe80::1", "0.0.0.0", "224.0.0.1"} {
		r := addressResult(t, ip, "127.0.0.1/8")
		if r.Status != hostcheck.Failed || !r.Blocking ||
			r.Detail != ip+" cannot be reached from another machine (loopback, link-local or multicast address)" ||
			r.Fix != "Give this server's IP address, then press Enter." {
			t.Fatalf("%s: got %+v", ip, r)
		}
	}
}

func link(name string, cidrs ...string) hostcheck.Link {
	l := hostcheck.Link{Name: name}
	for _, c := range cidrs {
		ip, n, _ := net.ParseCIDR(c)
		n.IP = ip
		l.Addrs = append(l.Addrs, n)
	}
	return l
}

func privateIPs(t *testing.T, routes string, links ...hostcheck.Link) []string {
	t.Helper()
	h := hostcheck.Host{
		Links:  func() ([]hostcheck.Link, error) { return links, nil },
		Routes: func() string { return routes },
	}
	var out []string
	for _, ip := range h.PrivateIPs() {
		out = append(out, ip.String())
	}
	return out
}

// Lima-like machine: two default routes, the lowest metric wins.
const twoDefaults = `Iface	Destination	Gateway 	Flags	RefCnt	Use	Metric	Mask		MTU	Window	IRTT
lima0	00000000	0140A8C0	0003	0	0	100	00000000	0	0	0
eth0	00000000	0205A8C0	0003	0	0	200	00000000	0	0	0
eth0	0005A8C0	00000000	0001	0	0	200	00FFFFFF	0	0	0
`

func TestPrivateIPs_DefaultRouteFirst(t *testing.T) {
	got := privateIPs(t, twoDefaults,
		link("lo", "127.0.0.1/8", "::1/128"),
		link("eth0", "192.168.5.15/24", "fe80::1/64"),
		link("lima0", "192.168.64.3/24", "fd00::3/64"),
		link("docker0", "172.17.0.1/16"),
		link("br-1a2b", "172.18.0.1/16"),
		link("veth12", "10.9.0.1/24"),
	)
	if want := []string{"192.168.64.3", "fd00::3", "192.168.5.15"}; !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestPrivateIPs_NoRouteTable(t *testing.T) {
	got := privateIPs(t, "", link("eth0", "fd00::3/64", "10.0.0.5/24"), link("wg0", "100.64.1.2/10"))
	if want := []string{"10.0.0.5", "100.64.1.2", "fd00::3"}; !slices.Equal(got, want) {
		t.Errorf("IPv4 first, then interface order: got %v, want %v", got, want)
	}
}

func TestPrivateIPs_PublicOnly(t *testing.T) {
	if got := privateIPs(t, "", link("eth0", "203.0.113.5/24", "127.0.0.1/8")); len(got) != 0 {
		t.Errorf("got %v, want none", got)
	}
}

func TestListeners_TCPAndUDP(t *testing.T) {
	f := systemtest.New(t)
	f.On("ss -ltnupH", out(`tcp   LISTEN 0      4096         0.0.0.0:22        0.0.0.0:*    users:(("sshd",pid=2,fd=3))
tcp   LISTEN 0      4096       127.0.0.1:5432      0.0.0.0:*    users:(("postgres",pid=10,fd=7))   
tcp   LISTEN 0      4096            [::]:8080         [::]:*    users:(("docker-proxy",pid=30,fd=4))
udp   UNCONN 0      0            0.0.0.0:51820     0.0.0.0:*
udp   UNCONN 0      0      127.0.0.53%lo:53        0.0.0.0:*    users:(("systemd-resolve",pid=5,fd=13))
udp   UNCONN 0      0              [::1]:323          [::]:*    users:(("chronyd",pid=6,fd=6))
`), nil)
	ls, err := hostcheck.Host{Runner: f}.Listeners(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := []hostcheck.Listener{
		{Port: 22, Proto: "tcp", Addr: "0.0.0.0", Program: "sshd"},
		{Port: 5432, Proto: "tcp", Addr: "127.0.0.1", Program: "postgres", Loopback: true},
		{Port: 8080, Proto: "tcp", Addr: "::", Program: "docker-proxy"},
		{Port: 51820, Proto: "udp", Addr: "0.0.0.0"},
		{Port: 53, Proto: "udp", Addr: "127.0.0.53", Program: "systemd-resolve", Loopback: true},
		{Port: 323, Proto: "udp", Addr: "::1", Program: "chronyd", Loopback: true},
	}
	if !reflect.DeepEqual(ls, want) {
		t.Fatalf("Listeners:\n got %+v\nwant %+v", ls, want)
	}
}

// CandidateSSHPorts (refresh): socket host, systemd still reports 22 (not
// reloaded yet), sshd_config already says 2222: 2222 is a candidate.
func TestCandidateSSHPorts_SocketHostConfigAhead(t *testing.T) {
	f := sshBase(t, "", "")
	socketActive(f, "Listen=[::]:22 (Stream)\n")
	f.On("sshd -T", out("port 2222\n"), nil)
	files := procs(t, nil)
	writeConf(t, files, "/etc/ssh/sshd_config", "Include /etc/ssh/sshd_config.d/*.conf\n")
	writeConf(t, files, "/etc/ssh/sshd_config.d/port.conf", "  Port 2222\n")
	got, err := hostcheck.CandidateSSHPorts(context.Background(), f, files)
	if err != nil || !reflect.DeepEqual(got, []int{22, 2222}) {
		t.Errorf("got %v %v", got, err)
	}
}

func writeConf(t *testing.T, files system.Files, p, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(files.Root, filepath.Dir(p)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := files.Write(p, []byte(body), 0o644, "", ""); err != nil {
		t.Fatal(err)
	}
}

// Socket host, sshd_config without a Port line (only commented): the 22 of
// "sshd -T" is sshd's default, not the user's choice, and is not a candidate.
// Without ssh.socket, sshd -T counts as before.
func TestCandidateSSHPorts_SocketHostDefaultConfig(t *testing.T) {
	f := sshBase(t, "", "")
	socketActive(f, "Listen=[::]:2222 (Stream)\n")
	f.On("sshd -T", out("port 22\n"), nil)
	files := procs(t, nil)
	writeConf(t, files, "/etc/ssh/sshd_config", "#Port 22\n# Port 22\n")
	writeConf(t, files, "/etc/ssh/sshd_config.d/x.conf", "PasswordAuthentication no\n")
	writeConf(t, files, "/etc/ssh/sshd_config.d/notes.txt", "Port 2200\n")
	got, err := hostcheck.CandidateSSHPorts(context.Background(), f, files)
	if err != nil || !reflect.DeepEqual(got, []int{2222}) {
		t.Errorf("socket host: %v %v", got, err)
	}

	f = sshBase(t, "", "")
	f.On("sshd -T", out("port 2200\n"), nil)
	got, err = hostcheck.CandidateSSHPorts(context.Background(), f, procs(t, nil))
	if err != nil || !reflect.DeepEqual(got, []int{2200}) {
		t.Errorf("no socket: %v %v", got, err)
	}
}

// The ListenStream= lines of the ssh.socket drop-ins (admin and generator)
// count before any daemon-reload; an empty ListenStream= (reset), a path and
// a file that is not .conf add nothing.
func TestCandidateSSHPorts_SocketDropIns(t *testing.T) {
	f := sshBase(t, "", "")
	socketActive(f, "Listen=[::]:22 (Stream)\n")
	files := procs(t, nil)
	for p, body := range map[string]string{
		"/etc/systemd/system/ssh.socket.d/port.conf":         "[Socket]\nListenStream=\nListenStream=0.0.0.0:2223\nListenStream = [::]:2224\nListenStream=/run/x.sock\nListenStream=127.0.0.1:2230\nListenStream=[::1]:2231\nListenStream=127.0.0.53:2232\n",
		"/etc/systemd/system/ssh.socket.d/notes.txt":         "ListenStream=9999\n",
		"/run/systemd/generator/ssh.socket.d/addresses.conf": "[Socket]\nListenStream=\nListenStream=2225\n",
	} {
		if err := os.MkdirAll(filepath.Join(files.Root, filepath.Dir(p)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := files.Write(p, []byte(body), 0o644, "", ""); err != nil {
			t.Fatal(err)
		}
	}
	got, err := hostcheck.CandidateSSHPorts(context.Background(), f, files)
	if err != nil || !reflect.DeepEqual(got, []int{22, 2223, 2224, 2225}) {
		t.Errorf("got %v %v", got, err)
	}
}

// Nothing found anywhere: no candidate (the guess 22 adds nothing).
func TestCandidateSSHPorts_GuessIsNothing(t *testing.T) {
	f := sshBase(t, "", "")
	f.On("ss -ltnpH", system.Result{}, errExit)
	got, err := hostcheck.CandidateSSHPorts(context.Background(), f, procs(t, nil))
	if err != nil || len(got) != 0 {
		t.Errorf("got %v %v", got, err)
	}
}

// Cgroups as /proc/<pid>/cgroup gives them: Basalith's Postgres runs in a
// Docker container, an apt Postgres in its systemd unit.
const (
	dockerCgroup = "0::/system.slice/docker-3f2a9c0d1e.scope\n"
	aptCgroup    = "0::/system.slice/system-postgresql.slice/postgresql@16-main.service\n"
)

// cgroup writes /proc/<pid>/cgroup under the root of h.
func cgroup(t *testing.T, h hostcheck.Host, pid int, content string) {
	t.Helper()
	dir := filepath.Join(h.Files.Root, "proc", strconv.Itoa(pid))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "cgroup"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// On resume, a process named postgres on Basalith's port is Basalith's only
// when it runs in a container: an apt Postgres has the same name.
func TestConflicts_ResumedAptPostgresIsNotBasalith(t *testing.T) {
	const ss = `LISTEN 0 244 127.0.0.1:5432 0.0.0.0:* users:(("postgres",pid=10,fd=3))
`
	for _, c := range []struct {
		name, cgroup string
		owned        bool
	}{
		{"apt Postgres", aptCgroup, false},
		{"cgroup unreadable", "", false},
		{"Basalith's container (systemd driver)", dockerCgroup, true},
		{"Basalith's container (cgroupfs driver)", "12:memory:/docker/3f2a9c0d1e\n0::/docker/3f2a9c0d1e\n", true},
	} {
		h, f := quietHost(t)
		f.On("dpkg-query", out("ii  postgresql-16\n"), nil)
		f.On("systemctl is-active postgresql", out("active\n"), nil)
		f.On("ss -ltnpH", out(ss), nil)
		if c.cgroup != "" {
			cgroup(t, h, 10, c.cgroup)
		}
		r := h.Conflicts(context.Background(), ports, true)
		if c.owned {
			if r.Status != hostcheck.OK {
				t.Errorf("%s: %+v", c.name, r)
			}
			continue
		}
		if r.Status != hostcheck.Failed || r.Detail != "Port 5432 is used by postgres." ||
			!reflect.DeepEqual(r.PostgresPortTaken, &hostcheck.TakenPort{Port: 5432, Program: "postgres", Free: 5433}) {
			t.Errorf("%s: %+v", c.name, r)
		}
	}
}

// No free port to suggest: the fix gives the option with a placeholder,
// never port 0.
func TestConflicts_NoFreePortToSuggest(t *testing.T) {
	h, f := quietHost(t)
	f.On("ss -ltnpH", out(`LISTEN 0 244 127.0.0.1:65535 0.0.0.0:* users:(("postgres",pid=10,fd=3))
`), nil)
	own := []hostcheck.PortUse{{Port: 65535, What: hostcheck.WhatPostgres, Owner: "postgres"}}
	r := h.Conflicts(context.Background(), own, false)
	if r.PostgresPortTaken == nil || r.PostgresPortTaken.Free != 0 {
		t.Fatalf("%+v", r)
	}
	if r.Fix != "Choose another port: sudo basalith install --postgres-port <port>" {
		t.Errorf("fix = %q", r.Fix)
	}
	if q := hostcheck.PostgresPortQuestion(*r.PostgresPortTaken); q != "Port 65535 is used by postgres. Postgres port for Basalith:" {
		t.Errorf("question = %q", q)
	}
}
