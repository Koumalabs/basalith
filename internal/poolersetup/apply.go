package poolersetup

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/basalith/basalith/internal/system"
)

// PoolSettings: the four pool settings that ApplySettings changes without
// an outage.
type PoolSettings struct {
	Mode            string
	MaxClientConn   int
	DefaultPoolSize int
	ReservePoolSize int
}

// showConfigFn reads SHOW CONFIG; replaced in the tests.
var showConfigFn = ShowConfig

// restoreTimeout bounds putting the old file back and its RELOAD: it is
// done even if the caller's context is canceled.
const restoreTimeout = 30 * time.Second

// SetPoolLines replaces pool_mode, max_client_conn, default_pool_size and
// reserve_pool_size in the [pgbouncer] section; the rest of the file is
// kept as is. Each of these keys must appear there exactly once.
func SetPoolLines(ini []byte, s PoolSettings) ([]byte, error) {
	switch s.Mode {
	case "session", "transaction", "statement":
	default:
		return nil, fmt.Errorf("unknown pool mode %q", s.Mode)
	}
	if s.MaxClientConn < 1 || s.DefaultPoolSize < 1 || s.ReservePoolSize < 0 {
		return nil, errors.New("pool settings out of range")
	}
	vals := map[string]string{
		"pool_mode":         s.Mode,
		"max_client_conn":   strconv.Itoa(s.MaxClientConn),
		"default_pool_size": strconv.Itoa(s.DefaultPoolSize),
		"reserve_pool_size": strconv.Itoa(s.ReservePoolSize),
	}
	seen := map[string]int{}
	lines := strings.Split(string(ini), "\n")
	section := ""
	for i, l := range lines {
		t := strings.TrimSpace(l)
		if strings.HasPrefix(t, "[") && strings.HasSuffix(t, "]") {
			section = strings.TrimSpace(t[1 : len(t)-1])
			continue
		}
		if section != "pgbouncer" || t == "" || strings.HasPrefix(t, ";") || strings.HasPrefix(t, "#") {
			continue
		}
		k, _, ok := strings.Cut(t, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		if v, mine := vals[k]; mine {
			seen[k]++
			lines[i] = k + " = " + v
		}
	}
	keys := make([]string, 0, len(vals))
	for k := range vals {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if seen[k] != 1 {
			return nil, fmt.Errorf("pgbouncer.ini: %s appears %d times in [pgbouncer], it must appear exactly once", k, seen[k])
		}
	}
	return []byte(strings.Join(lines, "\n")), nil
}

// adminConn opens the PgBouncer console in simple protocol (the extended
// protocol is refused there). pw is used to mask the password in errors.
func adminConn(ctx context.Context, dsn string) (conn *pgx.Conn, pw string, err error) {
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		return nil, "", errors.New("invalid PgBouncer console DSN")
	}
	cfg.DefaultQueryExecMode = pgx.QueryExecModeSimpleProtocol
	if cfg.ConnectTimeout == 0 {
		cfg.ConnectTimeout = 10 * time.Second
	}
	pw = cfg.Password
	conn, err = pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		if ctx.Err() != nil {
			return nil, pw, ctx.Err()
		}
		return nil, pw, fmt.Errorf("connecting to the PgBouncer console: %s", scrub(err, pw))
	}
	return conn, pw, nil
}

// ShowConfig returns SHOW CONFIG: the name of each setting mapped to its current
// value in PgBouncer. Errors never contain the password.
func ShowConfig(ctx context.Context, adminDSN string) (map[string]string, error) {
	conn, pw, err := adminConn(ctx, adminDSN)
	if err != nil {
		return nil, err
	}
	defer conn.Close(context.WithoutCancel(ctx))
	rows, err := conn.Query(ctx, "SHOW CONFIG")
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("SHOW CONFIG: %s", scrub(err, pw))
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		vals, err := rows.Values()
		if err != nil || len(vals) < 2 {
			return nil, errors.New("SHOW CONFIG: unreadable answer")
		}
		k, _ := vals[0].(string)
		v := ""
		if s, ok := vals[1].(string); ok {
			v = s
		} else if vals[1] != nil {
			v = fmt.Sprint(vals[1])
		}
		out[k] = v
	}
	if err := rows.Err(); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("SHOW CONFIG: %s", scrub(err, pw))
	}
	return out, nil
}

// ApplySettings writes the settings to pgbouncer.ini, sends RELOAD (open
// connections are not cut), rereads SHOW CONFIG and compares the
// four values. If RELOAD fails or if the values
// reread are not the right ones, the old file is put back and reloaded; the error
// states the real final state of PgBouncer. The file is written the way Ensure does.
func ApplySettings(ctx context.Context, f system.Files, iniPath, adminDSN string, s PoolSettings) error {
	old, err := f.Read(iniPath)
	if err != nil {
		return fmt.Errorf("reading %s: %w", iniPath, err)
	}
	next, err := SetPoolLines(old, s)
	if err != nil {
		return err
	}
	if err := f.Write(iniPath, next, 0o644, "root", "root"); err != nil {
		// Write is atomic: the old file should still be there.
		if cur, rerr := f.Read(iniPath); rerr == nil && bytes.Equal(cur, old) {
			return fmt.Errorf("writing %s failed, nothing changed: %w", iniPath, err)
		}
		return restoreOld(ctx, f, iniPath, adminDSN, old, fmt.Sprintf("writing %s was interrupted: %v", iniPath, err))
	}

	cause := ""
	if err := reloadFn(ctx, adminDSN); err != nil {
		cause = "RELOAD failed: " + err.Error()
	} else if got, err := showConfigFn(ctx, adminDSN); err != nil {
		cause = "the settings read back could not be verified: " + err.Error()
	} else if diff := mismatch(got, s); diff != "" {
		cause = "PgBouncer did not take the wanted settings (" + diff + ")"
	} else {
		return nil
	}
	return restoreOld(ctx, f, iniPath, adminDSN, old, cause)
}

// mismatch lists the settings that PgBouncer does not report as wanted.
func mismatch(got map[string]string, s PoolSettings) string {
	want := []struct{ k, v string }{
		{"pool_mode", s.Mode},
		{"max_client_conn", strconv.Itoa(s.MaxClientConn)},
		{"default_pool_size", strconv.Itoa(s.DefaultPoolSize)},
		{"reserve_pool_size", strconv.Itoa(s.ReservePoolSize)},
	}
	var diffs []string
	for _, w := range want {
		g, ok := got[w.k]
		if !ok {
			diffs = append(diffs, w.k+" missing")
		} else if g != w.v {
			diffs = append(diffs, fmt.Sprintf("%s = %s instead of %s", w.k, g, w.v))
		}
	}
	return strings.Join(diffs, ", ")
}

// restoreOld puts the old file back, has it reread and returns an error that
// says what really happened.
func restoreOld(ctx context.Context, f system.Files, iniPath, adminDSN string, old []byte, cause string) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), restoreTimeout)
	defer cancel()
	if err := f.Write(iniPath, old, 0o644, "root", "root"); err != nil {
		return fmt.Errorf("%s; the old file could not be put back (%v): %s may still contain the new settings, run sudo basalith install", cause, err, iniPath)
	}
	if cur, err := f.Read(iniPath); err != nil || !bytes.Equal(cur, old) {
		return fmt.Errorf("%s; the old file that was put back does not reread identically: run sudo basalith install", cause)
	}
	if err := reloadFn(ctx, adminDSN); err != nil {
		return fmt.Errorf("%s; PgBouncer did not reread the old file: run sudo basalith install (%v)", cause, err)
	}
	return fmt.Errorf("%s; PgBouncer runs with the old settings", cause)
}
