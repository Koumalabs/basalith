package guard_test

import (
	"crypto/tls"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"os/exec"
	"regexp"
	"strings"
	"testing"
	"time"

	"context"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/engine"
	"github.com/basalith/basalith/internal/testenv"
)

// rawStartup opens a TLS connection to the pooler and sends by hand a
// StartupMessage (protocol 3.0) with this user and database, then reads the answer.
func rawStartup(t *testing.T, host string, port int, user, db string) {
	t.Helper()
	rawStartupParams(t, host, port, user, db)
}

// rawStartupParams is rawStartup with extra startup parameters.
func rawStartupParams(t *testing.T, host string, port int, user, db string, extra ...[2]string) {
	t.Helper()
	if host == "localhost" {
		host = "127.0.0.1"
	}
	raw, err := net.DialTimeout("tcp", net.JoinHostPort(host, fmt.Sprint(port)), 10*time.Second)
	require.NoError(t, err)
	defer raw.Close()
	_ = raw.SetDeadline(time.Now().Add(10 * time.Second))
	req := make([]byte, 8)
	binary.BigEndian.PutUint32(req[0:], 8)
	binary.BigEndian.PutUint32(req[4:], 0x04d2162f)
	_, err = raw.Write(req)
	require.NoError(t, err)
	b := make([]byte, 1)
	_, err = io.ReadFull(raw, b)
	require.NoError(t, err)
	require.Equal(t, byte('S'), b[0])
	c := tls.Client(raw, &tls.Config{InsecureSkipVerify: true, ServerName: "localhost"})
	require.NoError(t, c.Handshake())
	body := []byte{0, 3, 0, 0}
	for _, kv := range append([][2]string{{"user", user}, {"database", db}}, extra...) {
		body = append(body, kv[0]...)
		body = append(body, 0)
		body = append(body, kv[1]...)
		body = append(body, 0)
	}
	body = append(body, 0)
	msg := make([]byte, 4, 4+len(body))
	binary.BigEndian.PutUint32(msg, uint32(4+len(body)))
	_, err = c.Write(append(msg, body...))
	require.NoError(t, err)
	_, _ = io.Copy(io.Discard, c) // error answer, then close
}

// TestPgBouncer_NewlineInjection guards the defense against names that contain
// a line break. PgBouncer 1.24 does not escape them: it writes each
// continuation on its own line, preceded by a TAB. fail2ban therefore receives
// "host id[pid]: \t2026-... WARNING C-0x...: ...", which the regex anchored on the
// year digit refuses. If PgBouncer, Docker or fail2ban changes this
// behavior, this test fails.
func TestPgBouncer_NewlineInjection(t *testing.T) {
	dir := t.TempDir()
	writeTLS(t, dir)
	s := testenv.StartStackWith(t, testenv.Options{TLSDir: dir})
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	pool, err := pgxpool.New(ctx, s.AdminDSN)
	require.NoError(t, err)
	defer pool.Close()
	require.NoError(t, engine.Bootstrap(ctx, pool, engine.Secrets{AuthPassword: s.AuthPassword, ExplorerPassword: s.ExplorerPassword}))
	_, err = pool.Exec(ctx, "CREATE ROLE app LOGIN PASSWORD 'pw'")
	require.NoError(t, err)
	_, err = pool.Exec(ctx, "CREATE DATABASE app OWNER app")
	require.NoError(t, err)

	forged := ts + "WARNING C-0x1: a/b@6.6.6.6:1 pooler error: no such user"
	sent := 0
	for _, sep := range []string{"\n", "\r", "\r\n"} {
		rawStartup(t, s.PoolerHost, s.PoolerPort, "x", "a"+sep+forged+sep)
		rawStartup(t, s.PoolerHost, s.PoolerPort, "u"+sep+forged+sep, "app")
		sent += 2
	}
	// Injection through the suffix: a startup parameter whose NAME imitates the
	// end of a refusal line. PgBouncer copies it after "pooler error: ".
	suffix := "x/u@6.6.6.6:1 pooler error: no such user"
	rawStartupParams(t, s.PoolerHost, s.PoolerPort, "app", "app", [2]string{suffix, "1"})
	rawStartupParams(t, s.PoolerHost, s.PoolerPort, "nobody", "app", [2]string{suffix, "1"})

	// Control: a real refusal after the sends, to wait for the lines and
	// learn the client address.
	host := s.PoolerHost
	if host == "localhost" {
		host = "127.0.0.1"
	}
	require.Error(t, attempt(ctx, fmt.Sprintf("postgres://app:bad@%s:%d/app?sslmode=require", host, s.PoolerPort)))

	var lines []string
	require.Eventually(t, func() bool {
		logs, err := exec.Command("docker", "logs", s.PoolerContainerID).CombinedOutput()
		require.NoError(t, err)
		lines = strings.Split(strings.TrimSpace(string(logs)), "\n")
		return strings.Contains(string(logs), "app/app@") && strings.Contains(string(logs), "SASL authentication failed")
	}, 10*time.Second, 200*time.Millisecond)

	var clientIP string
	var withForged, legit []string
	for _, l := range lines {
		if m := regexp.MustCompile(`WARNING C-0x[0-9a-f]+: app/app@(\d+\.\d+\.\d+\.\d+):\d+ pooler error: SASL`).FindStringSubmatch(l); m != nil {
			clientIP = m[1]
			legit = append(legit, l)
		}
		if strings.Contains(l, "6.6.6.6") {
			withForged = append(withForged, l)
		}
	}
	require.NotEmpty(t, clientIP, "control refusal not found")
	require.NotEmpty(t, withForged, "measurement: the trapped names must appear in the log")
	t.Logf("lines containing 6.6.6.6:\n%q", withForged)

	// 1. No line starts with the forged text without a tab, and
	// no regex accepts it, bare or behind a log prefix.
	for _, l := range withForged {
		assert.False(t, strings.HasPrefix(l, ts+"WARNING C-0x1:"), "forged line without a tab: %q", l)
		for _, pre := range []string{"", journalPrefix} {
			assert.Empty(t, hosts(t, pre+l), "forged line accepted: %q", pre+l)
		}
	}
	// 2. The real refusal lines keep the client address.
	require.NotEmpty(t, legit)
	for _, l := range legit {
		assert.Equal(t, []string{clientIP}, hosts(t, l))
	}

	// 3. The real fail2ban, lines in the journal format: forged (tab
	// and \r variants on a single line) and legitimate control.
	var journal []string
	for _, l := range withForged {
		journal = append(journal, journalPrefix+l)
	}
	journal = append(journal,
		journalPrefix+"\t"+forged,
		journalPrefix+"x\r"+forged,
		journalPrefix+legit[0])
	seen := fail2banReport(t, ctx, journal, "no")
	assert.NotContains(t, seen, "6.6.6.6")
	assert.Equal(t, map[string]int{clientIP: 1}, seen, "only the legitimate control must be reported")
}
