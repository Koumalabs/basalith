package status

import (
	"context"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/basalith/basalith/internal/store"
)

// Read caps (decision 7).
const (
	maxFileRead = 4 << 20
	maxPassRead = 8 << 20
	readChunk   = 1 << 20
	maxMessage  = 300
)

// Cursors gives the memorized read positions.
type Cursors interface {
	LogCursors(ctx context.Context, prefix string) (map[string]int64, error)
}

// pgxQuerier is the minimal pgx interface, implemented by *pgxpool.Pool.
type pgxQuerier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

const (
	listSQL = `SELECT name, size FROM pg_ls_logdir() ORDER BY modification, name`
	// (name, fingerprint length, position): start of the file and the byte before the position.
	headSQL = `SELECT pg_read_binary_file('log/' || $1::text, 0, $2::bigint, true),
		CASE WHEN $3::bigint > 0 THEN pg_read_binary_file('log/' || $1::text, $3::bigint - 1, 1, true) END`
	dataSQL = `SELECT pg_read_binary_file('log/' || $1::text, $2::bigint, $3::bigint, true)`

	fpLen = 256 // bytes of the start of the file that form the fingerprint
)

// IngestResult is the result of a pass. Nothing is saved: the caller
// passes Errors and Cursors to store.SaveIngest, in one transaction.
type IngestResult struct {
	Errors   []store.LogError
	Skipped  int // lines that are too long and unreadable records
	LogBytes int64
	// LostBytes: bytes emptied without being read (absolute cap of the pooler; record
	// of "logs trim" for Postgres).
	LostBytes int64
	// LagSeconds: age, at read time, of the oldest unread line
	// (capped read); 0 if everything is read or if it cannot be dated.
	LagSeconds int
	// Cursors: new positions. "pg:<name>" is the offset, "pg:<name>#head"
	// the fingerprint of the first bytes, which detects a reused file.
	Cursors map[string]int64
}

type logFile struct {
	name string
	size int64
}

// fingerprint: FNV-64a, stored in an int64.
func fingerprint(b []byte) int64 {
	h := fnv.New64a()
	h.Write(b)
	return int64(h.Sum64())
}

// ReadPgLogs reads the jsonlog files of pg_ls_logdir() from their position.
func ReadPgLogs(ctx context.Context, q pgxQuerier, c Cursors) (IngestResult, error) {
	return readPgLogs(ctx, q, c, time.Now().UTC())
}

func readPgLogs(ctx context.Context, q pgxQuerier, c Cursors, now time.Time) (IngestResult, error) {
	res := IngestResult{Cursors: map[string]int64{}}
	rows, err := q.Query(ctx, listSQL)
	if err != nil {
		return res, fmt.Errorf("listing Postgres logs: %w", err)
	}
	var files []logFile
	for rows.Next() {
		var f logFile
		if err := rows.Scan(&f.name, &f.size); err != nil {
			rows.Close()
			return res, fmt.Errorf("listing Postgres logs: %w", err)
		}
		res.LogBytes += f.size
		if strings.HasSuffix(f.name, ".json") {
			files = append(files, f)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return res, fmt.Errorf("listing Postgres logs: %w", err)
	}
	saved, err := c.LogCursors(ctx, "pg:")
	if err != nil {
		return res, err
	}

	passLeft := int64(maxPassRead)
	lagFound := false
	for _, f := range files {
		key := "pg:" + f.name
		pos, known := saved[key]
		if known && pos == f.size {
			continue // nothing new: no query, no write
		}
		if known && (pos < 0 || pos > f.size) {
			// File rotated (log_truncate_on_rotation) or emptied by "logs trim":
			// start again from 0. The bytes emptied by "logs trim" are counted
			// from its record (trimLoss), not from the size.
			pos = 0
		}
		if !known {
			pos = f.size // first view: no catch-up
		}
		// Start of the file (fingerprint) and the byte before the position.
		var head, prev []byte
		hl := min(int64(fpLen), f.size)
		if err := q.QueryRow(ctx, headSQL, f.name, hl, pos).Scan(&head, &prev); err != nil {
			return res, fmt.Errorf("reading a Postgres log: %w", err)
		}
		if known && pos > 0 {
			fp, hasFP := saved[key+"#head"]
			ok := hasFP && int64(len(head)) >= min(int64(fpLen), pos) &&
				fp == fingerprint(head[:min(int64(fpLen), pos)]) &&
				len(prev) == 1 && prev[0] == '\n'
			if !ok {
				pos = 0 // file reused: start again from the beginning
			}
		}
		if known {
			skipping := false
			fileLeft := int64(maxFileRead)
			for pos < f.size && fileLeft > 0 && passLeft > 0 {
				n := min(int64(readChunk), f.size-pos, fileLeft, passLeft)
				var buf []byte
				if err := q.QueryRow(ctx, dataSQL, f.name, pos, n).Scan(&buf); err != nil {
					return res, fmt.Errorf("reading a Postgres log: %w", err)
				}
				if len(buf) == 0 {
					break
				}
				fileLeft -= int64(len(buf))
				passLeft -= int64(len(buf))
				lines, consumed, skipped, still := scanLines(buf, maxLine, skipping)
				skipping = still
				res.Skipped += skipped
				for _, l := range lines {
					e, ok, bad := parseRecord(l)
					if ok {
						res.Errors = append(res.Errors, e)
					} else if bad {
						res.Skipped++
					}
				}
				if consumed == 0 {
					break // incomplete line: wait for the rest
				}
				pos += int64(consumed)
			}
		}
		// Files in modification order: the first one that remains to be read holds
		// the oldest unread line.
		if known && pos < f.size && !lagFound {
			var buf []byte
			if err := q.QueryRow(ctx, dataSQL, f.name, pos, min(int64(lagProbe), f.size-pos)).Scan(&buf); err == nil {
				if age := lineAge(buf, now, pgStamp); age >= 0 {
					res.LagSeconds, lagFound = age, true
				}
			}
		}
		res.Cursors[key] = pos
		res.Cursors[key+"#head"] = fingerprint(head[:min(int64(fpLen), int64(len(head)), pos)])
	}
	return res, nil
}

type pgJSON struct {
	Timestamp string `json:"timestamp"`
	User      string `json:"user"`
	DBName    string `json:"dbname"`
	Severity  string `json:"error_severity"`
	State     string `json:"state_code"`
	Message   string `json:"message"`
}

// pgStamp reads the timestamp of a jsonlog line, of any severity.
func pgStamp(line []byte) (time.Time, bool) {
	var j pgJSON
	if json.Unmarshal(line, &j) != nil {
		return time.Time{}, false
	}
	at, err := time.Parse(tsLayout, j.Timestamp)
	return at.UTC(), err == nil
}

// The server is set to log_timezone = 'UTC' (pgsetup).
const tsLayout = "2006-01-02 15:04:05.000 UTC"

// keepMessage: SQLSTATEs whose message only carries object names or
// general causes, useful for diagnosis. All the others are cut.
var keepMessage = map[string]bool{
	"42P01": true, "42703": true, "42883": true, "42P07": true,
	"23505": true, "23503": true, "23502": true, "23514": true,
	"40P01": true, "57014": true, "53300": true,
	"28P01": true, "28000": true, "3D000": true, "42501": true,
}

// redact: refuse by default. Outside the list, the message is cut at the first
// quote (single or double) or at the first ": " and completed with " …": what
// follows is a value or a tenant's text. P0001 (RAISE EXCEPTION)
// is entirely tenant text: only "…" is left.
func redact(state, msg string) string {
	if keepMessage[state] {
		return msg
	}
	// Class P0 (PL/pgSQL: RAISE, ASSERT...): the text comes entirely from the
	// project's code, with no quote that would let it be cut.
	if strings.HasPrefix(state, "P0") {
		return "…"
	}
	cut := -1
	for _, sep := range []string{`"`, `'`, ": "} {
		if i := strings.Index(msg, sep); i >= 0 && (cut < 0 || i < cut) {
			cut = i
		}
	}
	if cut < 0 {
		return msg
	}
	return strings.TrimSpace(msg[:cut]) + " …"
}

// parseRecord reads a jsonlog line. ok: a retained error. bad: an error
// whose timestamp is unreadable, to be counted. detail, hint, statement and query,
// which carry values, are never read.
func parseRecord(line []byte) (e store.LogError, ok bool, bad bool) {
	var j pgJSON
	if err := json.Unmarshal(line, &j); err != nil {
		return store.LogError{}, false, false
	}
	switch j.Severity {
	case "ERROR", "FATAL", "PANIC":
	default:
		return store.LogError{}, false, false
	}
	at, err := time.Parse(tsLayout, j.Timestamp)
	if err != nil {
		return store.LogError{}, false, true
	}
	return store.LogError{
		At: at.UTC(), Source: "postgres", Severity: j.Severity, SQLState: j.State,
		Database: j.DBName, User: j.User, Message: truncateUTF8(redact(j.State, j.Message), maxMessage),
	}, true, false
}

// parsePgJSON: false if the severity is below ERROR, if the JSON or
// the timestamp is invalid.
func parsePgJSON(line []byte) (store.LogError, bool) {
	e, ok, _ := parseRecord(line)
	return e, ok
}

// truncateUTF8 cuts s to at most n bytes, on a character boundary.
func truncateUTF8(s string, n int) string {
	if len(s) <= n {
		return strings.ToValidUTF8(s, "")
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return strings.ToValidUTF8(s[:n], "")
}
