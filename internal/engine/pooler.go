package engine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Pooler manages the PgBouncer migration aliases.
type Pooler interface {
	AddMigrateAlias(ctx context.Context, project string) error
	RemoveMigrateAlias(ctx context.Context, project string) error
	// KillDatabase cuts the connections of the database; a database PgBouncer does not know is not an error.
	KillDatabase(ctx context.Context, db string) error
	// ResumeDatabase resumes a database paused by KillDatabase; a database
	// PgBouncer does not know is not an error.
	ResumeDatabase(ctx context.Context, db string) error
	// Waiting returns the number of clients waiting for a server connection
	// (sum of cl_waiting from SHOW POOLS).
	Waiting(ctx context.Context) (int, error)
	// KillUserClients cuts only the clients of user (the role name
	// as is, <database>.<name> for an account), on all databases;
	// no client is not an error. The other clients, the application
	// included, stay connected.
	KillUserClients(ctx context.Context, user string) error
}

// identRe: only these characters reach the alias file or the console.
var identRe = regexp.MustCompile(`^[a-z0-9_]{1,64}$`)

// PgBouncerPooler writes projects.ini and reloads PgBouncer.
type PgBouncerPooler struct {
	projectsFile string
	adminDSN     string
	backendHost  string
	backendPort  int

	mu sync.Mutex

	// Replaceable in tests.
	reload       func(ctx context.Context) error
	hasAlias     func(ctx context.Context, alias string) (bool, error)
	aliasTargets func(ctx context.Context) (map[string]aliasTarget, error)
	pollInterval time.Duration
	pollTimeout  time.Duration
	// lockWait bounds the wait for the projects.ini lock (ProjectsLockName).
	lockWait time.Duration
}

var _ Pooler = (*PgBouncerPooler)(nil)

func NewPgBouncerPooler(projectsFile, adminDSN, backendHost string, backendPort int) *PgBouncerPooler {
	p := &PgBouncerPooler{
		projectsFile: projectsFile,
		adminDSN:     adminDSN,
		backendHost:  backendHost,
		backendPort:  backendPort,
		pollInterval: 250 * time.Millisecond,
		pollTimeout:  10 * time.Second,
		lockWait:     30 * time.Second,
	}
	p.reload = func(ctx context.Context) error {
		return p.withAdmin(ctx, func(c *pgx.Conn) error {
			_, err := c.Exec(ctx, "RELOAD;")
			return err
		})
	}
	p.hasAlias = p.aliasListed
	p.aliasTargets = p.listedTargets
	return p
}

// withAdmin opens a session on the admin console (simple protocol).
func (p *PgBouncerPooler) withAdmin(ctx context.Context, fn func(*pgx.Conn) error) error {
	cfg, err := p.adminConfig()
	if err != nil {
		return err
	}
	c, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		err = fmt.Errorf("PgBouncer console: %w", err)
		var op *net.OpError
		if ctx.Err() == nil && errors.As(err, &op) { // unreachable, not refused or canceled
			return unreachableError{err}
		}
		return err
	}
	defer c.Close(context.WithoutCancel(ctx))
	return fn(c)
}

// unreachableError keeps the text of the connection error and is recognized as
// ErrPoolerUnreachable.
type unreachableError struct{ error }

func (e unreachableError) Unwrap() error        { return e.error }
func (e unreachableError) Is(target error) bool { return target == ErrPoolerUnreachable }

// adminConfig: configuration of the console (simple protocol, default
// connection timeout).
func (p *PgBouncerPooler) adminConfig() (*pgx.ConnConfig, error) {
	cfg, err := pgx.ParseConfig(p.adminDSN)
	if err != nil {
		return nil, errors.New("invalid PgBouncer console DSN")
	}
	cfg.DefaultQueryExecMode = pgx.QueryExecModeSimpleProtocol
	withConnectTimeout(&cfg.Config)
	return cfg, nil
}

func (p *PgBouncerPooler) aliasListed(ctx context.Context, alias string) (bool, error) {
	found := false
	err := p.withAdmin(ctx, func(c *pgx.Conn) error {
		rows, err := c.Query(ctx, "SHOW DATABASES")
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			vals, err := rows.Values()
			if err != nil {
				return err
			}
			for i, f := range rows.FieldDescriptions() {
				if f.Name == "name" {
					if n, _ := vals[i].(string); n == alias {
						found = true
					}
				}
			}
		}
		return rows.Err()
	})
	return found, err
}

// aliasTarget is the target of a SHOW DATABASES database.
type aliasTarget struct {
	host string
	port int
}

// listedTargets returns the host and port of each SHOW DATABASES database.
func (p *PgBouncerPooler) listedTargets(ctx context.Context) (map[string]aliasTarget, error) {
	targets := map[string]aliasTarget{}
	err := p.withAdmin(ctx, func(c *pgx.Conn) error {
		rows, err := c.Query(ctx, "SHOW DATABASES")
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			vals, err := rows.Values()
			if err != nil {
				return err
			}
			var name string
			var tg aliasTarget
			for i, f := range rows.FieldDescriptions() {
				switch f.Name {
				case "name":
					name, _ = vals[i].(string)
				case "host":
					tg.host, _ = vals[i].(string)
				case "port":
					tg.port = asInt(vals[i])
				}
			}
			targets[name] = tg
		}
		return rows.Err()
	})
	return targets, err
}

// asInt reads an integer returned by the console (simple protocol: text, or
// integer depending on the version).
func asInt(v any) int {
	switch x := v.(type) {
	case int32:
		return int(x)
	case int64:
		return int(x)
	case string:
		n, _ := strconv.Atoi(x)
		return n
	}
	return 0
}

func (p *PgBouncerPooler) aliasLine(project string) string {
	return fmt.Sprintf("%s%s = host=%s port=%d dbname=%s pool_mode=session pool_size=%d",
		project, MigrateSuffix, p.backendHost, p.backendPort, project, MigratePoolSize)
}

func (p *PgBouncerPooler) AddMigrateAlias(ctx context.Context, project string) error {
	return p.change(ctx, project, true)
}

func (p *PgBouncerPooler) RemoveMigrateAlias(ctx context.Context, project string) error {
	return p.change(ctx, project, false)
}

func (p *PgBouncerPooler) change(ctx context.Context, project string, add bool) error {
	if !identRe.MatchString(project) {
		return fmt.Errorf("%w: %q", ErrInvalidName, project)
	}
	alias := project + MigrateSuffix

	// The file lock first, p.mu after: waiting (bounded) for another
	// process does not hold p.mu.
	unlock, err := p.lockProjects(ctx)
	if err != nil {
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	err = p.rewrite(alias, add, p.aliasLine(project))
	unlock()
	if err != nil {
		return err
	}
	return p.reloadAndConfirm(ctx, alias, add)
}

// rewrite applies the change to the file, atomically.
func (p *PgBouncerPooler) rewrite(alias string, add bool, line string) error {
	mode := os.FileMode(0o644)
	var lines []string
	data, err := readProjectsFile(p.projectsFile)
	switch {
	case err == nil:
		mode = data.mode
		if s := strings.TrimSuffix(string(data.content), "\n"); s != "" {
			lines = strings.Split(s, "\n")
		}
	case errors.Is(err, os.ErrNotExist):
	default:
		return err
	}
	out := make([]string, 0, len(lines)+1)
	present := false
	for _, l := range lines {
		if strings.HasPrefix(l, alias+" ") || strings.HasPrefix(l, alias+"\t") || strings.HasPrefix(l, alias+"=") {
			if add && !present {
				present = true
				out = append(out, line) // replaces a stale line in place
			}
			continue
		}
		out = append(out, l)
	}
	if add && !present {
		out = append(out, line)
	}
	content := ""
	if len(out) > 0 {
		content = strings.Join(out, "\n") + "\n"
	}
	if err == nil && content == string(data.content) {
		return nil
	}
	// The rename replaces the directory entry, without following a link put there
	// in the meantime.
	return writeAtomic(p.projectsFile, []byte(content), mode)
}

// Repoint rewrites each alias line of projects.ini whose host or
// port differs from the pooler's (Postgres moved to another port), then
// reloads PgBouncer. Only host= and port= change: the rest of the line
// is kept. It returns the number of lines rewritten; 0: nothing is written or
// reloaded (missing file included).
func (p *PgBouncerPooler) Repoint(ctx context.Context) (int, error) {
	unlock, err := p.lockProjects(ctx)
	if err != nil {
		return 0, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	written, err := p.repointFile()
	unlock()
	if err != nil || len(written) == 0 {
		return 0, err
	}
	return len(written), p.reloadAndConfirmPorts(ctx, written)
}

// repointFile rewrites the alias lines to repoint and returns their aliases.
// The caller holds the directory lock.
func (p *PgBouncerPooler) repointFile() ([]string, error) {
	data, err := readProjectsFile(p.projectsFile)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	lines := strings.Split(string(data.content), "\n")
	var aliases []string
	for i, l := range lines {
		if nl, alias, changed := p.repointLine(l); changed {
			lines[i] = nl
			aliases = append(aliases, alias)
		}
	}
	if len(aliases) == 0 {
		return nil, nil
	}
	if err := writeAtomic(p.projectsFile, []byte(strings.Join(lines, "\n")), data.mode); err != nil {
		return nil, err
	}
	return aliases, nil
}

// ProjectsLockName is the lock file of projects.ini, in its
// directory. The console (project creation) and "install" (Repoint, as
// root) write there from two processes; since projects.ini is replaced by
// renaming, the lock cannot sit on it. The file is 0600 and reserved to
// the console (root overrides): neither the PgBouncer container (pooler
// group) nor another local user can open it, so none can hold it.
const ProjectsLockName = ".projects.lock"

// ErrProjectsLocked: the projects.ini lock stayed held beyond
// the wait.
var ErrProjectsLocked = errors.New("projects.ini is locked by another Basalith command for more than 30 seconds: try again in a moment")

// lockProjects takes the projects.ini lock (exclusive flock, without
// blocking, retried until lockWait or the end of ctx). The file is created
// as 0600 if missing, never followed if it is a link; created by root, it
// takes the owner and group of the directory, so the console can
// open it afterwards. The returned function releases it.
func (p *PgBouncerPooler) lockProjects(ctx context.Context) (func(), error) {
	dir := filepath.Dir(p.projectsFile)
	path := filepath.Join(dir, ProjectsLockName)
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0o600)
	if err != nil {
		return nil, fmt.Errorf("lock %s: %w", path, err)
	}
	fail := func(err error) (func(), error) {
		_ = f.Close()
		return nil, err
	}
	st, err := f.Stat()
	if err != nil {
		return fail(fmt.Errorf("lock %s: %w", path, err))
	}
	sys, ok := st.Sys().(*syscall.Stat_t)
	if !st.Mode().IsRegular() || !ok || sys.Nlink != 1 {
		return fail(fmt.Errorf("lock %s: not a regular file", path))
	}
	// The umask may have removed rights at creation; fchmod by descriptor.
	if st.Mode().Perm() != 0o600 && sys.Uid == uint32(os.Geteuid()) {
		_ = f.Chmod(0o600)
	}
	if os.Geteuid() == 0 && sys.Uid == 0 {
		var ds syscall.Stat_t
		if err := syscall.Stat(dir, &ds); err == nil && ds.Uid != 0 {
			_ = f.Chown(int(ds.Uid), int(ds.Gid))
		}
	}
	deadline := time.Now().Add(p.lockWait)
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return func() { _ = f.Close() }, nil // closing releases the lock
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			return fail(fmt.Errorf("lock %s: %w", path, err))
		}
		if !time.Now().Before(deadline) {
			return fail(ErrProjectsLocked)
		}
		select {
		case <-ctx.Done():
			return fail(ctx.Err())
		case <-time.After(min(100*time.Millisecond, time.Until(deadline))):
		}
	}
}

// reloadAndConfirmPorts sends RELOAD then waits for PgBouncer to give the
// new port for each alias, sending RELOAD again between attempts (same
// reason as reloadAndConfirm).
func (p *PgBouncerPooler) reloadAndConfirmPorts(ctx context.Context, aliases []string) error {
	deadline := time.Now().Add(p.pollTimeout)
	for {
		reloadErr := p.reload(ctx)
		if reloadErr != nil && !configNotLoaded(reloadErr) {
			return fmt.Errorf("reload PgBouncer: %w", reloadErr)
		}
		targets, err := p.aliasTargets(ctx)
		if err != nil {
			return fmt.Errorf("list PgBouncer databases: %w", err)
		}
		var stale []string
		for _, a := range aliases {
			if tg := targets[a]; tg.port != p.backendPort || tg.host != p.backendHost {
				stale = append(stale, a)
			}
		}
		if len(stale) == 0 {
			return nil
		}
		if !time.Now().Add(p.pollInterval).Before(deadline) {
			if reloadErr != nil {
				return fmt.Errorf("reload PgBouncer: %w", reloadErr)
			}
			return fmt.Errorf("PgBouncer still does not target %s for %s after %s",
				net.JoinHostPort(p.backendHost, strconv.Itoa(p.backendPort)), strings.Join(stale, ", "), p.pollTimeout)
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("waiting for the repointed aliases: %w", ctx.Err())
		case <-time.After(p.pollInterval):
		}
	}
}

// repointLine makes an alias line ("name = key=value ...") target the pooler's
// host and port: host= and port= are replaced when they differ,
// and the missing one is added at the end of the line (without port=, PgBouncer
// would take its implicit port). Comments, blank lines and lines with no
// host or port are returned as they are.
func (p *PgBouncerPooler) repointLine(l string) (line, alias string, changed bool) {
	t := strings.TrimSpace(l)
	if t == "" || strings.HasPrefix(t, ";") || strings.HasPrefix(t, "#") || strings.HasPrefix(t, "[") {
		return l, "", false
	}
	name, rest, ok := strings.Cut(l, "=")
	if !ok {
		return l, "", false
	}
	want := []struct{ key, val string }{{"host", p.backendHost}, {"port", strconv.Itoa(p.backendPort)}}
	fields := strings.Fields(rest)
	found := map[string]bool{}
	for i, f := range fields {
		k, v, ok := strings.Cut(f, "=")
		if !ok {
			continue
		}
		for _, w := range want {
			if k != w.key {
				continue
			}
			found[k] = true
			if v != w.val {
				fields[i] = k + "=" + w.val
				changed = true
			}
		}
	}
	if len(found) == 0 {
		return l, "", false
	}
	for _, w := range want {
		if !found[w.key] {
			fields = append(fields, w.key+"="+w.val)
			changed = true
		}
	}
	if !changed {
		return l, "", false
	}
	alias = strings.TrimSpace(name)
	return alias + " = " + strings.Join(fields, " "), alias, true
}

type projectsContent struct {
	content []byte
	mode    os.FileMode
}

// readProjectsFile reads projects.ini without following a link and refuses anything that
// is not a regular file. The engine also runs as root (sudo
// basalith project ..., restore) while the directory belongs to the console:
// a link to a root-only file would get it copied into aliases/, a
// FIFO would block the command. O_NONBLOCK: opening a FIFO returns
// at once; the type is checked on the descriptor, and the mode comes from it too.
func readProjectsFile(path string) (projectsContent, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if errors.Is(err, syscall.ELOOP) {
		return projectsContent{}, notRegular(path)
	}
	if errors.Is(err, os.ErrNotExist) {
		return projectsContent{}, err
	}
	if err != nil {
		return projectsContent{}, fmt.Errorf("read %s: %w", path, err)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return projectsContent{}, fmt.Errorf("read %s: %w", path, err)
	}
	if !st.Mode().IsRegular() {
		return projectsContent{}, notRegular(path)
	}
	// A hard link to a root file would be read and copied: Basalith
	// never creates one, it is refused like a symbolic link.
	if sys, ok := st.Sys().(*syscall.Stat_t); ok && sys.Nlink != 1 {
		return projectsContent{}, notRegular(path)
	}
	b, err := io.ReadAll(f)
	if err != nil {
		return projectsContent{}, fmt.Errorf("read %s: %w", path, err)
	}
	return projectsContent{content: b, mode: st.Mode().Perm()}, nil
}

func notRegular(path string) error {
	return fmt.Errorf("%s is not a regular file (symbolic link or special file): Basalith refuses to read it. "+
		"Basalith never creates a file like this: look at what put it there (ls -l %s), move it aside (sudo mv -T %s %s.old), then run \"sudo basalith install\" again, which creates an empty one", path, path, path, path)
}

func writeAtomic(path string, content []byte, mode os.FileMode) (err error) {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".projects-*.tmp")
	if err != nil {
		return fmt.Errorf("temporary file: %w", err)
	}
	defer func() {
		if err != nil {
			_ = tmp.Close()
			_ = os.Remove(tmp.Name())
		}
	}()
	if _, err = tmp.Write(content); err != nil {
		return err
	}
	if err = tmp.Chmod(mode); err != nil {
		return err
	}
	if err = tmp.Sync(); err != nil {
		return err
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	if err = os.Rename(tmp.Name(), path); err != nil {
		return err
	}
	if d, derr := os.Open(dir); derr == nil { // rename durability, at best
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}

// configNotLoaded recognizes the answer of RELOAD when PgBouncer could not load
// its configuration (config_file_error) and kept the former one. Before 1.25,
// RELOAD answered without error in that case. On its own it is not a failure:
// with the file sharing of Docker on a Mac, projects.ini is missing for an
// instant after its rename (measured: 5 reloads out of 40, on 1.24 as on 1.26;
// none on Linux). It is reported if it lasts.
func configNotLoaded(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "F0000"
}

// reloadAndConfirm sends RELOAD then waits for PgBouncer to list (or no longer list)
// the alias, sending RELOAD again between attempts: a renamed file
// may take a moment to be visible in the container.
func (p *PgBouncerPooler) reloadAndConfirm(ctx context.Context, alias string, wantPresent bool) error {
	deadline := time.Now().Add(p.pollTimeout)
	for {
		reloadErr := p.reload(ctx)
		if reloadErr != nil && !configNotLoaded(reloadErr) {
			return fmt.Errorf("reload PgBouncer: %w", reloadErr)
		}
		got, err := p.hasAlias(ctx, alias)
		if err != nil {
			return fmt.Errorf("list PgBouncer databases: %w", err)
		}
		if got == wantPresent {
			return nil
		}
		if !time.Now().Add(p.pollInterval).Before(deadline) {
			if reloadErr != nil {
				return fmt.Errorf("reload PgBouncer: %w", reloadErr)
			}
			state := "absent"
			if !wantPresent {
				state = "still present"
			}
			return fmt.Errorf("PgBouncer alias %s %s after %s", alias, state, p.pollTimeout)
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("waiting for alias %s: %w", alias, ctx.Err())
		case <-time.After(p.pollInterval):
		}
	}
}

func (p *PgBouncerPooler) KillDatabase(ctx context.Context, db string) error {
	return p.console(ctx, "KILL", db)
}

func (p *PgBouncerPooler) ResumeDatabase(ctx context.Context, db string) error {
	return p.console(ctx, "RESUME", db)
}

// Waiting sums cl_waiting from SHOW POOLS.
func (p *PgBouncerPooler) Waiting(ctx context.Context) (int, error) {
	total := 0
	err := p.withAdmin(ctx, func(c *pgx.Conn) error {
		rows, err := c.Query(ctx, "SHOW POOLS")
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			vals, err := rows.Values()
			if err != nil {
				return err
			}
			for i, f := range rows.FieldDescriptions() {
				if f.Name != "cl_waiting" {
					continue
				}
				switch v := vals[i].(type) {
				case int32:
					total += int(v)
				case int64:
					total += int(v)
				case string:
					n, err := strconv.Atoi(v)
					if err != nil {
						return errors.New("unreadable cl_waiting")
					}
					total += n
				default:
					return errors.New("unexpected cl_waiting type")
				}
			}
		}
		return rows.Err()
	})
	return total, err
}

// killUserPasses bounds the SHOW CLIENTS re-reads of KillUserClients.
const killUserPasses = 3

// KillUserClients: SHOW CLIENTS, then KILL_CLIENT <id> for each client
// whose user column is exactly user (checked on 1.26, see the "Accounts of a
// database" plan, task 0). A client gone in the meantime ("client
// not found", 08P01) is not an error. The list is read again until
// no client of user remains, at most killUserPasses times: a client
// that was finishing authentication on the first pass is cut on the next.
// Only integers reach the console: user is never sent there.
func (p *PgBouncerPooler) KillUserClients(ctx context.Context, user string) error {
	if user == "" {
		return fmt.Errorf("%w: empty user", ErrInvalidName)
	}
	return p.withAdmin(ctx, func(c *pgx.Conn) error {
		for range killUserPasses {
			ids, err := userClientIDs(ctx, c, user)
			if err != nil {
				return fmt.Errorf("list PgBouncer clients: %w", err)
			}
			if len(ids) == 0 {
				return nil
			}
			for _, id := range ids {
				if _, err := c.Exec(ctx, "KILL_CLIENT "+strconv.Itoa(id)+";"); err != nil {
					var pgErr *pgconn.PgError
					if errors.As(err, &pgErr) && pgErr.Code == "08P01" && strings.HasPrefix(pgErr.Message, "client not found") {
						continue
					}
					return fmt.Errorf("cut PgBouncer client %d: %w", id, err)
				}
			}
		}
		ids, err := userClientIDs(ctx, c, user)
		if err != nil {
			return fmt.Errorf("list PgBouncer clients: %w", err)
		}
		if len(ids) > 0 {
			return fmt.Errorf("%d PgBouncer client(s) of %q still connected after %d passes", len(ids), user, killUserPasses)
		}
		return nil
	})
}

// userClientIDs returns the SHOW CLIENTS ids of the clients of user.
func userClientIDs(ctx context.Context, c *pgx.Conn, user string) ([]int, error) {
	rows, err := c.Query(ctx, "SHOW CLIENTS")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var cols []string
	for _, f := range rows.FieldDescriptions() {
		cols = append(cols, f.Name)
	}
	var all [][]any
	for rows.Next() {
		vals, err := rows.Values()
		if err != nil {
			return nil, err
		}
		all = append(all, vals)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return clientIDsFrom(cols, all, user)
}

// clientIDsFrom reads the ids of the SHOW CLIENTS rows (columns cols) whose
// user is exactly user. Without an id or user column (another PgBouncer
// version), an error: never "no client" by default.
func clientIDsFrom(cols []string, rows [][]any, user string) ([]int, error) {
	userCol, idCol := -1, -1
	for i, c := range cols {
		switch c {
		case "user":
			userCol = i
		case "id":
			idCol = i
		}
	}
	if userCol < 0 || idCol < 0 {
		return nil, errors.New("SHOW CLIENTS without an id or user column: PgBouncer version not supported")
	}
	var ids []int
	for _, vals := range rows {
		if len(vals) <= userCol || len(vals) <= idCol {
			return nil, errors.New("incomplete SHOW CLIENTS row")
		}
		if fmt.Sprint(vals[userCol]) != user {
			continue
		}
		id, err := strconv.Atoi(fmt.Sprint(vals[idCol]))
		if err != nil || id < 0 {
			return nil, errors.New("unreadable SHOW CLIENTS id")
		}
		ids = append(ids, id)
	}
	return ids, nil
}

// console sends "<cmd> <db>;" to the admin console. Only [a-z0-9_]
// names reach it.
func (p *PgBouncerPooler) console(ctx context.Context, cmd, db string) error {
	if !identRe.MatchString(db) {
		return fmt.Errorf("%w: %q", ErrInvalidName, db)
	}
	err := p.withAdmin(ctx, func(c *pgx.Conn) error {
		_, err := c.Exec(ctx, cmd+" "+pgx.Identifier{db}.Sanitize()+";")
		return err
	})
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		msg := pgErr.Message
		if strings.HasPrefix(msg, "no such database") {
			return nil
		}
		// "database <db> is not paused": the state RESUME wants.
		if cmd == "RESUME" && strings.HasPrefix(msg, "database ") && strings.HasSuffix(msg, " is not paused") {
			return nil
		}
	}
	return err
}
