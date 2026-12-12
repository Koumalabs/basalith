package units

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/basalith/basalith/internal/system"
)

// EnsureUsers creates the system accounts "basalith" (the console),
// "basalith-pgbouncer" (the pooler container), "basalith-logs" (the
// pooler log copy) and "basalith-valkey" (the cache container, created even
// when the cache module is off: the layout needs it) if they are missing, each with
// its group of the same name, no home folder and no shell. No additional
// group: the console reads /etc/basalith/basalith.conf (root:basalith)
// and writes to backups/ (root:basalith) through its primary group, and to
// aliases/ (basalith:basalith-pgbouncer) through its account. It is never
// in the docker group (decision 5).
//
// First of all, the Postgres account "basalith-postgres" (no rights) is
// resolved (PostgresAccountUID), and its uid and gid are returned: it
// takes uid 999 when it is free, otherwise useradd --system often gives 999
// to the first account created, the console, which would then own the
// database files.
func EnsureUsers(ctx context.Context, r system.Runner) (basalithUID, pgbouncerUID, pgbouncerGID, postgresUID, postgresGID int, err error) {
	fail := func(err error) (int, int, int, int, int, error) { return 0, 0, 0, 0, 0, err }
	if postgresUID, postgresGID, err = PostgresAccountUID(ctx, r); err != nil {
		return fail(err)
	}
	for _, name := range []string{userConsole, userPgbouncer, userLogs, userValkey} {
		if err = ensureUser(ctx, r, name); err != nil {
			return fail(err)
		}
	}
	// The "basalith" group is created by useradd --user-group; it is
	// checked anyway, for an account already there whose group has disappeared.
	if _, err = ensureGroup(ctx, r, userConsole); err != nil {
		return fail(err)
	}
	if basalithUID, err = uid(ctx, r, userConsole); err != nil {
		return fail(err)
	}
	if pgbouncerUID, err = uid(ctx, r, userPgbouncer); err != nil {
		return fail(err)
	}
	if pgbouncerGID, err = ensureGroup(ctx, r, userPgbouncer); err != nil {
		return fail(err)
	}
	return basalithUID, pgbouncerUID, pgbouncerGID, postgresUID, postgresGID, nil
}

func userError(name string, err error) *Error {
	return &Error{
		Cause: "Could not create the system account " + name + ".",
		Fix:   "Run \"sudo useradd --system --user-group --no-create-home --home-dir /nonexistent --shell /usr/sbin/nologin " + name + "\" to see the error, then run sudo basalith install again.",
	}
}

func ensureUser(ctx context.Context, r system.Runner, name string) error {
	_, err := r.Run(ctx, system.Cmd{Name: "id", Args: []string{"-u", name}})
	if err == nil {
		return nil
	}
	var ee *system.ExitError
	if !errors.As(err, &ee) {
		return userError(name, err)
	}
	_, err = r.Run(ctx, system.Cmd{Name: "useradd", Args: []string{
		"--system", "--user-group", "--no-create-home",
		"--home-dir", "/nonexistent", "--shell", "/usr/sbin/nologin", name,
	}})
	if err != nil {
		return userError(name, err)
	}
	return nil
}

func uid(ctx context.Context, r system.Runner, name string) (int, error) {
	res, err := r.Run(ctx, system.Cmd{Name: "id", Args: []string{"-u", name}})
	if err != nil {
		return 0, userError(name, err)
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(res.Stdout)))
	if err != nil {
		return 0, userError(name, fmt.Errorf("unreadable ID: %w", err))
	}
	return n, nil
}

// ensureGroup returns the gid of the group, which it creates (system group) if it is missing.
func ensureGroup(ctx context.Context, r system.Runner, name string) (int, error) {
	gid, err := groupID(ctx, r, name)
	if err == nil {
		return gid, nil
	}
	var ee *system.ExitError
	if !errors.As(err, &ee) {
		return 0, userError(name, err)
	}
	if _, err := r.Run(ctx, system.Cmd{Name: "groupadd", Args: []string{"--system", name}}); err != nil {
		return 0, userError(name, err)
	}
	if gid, err = groupID(ctx, r, name); err != nil {
		return 0, userError(name, err)
	}
	return gid, nil
}

// groupID reads "name:x:gid:members" in the output of getent group.
func groupID(ctx context.Context, r system.Runner, name string) (int, error) {
	res, err := r.Run(ctx, system.Cmd{Name: "getent", Args: []string{"group", name}})
	if err != nil {
		return 0, err
	}
	f := strings.Split(strings.TrimSpace(string(res.Stdout)), ":")
	if len(f) < 3 {
		return 0, fmt.Errorf("unreadable getent answer: %q", strings.TrimSpace(string(res.Stdout)))
	}
	return strconv.Atoi(f[2])
}

// PostgresUID is the uid of postgres in the postgres:18.7 image: the container
// writes the database files under this uid, on the host
// (/var/lib/basalith/postgres/18/docker), unless it runs with --user (see
// PostgresAccountUID).
const PostgresUID = 999

// PostgresAccount owns the database files: no shell, no rights. Its uid is
// PostgresUID when that was free at install time, otherwise another one.
const PostgresAccount = "basalith-postgres"

const userPostgres = PostgresAccount

// PostgresAccountUID returns the uid and gid that Postgres runs as, those of
// basalith-postgres, creating the account if it is missing:
//
//   - it exists (reinstall after "uninstall --keep-data", update): its ids,
//     those of the files it owns;
//   - otherwise, with uid 999 when it is free: the container runs without
//     --user, as on every server installed so far;
//   - otherwise (uid 999 held by another account, dnsmasq of docker.io for
//     example), as a system account whose uid the system chooses: the
//     container runs with --user.
//
// The account that holds 999 is never touched, and nothing is refused.
func PostgresAccountUID(ctx context.Context, r system.Runner) (uid, gid int, err error) {
	uid, gid, err = accountIDs(ctx, r, userPostgres)
	if err == nil {
		return uid, gid, nil
	}
	var ee *system.ExitError
	if !errors.As(err, &ee) {
		return 0, 0, userError(userPostgres, err)
	}
	args := []string{"--system", "--user-group", "--no-create-home",
		"--home-dir", "/nonexistent", "--shell", "/usr/sbin/nologin", userPostgres}
	free, err := uidFree(ctx, r, PostgresUID)
	if err != nil {
		return 0, 0, userError(userPostgres, err)
	}
	if free {
		args = append([]string{"--system", "--uid", strconv.Itoa(PostgresUID)}, args[1:]...)
	}
	if _, err := r.Run(ctx, system.Cmd{Name: "useradd", Args: args}); err != nil {
		return 0, 0, userError(userPostgres, err)
	}
	if uid, gid, err = accountIDs(ctx, r, userPostgres); err != nil {
		return 0, 0, userError(userPostgres, err)
	}
	return uid, gid, nil
}

// uidFree says whether no account has id (getent passwd: exit 2, absent).
func uidFree(ctx context.Context, r system.Runner, id int) (bool, error) {
	_, err := r.Run(ctx, system.Cmd{Name: "getent", Args: []string{"passwd", strconv.Itoa(id)}})
	if err == nil {
		return false, nil
	}
	var ee *system.ExitError
	if errors.As(err, &ee) && ee.Code == 2 {
		return true, nil
	}
	return false, err
}

// accountIDs reads the uid and gid of name (id -u, id -g). An absent
// account gives the *system.ExitError of id.
func accountIDs(ctx context.Context, r system.Runner, name string) (uid, gid int, err error) {
	read := func(flag string) (int, error) {
		res, err := r.Run(ctx, system.Cmd{Name: "id", Args: []string{flag, name}})
		if err != nil {
			return 0, err
		}
		n, err := strconv.Atoi(strings.TrimSpace(string(res.Stdout)))
		if err != nil {
			return 0, fmt.Errorf("unreadable ID of %s: %w", name, err)
		}
		return n, nil
	}
	if uid, err = read("-u"); err != nil {
		return 0, 0, err
	}
	if gid, err = read("-g"); err != nil {
		return 0, 0, err
	}
	return uid, gid, nil
}

// Accounts lists the system accounts created by EnsureUsers.
func Accounts() []string {
	return []string{userConsole, userPgbouncer, userLogs, userValkey, userPostgres}
}

// KeptAccounts are the accounts that own files kept by
// "uninstall --keep-data": basalith-postgres (the database folder; a
// reinstall finds its uid again, PostgresAccountUID), basalith (backups group) and basalith-valkey (the cache ACL
// folder). Deleting them would free their uid and gid for a future account.
func KeptAccounts() []string { return []string{userPostgres, userConsole, userValkey} }

// RemoveUsers deletes the accounts of Accounts, except those of keep (userdel
// without -r: the folders are removed separately, and userdel removes the group of the
// same name). A missing account is ignored; an error does not stop the next ones.
func RemoveUsers(ctx context.Context, r system.Runner, keep ...string) error {
	var errs []error
	for _, name := range Accounts() {
		if slices.Contains(keep, name) {
			continue
		}
		if _, err := r.Run(ctx, system.Cmd{Name: "id", Args: []string{"-u", name}}); err != nil {
			var ee *system.ExitError
			if errors.As(err, &ee) {
				continue // absent
			}
			errs = append(errs, fmt.Errorf("account %s: %w", name, err))
			continue
		}
		if _, err := r.Run(ctx, system.Cmd{Name: "userdel", Args: []string{name}}); err != nil {
			errs = append(errs, fmt.Errorf("deleting account %s: %w", name, err))
		}
	}
	return errors.Join(errs...)
}

// LockUsers locks the accounts of names that exist (invalid
// password, nologin shell: usermod has no extra effect on an already
// locked account) and returns "name (uid N, gid M)" for each. A missing account is
// ignored; an error does not stop the next ones.
func LockUsers(ctx context.Context, r system.Runner, names ...string) ([]string, error) {
	var out []string
	var errs []error
	for _, name := range names {
		uidRes, err := r.Run(ctx, system.Cmd{Name: "id", Args: []string{"-u", name}})
		if err != nil {
			var ee *system.ExitError
			if !errors.As(err, &ee) {
				errs = append(errs, fmt.Errorf("account %s: %w", name, err))
			}
			continue
		}
		gidRes, err := r.Run(ctx, system.Cmd{Name: "id", Args: []string{"-g", name}})
		if err != nil {
			errs = append(errs, fmt.Errorf("group of %s: %w", name, err))
			continue
		}
		if _, err := r.Run(ctx, system.Cmd{Name: "usermod", Args: []string{"-L", "-s", "/usr/sbin/nologin", name}}); err != nil {
			errs = append(errs, fmt.Errorf("locking account %s: %w", name, err))
			continue
		}
		out = append(out, fmt.Sprintf("%s (uid %s, gid %s)", name,
			strings.TrimSpace(string(uidRes.Stdout)), strings.TrimSpace(string(gidRes.Stdout))))
	}
	return out, errors.Join(errs...)
}
