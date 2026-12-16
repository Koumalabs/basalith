// Package backup backs up the databases with pg_dump (through docker exec), applies
// the rotation and, optionally, uploads the dumps to S3-compatible storage.
package backup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/shirou/gopsutil/v4/disk"

	"github.com/basalith/basalith/internal/system"
)

// DefaultContainer is the installer's Postgres container.
const DefaultContainer = "basalith-postgres"

// TimeLayout is the timestamp of the files, always in UTC.
const TimeLayout = "20060102T150405Z"

const (
	dumpExt    = ".dump"
	partialExt = ".partial"
	// stalePartialAge: a .partial older than this comes from a killed run.
	stalePartialAge = time.Hour
	// dbDirMode: the console (group basalith) deletes the content of the folder.
	dbDirMode  = os.ModeSetgid | 0o770
	dumpMode   = 0o640
	nameFormat = "%s-%s" + dumpExt
	// lockWait bounds the wait for a lock: a blocked dump does not hold
	// the service indefinitely.
	lockWait = "--lock-wait-timeout=5min"
	// pinRoleEnv: a database's owner can set ALTER DATABASE ...
	// SET role; pg_dump, connected as postgres, would otherwise run under that role.
	// A startup option takes precedence over the database setting.
	pinRoleEnv = "PGOPTIONS=-c role=none"
)

var dbNameRE = regexp.MustCompile(`^[a-z0-9_]{1,64}$`)

// ValidDB says whether name can be used as a database name and a folder.
func ValidDB(name string) bool { return dbNameRE.MatchString(name) }

func checkDB(name string) error {
	if !ValidDB(name) {
		return fmt.Errorf("invalid database name %q: 1 to 64 characters among a-z, 0-9 and _", name)
	}
	return nil
}

// Backup is a complete backup on disk.
type Backup struct {
	DB   string
	Path string
	Time time.Time // UTC, read from the file name
	Size int64

	// file is the descriptor written by Run. The upload reads this descriptor, never
	// the path: the console (group basalith) could replace the file with a
	// link to a root file after the rename. Nil for a backup
	// coming from List: it is not uploaded.
	file *os.File
}

// Close closes the descriptor kept by Run (no effect for a backup from
// List).
func (b Backup) Close() error {
	if b.file == nil {
		return nil
	}
	return b.file.Close()
}

// reader returns a reader of the dump, read from the original descriptor, and its
// size (fstat). It does not depend on the file's read position.
func (b Backup) reader() (io.Reader, int64, error) {
	if b.file == nil {
		return nil, 0, errors.New("backup without a descriptor: upload refused")
	}
	st, err := b.file.Stat()
	if err != nil {
		return nil, 0, err
	}
	return io.NewSectionReader(b.file, 0, st.Size()), st.Size(), nil
}

// Failure is the failure of one database. Run and Job group them with errors.Join;
// Failures finds them again.
type Failure struct {
	DB  string
	Err error
}

func (f *Failure) Error() string { return f.DB + ": " + f.Err.Error() }
func (f *Failure) Unwrap() error { return f.Err }

// Failures extracts all the *Failure from an error (joined or not).
func Failures(err error) []*Failure {
	var out []*Failure
	var walk func(error)
	walk = func(e error) {
		switch x := e.(type) {
		case nil:
		case *Failure:
			out = append(out, x)
		case interface{ Unwrap() []error }:
			for _, c := range x.Unwrap() {
				walk(c)
			}
		case interface{ Unwrap() error }:
			walk(x.Unwrap())
		}
	}
	walk(err)
	return out
}

// Dumper runs pg_dump in the Postgres container.
type Dumper struct {
	// Container is DefaultContainer if empty.
	Container string
	// Owner and Group own folders and dumps (empty: unchanged).
	Owner, Group string

	// Space reports the free bytes of the filesystem holding path and its
	// size as df shows it (used + available, without the blocks reserved
	// for root), like doctor. Nil: gopsutil disk.Usage.
	Space func(path string) (free, total uint64, err error)

	wrap func(io.Writer) io.Writer // tests: full disk
}

// NoSpaceError says a dump was skipped because it would leave less than 10%
// of the disk free.
type NoSpaceError struct {
	Dir               string
	Need, Free, Total uint64
}

func (e *NoSpaceError) Error() string {
	return fmt.Sprintf("not enough disk space: this backup needs about %s, %s free on %s, and 10%% of the disk must stay free. Free up space or grow the disk, then try again.",
		humanBytes(e.Need), humanBytes(e.Free), e.Dir)
}

// humanBytes writes a size in base 1024 units, one decimal below 10, like
// the sizes the CLI shows elsewhere.
func humanBytes(b uint64) string {
	units := []string{"B", "KB", "MB", "GB", "TB"}
	v, k := float64(b), 0
	for k < len(units)-1 && v >= 1023.5 {
		v /= 1024
		k++
	}
	if k == 0 {
		return fmt.Sprintf("%d B", b)
	}
	if r := math.Round(v*10) / 10; r < 10 {
		return fmt.Sprintf("%.1f %s", r, units[k])
	}
	return fmt.Sprintf("%.0f %s", v, units[k])
}

// checkSpace refuses a dump that would leave less than 10% of the disk free.
// The need is the last backup of db plus 20%; unreadable space attempts the dump.
func (d Dumper) checkSpace(dir, db string) error {
	space := d.Space
	if space == nil {
		space = func(p string) (uint64, uint64, error) {
			u, err := disk.Usage(p)
			if err != nil {
				return 0, 0, err
			}
			return u.Free, u.Used + u.Free, nil
		}
	}
	free, total, err := space(dir)
	if err != nil || total == 0 {
		return nil
	}
	var need uint64
	if last, ok, lerr := Latest(dir, db); lerr == nil && ok && last.Size > 0 {
		need = uint64(last.Size) + uint64(last.Size)/5
	}
	if free < need || (free-need)*100 < total*10 {
		return &NoSpaceError{Dir: dir, Need: need, Free: free, Total: total}
	}
	return nil
}

// Run backs up each database of dbs under dir/<db>/<db>-<timestamp>.dump.
// The dumps are written as they come into a .partial (O_EXCL), then
// fsynced, renamed, and the folder is fsynced. A failing database does not stop
// the others and leaves no file; the returned error joins the
// *Failure of the failing databases. The descriptors are closed on return.
func (d Dumper) Run(ctx context.Context, r system.Runner, dir string, dbs []string, now time.Time) ([]Backup, error) {
	done, err := d.runOpen(ctx, r, dir, dbs, now)
	for _, b := range done {
		_ = b.Close()
	}
	return done, err
}

// runOpen is Run keeping the dump descriptors open: the caller
// closes them (Backup.Close).
func (d Dumper) runOpen(ctx context.Context, r system.Runner, dir string, dbs []string, now time.Time) ([]Backup, error) {
	files := system.Files{}
	if err := files.MkdirAll(dir, dbDirMode, d.Owner, d.Group); err != nil {
		return nil, err
	}
	uid, gid, err := system.LookupIDs(d.Owner, d.Group)
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	var done []Backup
	var errs []error
	for _, db := range dbs {
		if err := d.checkSpace(dir, db); err != nil {
			errs = append(errs, &Failure{DB: db, Err: err})
			continue
		}
		b, err := d.dumpOne(ctx, r, root, dir, db, uid, gid, now.UTC())
		if err != nil {
			errs = append(errs, &Failure{DB: db, Err: err})
			continue
		}
		done = append(done, b)
	}
	return done, errors.Join(errs...)
}

// errWriter keeps the first write error: if the disk is full,
// pg_dump dies of SIGPIPE and only this error says why. It also keeps
// the first bytes, to recognize a dump in custom format.
type errWriter struct {
	w    io.Writer
	err  error
	head []byte
}

func (e *errWriter) Write(p []byte) (int, error) {
	if need := len(dumpMagic) - len(e.head); need > 0 {
		e.head = append(e.head, p[:min(need, len(p))]...)
	}
	n, err := e.w.Write(p)
	if err != nil && e.err == nil {
		e.err = err
	}
	return n, err
}

// dumpMagic opens every pg_dump -Fc dump.
const dumpMagic = "PGDMP"

// openDBDir prepares dir/<db> without ever following a symbolic link: `dir` is
// written by group basalith (the console), which could put a link there to
// /etc/cron.d. Every operation goes through root (os.Root) or a descriptor.
func openDBDir(root *os.Root, dir, db string, uid, gid int) (*os.File, error) {
	refuse := fmt.Errorf("%s is not a folder: backup refused", filepath.Join(dir, db))
	st, err := root.Lstat(db)
	switch {
	case err == nil:
		if !st.IsDir() {
			return nil, refuse
		}
	case errors.Is(err, fs.ErrNotExist):
		if err := root.Mkdir(db, 0o700); err != nil {
			return nil, err
		}
	default:
		return nil, err
	}
	d, err := root.OpenFile(db, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, refuse
	}
	if uid != -1 || gid != -1 {
		if err := d.Chown(uid, gid); err != nil {
			_ = d.Close()
			return nil, fmt.Errorf("chown of %s: %w", filepath.Join(dir, db), err)
		}
	}
	if err := d.Chmod(dbDirMode); err != nil {
		_ = d.Close()
		return nil, fmt.Errorf("chmod of %s: %w", filepath.Join(dir, db), err)
	}
	return d, nil
}

func (d Dumper) dumpOne(ctx context.Context, r system.Runner, root *os.Root, dir, db string, uid, gid int, now time.Time) (b Backup, err error) {
	if err := checkDB(db); err != nil {
		return Backup{}, err
	}
	container := d.Container
	if container == "" {
		container = DefaultContainer
	}
	dbd, err := openDBDir(root, dir, db, uid, gid)
	if err != nil {
		return Backup{}, err
	}
	defer dbd.Close()
	removeStalePartials(root, dbd, db, now)

	finalName := fmt.Sprintf(nameFormat, db, now.Format(TimeLayout))
	final := filepath.Join(dir, db, finalName)
	relFinal := db + "/" + finalName
	relPartial := relFinal + partialExt
	if _, serr := root.Lstat(relFinal); serr == nil {
		return Backup{}, fmt.Errorf("%s already exists (two backups in the same second)", finalName)
	}
	// O_EXCL: never overwrite. Under os.Root, OpenFile follows links that
	// stay inside dir (O_NOFOLLOW does not hold here): a link put there by the
	// console therefore never leads outside dir/, at worst to a wrong
	// filing. O_RDWR: the descriptor is then used for the S3 upload.
	f, err := root.OpenFile(relPartial, os.O_CREATE|os.O_EXCL|os.O_RDWR, dumpMode)
	if err != nil {
		if errors.Is(err, fs.ErrExist) {
			return Backup{}, fmt.Errorf("%s already exists (is another backup running?)", finalName+partialExt)
		}
		return Backup{}, diskErr(err)
	}
	defer func() {
		if err != nil {
			_ = f.Close()
			_ = root.Remove(relPartial)
		}
	}()
	// Owner and permissions through the descriptor, never through the path.
	if uid != -1 || gid != -1 {
		if err = f.Chown(uid, gid); err != nil {
			return Backup{}, fmt.Errorf("chown of %s: %w", finalName, err)
		}
	}
	if err = f.Chmod(dumpMode); err != nil {
		return Backup{}, fmt.Errorf("chmod of %s: %w", finalName, err)
	}

	var out io.Writer = f
	if d.wrap != nil {
		out = d.wrap(f)
	}
	ew := &errWriter{w: out}
	_, runErr := r.Run(ctx, system.Cmd{
		Name:   "docker",
		Args:   []string{"exec", "-e", pinRoleEnv, container, "pg_dump", "-Fc", lockWait, "-U", "postgres", "-d", db},
		Stdout: ew,
	})
	if ew.err != nil {
		return Backup{}, diskErr(ew.err)
	}
	if runErr != nil {
		return Backup{}, runErr
	}
	if string(ew.head) != dumpMagic {
		return Backup{}, errors.New("pg_dump returned output that is not a dump (PGDMP header missing); backup discarded")
	}
	if err = f.Sync(); err != nil {
		return Backup{}, diskErr(err)
	}
	if err = root.Rename(relPartial, relFinal); err != nil {
		return Backup{}, fmt.Errorf("rename of %s: %w", finalName+partialExt, err)
	}
	if err := dbd.Sync(); err != nil {
		return Backup{}, fmt.Errorf("fsync of %s: %w", filepath.Join(dir, db), err)
	}
	st, err := f.Stat()
	if err != nil {
		return Backup{}, err
	}
	return Backup{DB: db, Path: final, Time: now, Size: st.Size(), file: f}, nil
}

func diskErr(err error) error {
	if errors.Is(err, syscall.ENOSPC) {
		return fmt.Errorf("disk full: %w", err)
	}
	return err
}

// removeStalePartials deletes the .partial files older than an hour: leftovers of a
// killed run. Errors are of no consequence here.
func removeStalePartials(root *os.Root, dbd *os.File, db string, now time.Time) {
	entries, err := dbd.ReadDir(-1)
	if err != nil {
		return
	}
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), partialExt) || !e.Type().IsRegular() {
			continue
		}
		info, err := e.Info()
		if err != nil || now.Sub(info.ModTime()) <= stalePartialAge {
			continue
		}
		_ = root.Remove(db + "/" + e.Name())
	}
}

// parseName reads "<db>-<timestamp>.dump"; any other name is refused.
func parseName(db, name string) (time.Time, bool) {
	ts, ok := strings.CutPrefix(name, db+"-")
	if !ok {
		return time.Time{}, false
	}
	ts, ok = strings.CutSuffix(ts, dumpExt)
	if !ok {
		return time.Time{}, false
	}
	t, err := time.Parse(TimeLayout, ts)
	if err != nil || t.Format(TimeLayout) != ts {
		return time.Time{}, false
	}
	return t, true
}

// List returns the backups of db, from the most recent to the oldest.
// The .partial files, folders, links and any file with an unexpected name are
// ignored. A missing folder gives an empty list.
func List(dir, db string) ([]Backup, error) {
	if err := checkDB(db); err != nil {
		return nil, err
	}
	dbDir := filepath.Join(dir, db)
	if st, err := os.Lstat(dbDir); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	} else if !st.IsDir() {
		return nil, fmt.Errorf("%s is not a folder", dbDir)
	}
	entries, err := os.ReadDir(dbDir)
	if err != nil {
		return nil, err
	}
	var out []Backup
	for _, e := range entries {
		if !e.Type().IsRegular() {
			continue
		}
		t, ok := parseName(db, e.Name())
		if !ok {
			continue
		}
		info, err := e.Info()
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			return nil, err
		}
		out = append(out, Backup{DB: db, Path: filepath.Join(dbDir, e.Name()), Time: t, Size: info.Size()})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Time.After(out[j].Time) })
	return out, nil
}

// Latest returns the most recent backup of db, if there is one.
func Latest(dir, db string) (Backup, bool, error) {
	l, err := List(dir, db)
	if err != nil || len(l) == 0 {
		return Backup{}, false, err
	}
	return l[0], true, nil
}

// dbDirs lists the database folders of dir (valid names, links excluded).
func dbDirs(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var out []string
	for _, e := range entries {
		if e.Type().IsDir() && ValidDB(e.Name()) {
			out = append(out, e.Name())
		}
	}
	return out, nil
}

// ListAll returns the backups of all the databases, sorted by database then from
// the most recent to the oldest.
func ListAll(dir string) ([]Backup, error) {
	names, err := dbDirs(dir)
	if err != nil {
		return nil, err
	}
	var out []Backup
	for _, db := range names {
		l, err := List(dir, db)
		if err != nil {
			return nil, err
		}
		out = append(out, l...)
	}
	return out, nil
}

// DeletedMarker is the file MarkDeleted leaves in the backups folder of a
// project Basalith deleted while keeping its backups.
const DeletedMarker = ".deleted"

// MarkDeleted records that Basalith deleted the project db and kept its
// backups: from then on, Prune clears them past retention, the most recent
// included, then the folder. Only Basalith writes it (never a marker a
// database user can change, such as a database comment). A missing folder is
// not an error; a symbolic link is refused.
func MarkDeleted(dir, db string) error {
	if err := checkDB(db); err != nil {
		return err
	}
	st, err := os.Lstat(filepath.Join(dir, db))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !st.IsDir() {
		return fmt.Errorf("%s is not a backups folder", filepath.Join(dir, db))
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	return root.WriteFile(db+"/"+DeletedMarker, nil, 0o600)
}

// CreatedMarker is the file MarkCreated leaves in the backups folder of a
// project Basalith just created: its date tells doctor and the alerts that the
// first backup is still to come (the next night), not missing.
const CreatedMarker = ".created"

// MarkCreated records that Basalith created the project db at now, creating
// its backups folder if needed. Without a backups folder (module never
// enabled), it does nothing. A symbolic link in place of the folder is refused.
func MarkCreated(dir, db string, now time.Time) error {
	if err := checkDB(db); err != nil {
		return err
	}
	root, err := os.OpenRoot(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer root.Close()
	d, err := openDBDir(root, dir, db, -1, -1)
	if err != nil {
		return err
	}
	_ = d.Close()
	name := db + "/" + CreatedMarker
	if err := root.WriteFile(name, nil, 0o600); err != nil {
		return err
	}
	return root.Chtimes(name, now, now)
}

// CreatedAt returns the date MarkCreated recorded for db, if any.
func CreatedAt(dir, db string) (time.Time, bool, error) {
	if err := checkDB(db); err != nil {
		return time.Time{}, false, err
	}
	root, err := os.OpenRoot(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return time.Time{}, false, nil
	}
	if err != nil {
		return time.Time{}, false, err
	}
	defer root.Close()
	st, err := root.Lstat(db + "/" + CreatedMarker)
	if errors.Is(err, fs.ErrNotExist) {
		return time.Time{}, false, nil
	}
	if err != nil {
		return time.Time{}, false, err
	}
	return st.ModTime(), true, nil
}

// Prune deletes, database by database, the backups strictly older than
// retention, except the most recent of each database. The age comes from the
// file name. Returns the deleted paths.
//
// A folder holding DeletedMarker (MarkDeleted) has no such exception: its
// backups go as they pass retention, and the folder once empty. Other empty
// folders stay.
func Prune(dir string, retention time.Duration, now time.Time) ([]string, error) {
	return PruneKeeping(dir, retention, now, nil)
}

// PruneKeeping is Prune, except that for a database named in live a
// DeletedMarker is ignored: its most recent backup is kept and its folder is
// not removed. The backup job prunes before dumping, so a database created
// again under the same name still has its marker at that point.
func PruneKeeping(dir string, retention time.Duration, now time.Time, live []string) ([]string, error) {
	names, err := dbDirs(dir)
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	var removed []string
	var errs []error
	for _, db := range names {
		l, err := List(dir, db)
		if err != nil {
			errs = append(errs, &Failure{DB: db, Err: err})
			continue
		}
		_, statErr := root.Lstat(db + "/" + DeletedMarker)
		deleted := statErr == nil && !slices.Contains(live, db)
		keep := min(1, len(l))
		if deleted {
			keep = 0
		}
		left := keep
		for _, b := range l[keep:] {
			if now.Sub(b.Time) <= retention {
				left++
				continue
			}
			// By root: dir/<db> replaced by a link never leads outside dir.
			if err := root.Remove(db + "/" + filepath.Base(b.Path)); err != nil && !errors.Is(err, fs.ErrNotExist) {
				errs = append(errs, &Failure{DB: db, Err: err})
				left++
				continue
			}
			removed = append(removed, b.Path)
		}
		if deleted && left == 0 {
			// Remove refuses a folder that still holds other files.
			if err := root.Remove(db + "/" + CreatedMarker); err != nil && !errors.Is(err, fs.ErrNotExist) {
				errs = append(errs, &Failure{DB: db, Err: err})
				continue
			}
			if err := root.Remove(db + "/" + DeletedMarker); err == nil {
				if err := root.Remove(db); err != nil && !errors.Is(err, fs.ErrNotExist) {
					errs = append(errs, &Failure{DB: db, Err: err})
				}
			}
		}
	}
	return removed, errors.Join(errs...)
}

// RemoveAll deletes the backups of db and its folder. A missing folder
// is not an error; a symbolic link is refused.
func RemoveAll(dir, db string) error {
	if err := checkDB(db); err != nil {
		return err
	}
	p := filepath.Join(dir, db)
	st, err := os.Lstat(p)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	if !st.IsDir() {
		return fmt.Errorf("%s is not a backups folder", p)
	}
	return os.RemoveAll(p)
}
