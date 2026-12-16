package units

import (
	"context"
	"io/fs"

	"github.com/basalith/basalith/internal/system"
)

const (
	userConsole   = "basalith"
	userPgbouncer = "basalith-pgbouncer"
	userLogs      = "basalith-logs"
	userValkey    = "basalith-valkey"
)

// PoolerLogOwner: the account that writes PoolerLogPath.
const PoolerLogOwner = userLogs

// CacheLockPath: the lock (flock) of the operations that change a cache
// access. The console (basalith) and the root command line both open it,
// hence basalith:basalith 0660. It holds nothing.
const CacheLockPath = "/var/lib/basalith/cache.lock"

// ObsoleteCachePendingDir: the folder of the pending cache deletes of the
// database caches, which no longer exist. Install and uninstall remove it.
const ObsoleteCachePendingDir = "/var/lib/basalith/cache-pending-delete"

type dirSpec struct {
	path, owner, group string
	perm               fs.FileMode
}

// layout is the table of decision 6, in creation order (parents
// first). The folders that pgsetup, poolersetup, acme and firewall create
// themselves appear in it with the same permissions as the ones they impose.
var layout = []dirSpec{
	{"/etc/basalith", "root", "root", 0o755},
	{"/etc/basalith/pgbouncer", "root", "root", 0o755},
	// Setgid: the engine replaces projects.ini by renaming and the file
	// stays readable by the pooler group.
	{"/etc/basalith/pgbouncer/aliases", userConsole, userPgbouncer, 0o775 | fs.ModeSetgid},
	{"/etc/basalith/postgres", "root", "root", 0o755},
	{"/etc/basalith/valkey", "root", "root", 0o755},
	{"/etc/basalith/tls", "root", userPgbouncer, 0o750},
	{"/etc/basalith/acme", "root", "root", 0o700},
	// Traversable by everyone: the console reaches backups/, the container
	// Postgres reaches postgres/.
	{"/var/lib/basalith", "root", "root", 0o711},
	{"/var/lib/basalith/postgres", "root", "root", 0o711},
	{"/var/lib/basalith/backups", "root", userConsole, 0o770 | fs.ModeSetgid},
	// The Valkey ACL file (accesses and their password hashes): Valkey
	// alone reads and rewrites it, mounted as a folder because it saves by
	// renaming a temporary file. /run/basalith/valkey is not here: it is on
	// tmpfs, so tmpfiles creates it (SpoolTmpfiles).
	{"/var/lib/basalith/valkey-acl", userValkey, userValkey, 0o700},
	{"/var/log/basalith", "root", "root", 0o700},
	// Only root replaces a file there: neither basalith-logs (which writes the log)
	// nor the console (which reads and empties it, through the group) can put a
	// link there. The basalith group traverses the folder; the log itself is
	// basalith-logs:basalith 0660.
	{LogsDir, "root", userConsole, 0o750},
}

// layoutFiles: the files of the layout, created empty when missing; an
// existing file is neither rewritten nor emptied, its owner and permissions
// are reset.
var layoutFiles = []dirSpec{
	// basalith-logs writes the pooler log, the console reads and empties it.
	{PoolerLogPath, userLogs, userConsole, 0o660},
	{CacheLockPath, userConsole, userConsole, 0o660},
}

// EnsureLayout creates the Basalith folders with their owners and their
// permissions (decision 6), and the files of layoutFiles (pooler log, cache
// lock), empty, if they are missing: an existing file is neither rewritten
// nor emptied. It does not touch the rest of the content, and
// can be run again: owner and permissions are reset on each call. The
// users and groups must exist (EnsureUsers).
func EnsureLayout(ctx context.Context, f system.Files) error {
	for _, d := range layout {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := f.MkdirAll(d.path, d.perm, d.owner, d.group); err != nil {
			return &Error{
				Cause: "Could not prepare " + d.path + ": " + err.Error(),
				Fix:   "Check the disk space (df -h) and that the basalith accounts exist (id basalith), then run sudo basalith install again.",
			}
		}
	}
	for _, l := range layoutFiles {
		if err := f.EnsureFile(l.path, l.perm, l.owner, l.group); err != nil {
			return &Error{
				Cause: "Could not prepare " + l.path + ": " + err.Error(),
				Fix:   "Check the disk space (df -h) and that the " + l.owner + " account exists (id " + l.owner + "), then run sudo basalith install again.",
			}
		}
	}
	return nil
}
