package backup

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/basalith/basalith/internal/engine"
	"github.com/basalith/basalith/internal/system"
)

// RestoreNames returns the name of the new project to restore the database into:
// <database>_restore_<YYYYMMDD>, UTC date of now. If this name is not a valid
// project name (more than 41 characters, for example), the error wraps
// engine.ErrInvalidName and suggests --into.
func RestoreNames(base string, now time.Time) (string, error) {
	name := base + "_restore_" + now.UTC().Format("20060102")
	if err := engine.ValidateProjectName(name); err != nil {
		return "", fmt.Errorf("%w; pick another name with --into <name>", err)
	}
	return name, nil
}

var dateRE = regexp.MustCompile(`^[0-9]{8}$`)

// OpenBackup chooses and opens the backup of db designated by selector:
//   - empty: the most recent;
//   - YYYYMMDD: the most recent of that day (UTC date, like the file name);
//   - a file name "<db>-<YYYYMMDDTHHMMSSZ>.dump", without a folder.
//
// A path, "/" or ".." is refused. The file is opened by os.Root
// (never by path), and only reading the open descriptor counts: it
// must be a regular file, with the PGDMP header, owned by
// the user who runs the command (root) and without write permission for the
// group or others. The backups folder is written by the console
// (group basalith), which must never be able to pass another file off
// as a backup: pg_restore runs as Postgres superuser. The caller
// closes the result (Backup.Close).
func OpenBackup(dir, db, selector string) (Backup, error) {
	if err := checkDB(db); err != nil {
		return Backup{}, err
	}
	var name string
	var when time.Time
	switch {
	case selector == "":
		b, ok, err := Latest(dir, db)
		if err != nil {
			return Backup{}, err
		}
		if !ok {
			return Backup{}, fmt.Errorf("no backup of %s in %s", db, dir)
		}
		name, when = filepath.Base(b.Path), b.Time
	case dateRE.MatchString(selector):
		if _, err := time.Parse("20060102", selector); err != nil {
			return Backup{}, fmt.Errorf("invalid date %q: expected YYYYMMDD", selector)
		}
		list, err := List(dir, db)
		if err != nil {
			return Backup{}, err
		}
		for _, b := range list { // from the most recent to the oldest
			if b.Time.Format("20060102") == selector {
				name, when = filepath.Base(b.Path), b.Time
				break
			}
		}
		if name == "" {
			return Backup{}, fmt.Errorf("no backup of %s on %s (see \"basalith backup list %s\")", db, selector, db)
		}
	default:
		if strings.ContainsAny(selector, `/\`) || selector == "." || selector == ".." {
			return Backup{}, fmt.Errorf("%q is not a file name: give the name alone, without a folder", selector)
		}
		t, ok := parseName(db, selector)
		if !ok {
			return Backup{}, fmt.Errorf("%q is neither a YYYYMMDD date nor a backup name of %s (%s-YYYYMMDDTHHMMSSZ%s)", selector, db, db, dumpExt)
		}
		name, when = selector, t
	}
	return openDump(dir, db, name, when)
}

func openDump(dir, db, name string, when time.Time) (Backup, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return Backup{}, err
	}
	defer root.Close()
	rel := db + "/" + name
	// The database folder must not be a link (put there by the console): it
	// would pass dumps of another database off as those of db.
	if dst, err := root.Lstat(db); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return Backup{}, fmt.Errorf("no backup of %s in %s", db, dir)
		}
		return Backup{}, err
	} else if !dst.IsDir() {
		return Backup{}, fmt.Errorf("%s is not a regular folder: backup refused", filepath.Join(dir, db))
	}
	refuse := func(why string) (Backup, error) {
		return Backup{}, fmt.Errorf("%s refused: %s", filepath.Join(dir, rel), why)
	}
	lst, err := root.Lstat(rel)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return Backup{}, fmt.Errorf("the backup %s does not exist (see \"basalith backup list %s\")", name, db)
		}
		return Backup{}, err
	}
	if !lst.Mode().IsRegular() {
		return refuse("it is not a regular file")
	}
	f, err := root.OpenFile(rel, os.O_RDONLY, 0)
	if err != nil {
		return Backup{}, err
	}
	ok := false
	defer func() {
		if !ok {
			_ = f.Close()
		}
	}()
	st, err := f.Stat()
	if err != nil {
		return Backup{}, err
	}
	// The open file must be the one that was inspected: a link put between
	// Lstat and OpenFile would make it differ.
	if !st.Mode().IsRegular() || !os.SameFile(lst, st) {
		return refuse("the file changed while it was being opened")
	}
	if sys, isStat := st.Sys().(*syscall.Stat_t); isStat && !ownerAllowed(int(sys.Uid), os.Geteuid()) {
		return refuse(fmt.Sprintf("it is not owned by root (uid %d); a backup is written by \"basalith backup run\"", sys.Uid))
	}
	if st.Mode().Perm()&0o022 != 0 {
		return refuse(fmt.Sprintf("permissions %o: write access open to the group or others", st.Mode().Perm()))
	}
	head := make([]byte, len(dumpMagic))
	if _, err := f.ReadAt(head, 0); err != nil || string(head) != dumpMagic {
		return refuse("it is not a pg_dump -Fc dump (PGDMP header missing)")
	}
	ok = true
	return Backup{DB: db, Path: filepath.Join(dir, rel), Time: when, Size: st.Size(), file: f}, nil
}

// ownerAllowed: the dump must belong to root (uid 0). `restore` runs as
// root; a non-root process (tests only) accepts only its own
// files, never those of another user.
func ownerAllowed(fileUID, euid int) bool {
	if euid == 0 {
		return fileUID == 0
	}
	return fileUID == euid
}

// Restorer runs pg_restore in the Postgres container.
type Restorer struct {
	// Container is DefaultContainer if empty.
	Container string
}

// ErrWrongDump: the backup contains another database than the one it is filed
// under.
var ErrWrongDump = errors.New("backup of another database")

// wrongDump carries the message shown as is and satisfies errors.Is(ErrWrongDump).
type wrongDumpError string

func wrongDump(msg string) error { return wrongDumpError(msg) }

func (e wrongDumpError) Error() string        { return string(e) }
func (e wrongDumpError) Is(target error) bool { return target == ErrWrongDump }

func (r Restorer) container() string {
	if r.Container == "" {
		return DefaultContainer
	}
	return r.Container
}

// listContents reads "pg_restore -l" on b's descriptor (from the start)
// and checks that the "dbname:" header is b.DB's database: a file filed
// under <database>/ must be a dump of <database>.
func (r Restorer) listContents(ctx context.Context, run system.Runner, b Backup) ([]byte, error) {
	if b.file == nil {
		return nil, errors.New("backup without a descriptor: restore refused")
	}
	if _, err := b.file.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	res, err := run.Run(ctx, system.Cmd{
		Name:  "docker",
		Args:  []string{"exec", "-i", r.container(), "pg_restore", "-l"},
		Stdin: b.file,
	})
	if err != nil {
		return nil, fmt.Errorf("read the backup content: %w", err)
	}
	m := dbnameRE.FindSubmatch(res.Stdout)
	if m == nil {
		return nil, wrongDump("This backup is not the one of " + b.DB + " (its header names no database): nothing was changed.")
	}
	if got := string(m[1]); got != b.DB {
		return nil, wrongDump(fmt.Sprintf("This backup is not the one of %s (it contains %s): nothing was changed.", b.DB, got))
	}
	return res.Stdout, nil
}

var dbnameRE = regexp.MustCompile(`(?m)^;\s+dbname: (.*?)\s*$`)

// Check verifies that b is a dump of its database (ErrWrongDump otherwise), before
// any change.
func (r Restorer) Check(ctx context.Context, run system.Runner, b Backup) error {
	_, err := r.listContents(ctx, run, b)
	return err
}

// Restore restores b into the database target (which already exists, prepared by the
// engine: owner, extension, permissions):
//
//	docker exec -i <container> pg_restore -L <list> --no-owner --no-privileges \
//	    --exit-on-error -U <owner> -d <target>
//
// pg_restore connects directly as owner, through the local socket of the
// container (trust, reserved to whoever can run docker exec): never as
// superuser, even with --role, because code from the dump run during the
// restore (an expression index's function) would go back to superuser through
// RESET ROLE. Everything that needs postgres rights is done beforehand, by
// the engine. --no-privileges: without it, the dump's GRANTs would give the
// original role access to target.
//
// The list (-L) is the one from "pg_restore -l", read on the same descriptor
// (first pass, then back to the start), without the pg_stat_statements extension
// or its comment: the engine already installed it, and COMMENT ON EXTENSION
// requires owning it (postgres). The dump must be the one of b.DB.
func (r Restorer) Restore(ctx context.Context, run system.Runner, b Backup, target, owner string) error {
	if b.file == nil {
		return errors.New("backup without a descriptor: restore refused")
	}
	if err := checkDB(target); err != nil {
		return err
	}
	if err := checkDB(owner); err != nil {
		return err
	}
	container := r.container()
	list, err := r.listContents(ctx, run, b)
	if err != nil {
		return err
	}

	var tag [8]byte
	if _, err := rand.Read(tag[:]); err != nil {
		return err
	}
	listPath := "/tmp/basalith-restore-" + hex.EncodeToString(tag[:]) + ".list"
	if _, err := run.Run(ctx, system.Cmd{
		Name:  "docker",
		Args:  []string{"exec", "-i", container, "sh", "-c", `cat > "$1"`, "sh", listPath},
		Stdin: bytes.NewReader(filterTOC(list)),
	}); err != nil {
		return fmt.Errorf("prepare the restore list: %w", err)
	}
	defer func() {
		// Best-effort cleanup, even if ctx is canceled.
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		_, _ = run.Run(cctx, system.Cmd{Name: "docker", Args: []string{"exec", container, "rm", "-f", listPath}})
	}()

	if _, err := b.file.Seek(0, io.SeekStart); err != nil {
		return err
	}
	if _, err := run.Run(ctx, system.Cmd{
		Name: "docker",
		Args: []string{"exec", "-i", container, "pg_restore", "-L", listPath,
			"--no-owner", "--no-privileges", "--exit-on-error",
			"-U", owner, "-d", target},
		Stdin: b.file,
	}); err != nil {
		return fmt.Errorf("pg_restore into %s: %w", target, err)
	}
	return nil
}

// Restore is Restorer{}.Restore: the installer's Postgres container.
func Restore(ctx context.Context, r system.Runner, b Backup, target, owner string) error {
	return Restorer{}.Restore(ctx, r, b, target, owner)
}

// Check is Restorer{}.Check.
func Check(ctx context.Context, r system.Runner, b Backup) error {
	return Restorer{}.Check(ctx, r, b)
}

// extensionEntryRE recognizes, in the output of "pg_restore -l", the
// pg_stat_statements extension and its comment.
var extensionEntryRE = regexp.MustCompile(`^[0-9]+; [0-9]+ [0-9]+ (EXTENSION - |COMMENT - EXTENSION )pg_stat_statements\s*$`)

// filterTOC removes the pg_stat_statements extension entries from the list.
func filterTOC(list []byte) []byte {
	var out bytes.Buffer
	for _, line := range strings.SplitAfter(string(list), "\n") {
		if extensionEntryRE.MatchString(strings.TrimRight(line, "\r\n")) {
			continue
		}
		out.WriteString(line)
	}
	return out.Bytes()
}
