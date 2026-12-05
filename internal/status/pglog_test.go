package status

import (
	"context"
	"encoding/json"
	"maps"

	"bytes"
	"github.com/jackc/pgx/v5"
	"os"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/stretchr/testify/require"
)

func TestParsePgJSON(t *testing.T) {
	raw, err := os.ReadFile("testdata/pg18.jsonl")
	require.NoError(t, err)
	line := bytes.TrimSpace(bytes.SplitN(raw, []byte("\n"), 2)[0])
	e, ok := parsePgJSON(line)
	require.True(t, ok)
	require.Equal(t, "postgres", e.Source)
	require.Equal(t, "ERROR", e.Severity)
	require.Equal(t, "22012", e.SQLState)
	require.NotEmpty(t, e.Database)
	require.NotEmpty(t, e.User)
	require.Equal(t, "division by zero", e.Message)
	require.Equal(t, time.Date(2026, 11, 12, 14, 18, 44, 829_000_000, time.UTC), e.At)
	require.Equal(t, "project_app", e.Database)
	require.Equal(t, "postgres", e.User)

	// detail, statement and hint are never copied
	e, ok = parsePgJSON([]byte(`{"timestamp":"2026-11-12 14:18:44.829 UTC","error_severity":"ERROR","state_code":"23505","message":"m","detail":"SECRET","hint":"SECRET","statement":"SECRET"}`))
	require.True(t, ok)
	require.NotContains(t, e.Message+e.SQLState+e.Database+e.User, "SECRET")

	for _, sev := range []string{"LOG", "WARNING", ""} {
		_, ok = parsePgJSON([]byte(`{"error_severity":"` + sev + `","message":"x"}`))
		require.False(t, ok, sev)
	}
	_, ok = parsePgJSON([]byte(`not json`))
	require.False(t, ok)

	e, ok = parsePgJSON([]byte(`{"timestamp":"2026-11-12 14:18:44.829 UTC","error_severity":"FATAL","message":"` + strings.Repeat("é", 1000) + `"}`))
	require.True(t, ok)
	require.LessOrEqual(t, len(e.Message), 300)
	require.True(t, utf8.ValidString(e.Message))
	require.Greater(t, len(e.Message), 290)
}

func TestScanLines(t *testing.T) {
	lines, consumed, skipped, still := scanLines([]byte("a\nbb\ncc"), 100, false)
	require.Equal(t, [][]byte{[]byte("a"), []byte("bb")}, lines)
	require.Equal(t, 5, consumed)
	require.Zero(t, skipped)
	require.False(t, still)

	// line too long, entirely in the buffer
	buf := append(bytes.Repeat([]byte("x"), 20), "\nok\n"...)
	lines, consumed, skipped, still = scanLines(buf, 10, false)
	require.Equal(t, [][]byte{[]byte("ok")}, lines)
	require.Equal(t, len(buf), consumed)
	require.Equal(t, 1, skipped)
	require.False(t, still)

	// straddling two reads
	lines, consumed, skipped, still = scanLines(bytes.Repeat([]byte("x"), 20), 10, false)
	require.Empty(t, lines)
	require.Equal(t, 20, consumed)
	require.Equal(t, 1, skipped)
	require.True(t, still)
	lines, consumed, skipped, still = scanLines([]byte("xxx\ntail1\npart"), 10, true)
	require.Equal(t, [][]byte{[]byte("tail1")}, lines)
	require.Equal(t, 10, consumed)
	require.Zero(t, skipped, "already counted")
	require.False(t, still)
}

func TestParsePgJSON_BadTimestamp(t *testing.T) {
	_, ok, bad := parseRecord([]byte(`{"timestamp":"yesterday","error_severity":"ERROR","message":"x"}`))
	require.False(t, ok)
	require.True(t, bad)
	_, ok, bad = parseRecord([]byte(`{"timestamp":"yesterday","error_severity":"LOG","message":"x"}`))
	require.False(t, ok)
	require.False(t, bad, "outside severity: not a read error")
}

func TestParsePgJSON_RedactsValues(t *testing.T) {
	mk := func(state, msg string) string {
		b, _ := json.Marshal(map[string]string{"timestamp": "2026-11-12 14:18:44.829 UTC",
			"error_severity": "ERROR", "state_code": state, "message": msg})
		return string(b)
	}
	cases := []struct{ state, in, want string }{
		{"22P02", `invalid input syntax for type integer: "a"b"secret"`, `invalid input syntax for type integer …`},
		{"42601", `syntax error at or near "s3cr3t"`, `syntax error at or near …`},
		{"P0001", `token=abc`, `…`},
		{"P0001", `x: token=abc`, `…`},
		{"P0004", `assertion failed: token=abc`, `…`},
		{"P0003", `query returned more than one row`, `…`},
		{"XX000", `boom 'token=abc' end`, `boom …`},
		{"", `value: secret`, `value …`},
		{"22003", `value out of range`, `value out of range`},
		{"42P01", `relation "users" does not exist`, `relation "users" does not exist`},
		{"23505", `duplicate key value violates unique constraint "u_email"`, `duplicate key value violates unique constraint "u_email"`},
	}
	for _, c := range cases {
		e, ok := parsePgJSON([]byte(mk(c.state, c.in)))
		require.True(t, ok)
		require.Equal(t, c.want, e.Message, c.state+" "+c.in)
		require.NotContains(t, e.Message, "secret")
		require.NotContains(t, e.Message, "token")
	}
}

// ---- fake server -------------------------------------------------------

type fakeLogs struct {
	files     []string          // order of pg_ls_logdir
	content   map[string][]byte // name -> content
	cursors   map[string]int64
	dataRead  int64
	headCalls int // head queries
}

func (f *fakeLogs) LogCursors(_ context.Context, _ string) (map[string]int64, error) {
	return maps.Clone(f.cursors), nil
}

type fakeRows struct {
	pgx.Rows
	f *fakeLogs
	i int
}

func (r *fakeRows) Next() bool { r.i++; return r.i <= len(r.f.files) }
func (r *fakeRows) Scan(d ...any) error {
	n := r.f.files[r.i-1]
	*d[0].(*string) = n
	*d[1].(*int64) = int64(len(r.f.content[n]))
	return nil
}
func (r *fakeRows) Close()     {}
func (r *fakeRows) Err() error { return nil }

type fakeRow struct{ vals []any }

func (r fakeRow) Scan(d ...any) error {
	for i, v := range r.vals {
		*d[i].(*[]byte) = v.([]byte)
	}
	return nil
}

func (f *fakeLogs) Query(_ context.Context, sql string, _ ...any) (pgx.Rows, error) {
	if sql != listSQL {
		panic("unexpected query: " + sql)
	}
	return &fakeRows{f: f}, nil
}

func (f *fakeLogs) QueryRow(_ context.Context, sql string, a ...any) pgx.Row {
	name := a[0].(string)
	c := f.content[name]
	switch sql {
	case headSQL: // (name, fingerprint length, position)
		f.headCalls++
		hl, pos := a[1].(int64), a[2].(int64)
		var prev []byte
		if pos > 0 && pos <= int64(len(c)) {
			prev = c[pos-1 : pos]
		}
		return fakeRow{[]any{c[:hl], prev}}
	case dataSQL: // (name, position, length)
		pos, n := a[1].(int64), a[2].(int64)
		end := min(pos+n, int64(len(c)))
		f.dataRead += end - pos
		return fakeRow{[]any{c[pos:end]}}
	}
	panic("unexpected query: " + sql)
}

func (f *fakeLogs) seen(name string, pos int64) {
	c := f.content[name]
	f.cursors["pg:"+name] = pos
	f.cursors["pg:"+name+"#head"] = fingerprint(c[:min(int64(256), pos)])
}

func errLine(state, msg string) string {
	return `{"timestamp":"2026-11-12 14:18:44.829 UTC","user":"u","dbname":"d","error_severity":"ERROR","state_code":"` + state + `","message":"` + msg + `"}` + "\n"
}

func TestReadPgLogs_ReusedFileRestarts(t *testing.T) {
	pad := strings.Repeat("p", 300)
	old := errLine("23505", pad)
	t.Run("other start", func(t *testing.T) {
		// the first line has the length of the old file: the byte before the position is indeed '\n'
		nw := errLine("22012", pad) + errLine("22012", "n2") + errLine("22012", "n3") + errLine("22012", "n4")
		require.Greater(t, len(nw), len(old))
		f := &fakeLogs{files: []string{"a.json"}, content: map[string][]byte{"a.json": []byte(nw)}, cursors: map[string]int64{}}
		f.content["a.json"] = []byte(nw)
		f.cursors["pg:a.json"] = int64(len(old))
		f.cursors["pg:a.json#head"] = fingerprint([]byte(old)[:256])
		res, err := ReadPgLogs(context.Background(), f, f)
		require.NoError(t, err)
		require.Len(t, res.Errors, 4, "reread from 0")
		require.Equal(t, int64(len(nw)), res.Cursors["pg:a.json"])
	})
	t.Run("same start, previous byte not a newline", func(t *testing.T) {
		nw := strings.TrimSuffix(old, "\n") + " \n" + errLine("22012", "n2")
		f := &fakeLogs{files: []string{"a.json"}, content: map[string][]byte{"a.json": []byte(nw)}, cursors: map[string]int64{}}
		f.cursors["pg:a.json"] = int64(len(old))
		f.cursors["pg:a.json#head"] = fingerprint([]byte(old)[:256])
		res, err := ReadPgLogs(context.Background(), f, f)
		require.NoError(t, err)
		require.Len(t, res.Errors, 2)
	})
	t.Run("same file that grew: we continue", func(t *testing.T) {
		nw := old + errLine("22012", "n2")
		f := &fakeLogs{files: []string{"a.json"}, content: map[string][]byte{"a.json": []byte(nw)}, cursors: map[string]int64{}}
		f.cursors["pg:a.json"] = int64(len(old))
		f.cursors["pg:a.json#head"] = fingerprint([]byte(old)[:256])
		res, err := ReadPgLogs(context.Background(), f, f)
		require.NoError(t, err)
		require.Len(t, res.Errors, 1)
		require.Equal(t, int64(len(nw)), res.Cursors["pg:a.json"])
	})
	t.Run("file never seen: size, without reading", func(t *testing.T) {
		f := &fakeLogs{files: []string{"b.json", "x.log"}, content: map[string][]byte{"b.json": []byte(old), "x.log": []byte("zzz")}, cursors: map[string]int64{}}
		res, err := ReadPgLogs(context.Background(), f, f)
		require.NoError(t, err)
		require.Empty(t, res.Errors)
		require.Equal(t, int64(len(old)), res.Cursors["pg:b.json"])
		require.Equal(t, fingerprint([]byte(old)[:256]), res.Cursors["pg:b.json#head"])
		require.NotContains(t, res.Cursors, "pg:x.log")
		require.Equal(t, int64(len(old)+3), res.LogBytes, "all the files of the folder")
		require.Zero(t, f.dataRead)
	})
	t.Run("unreadable timestamp: counted, not ingested", func(t *testing.T) {
		nw := strings.Replace(errLine("22012", "m"), "2026-11-12 14:18:44.829 UTC", "anything at all", 1)
		f := &fakeLogs{files: []string{"a.json"}, content: map[string][]byte{"a.json": []byte(nw)}, cursors: map[string]int64{}}
		f.seen("a.json", 0)
		res, err := ReadPgLogs(context.Background(), f, f)
		require.NoError(t, err)
		require.Empty(t, res.Errors)
		require.Equal(t, 1, res.Skipped)
	})
}

func TestReadPgLogs_PassCapAcrossFiles(t *testing.T) {
	line := strings.Repeat("a", 63) + "\n" // 64 bytes, invalid JSON: ignored
	body := []byte(strings.Repeat(line, (4<<20)/64))
	f := &fakeLogs{files: []string{"a.json", "b.json", "c.json"}, content: map[string][]byte{"a.json": body, "b.json": body, "c.json": body}, cursors: map[string]int64{}}
	for _, n := range f.files {
		f.seen(n, 0)
	}
	res, err := ReadPgLogs(context.Background(), f, f)
	require.NoError(t, err)
	require.Equal(t, int64(8<<20)+lagProbe, f.dataRead, "8 MiB per pass, and a probe to date the lag")
	require.Equal(t, int64(4<<20), res.Cursors["pg:a.json"])
	require.Equal(t, int64(4<<20), res.Cursors["pg:b.json"])
	require.Zero(t, res.Cursors["pg:c.json"])
	// the next pass catches up with the last one
	maps.Copy(f.cursors, res.Cursors)
	f.dataRead = 0
	res, err = ReadPgLogs(context.Background(), f, f)
	require.NoError(t, err)
	require.Equal(t, int64(4<<20), f.dataRead)
	require.Equal(t, int64(4<<20), res.Cursors["pg:c.json"])
}

func TestReadPgLogs_SkipCarriesAcrossChunks(t *testing.T) {
	pad := strings.Repeat(strings.Repeat("a", 63)+"\n", (readChunk-100<<10)/64)
	require.Equal(t, readChunk-100<<10, len(pad))
	huge := strings.Repeat("h", 300<<10) + "\n" // starts 100 KiB before the end of the first chunk
	content := pad + huge + errLine("23505", "after")
	f := &fakeLogs{files: []string{"a.json"}, content: map[string][]byte{"a.json": []byte(content)}, cursors: map[string]int64{}}
	f.seen("a.json", 0)
	res, err := ReadPgLogs(context.Background(), f, f)
	require.NoError(t, err)
	require.Equal(t, 1, res.Skipped, "the huge line is only counted once")
	require.Len(t, res.Errors, 1)
	require.Equal(t, "after", res.Errors[0].Message)
	require.Equal(t, int64(len(content)), res.Cursors["pg:a.json"])
}

func TestReadPgLogs_SteadyStateOneHeadQuery(t *testing.T) {
	f := &fakeLogs{content: map[string][]byte{}, cursors: map[string]int64{}}
	for _, n := range []string{"a.json", "b.json", "c.json", "d.json", "e.json", "f.json"} {
		f.files = append(f.files, n)
		f.content[n] = []byte(errLine("23505", "x") + errLine("23505", "y"))
	}
	res, err := ReadPgLogs(context.Background(), f, f) // first view
	require.NoError(t, err)
	require.Equal(t, 6, f.headCalls)
	maps.Copy(f.cursors, res.Cursors)

	f.headCalls, f.dataRead = 0, 0
	res, err = ReadPgLogs(context.Background(), f, f) // nothing changed
	require.NoError(t, err)
	require.Zero(t, f.headCalls)
	require.Zero(t, f.dataRead)
	require.Empty(t, res.Errors)

	f.content["f.json"] = append(f.content["f.json"], errLine("22012", "z")...)
	f.headCalls = 0
	res, err = ReadPgLogs(context.Background(), f, f)
	require.NoError(t, err)
	require.Equal(t, 1, f.headCalls, "one head query, for the only file that grew")
	require.Len(t, res.Errors, 1)
	require.Equal(t, int64(len(f.content["f.json"])), res.Cursors["pg:f.json"])
	require.NotContains(t, res.Cursors, "pg:a.json", "unchanged positions not rewritten")
}

// M2: after a capped pass, the lag is the age of the oldest
// unread line.
func TestReadPgLogs_LagIsAgeOfOldestUnreadLine(t *testing.T) {
	now := time.Date(2026, 11, 12, 14, 28, 44, 0, time.UTC) // 10 min after errLine
	line := errLine("23505", strings.Repeat("a", 500))
	body := []byte(strings.Repeat(line, (9<<20)/len(line)+1)) // more than the file cap (4 MiB)
	f := &fakeLogs{files: []string{"a.json"}, content: map[string][]byte{"a.json": body}, cursors: map[string]int64{}}
	f.seen("a.json", 0)
	res, err := readPgLogs(context.Background(), f, f, now)
	require.NoError(t, err)
	require.Less(t, res.Cursors["pg:a.json"], int64(len(body)))
	require.Equal(t, 600-1, res.LagSeconds, "14:18:44.829 -> 14:28:44.000")

	// Everything is read: no lag.
	f2 := &fakeLogs{files: []string{"a.json"}, content: map[string][]byte{"a.json": []byte(line + line)}, cursors: map[string]int64{}}
	f2.seen("a.json", 0)
	res, err = readPgLogs(context.Background(), f2, f2, now)
	require.NoError(t, err)
	require.Zero(t, res.LagSeconds)
}

// A file shorter than the memorized position is a rotated file
// (log_truncate_on_rotation reuses the names): start again from 0, without loss.
func TestReadPgLogs_FileShrunkIsRotation(t *testing.T) {
	old := errLine("23505", strings.Repeat("p", 300))
	nw := errLine("22012", "n1")
	require.Less(t, len(nw), len(old))
	f := &fakeLogs{files: []string{"a.json"}, content: map[string][]byte{"a.json": []byte(nw)}, cursors: map[string]int64{}}
	f.cursors["pg:a.json"] = int64(len(old))
	f.cursors["pg:a.json#head"] = fingerprint([]byte(old)[:256])
	res, err := ReadPgLogs(context.Background(), f, f)
	require.NoError(t, err)
	require.Len(t, res.Errors, 1, "reread from 0")
	require.Equal(t, int64(len(nw)), res.Cursors["pg:a.json"])
	require.Zero(t, res.LostBytes)
}

// Only the "logs trim" truncations are losses, counted once.
func TestTrimLoss_CountedOnce(t *testing.T) {
	t0 := time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
	entries := []TrimEntry{{File: "a.json", At: t0, Bytes: 300}, {File: "b.json", At: t0, Bytes: 200}}
	lost, cur := trimLoss(entries, 0, false)
	require.EqualValues(t, 500, lost)
	require.Equal(t, t0.UnixNano(), cur)

	lost, cur2 := trimLoss(entries, cur, true)
	require.Zero(t, lost, "already counted")
	require.Equal(t, cur, cur2)

	entries = append(entries, TrimEntry{File: "a.json", At: t0.Add(10 * time.Minute), Bytes: 7})
	lost, cur = trimLoss(entries, cur, true)
	require.EqualValues(t, 7, lost)
	require.Equal(t, t0.Add(10*time.Minute).UnixNano(), cur)
}
