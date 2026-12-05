package status

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/basalith/basalith/internal/store"
	"github.com/basalith/basalith/internal/units"
)

// PoolerLogPath is the file where basalith-pooler-log copies the PgBouncer
// logs (decision 5). It is created at install time.
const PoolerLogPath = units.PoolerLogPath

// poolerKey is the cursor key of this file in Cursors.
const poolerKey = "pooler"

// ErrNoPoolerLog: the file does not exist (service not installed yet). This
// is not a fault: the collector then counts 0 with no step code.
var ErrNoPoolerLog = errors.New("pooler log missing")

// ReadPoolerLog reads the new lines of path from the position
// Cursors["pooler"], at most maxFileRead bytes per call. Positions are
// returned in the result, without saving anything; an unchanged position is not
// listed. The file is dedicated and created at install time: with no known
// position, we read from the start.
//
// Emptying (PgBouncer writes at least one line per minute: the file is
// never "already all read" at the start of a pass): if the read reaches the
// size noted at the start of the pass and that size exceeds
// truncateAbove, the file is emptied and the position goes back to 0; the writer,
// in append mode, continues at the start. Lines written between the end of the read
// and the emptying are lost without being counted: this is the accepted cost of
// decision 5. Absolute cap: if more than 4 × truncateAbove remain to be read, the
// file is emptied without reading and the abandoned bytes are returned in
// LostBytes.
//
// Replay: journalctl only writes its cursor on exit; after a hard
// stop (OOM, SIGKILL, power cut), it copies again everything it had
// copied since the last clean stop, and at its first start the last 10
// lines of the journal. The high mark is returned with the position
// for the same SaveIngest: it is the pair (maximum ingested timestamp in ms,
// Cursors["pooler#at"]; SHA-256 fingerprints of the raw lines ingested at that
// millisecond, Cursors["pooler#h0"...]). A line dated before the mark is
// discarded; at the millisecond of the mark, it is only if its
// fingerprint is known: two distinct failures in the same millisecond make
// two errors. Fingerprints fit in 8 bytes (63 useful bits of the
// SHA-256) and are capped at maxMarkHashes per millisecond: beyond that, the
// line is ingested without being kept. An old mark (timestamp only)
// is readable: without fingerprints, every line of its millisecond is new. Without a
// mark (first pass), the mark is the read time: what precedes
// the first read is not ingested. The mark advances line by line: a
// replay read in the same pass as the originals is discarded too.
//
// At: the timestamp of the line if it is readable (in UTC); a line older than 7
// days (retention) is discarded. A line without a readable timestamp or dated more than
// futureSlack in the future takes the read time and does not advance the
// mark (otherwise a single badly dated line would hide the following ones):
// so that a replay does not count it again, the fingerprint of the last maxUndated is
// kept (Cursors["pooler#u0"...], ring, next index "pooler#un"). A
// line dated less than futureSlack in the future (clock drift) is
// treated as a dated line, At bounded to the read time.
func ReadPoolerLog(ctx context.Context, path string, c Cursors, truncateAbove int64) (IngestResult, error) {
	return readPoolerLog(ctx, path, c, truncateAbove, time.Now().UTC())
}

// markKey: key of the high mark (see ReadPoolerLog).
const markKey = poolerKey + "#at"

const (
	hashKeyPrefix  = poolerKey + "#h" // fingerprints of the mark's millisecond
	undatedPrefix  = poolerKey + "#u" // ring of fingerprints of badly dated lines
	undatedNextKey = poolerKey + "#un"
	maxMarkHashes  = 64
	maxUndated     = 32
	futureSlack    = 5 * time.Minute
)

// lineHash: 8 bytes of the SHA-256 of the raw line, never 0 (0 marks a
// free slot).
func lineHash(line []byte) int64 {
	sum := sha256.Sum256(line)
	v := int64(binary.BigEndian.Uint64(sum[:8]) >> 1)
	if v == 0 {
		v = 1
	}
	return v
}

// slots reads the non-empty slots prefix0...prefix{n-1} of saved.
func slots(saved map[string]int64, prefix string, n int) []int64 {
	var out []int64
	for i := 0; i < n; i++ {
		if v := saved[prefix+strconv.Itoa(i)]; v != 0 {
			out = append(out, v)
		}
	}
	return out
}

// putSlots writes vals into prefix0...prefix{n-1} (0 for the free ones), without
// rewriting what has not changed.
func putSlots(out, saved map[string]int64, prefix string, n int, vals []int64) {
	for i := 0; i < n; i++ {
		var v int64
		if i < len(vals) {
			v = vals[i]
		}
		k := prefix + strconv.Itoa(i)
		if old, ok := saved[k]; (ok && old != v) || (!ok && v != 0) {
			out[k] = v
		}
	}
}

func readPoolerLog(ctx context.Context, path string, c Cursors, truncateAbove int64, now time.Time) (IngestResult, error) {
	res := IngestResult{Cursors: map[string]int64{}}
	// Without following a symbolic link or blocking on a FIFO; opened
	// read-write so it can be emptied, by descriptor.
	f, err := os.OpenFile(path, os.O_RDWR|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return res, ErrNoPoolerLog
	}
	if err != nil {
		return res, fmt.Errorf("opening the pooler log: %w", err)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return res, fmt.Errorf("reading the pooler log: %w", err)
	}
	if !st.Mode().IsRegular() {
		return res, errors.New("pooler log: not a regular file")
	}
	saved, err := c.LogCursors(ctx, poolerKey)
	if err != nil {
		return res, err
	}
	old, known := saved[poolerKey]
	pos, size := old, st.Size()
	if pos < 0 || pos > size {
		pos = 0 // file emptied or replaced
	}
	oldMark, haveMark := saved[markKey]
	if !haveMark {
		oldMark = now.UnixMilli()
	}
	mark := oldMark
	// Fingerprints of the mark's millisecond (empty for a fresh mark).
	markHashes := slots(saved, hashKeyPrefix, maxMarkHashes)
	undated := slots(saved, undatedPrefix, maxUndated)
	undatedNext := int(saved[undatedNextKey])
	if undatedNext < 0 || undatedNext >= maxUndated {
		undatedNext = 0
	}
	save := func() {
		putSlots(res.Cursors, saved, hashKeyPrefix, maxMarkHashes, markHashes)
		putSlots(res.Cursors, saved, undatedPrefix, maxUndated, undated)
		if undatedNext != int(saved[undatedNextKey]) {
			res.Cursors[undatedNextKey] = int64(undatedNext)
		}
		if !known || pos != old {
			res.Cursors[poolerKey] = pos
		}
		if !haveMark || mark != oldMark {
			res.Cursors[markKey] = mark
		}
	}

	if size-pos > 4*truncateAbove {
		if err := f.Truncate(0); err != nil {
			return res, fmt.Errorf("emptying the pooler log: %w", err)
		}
		res.LostBytes = size - pos
		pos = 0
		save()
		return res, nil
	}

	if pos < size {
		buf := make([]byte, min(size-pos, int64(maxFileRead)))
		n, err := f.ReadAt(buf, pos)
		if err != nil && !errors.Is(err, io.EOF) {
			return res, fmt.Errorf("reading the pooler log: %w", err)
		}
		buf = buf[:n]
		// Resuming in the middle of a line that is too long: the byte before the
		// position is not a newline, the rest is dropped.
		skipping := false
		if pos > 0 {
			var prev [1]byte
			if _, err := f.ReadAt(prev[:], pos-1); err != nil {
				return res, fmt.Errorf("reading the pooler log: %w", err)
			}
			if prev[0] != '\n' {
				skipping = true
				res.Skipped++
			}
		}
		lines, consumed, skipped, _ := scanLines(buf, maxLine, skipping)
		res.Skipped += skipped
		for _, l := range lines {
			e, ok := parsePoolerLine(l)
			if !ok {
				continue
			}
			fp := lineHash(l)
			if !e.At.IsZero() && e.At.Before(now.Add(-retention)) {
				continue // too old: a replay, not a current error
			}
			if e.At.IsZero() || e.At.After(now.Add(futureSlack)) {
				// unreadable or doubtful clock: kept once, without touching the mark
				if slices.Contains(undated, fp) {
					continue
				}
				if len(undated) < maxUndated {
					undated = append(undated, fp)
				} else {
					undated[undatedNext] = fp
				}
				undatedNext = (undatedNext + 1) % maxUndated
				e.At = now
				res.Errors = append(res.Errors, e)
				continue
			}
			// The mark never exceeds the read time: a line dated
			// a few minutes in the future does not hide the following ones.
			ms := min(e.At.UnixMilli(), now.UnixMilli())
			switch {
			case ms < mark:
				continue // already ingested (journalctl replay)
			case ms == mark:
				if slices.Contains(markHashes, fp) {
					continue
				}
				if len(markHashes) < maxMarkHashes {
					markHashes = append(markHashes, fp)
				}
			default:
				mark = ms
				markHashes = append(markHashes[:0], fp)
			}
			if e.At.After(now) {
				e.At = now
			}
			res.Errors = append(res.Errors, e)
		}
		pos += int64(consumed)
	}
	if pos < size {
		buf := make([]byte, min(size-pos, int64(lagProbe)))
		n, _ := f.ReadAt(buf, pos)
		if age := lineAge(buf[:n], now, poolerStamp); age >= 0 {
			res.LagSeconds = age
		}
	}
	if pos == size && size > truncateAbove {
		if err := f.Truncate(0); err != nil {
			return res, fmt.Errorf("emptying the pooler log: %w", err)
		}
		pos = 0
	}
	save()
	return res, nil
}

// poolerLine: "<date> <time> UTC [pid] <SEVERITY> <rest>" (PgBouncer 1.24,
// journald --output=cat output; format documented in guard/fail2ban.go).
var poolerLine = regexp.MustCompile(`^(\d{4}-\d\d-\d\d \d\d:\d\d:\d\d\.\d+ \S+) \[\d+\] (WARNING|ERROR|FATAL) (.*)$`)

// tsPooler: the PgBouncer server in the container writes in UTC.
const tsPooler = "2006-01-02 15:04:05 UTC"

// poolerStampLine: start of any dated line of the log, of any severity.
var poolerStampLine = regexp.MustCompile(`^(\d{4}-\d\d-\d\d \d\d:\d\d:\d\d(?:\.\d+)? UTC) `)

// poolerStamp reads the timestamp of a PgBouncer log line.
func poolerStamp(line []byte) (time.Time, bool) {
	m := poolerStampLine.FindSubmatch(line)
	if m == nil {
		return time.Time{}, false
	}
	at, err := time.Parse(tsPooler, string(m[1]))
	return at.UTC(), err == nil
}

// poolerConn: connection prefix "C-0x...: database/user@address:port".
// Database and user come from the client: only safe tokens are kept
// (same form as the fail2ban filter).
var (
	poolerConnAny  = regexp.MustCompile(`^[CS]-0x[0-9a-f]+: `)
	poolerConnSafe = regexp.MustCompile(`^([CS])-0x[0-9a-f]+: ((?:[a-z0-9_]{1,64}|\(nodb\))/(?:[a-z0-9_]{1,64}|\(nouser\)))@(\S+) (.*)$`)
)

const poolerErrorPrefix = "pooler error: "

// tlsPeerEOF: a client that left without close_notify after a successful
// handshake (line with no connection prefix, seen on a VM with PgBouncer
// 1.24.0 and OpenSSL 3.5); no query failed.
var tlsPeerEOF = regexp.MustCompile(`^tls_sbufio_recv: read failed: .*unexpected eof while reading$`)

// parsePoolerLine reads a line of the PgBouncer log. Only WARNING, ERROR
// and FATAL are kept. A line that starts with a tab or a
// space is the continuation of a name containing a newline (PgBouncer does not
// escape it): ignored. The client's address and port are kept
// nowhere. At is the timestamp of the line, empty if it is not readable or is not
// in UTC: ReadPoolerLog then bounds it to the read time.
//
// One error per failure: for a client connection ("C-0x..."), only the
// "pooler error: ..." message is kept, the one PgBouncer sends to the client
// when disconnecting it (same definition as guard/fail2ban.go). PgBouncer 1.24
// writes before it an ERROR of the same failure ("password authentication failed"
// then "pooler error: SASL authentication failed"). A connection from the
// loopback (127.0.0.0/8, ::1) is discarded: these are the TLS probes
// of install and doctor. Unsafe database or user: the address and the start
// of the message cannot be read reliably; the line is kept if it
// contains "pooler error: ", without testing the address. A TLS connection end
// without close_notify (tlsPeerEOF) is discarded: it is a client that left, not a
// failure; Basalith's probes, for their part, send close_notify.
func parsePoolerLine(line []byte) (store.LogError, bool) {
	m := poolerLine.FindSubmatch(line)
	if m == nil {
		return store.LogError{}, false
	}
	e := store.LogError{Source: "pooler", Severity: string(m[2])}
	if at, err := time.Parse(tsPooler, string(m[1])); err == nil {
		e.At = at.UTC()
	}
	rest := string(m[3])
	if tlsPeerEOF.MatchString(rest) {
		return store.LogError{}, false
	}
	switch {
	case poolerConnSafe.MatchString(rest):
		cm := poolerConnSafe.FindStringSubmatch(rest)
		if cm[1] == "C" && (loopback(cm[3]) || !strings.HasPrefix(cm[4], poolerErrorPrefix)) {
			return store.LogError{}, false
		}
		e.Database, e.User, _ = strings.Cut(cm[2], "/")
		rest = cm[4]
	case poolerConnAny.MatchString(rest):
		if strings.HasPrefix(rest, "C-") && !strings.Contains(rest, " "+poolerErrorPrefix) {
			return store.LogError{}, false
		}
		rest = "…" // doubtful database or user name: no text
	}
	e.Message = truncateUTF8(stripControl(redactPooler(rest)), maxMessage)
	return e, true
}

// loopback: the "host:port" address (IPv6 in brackets) is on the loopback.
func loopback(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// redactPooler cuts what follows the first quote or ":" of the pattern: it
// may copy client text ("unsupported startup parameter: ...").
// The "pooler error: " prefix, written by PgBouncer, is kept.
func redactPooler(msg string) string {
	pre := ""
	if strings.HasPrefix(msg, poolerErrorPrefix) {
		pre, msg = poolerErrorPrefix, msg[len(poolerErrorPrefix):]
	}
	return pre + redact("", msg)
}

// stripControl removes control characters (terminal escapes,
// carriage return, tab).
func stripControl(s string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) {
			return -1
		}
		return r
	}, s)
}
