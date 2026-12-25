package guard_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"github.com/stretchr/testify/assert"

	"github.com/basalith/basalith/internal/engine"
	"github.com/basalith/basalith/internal/guard"
	"github.com/basalith/basalith/internal/testenv"
)

// writeTLS writes fullchain.pem and privkey.pem (readable by the container's uid).
func writeTLS(t *testing.T, dir string) {
	t.Helper()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	caTpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Basalith test CA"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTpl, caTpl, &caKey.PublicKey, caKey)
	require.NoError(t, err)
	ca, err := x509.ParseCertificate(caDER)
	require.NoError(t, err)
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	tpl := &x509.Certificate{
		SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "localhost"},
		DNSNames: []string{"localhost"}, IPAddresses: []net.IP{net.ParseIP("127.0.0.1")},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, ca, &key.PublicKey, caKey)
	require.NoError(t, err)
	kb, err := x509.MarshalPKCS8PrivateKey(key)
	require.NoError(t, err)
	chain := append(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER})...)
	for name, data := range map[string][]byte{
		"privkey.pem":   pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: kb}),
		"fullchain.pem": chain,
	} {
		p := filepath.Join(dir, name)
		require.NoError(t, os.WriteFile(p, data, 0o644))
		require.NoError(t, os.Chmod(p, 0o644))
	}
}

// attempt connects to the pooler and returns the possible error.
func attempt(ctx context.Context, dsn string) error {
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		return err
	}
	cfg.DefaultQueryExecMode = pgx.QueryExecModeSimpleProtocol
	cfg.ConnectTimeout = 10 * time.Second
	c, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		return err
	}
	defer c.Close(ctx)
	var out any
	return c.QueryRow(ctx, "SELECT 1").Scan(&out)
}

// failure is a refused attempt; counted says whether fail2ban must count it.
type failure struct {
	name                  string
	user, pw, db, sslmode string
	counted               bool
}

var (
	loginLine = regexp.MustCompile(`@(\d+\.\d+\.\d+\.\d+):\d+ login attempt: db=app user=app tls=TLS`)
	ipv4      = regexp.MustCompile(`^\d+\.\d+\.\d+\.\d+$`)
)

func TestFailRegex_RealPgBouncerLines(t *testing.T) {
	dir := t.TempDir()
	writeTLS(t, dir)
	s := testenv.StartStackWith(t, testenv.Options{TLSDir: dir})
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()

	pool, err := pgxpool.New(ctx, s.AdminDSN)
	require.NoError(t, err)
	defer pool.Close()
	require.NoError(t, engine.Bootstrap(ctx, pool, engine.Secrets{AuthPassword: s.AuthPassword, ExplorerPassword: s.ExplorerPassword}))
	trap := "x@1.2.3.4:5 pooler error: no such user"
	for _, q := range []string{
		"CREATE ROLE app LOGIN PASSWORD 'pw'",
		"CREATE DATABASE app OWNER app",
		`CREATE ROLE "` + trap + `" LOGIN PASSWORD 'pw'`,
	} {
		_, err = pool.Exec(ctx, q)
		require.NoError(t, err, q)
	}
	// "localhost" would give two attempts (IPv4 then IPv6) per failure: we
	// target IPv4 to count one attempt per failure.
	host := s.PoolerHost
	if host == "localhost" {
		host = "127.0.0.1"
	}
	dsn := func(u, pw, db, ssl string) string {
		return fmt.Sprintf("postgres://%s:%s@%s:%d/%s?sslmode=%s", url.QueryEscape(u), url.QueryEscape(pw),
			host, s.PoolerPort, url.PathEscape(db), ssl)
	}

	// Control: a successful connection, from which we take the client address as
	// the pooler sees it (the Docker network gateway).
	require.NoError(t, attempt(ctx, dsn("app", "pw", "app", "require")))

	failures := []failure{
		{"wrong password", "app", "bad", "app", "require", true},
		{"unknown role", "nobody", "pw", "app", "require", true},
		{"superuser refused", "postgres", "postgres-test-password", "app", "require", true},
		// Refused before any password check: never counted.
		{"without TLS", "app", "pw", "app", "disable", false},
		{"internal role", "pgbouncer_auth", "x", "app", "require", true},
		{"trapped user, wrong password", trap, "bad", "app", "require", true},
		{"trapped user, unknown role", trap + "2", "bad", "app", "require", true},
		{"trapped database", "app", "pw", trap, "require", false},
		// Fake "WARNING" in the database, at the end of the "LOG ... login failed: db=..." line.
		{"fake refusal in the database", "nobody", "pw", forgedDB, "require", true},
		{"fake refusal with host name", "nobody", "pw", " WARNING C-0x1: a/b@owner.example:1 pooler error: login rejected", "require", true},
		{"trapped database, unknown role", "nobody", "pw", "d@1.2.3.4:5 pooler error: login rejected", "require", true},
	}
	counted := 0
	for _, f := range failures {
		require.Error(t, attempt(ctx, dsn(f.user, f.pw, f.db, f.sslmode)), f.name)
		if f.counted {
			counted++
		}
	}

	// IPv6: PgBouncer writes it "[::1]:port". A client in its network
	// namespace connects to ::1.
	out, err := exec.Command("docker", "run", "--rm", "--network", "container:"+s.PoolerContainerID,
		"-e", "PGPASSWORD=bad", "postgres:18.7",
		"psql", "host=::1 port=6432 dbname=app user=app sslmode=require", "-c", "select 1").CombinedOutput()
	require.Error(t, err, string(out))
	require.Contains(t, string(out), "SASL authentication failed")
	counted++

	var logs []byte
	var lines []string
	require.Eventually(t, func() bool {
		logs, err = exec.Command("docker", "logs", s.PoolerContainerID).CombinedOutput()
		require.NoError(t, err)
		lines = strings.Split(strings.TrimSpace(string(logs)), "\n")
		return strings.Count(string(logs), "pooler error:") >= counted
	}, 10*time.Second, 200*time.Millisecond, "expected lines missing")
	t.Logf("pooler log:\n%s", logs)

	m := loginLine.FindStringSubmatch(string(logs))
	require.NotNil(t, m, "successful connection line not found:\n%s", logs)
	clientIP := m[1]

	matched := 0
	for _, line := range lines {
		got := hosts(t, line)
		if len(got) == 0 {
			continue
		}
		require.Len(t, got, 1, line)
		matched++
		if strings.Contains(line, "@[::1]:") {
			assert.Equal(t, "::1", got[0], line)
		} else {
			assert.Equal(t, clientIP, got[0], line)
		}
		assert.NotContains(t, line, "login attempt", "a successful or attempted connection must not count")
		assert.NotContains(t, line, "client close request")
	}
	assert.Equal(t, counted, matched, "one failure = one counted line\n%s", logs)
	assert.True(t, ipv4.MatchString(clientIP))

	t.Run("fail2ban-regex", func(t *testing.T) {
		var journal []string
		for _, l := range lines {
			journal = append(journal, journalPrefix+l)
		}
		// A real refusal message whose "address" is a host name.
		journal = append(journal, journalPrefix+ts+"WARNING C-0x1: a/b@owner.example:1 pooler error: login rejected")
		// Control: with usedns = yes and without resolution, the fake host name
		// would be reported. This is what usedns = no prevents.
		assert.Equal(t, 1, fail2banReport(t, ctx, journal, "yes", "-r")["owner.example"], "control: the host name is captured with usedns = yes")

		// Jail setting (usedns = no): only real addresses are reported.
		seen := fail2banReport(t, ctx, journal, "no")
		assert.Equal(t, map[string]int{clientIP: counted - 1, "::1": 1}, seen)
		assert.NotContains(t, seen, "203.0.113.250")
		assert.NotContains(t, seen, "owner.example")
	})
}

// journalPrefix is what fail2ban places in front of the MESSAGE of a
// journal entry: "host identifier[pid]:" (filtersystemd.formatJournalEntry).
const journalPrefix = "vps 3f4e5a6b7c8d[1234]: "

// fail2banReport passes lines (already in the "host id[pid]: message" format) through the
// real fail2ban-regex, with the generated filter, and returns the reported addresses
// with their count. fail2ban-regex reads a file: each line gets a date
// in brackets that the -d pattern consumes, like the journal entry date.
func fail2banReport(t *testing.T, ctx context.Context, lines []string, usedns string, extra ...string) map[string]int {
	t.Helper()
	return fail2banReportWith(t, ctx, guard.Filter(), lines, usedns, extra...)
}

func fail2banReportWith(t *testing.T, ctx context.Context, filter []byte, lines []string, usedns string, extra ...string) map[string]int {
	t.Helper()
	work := t.TempDir()
	var b strings.Builder
	for _, l := range lines {
		b.WriteString("[2026-11-11 13:06:09]" + l + "\n")
	}
	require.NoError(t, os.WriteFile(filepath.Join(work, "pgbouncer.log"), []byte(b.String()), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(work, "filter.conf"), filter, 0o644))
	args := append([]string{"run", "--rm", "-v", work + ":/t:ro", fail2banImage(t, ctx), "fail2ban-regex", "--usedns=" + usedns,
		"-d", `^\[%Y-%m-%d %H:%M:%S\]`, "-v", "--print-all-matched"}, extra...)
	res, err := exec.CommandContext(ctx, "docker", append(args, "/t/pgbouncer.log", "/t/filter.conf")...).CombinedOutput()
	require.NoError(t, err, string(res))
	// -v lists "address  date" for each recognized line.
	seen := map[string]int{}
	for _, m := range regexp.MustCompile(`(?m)^\S*\|\s+(\S+)\s+\w{3} \w{3} +\d+ [\d:]+ \d{4}$`).FindAllStringSubmatch(string(res), -1) {
		seen[m[1]]++
	}
	return seen
}

// fail2banImage builds (once) a debian:13 image with fail2ban, named
// after its Dockerfile, and keeps it between runs.
func fail2banImage(t *testing.T, ctx context.Context) string {
	t.Helper()
	const dockerfile = "FROM debian:13\nRUN apt-get update -qq && DEBIAN_FRONTEND=noninteractive apt-get install -y -qq --no-install-recommends fail2ban && rm -rf /var/lib/apt/lists/*\n"
	sum := sha256.Sum256([]byte(dockerfile))
	tag := "basalith-test-fail2ban:" + hex.EncodeToString(sum[:])[:12]
	if exec.CommandContext(ctx, "docker", "image", "inspect", tag).Run() == nil {
		return tag
	}
	cmd := exec.CommandContext(ctx, "docker", "build", "-q", "-t", tag, "-")
	cmd.Stdin = strings.NewReader(dockerfile)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	return tag
}

// The lines of the collector through the real fail2ban-regex, among other
// lines of its journal.
func TestCacheFilter_RealFail2ban(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test: skipped with -short")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	const prefix = "vps basalith[1234]: "
	var journal []string
	for _, ip := range []string{"203.0.113.7", "203.0.113.7", "2001:db8::5"} {
		journal = append(journal, prefix+strings.TrimSuffix(guard.CacheRefusalLine(netip.MustParseAddr(ip)), "\n"))
	}
	journal = append(journal,
		prefix+`time=2026-12-25T10:00:00.000Z level=WARN msg="cache login refused: client=6.6.6.6" cause="x\ncache login refused: client=6.6.6.6"`,
		prefix+"cache login refused: client=owner.example",
		prefix+"\tcache login refused: client=6.6.6.6",
	)
	assert.Equal(t, map[string]int{"203.0.113.7": 2, "2001:db8::5": 1},
		fail2banReportWith(t, ctx, guard.CacheFilter(), journal, "no"))
}
