package status

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestParsePoolerLine(t *testing.T) {
	raw, err := os.ReadFile("testdata/pgbouncer.log")
	require.NoError(t, err)
	lines := bytes.Split(raw, []byte("\n"))

	// LOG: ignored.
	_, ok := parsePoolerLine(lines[0])
	require.False(t, ok)
	_, ok = parsePoolerLine(lines[1])
	require.False(t, ok)

	// WARNING: source, severity, database, user; no address or port.
	e, ok := parsePoolerLine(lines[2])
	require.True(t, ok)
	require.Equal(t, "pooler", e.Source)
	require.Equal(t, "WARNING", e.Severity)
	require.Equal(t, "project_app", e.Database)
	require.Equal(t, "project_app", e.User)
	require.Equal(t, "pooler error: password authentication failed", e.Message)
	require.Empty(t, e.SQLState)
	for _, s := range []string{"203.0.113.9", "51234", "0x55a1"} {
		require.NotContains(t, e.Message+e.Database+e.User, s)
	}

	// ERROR kept; what follows ":" is cut.
	e, ok = parsePoolerLine(lines[3])
	require.True(t, ok)
	require.Equal(t, "ERROR", e.Severity)
	require.Equal(t, "project_app", e.Database)
	require.Equal(t, "pooler error: server login has been failing, cached error …", e.Message)
	require.NotContains(t, e.Message, "10.0.0.5")

	// Text from the client: cut.
	e, ok = parsePoolerLine(lines[4])
	require.True(t, ok)
	require.Equal(t, "(nodb)", e.Database)
	require.Equal(t, "(nouser)", e.User)
	require.NotContains(t, e.Message, "SECRET_PARAM")
	require.NotContains(t, e.Message, "198.51.100.7")

	// Continuation line (tab, space): ignored.
	_, ok = parsePoolerLine(lines[5])
	require.False(t, ok)
	_, ok = parsePoolerLine([]byte(" 2026-11-12 10:00:08.000 UTC [1] WARNING x"))
	require.False(t, ok)

	// Unsafe database: no database or user, no address.
	e, ok = parsePoolerLine([]byte("2026-11-12 10:00:08.000 UTC [1] WARNING C-0x1: a b/c@9.9.9.9:1 pooler error: no such user"))
	require.True(t, ok)
	require.Empty(t, e.Database+e.User)
	require.NotContains(t, e.Message, "9.9.9.9")

	// Control characters removed, length capped.
	e, ok = parsePoolerLine([]byte("2026-11-12 10:00:08.000 UTC [1] ERROR boom\x1b[31m\r " + strings.Repeat("é", 500)))
	require.True(t, ok)
	require.NotContains(t, e.Message, "\x1b")
	require.NotContains(t, e.Message, "\r")
	require.LessOrEqual(t, len(e.Message), maxMessage)

	// Line timestamp kept (UTC); unreadable or not UTC: empty.
	e, ok = parsePoolerLine(lines[2])
	require.True(t, ok)
	require.Equal(t, time.Date(2026, 11, 12, 10, 0, 5, 121_000_000, time.UTC), e.At)
	e, ok = parsePoolerLine([]byte("2026-11-12 10:00:05.121 CET [1] WARNING boom"))
	require.True(t, ok)
	require.True(t, e.At.IsZero())

	_, ok = parsePoolerLine([]byte("anything at all"))
	require.False(t, ok)
}

// testNow: read time of the tests; testMark: high mark earlier than
// all the test lines (readLog supplies it if the positions have none).
var (
	testNow  = time.Date(2026, 11, 12, 18, 0, 0, 0, time.UTC)
	testMark = time.Date(2026, 11, 12, 0, 0, 0, 0, time.UTC).UnixMilli()
)

type withMark struct{ Cursors }

func (w withMark) LogCursors(ctx context.Context, prefix string) (map[string]int64, error) {
	m, err := w.Cursors.LogCursors(ctx, prefix)
	if _, ok := m[markKey]; err == nil && !ok && strings.HasPrefix(markKey, prefix) {
		m[markKey] = testMark
	}
	return m, err
}

// readLog reads at testNow, with an old high mark if c has none.
func readLog(ctx context.Context, path string, c Cursors, truncateAbove int64) (IngestResult, error) {
	return readPoolerLog(ctx, path, withMark{c}, truncateAbove, testNow)
}

type memCursors map[string]int64

func (m memCursors) LogCursors(_ context.Context, prefix string) (map[string]int64, error) {
	out := map[string]int64{}
	for k, v := range m {
		if strings.HasPrefix(k, prefix) {
			out[k] = v
		}
	}
	return out, nil
}

func appendTo(t *testing.T, path, s string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	require.NoError(t, err)
	_, err = f.WriteString(s)
	require.NoError(t, err)
	require.NoError(t, f.Close())
}

const (
	warnLine  = "2026-11-12 10:00:05.121 UTC [1] WARNING C-0x1: a/b@1.2.3.4:5 pooler error: password authentication failed\n"
	warnLine2 = "2026-11-12 10:00:05.122 UTC [1] WARNING C-0x2: a/b@1.2.3.4:6 pooler error: password authentication failed\n"
	logLine   = "2026-11-12 10:00:05.121 UTC [1] LOG stats: 0\n"
)

func TestReadPoolerLog(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "pgbouncer.log")
	cur := memCursors{}

	_, err := readLog(ctx, path, cur, 16<<20)
	require.ErrorIs(t, err, ErrNoPoolerLog)

	// Two distinct failures (different timestamps: two lines of the same
	// millisecond in one pass are a replay, see ReplayAfterHardStop).
	appendTo(t, path, warnLine+logLine+warnLine2)
	res, err := readLog(ctx, path, cur, 16<<20)
	require.NoError(t, err)
	require.Len(t, res.Errors, 2)
	require.False(t, res.Errors[0].At.IsZero())
	require.Equal(t, int64(len(warnLine+logLine+warnLine2)), res.Cursors["pooler"])
	cur["pooler"] = res.Cursors["pooler"]

	// Nothing new: no error.
	res, err = readLog(ctx, path, cur, 16<<20)
	require.NoError(t, err)
	require.Empty(t, res.Errors)

	// Only the new lines, the final line without \n is not consumed.
	appendTo(t, path, warnLine+"2026-11-12 10:00:09.000 UTC [1] WARNING partial")
	res, err = readLog(ctx, path, cur, 16<<20)
	require.NoError(t, err)
	require.Len(t, res.Errors, 1)
	cur["pooler"] = res.Cursors["pooler"]
	appendTo(t, path, "\n")
	res, err = readLog(ctx, path, cur, 16<<20)
	require.NoError(t, err)
	require.Len(t, res.Errors, 1)
	cur["pooler"] = res.Cursors["pooler"]

	// File shorter than the position: resume at 0.
	require.NoError(t, os.WriteFile(path, []byte(warnLine), 0o600))
	res, err = readLog(ctx, path, cur, 16<<20)
	require.NoError(t, err)
	require.Len(t, res.Errors, 1)
	require.Equal(t, int64(len(warnLine)), res.Cursors["pooler"])
}

func TestReadPoolerLog_TruncatesWithConcurrentWrites(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "pgbouncer.log")
	cur := memCursors{}
	limit := int64(2 * len(warnLine))

	// One line is added between each pass, like PgBouncer's LOG stats:.
	for i := 1; i <= 6; i++ {
		appendTo(t, path, warnLine)
		res, err := readLog(ctx, path, cur, limit)
		require.NoError(t, err)
		require.Len(t, res.Errors, 1, "passe %d", i)
		st, _ := os.Stat(path)
		if i%3 == 0 {
			// Size 3 lines > threshold: emptied on this pass.
			require.Zero(t, st.Size(), "passe %d", i)
			require.Contains(t, res.Cursors, "pooler")
			require.Zero(t, res.Cursors["pooler"])
		} else {
			require.Equal(t, int64(i%3*len(warnLine)), st.Size(), "passe %d", i)
		}
		if p, ok := res.Cursors["pooler"]; ok {
			cur["pooler"] = p
		}
	}
	// A line added after the emptying is read.
	appendTo(t, path, warnLine)
	res, err := readLog(ctx, path, cur, limit)
	require.NoError(t, err)
	require.Len(t, res.Errors, 1)
}

func TestReadPoolerLog_HardCap(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "pgbouncer.log")
	appendTo(t, path, strings.Repeat(warnLine, 6)) // more than 4 × 100 bytes
	size := int64(6 * len(warnLine))
	res, err := readLog(ctx, path, memCursors{}, 100)
	require.NoError(t, err)
	require.Empty(t, res.Errors, "emptied without reading")
	require.Equal(t, size, res.LostBytes)
	require.Contains(t, res.Cursors, "pooler")
	require.Zero(t, res.Cursors["pooler"])
	st, _ := os.Stat(path)
	require.Zero(t, st.Size())

	// Normal read: no byte lost.
	appendTo(t, path, warnLine)
	res, err = readLog(ctx, path, memCursors{}, 1<<20)
	require.NoError(t, err)
	require.Zero(t, res.LostBytes)
}

func TestReadPoolerLog_ResumeInsideLongLine(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "pgbouncer.log")
	prefixLines := (maxFileRead - 70000) / len(logLine)
	prefix := strings.Repeat(logLine, prefixLines)
	junk := strings.Repeat("x", maxFileRead-len(prefix)) // the cut falls just before the end
	appendTo(t, path, prefix+junk+warnLine+warnLine)

	cur := memCursors{}
	res, err := readLog(ctx, path, cur, 1<<30)
	require.NoError(t, err)
	require.Empty(t, res.Errors)
	require.Equal(t, int64(maxFileRead), res.Cursors["pooler"])
	cur["pooler"] = res.Cursors["pooler"]

	// The rest of the line looks like a valid WARNING: it is dropped.
	res, err = readLog(ctx, path, cur, 1<<30)
	require.NoError(t, err)
	require.Len(t, res.Errors, 1, "only the following whole line")
	require.Equal(t, 1, res.Skipped)
}

// Timestamp: future → read time; more than 7 days → discarded (and not
// re-timestamped: it is a replay, not a current error).
func TestReadPoolerLog_TimestampBounds(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "pgbouncer.log")
	future := "2999-01-01 00:00:00.000 UTC [1] WARNING C-0x1: a/b@1.2.3.4:5 pooler error: no such user\n"
	old := testNow.Add(-8*24*time.Hour).Format("2006-01-02 15:04:05.000") +
		" UTC [1] WARNING C-0x1: a/b@1.2.3.4:5 pooler error: no such user\n"
	recent := testNow.Add(-time.Hour)
	recentLine := recent.Format("2006-01-02 15:04:05.000") +
		" UTC [1] WARNING C-0x1: a/b@1.2.3.4:5 pooler error: password authentication failed\n"
	appendTo(t, path, recentLine+future+old)
	res, err := readPoolerLog(ctx, path, memCursors{markKey: testNow.Add(-2 * time.Hour).UnixMilli()}, 1<<20, testNow)
	require.NoError(t, err)
	require.Len(t, res.Errors, 2, "the 8-day line is discarded")
	require.Equal(t, recent, res.Errors[0].At)
	require.Equal(t, testNow, res.Errors[1].At, "future: read time")
	require.Equal(t, recent.UnixMilli(), res.Cursors[markKey], "a line from the future does not advance the mark")
}

func TestReadPoolerLog_SkipsLongLinesAndCapsRead(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "pgbouncer.log")
	long := "2026-11-12 10:00:05.121 UTC [1] WARNING " + strings.Repeat("x", maxLine+10) + "\n"
	appendTo(t, path, long+warnLine)
	res, err := readLog(ctx, path, memCursors{}, 16<<20)
	require.NoError(t, err)
	require.Len(t, res.Errors, 1)
	require.Equal(t, 1, res.Skipped)

	// Cap of 4 MiB per call: the position does not advance further.
	big := strings.Repeat(logLine, (maxFileRead/len(logLine))+10)
	path2 := filepath.Join(t.TempDir(), "p.log")
	appendTo(t, path2, big)
	res, err = readLog(ctx, path2, memCursors{}, 1<<30)
	require.NoError(t, err)
	require.LessOrEqual(t, res.Cursors["pooler"], int64(maxFileRead))
	require.Less(t, res.Cursors["pooler"], int64(len(big)))
}

func TestReadPoolerLog_RefusesSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target")
	appendTo(t, target, warnLine)
	link := filepath.Join(dir, "pgbouncer.log")
	require.NoError(t, os.Symlink(target, link))
	_, err := readLog(context.Background(), link, memCursors{}, 16<<20)
	require.Error(t, err)
	require.False(t, errors.Is(err, ErrNoPoolerLog))
}

// Pair seen on the VM (task-9, check 3b): PgBouncer 1.24 writes two
// lines per refused password, the client's ERROR and the WARNING "pooler
// error:" (the one fail2ban counts). A single entry.
const (
	pairError = "2026-11-12 17:11:02.345 UTC [1] ERROR C-0x55d0c0a1b2c3: e2eapp/e2eapp@192.168.64.1:51234 password authentication failed\n"
	pairWarn  = "2026-11-12 17:11:02.345 UTC [1] WARNING C-0x55d0c0a1b2c3: e2eapp/e2eapp@192.168.64.1:51234 pooler error: SASL authentication failed\n"
)

func TestParsePoolerLine_OneEntryPerClientFailure(t *testing.T) {
	_, ok := parsePoolerLine([]byte(strings.TrimSuffix(pairError, "\n")))
	require.False(t, ok, "client ERROR without \"pooler error:\": duplicate of the failure")
	e, ok := parsePoolerLine([]byte(strings.TrimSuffix(pairWarn, "\n")))
	require.True(t, ok)
	require.Equal(t, "WARNING", e.Severity)
	require.Equal(t, "e2eapp", e.Database)
	require.Equal(t, "pooler error: SASL authentication failed", e.Message)

	// S- lines and lines without a prefix: unchanged.
	e, ok = parsePoolerLine([]byte("2026-11-12 10:00:06.200 UTC [1] ERROR S-0x55a1: project_app/project_app@10.0.0.5:5432 server conn crashed?"))
	require.True(t, ok)
	require.Equal(t, "server conn crashed?", e.Message)
	_, ok = parsePoolerLine([]byte("2026-11-12 10:00:06.200 UTC [1] WARNING tls_sbufio_recv: read failed"))
	require.True(t, ok)
}

// Lines seen on the VM (PgBouncer 1.24.0, OpenSSL 3.5.9), without a connection
// prefix or address, so indistinguishable from a real client.
const (
	// Install/upgrade probe (poolersetup.checkTLS) and doctor probe
	// (install.checkTLS) before the fix: successful handshake, then
	// close without close_notify. One line per probe.
	probeEOFLine = "2026-11-12 22:51:20.763 UTC [1] WARNING tls_sbufio_recv: read failed: error:0A000126:SSL routines::unexpected eof while reading"
	// doctor when the certificate does not verify (root missing from the
	// store): the client refuses the certificate.
	badCertLine = "2026-11-12 22:52:21.975 UTC [1] WARNING TLS handshake error: handshake failed: error:0A000412:SSL routines::ssl/tls alert bad certificate"
)

// A client that leaves without close_notify after a successful handshake
// is not a pooler error: no query failed. This is the line
// that the TLS probes left at every doctor, install and upgrade.
func TestParsePoolerLine_ProbeEOFIgnored(t *testing.T) {
	_, ok := parsePoolerLine([]byte(probeEOFLine))
	require.False(t, ok, "TLS connection end without close_notify: not an error")

	dir := t.TempDir()
	path := filepath.Join(dir, "pgbouncer.log")
	require.NoError(t, os.WriteFile(path, []byte(probeEOFLine+"\n"+probeEOFLine+"\n"), 0o600))
	now := time.Date(2026, 11, 12, 22, 53, 0, 0, time.UTC)
	c := memCursors{markKey: now.Add(-time.Hour).UnixMilli()}
	res, err := readPoolerLog(context.Background(), path, c, 1<<20, now)
	require.NoError(t, err)
	require.Empty(t, res.Errors)
}

// A certificate refused by the client stays counted: it is a real outage seen
// by the applications, which doctor also reports (TLS failing).
func TestParsePoolerLine_BadCertificateCounted(t *testing.T) {
	e, ok := parsePoolerLine([]byte(badCertLine))
	require.True(t, ok)
	require.Equal(t, "WARNING", e.Severity)
	require.Contains(t, e.Message, "TLS handshake error")
}

// Install and doctor TLS probes: client on the loopback, discarded.
func TestParsePoolerLine_SkipsLoopbackClients(t *testing.T) {
	for _, l := range []string{
		"2026-11-12 10:00:06.200 UTC [1] WARNING C-0x1: (nodb)/(nouser)@127.0.0.1:40000 pooler error: TLS handshake error",
		"2026-11-12 10:00:06.200 UTC [1] WARNING C-0x1: (nodb)/(nouser)@127.8.9.1:40000 pooler error: TLS handshake error",
		"2026-11-12 10:00:06.200 UTC [1] WARNING C-0x1: (nodb)/(nouser)@[::1]:40000 pooler error: TLS handshake error",
	} {
		_, ok := parsePoolerLine([]byte(l))
		require.False(t, ok, l)
	}
	for _, l := range []string{
		"2026-11-12 10:00:06.200 UTC [1] WARNING C-0x1: (nodb)/(nouser)@128.0.0.1:40000 pooler error: TLS handshake error",
		"2026-11-12 10:00:06.200 UTC [1] WARNING C-0x1: (nodb)/(nouser)@[2001:db8::1]:40000 pooler error: TLS handshake error",
	} {
		_, ok := parsePoolerLine([]byte(l))
		require.True(t, ok, l)
	}
}

func TestReadPoolerLog_RealFailurePairIsOneEntry(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pgbouncer.log")
	appendTo(t, path, pairError+pairWarn)
	res, err := readLog(context.Background(), path, memCursors{}, 16<<20)
	require.NoError(t, err)
	require.Len(t, res.Errors, 1)
	for _, e := range res.Errors {
		require.NotContains(t, e.Message, "192.168.64.1")
	}
}

// journalctl only writes its cursor at stop: after a hard stop, it
// replays everything it copied since the last clean stop. The high mark
// (maximum ingested timestamp) discards this replay.
func TestReadPoolerLog_ReplayAfterHardStopIsIgnored(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "pgbouncer.log")
	line := func(at time.Time) string {
		return at.Format("2006-01-02 15:04:05.000") + " UTC [1] WARNING C-0x1: a/b@1.2.3.4:5 pooler error: password authentication failed\n"
	}
	t1, t2 := testNow.Add(-3*time.Minute), testNow.Add(-2*time.Minute)
	cur := memCursors{markKey: testNow.Add(-time.Hour).UnixMilli()}
	appendTo(t, path, line(t1)+line(t2))
	res, err := readPoolerLog(ctx, path, cur, 16<<20, testNow)
	require.NoError(t, err)
	require.Len(t, res.Errors, 2)
	require.Equal(t, t2.UnixMilli(), res.Cursors[markKey], "mark returned with the position, for the same SaveIngest")
	for k, v := range res.Cursors {
		cur[k] = v
	}

	// SIGKILL then restart: journalctl copies the two lines again,
	// then a real new error.
	t3 := testNow.Add(-time.Minute)
	appendTo(t, path, line(t1)+line(t2)+line(t3))
	res, err = readPoolerLog(ctx, path, cur, 16<<20, testNow)
	require.NoError(t, err)
	require.Len(t, res.Errors, 1, "only the new line")
	require.Equal(t, t3, res.Errors[0].At)
	require.Equal(t, t3.UnixMilli(), res.Cursors[markKey])
	for k, v := range res.Cursors {
		cur[k] = v
	}

	// Originals and replay read in the same pass: the replay is discarded too.
	t4, t5 := testNow.Add(-50*time.Second), testNow.Add(-40*time.Second)
	appendTo(t, path, line(t4)+line(t5)+line(t4)+line(t5))
	res, err = readPoolerLog(ctx, path, cur, 16<<20, testNow)
	require.NoError(t, err)
	require.Len(t, res.Errors, 2)
	for k, v := range res.Cursors {
		cur[k] = v
	}

	// Replay alone: 0 new entries, mark unchanged (absent from the result).
	appendTo(t, path, line(t1)+line(t2)+line(t3)+line(t4)+line(t5))
	res, err = readPoolerLog(ctx, path, cur, 16<<20, testNow)
	require.NoError(t, err)
	require.Empty(t, res.Errors)
	require.NotContains(t, res.Cursors, markKey)

	// A line without a readable timestamp takes the read time, even under the mark.
	appendTo(t, path, "2026-11-12 10:00:05.121 CET [1] WARNING boom\n")
	res, err = readPoolerLog(ctx, path, cur, 16<<20, testNow)
	require.NoError(t, err)
	require.Len(t, res.Errors, 1)
	require.Equal(t, testNow, res.Errors[0].At)
	require.NotContains(t, res.Cursors, markKey, "the read time does not advance the mark")
}

// First pass (no mark): mark = read time. The 10 lines
// that journalctl --follow replays at its first start are discarded.
func TestReadPoolerLog_FirstPassStartsAtReadTime(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "pgbouncer.log")
	var b strings.Builder
	for i := 10; i >= 1; i-- {
		b.WriteString(testNow.Add(-time.Duration(i)*time.Minute).Format("2006-01-02 15:04:05.000") +
			" UTC [1] WARNING C-0x1: a/b@1.2.3.4:5 pooler error: no such user\n")
	}
	appendTo(t, path, b.String())
	res, err := readPoolerLog(ctx, path, memCursors{}, 16<<20, testNow)
	require.NoError(t, err)
	require.Empty(t, res.Errors)
	require.Equal(t, testNow.UnixMilli(), res.Cursors[markKey], "the mark is recorded from the first pass")
	require.Equal(t, int64(b.Len()), res.Cursors["pooler"])

	// Empty file on the first pass: the mark is recorded too.
	empty := filepath.Join(t.TempDir(), "empty.log")
	appendTo(t, empty, "")
	res, err = readPoolerLog(ctx, empty, memCursors{}, 16<<20, testNow)
	require.NoError(t, err)
	require.Equal(t, testNow.UnixMilli(), res.Cursors[markKey])
}

// passe reads a pass then saves its positions and its mark, like the
// collector (SaveIngest): the mark of the previous pass is fed back in.
func passe(t *testing.T, path string, cur memCursors) IngestResult {
	t.Helper()
	res, err := readLog(context.Background(), path, cur, 16<<20)
	require.NoError(t, err)
	for k, v := range res.Cursors {
		cur[k] = v
	}
	return res
}

// Two different failures of the same millisecond are two errors; the same
// raw line reread after the mark is discarded.
func TestReadPoolerLog_SameMillisecondDistinctLines(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pgbouncer.log")
	a := "2026-11-12 10:00:05.121 UTC [1] WARNING C-0x1: a/b@1.2.3.4:5 pooler error: password authentication failed\n"
	b := "2026-11-12 10:00:05.121 UTC [1] WARNING C-0x2: a/b@1.2.3.4:6 pooler error: no such user\n"
	cur := memCursors{}
	appendTo(t, path, a+b)
	require.Len(t, passe(t, path, cur).Errors, 2, "same millisecond, distinct lines")

	// replay (journalctl SIGKILL): everything is already known
	appendTo(t, path, a+b)
	require.Empty(t, passe(t, path, cur).Errors)

	// a third line of the same millisecond, read later, is new;
	// the same raw line reread right after is not.
	c := "2026-11-12 10:00:05.121 UTC [1] WARNING C-0x3: a/b@1.2.3.4:7 pooler error: password authentication failed\n"
	appendTo(t, path, c+a)
	require.Len(t, passe(t, path, cur).Errors, 1)

	// one millisecond later: the fingerprints of the previous one are forgotten
	d := "2026-11-12 10:00:05.122 UTC [1] WARNING C-0x4: a/b@1.2.3.4:8 pooler error: no such user\n"
	appendTo(t, path, d+a+d)
	res := passe(t, path, cur)
	require.Len(t, res.Errors, 1)
	require.Equal(t, time.Date(2026, 11, 12, 10, 0, 5, 122e6, time.UTC).UnixMilli(), cur[markKey])
}

// The mark (timestamp and fingerprints) of a pass is reread on the next.
func TestReadPoolerLog_MarkCarriedAcrossPasses(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pgbouncer.log")
	cur := memCursors{}
	appendTo(t, path, warnLine)
	res := passe(t, path, cur)
	require.Len(t, res.Errors, 1)
	require.Contains(t, res.Cursors, markKey)
	require.NotEqual(t, testMark, cur[markKey], "the returned mark replaces the starting one")
	appendTo(t, path, warnLine+warnLine2)
	res = passe(t, path, cur)
	require.Len(t, res.Errors, 1, "warnLine is replayed, warnLine2 is new")
	require.Equal(t, "password authentication failed", res.Errors[0].Message[len("pooler error: "):])
	appendTo(t, path, warnLine2+warnLine)
	require.Empty(t, passe(t, path, cur).Errors)
}

// An old mark (timestamp only, without fingerprints) is still readable.
func TestReadPoolerLog_OldMarkWithoutHashesLoads(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pgbouncer.log")
	mark := time.Date(2026, 11, 12, 10, 0, 5, 121e6, time.UTC).UnixMilli()
	cur := memCursors{markKey: mark}
	appendTo(t, path, warnLine+warnLine2)
	res := passe(t, path, cur)
	require.Len(t, res.Errors, 2, "without fingerprints, the lines of the mark's millisecond are new")
	appendTo(t, path, warnLine+warnLine2)
	require.Empty(t, passe(t, path, cur).Errors, "then their fingerprints are known")
}

// A line dated more than 5 min in the future, or without a timestamp, is
// ingested only once (journalctl replays do not count it again), at the
// read time.
func TestReadPoolerLog_FutureLineIngestedOnce(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pgbouncer.log")
	future := "2999-01-01 00:00:00.000 UTC [1] WARNING C-0x1: a/b@1.2.3.4:5 pooler error: no such user\n"
	undated := "2026-11-12 10:00:05.121 CET [1] WARNING boom\n"
	cur := memCursors{}
	for i := 0; i < 3; i++ {
		appendTo(t, path, future+undated)
		res := passe(t, path, cur)
		if i == 0 {
			require.Len(t, res.Errors, 2)
			for _, e := range res.Errors {
				require.Equal(t, testNow, e.At)
			}
		} else {
			require.Empty(t, res.Errors, "passe %d", i)
		}
	}
	// a different future line is still ingested
	appendTo(t, path, strings.Replace(future, "no such user", "other", 1))
	require.Len(t, passe(t, path, cur).Errors, 1)
}

// The mark does not exceed the read time: a line dated +4 min 59 s
// does not hide the real lines that follow.
func TestReadPoolerLog_NearFutureLineDoesNotMaskGenuine(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pgbouncer.log")
	line := func(at time.Time, who string) string {
		return at.Format("2006-01-02 15:04:05.000") + " UTC [1] WARNING C-0x1: a/b@1.2.3.4:5 pooler error: " + who + "\n"
	}
	soon := testNow.Add(4*time.Minute + 59*time.Second)
	cur := memCursors{}
	appendTo(t, path, line(soon, "no such user"))
	res := passe(t, path, cur)
	require.Len(t, res.Errors, 1)
	require.Equal(t, testNow, res.Errors[0].At, "date bounded to the read time")
	require.LessOrEqual(t, cur[markKey], testNow.UnixMilli())
	appendTo(t, path, line(soon, "no such user")+line(testNow.Add(time.Second), "password authentication failed"))
	res = passe(t, path, cur)
	require.Len(t, res.Errors, 1, "the replay is discarded, the real line is counted")
	require.Contains(t, res.Errors[0].Message, "password authentication failed")
}

// M9: lines of the administration account from the loopback (the
// collector, PgBouncer on the "host" network) are discarded on the validated
// fields; never by text search, a client chooses its names.
func TestReadPoolerLog_AdminLines(t *testing.T) {
	admin := "2026-11-12 10:00:05.121 UTC [1] WARNING C-0x1: pgbouncer/pgbouncer_admin@127.0.0.1:40000 pooler error: password authentication failed"
	_, ok := parsePoolerLine([]byte(admin))
	require.False(t, ok, "administration, loopback: discarded")
	e, ok := parsePoolerLine([]byte(strings.Replace(admin, "127.0.0.1", "203.0.113.9", 1)))
	require.True(t, ok, "same account from another address: kept")
	require.Equal(t, "pgbouncer_admin", e.User)
	// hostile name: unsafe tokens, kept and counted
	hostile := "2026-11-12 10:00:05.121 UTC [1] WARNING C-0x1: x/pgbouncer_admin@127.0.0.1:1@203.0.113.9:40000 pooler error: no such user"
	_, ok = parsePoolerLine([]byte(hostile))
	require.True(t, ok, "a name containing \"pgbouncer_admin@127.0.0.1: \" does not hide the failure")
	path := filepath.Join(t.TempDir(), "pgbouncer.log")
	appendTo(t, path, hostile+"\n"+admin+"\n")
	require.Len(t, passe(t, path, memCursors{}).Errors, 1)
}

// M2: after a capped read, the lag is the age of the oldest
// unread line; when all is read, it is zero.
func TestReadPoolerLog_LagIsAgeOfOldestUnreadLine(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pgbouncer.log")
	recent := "2026-11-12 17:50:00.500 UTC [1] LOG stats: 0\n"
	appendTo(t, path, strings.Repeat(logLine, (maxFileRead/len(logLine))+1)+recent)
	cur := memCursors{}
	res := passe(t, path, cur)
	// The oldest unread line is a 10:00:05.121 line, not the last one.
	require.Equal(t, 7*3600+59*60+54, res.LagSeconds, "10:00:05.121 -> 18:00:00")
	res = passe(t, path, cur)
	require.Zero(t, res.LagSeconds, "all is read")
}
