package status

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/basalith/basalith/internal/pgsetup"
	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/units"
)

// Cap per file; the folder is pgsetup.HostLogDir.
const (
	MaxLogFileBytes = 256 << 20

	trimKeepFor     = 7 * 24 * time.Hour
	trimKeepEntries = 500
)

// lookupPostgresUID reads the uid of an account (replaced in the tests).
var lookupPostgresUID = func(name string) (int, error) {
	uid, _, err := system.LookupIDs(name, "")
	return uid, err
}

// trimOwner is the uid of the log files: that of units.PostgresAccount,
// which is units.PostgresUID only when that uid was free at install time.
// Without the account (server installed before it existed), the uid of the
// image.
func trimOwner() int {
	if uid, err := lookupPostgresUID(units.PostgresAccount); err == nil {
		return uid
	}
	return units.PostgresUID
}

// rotateWait: wait after pg_rotate_logfile(). Nothing signals the
// end of the rotation to the same name (same file, same inode, nothing in
// current_logfiles): the syslogger handles it as soon as it gets the signal, so we
// leave a fixed, generous wait.
var rotateWait = 2 * time.Second

// TrimEntry: a file emptied by "logs trim" and what it contained.
type TrimEntry struct {
	File  string    `json:"file"`
	At    time.Time `json:"at"`
	Bytes int64     `json:"bytes"`
}

// Trim empties the .json and .log files of dir that exceed maxBytes and notes
// each truncation in units.LogTrimRecordPath. The file stays in place,
// on the same inode, without following a symbolic link or descending into
// subfolders, and only for regular files of the Postgres
// uid (checked on the open descriptor). Returns the emptied names.
//
// The file being written (the most recently modified) is opened by the
// Postgres syslogger in "w" after a time-based rotation, without O_APPEND:
// emptied from outside, its offset would stay in place and the next write
// would recreate a sparse file of the same size. Before emptying it, we run
// pg_rotate_logfile(), whose rotation to the same name reopens it in append mode.
// If this rotation fails, the file is not emptied. The other files are not
// opened by Postgres: emptied directly.
func Trim(ctx context.Context, r system.Runner, f system.Files, dir string, maxBytes int64, now time.Time) ([]string, error) {
	names, err := f.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	dir = strings.TrimSuffix(dir, "/")
	var cands []string
	current, newest := "", time.Time{}
	for _, n := range names {
		if !strings.HasSuffix(n, ".json") && !strings.HasSuffix(n, ".log") {
			continue
		}
		cands = append(cands, n)
		if st, err := f.Lstat(dir + "/" + n); err == nil && st.Mode().IsRegular() && st.ModTime().After(newest) {
			current, newest = n, st.ModTime()
		}
	}
	var done []string
	var errs []error
	var entries []TrimEntry
	owner := trimOwner()
	for _, n := range cands {
		var before func() error
		if n == current {
			before = func() error { return rotateLog(ctx, r) }
		}
		dropped, err := f.TruncateOversize(dir+"/"+n, maxBytes, owner, before)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if dropped > 0 {
			done = append(done, n)
			entries = append(entries, TrimEntry{File: n, At: now.UTC(), Bytes: dropped})
		}
	}
	if len(entries) > 0 {
		if err := recordTrims(f, entries, now); err != nil {
			errs = append(errs, err)
		}
	}
	return done, errors.Join(errs...)
}

func rotateLog(ctx context.Context, r system.Runner) error {
	_, err := r.Run(ctx, system.Cmd{Name: "docker", Args: []string{"exec", pgsetup.Container,
		"psql", "-U", "postgres", "-d", "postgres", "-v", "ON_ERROR_STOP=1", "-c", "SELECT pg_rotate_logfile()"}})
	if err != nil {
		return err
	}
	select {
	case <-time.After(rotateWait):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// recordTrims adds entries to the record, keeping 7 days and 500 entries at most.
func recordTrims(f system.Files, entries []TrimEntry, now time.Time) error {
	old, _ := f.Read(units.LogTrimRecordPath) // absent or unreadable: start from zero
	all := append(ParseTrimRecord(old), entries...)
	all = slices.DeleteFunc(all, func(e TrimEntry) bool { return now.Sub(e.At) > trimKeepFor })
	if len(all) > trimKeepEntries {
		all = all[len(all)-trimKeepEntries:]
	}
	data, err := json.Marshal(all)
	if err != nil {
		return err
	}
	return f.Write(units.LogTrimRecordPath, append(data, '\n'), 0o644, "root", "root")
}

// ParseTrimRecord reads the record; unreadable content gives an empty list.
func ParseTrimRecord(data []byte) []TrimEntry {
	var all []TrimEntry
	if json.Unmarshal(data, &all) != nil {
		return nil
	}
	return all
}

// trimCursorKey: timestamp (UnixNano) of the last counted truncation.
const trimCursorKey = "pg:#trim"

// trimLoss adds up the truncations more recent than the saved cursor
// (have: it exists) and returns the new cursor. Only the truncations of
// "logs trim" are losses: a file shrunk without a trace is a rotation.
func trimLoss(entries []TrimEntry, saved int64, have bool) (lost, cursor int64) {
	cursor = saved
	for _, e := range entries {
		t := e.At.UnixNano()
		if have && t <= saved {
			continue
		}
		lost += e.Bytes
		cursor = max(cursor, t)
	}
	return lost, cursor
}

// MaxPoolerLogBytes caps units.PoolerLogPath. The console's collector
// empties it after reading (above 16 MiB); this cap holds when the collector
// does not run.
const MaxPoolerLogBytes = 50 << 20

// lookupLogsUID reads the uid of the account that writes the pooler log
// (replaced in the tests).
var lookupLogsUID = func(name string) (int, error) {
	uid, _, err := system.LookupIDs(name, "")
	return uid, err
}

// TrimPoolerLog keeps the last maxBytes of the pooler log (cut at a line
// boundary), on the same inode: basalith-pooler-log.service appends to it
// and goes on at the new end. Only a regular file of the basalith-logs
// account is touched. Returns the number of bytes dropped (0: nothing done).
func TrimPoolerLog(f system.Files, path string, maxBytes int64) (int64, error) {
	owner := -1
	if f.Root == "" {
		uid, err := lookupLogsUID(units.PoolerLogOwner)
		if err != nil {
			return 0, nil // no account: Basalith's log is not there
		}
		owner = uid
	}
	return f.KeepTail(path, maxBytes, owner)
}
