package system

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Files writes and reads files on the machine. Root is a prefix for
// the tests; it is empty in production.
type Files struct{ Root string }

func (f Files) resolve(path string) (string, error) {
	if f.Root == "" {
		return path, nil
	}
	if !filepath.IsAbs(path) {
		return "", fmt.Errorf("the path %q must be absolute", path)
	}
	return filepath.Join(f.Root, path), nil
}

// ids resolves owner and group; -1 means "unchanged".
func (f Files) ids(owner, group string) (uid, gid int, err error) {
	if f.Root != "" {
		return -1, -1, nil
	}
	return LookupIDs(owner, group)
}

// LookupIDs resolves owner and group to IDs; an empty string
// gives -1 (unchanged).
func LookupIDs(owner, group string) (uid, gid int, err error) {
	uid, gid = -1, -1
	if owner != "" {
		u, e := user.Lookup(owner)
		if e != nil {
			return 0, 0, fmt.Errorf("unknown user %q: %w", owner, e)
		}
		if uid, err = strconv.Atoi(u.Uid); err != nil {
			return 0, 0, fmt.Errorf("unreadable uid of %q: %w", owner, err)
		}
	}
	if group != "" {
		g, e := user.LookupGroup(group)
		if e != nil {
			return 0, 0, fmt.Errorf("unknown group %q: %w", group, e)
		}
		if gid, err = strconv.Atoi(g.Gid); err != nil {
			return 0, 0, fmt.Errorf("unreadable gid of %q: %w", group, err)
		}
	}
	return
}

// Write writes data atomically: temporary file in the same
// folder, fsync, chown, chmod, rename, then fsync of the folder. On
// failure, no temporary file remains.
func (f Files) Write(path string, data []byte, perm fs.FileMode, owner, group string) (err error) {
	full, err := f.resolve(path)
	if err != nil {
		return err
	}
	uid, gid, err := f.ids(owner, group)
	if err != nil {
		return err
	}
	dir := filepath.Dir(full)
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(full)+".tmp-*")
	if err != nil {
		return fmt.Errorf("creating the temporary file in %s: %w", dir, err)
	}
	defer func() {
		if err != nil {
			_ = tmp.Close()
			_ = os.Remove(tmp.Name())
		}
	}()
	if _, err = tmp.Write(data); err != nil {
		return fmt.Errorf("writing %s: %w", full, err)
	}
	if err = tmp.Sync(); err != nil {
		return fmt.Errorf("fsync %s: %w", full, err)
	}
	// Never chown/chmod by path: only by descriptor, otherwise a
	// symbolic link slipped in between the creation and the call would be followed.
	if uid != -1 || gid != -1 {
		if err = tmp.Chown(uid, gid); err != nil {
			return fmt.Errorf("chown %s: %w", full, err)
		}
	}
	if err = tmp.Chmod(perm); err != nil {
		return fmt.Errorf("chmod %s: %w", full, err)
	}
	if err = tmp.Close(); err != nil {
		return fmt.Errorf("closing %s: %w", full, err)
	}
	if err = os.Rename(tmp.Name(), full); err != nil {
		return fmt.Errorf("renaming to %s: %w", full, err)
	}
	return syncDir(dir)
}

// Create creates path write-only, with O_EXCL: an existing file (other
// run, same second) is an error (fs.ErrExist), never overwritten. The
// owner and permissions are applied. The caller closes and deletes the
// file.
func (f Files) Create(path string, perm fs.FileMode, owner, group string) (*os.File, error) {
	full, err := f.resolve(path)
	if err != nil {
		return nil, err
	}
	uid, gid, err := f.ids(owner, group)
	if err != nil {
		return nil, err
	}
	file, err := os.OpenFile(full, os.O_CREATE|os.O_EXCL|os.O_WRONLY|syscall.O_NOFOLLOW, perm)
	if err != nil {
		return nil, fmt.Errorf("creating %s: %w", full, err)
	}
	fail := func(format string, e error) (*os.File, error) {
		_ = file.Close()
		_ = os.Remove(full)
		return nil, fmt.Errorf(format, full, e)
	}
	if uid != -1 || gid != -1 {
		if err := file.Chown(uid, gid); err != nil {
			return fail("chown %s: %w", err)
		}
	}
	if err := file.Chmod(perm); err != nil {
		return fail("chmod %s: %w", err)
	}
	return file, nil
}

// EnsureFile creates path empty if it does not exist, then resets owner and
// permissions, in all cases. An existing file is never rewritten or emptied:
// for a log that another process fills in append mode. A symbolic link
// or a file that is not regular is refused; chown and chmod are done through the
// descriptor.
func (f Files) EnsureFile(path string, perm fs.FileMode, owner, group string) error {
	full, err := f.resolve(path)
	if err != nil {
		return err
	}
	uid, gid, err := f.ids(owner, group)
	if err != nil {
		return err
	}
	const flags = syscall.O_NOFOLLOW | syscall.O_NONBLOCK
	file, err := os.OpenFile(full, os.O_CREATE|os.O_EXCL|os.O_WRONLY|flags, perm)
	if errors.Is(err, fs.ErrExist) {
		file, err = os.OpenFile(full, os.O_RDONLY|flags, 0)
	}
	if err != nil {
		return fmt.Errorf("opening %s: %w", full, err)
	}
	defer file.Close()
	st, err := file.Stat()
	if err != nil {
		return fmt.Errorf("reading %s: %w", full, err)
	}
	if !st.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file", full)
	}
	// A hard link would share owner and permissions with another path.
	if sys, ok := st.Sys().(*syscall.Stat_t); ok && sys.Nlink != 1 {
		return fmt.Errorf("%s has several hard links: delete the other links (find / -xdev -samefile %s) before running again", full, full)
	}
	if uid != -1 || gid != -1 {
		if err := file.Chown(uid, gid); err != nil {
			return fmt.Errorf("chown %s: %w", full, err)
		}
	}
	if err := file.Chmod(perm); err != nil {
		return fmt.Errorf("chmod %s: %w", full, err)
	}
	return nil
}

func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return fmt.Errorf("opening %s: %w", dir, err)
	}
	defer d.Close()
	if err := d.Sync(); err != nil {
		return fmt.Errorf("fsync %s: %w", dir, err)
	}
	return nil
}

// MkdirAll creates the folder and its parents. Permissions and owner are
// applied to the final folder.
func (f Files) MkdirAll(path string, perm fs.FileMode, owner, group string) error {
	full, err := f.resolve(path)
	if err != nil {
		return err
	}
	uid, gid, err := f.ids(owner, group)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(full, perm); err != nil {
		return fmt.Errorf("creating %s: %w", full, err)
	}
	// The last element is reopened without following links, then changed through
	// the descriptor: a symbolic link placed there is never followed.
	d, err := os.OpenFile(full, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return fmt.Errorf("%s is not a real folder (symbolic link?): %w", full, err)
	}
	defer d.Close()
	if uid != -1 || gid != -1 {
		if err := d.Chown(uid, gid); err != nil {
			return fmt.Errorf("chown %s: %w", full, err)
		}
	}
	if err := d.Chmod(perm); err != nil {
		return fmt.Errorf("chmod %s: %w", full, err)
	}
	return nil
}

// Read reads a file.
func (f Files) Read(path string) ([]byte, error) {
	full, err := f.resolve(path)
	if err != nil {
		return nil, err
	}
	return os.ReadFile(full)
}

// Lstat describes the path itself, without following a symbolic link.
func (f Files) Lstat(path string) (fs.FileInfo, error) {
	full, err := f.resolve(path)
	if err != nil {
		return nil, err
	}
	return os.Lstat(full)
}

// SetModTime changes the modification time of a regular file (not
// of a symbolic link).
func (f Files) SetModTime(path string, t time.Time) error {
	full, err := f.resolve(path)
	if err != nil {
		return err
	}
	fi, err := os.Lstat(full)
	if err != nil {
		return err
	}
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file", full)
	}
	return os.Chtimes(full, t, t)
}

// Readlink returns the target of a symbolic link (e.g. /proc/<pid>/exe). The
// target is returned as is, without the Root prefix.
func (f Files) Readlink(path string) (string, error) {
	full, err := f.resolve(path)
	if err != nil {
		return "", err
	}
	return os.Readlink(full)
}

// EvalSymlinks returns the real path of path, symbolic links resolved. With
// Root, the result is brought back under Root (error if it leaves it).
func (f Files) EvalSymlinks(path string) (string, error) {
	full, err := f.resolve(path)
	if err != nil {
		return "", err
	}
	real, err := filepath.EvalSymlinks(full)
	if err != nil || f.Root == "" {
		return real, err
	}
	root, err := filepath.EvalSymlinks(f.Root)
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(root, real)
	if err != nil || rel == ".." || strings.HasPrefix(rel, "../") {
		return "", fmt.Errorf("%s leads outside %s", path, f.Root)
	}
	return filepath.Join("/", rel), nil
}

// LinkTarget returns the target of the link path, a single hop, as a cleaned
// absolute path seen by Files: a relative target is taken from the
// link's folder; with Root, an absolute target is brought back under Root
// (error if it leaves it).
func (f Files) LinkTarget(path string) (string, error) {
	t, err := f.Readlink(path)
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(t) {
		return filepath.Join(filepath.Dir(path), t), nil
	}
	if f.Root == "" {
		return filepath.Clean(t), nil
	}
	roots := []string{filepath.Clean(f.Root)}
	if real, err := filepath.EvalSymlinks(f.Root); err == nil {
		roots = append(roots, real)
	}
	for _, root := range roots {
		if rel, err := filepath.Rel(root, t); err == nil && rel != ".." && !strings.HasPrefix(rel, "../") {
			return filepath.Join("/", rel), nil
		}
	}
	return "", fmt.Errorf("%s leads outside %s", path, f.Root)
}

// Rename renames oldPath to newPath (os.Rename: atomic on the same
// file system; a file in place at newPath is replaced).
func (f Files) Rename(oldPath, newPath string) error {
	from, err := f.resolve(oldPath)
	if err != nil {
		return err
	}
	to, err := f.resolve(newPath)
	if err != nil {
		return err
	}
	return os.Rename(from, to)
}

// Remove deletes a file; a missing file is not an error.
func (f Files) Remove(path string) error {
	full, err := f.resolve(path)
	if err != nil {
		return err
	}
	if err := os.Remove(full); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// OpenLock opens (creating if needed) a lock file, without following
// symbolic links and without blocking on a FIFO; the caller must check type
// and owner with fstat. The owner is not changed.
func (f Files) OpenLock(path string, perm fs.FileMode) (*os.File, error) {
	full, err := f.resolve(path)
	if err != nil {
		return nil, err
	}
	file, err := os.OpenFile(full, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, perm)
	if err != nil {
		return nil, fmt.Errorf("opening %s: %w", full, err)
	}
	return file, nil
}

// OpenNoFollow opens a file for reading without following symbolic links
// and without blocking on a FIFO; the caller must check type, owner
// and size with fstat on the open descriptor.
func (f Files) OpenNoFollow(path string) (*os.File, error) {
	full, err := f.resolve(path)
	if err != nil {
		return nil, err
	}
	return os.OpenFile(full, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
}

// RemoveAll deletes path and everything it contains, without following symbolic
// links; a missing path is not an error.
func (f Files) RemoveAll(path string) error {
	full, err := f.resolve(path)
	if err != nil {
		return err
	}
	return os.RemoveAll(full)
}

// ReadDir returns the names of the contents of a folder; a missing folder gives
// an empty list.
func (f Files) ReadDir(path string) ([]string, error) {
	full, err := f.resolve(path)
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(full)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names, nil
}

// Size adds up the size of the files under path (without following links).
// A missing path gives 0.
func (f Files) Size(path string) (int64, error) {
	full, err := f.resolve(path)
	if err != nil {
		return 0, err
	}
	var total int64
	err = filepath.WalkDir(full, func(_ string, d fs.DirEntry, werr error) error {
		if werr != nil {
			if errors.Is(werr, fs.ErrNotExist) {
				return nil
			}
			return werr
		}
		if d.Type().IsRegular() {
			info, ierr := d.Info()
			if ierr != nil {
				return nil
			}
			total += info.Size()
		}
		return nil
	})
	return total, err
}

// ReadTrusted reads a file that contains a secret placed by Basalith: opened
// without following symbolic links, then, on the open descriptor, regular,
// with no hard link, with permissions exactly perm, owned by root (in tests, with
// Root, by the current user). Otherwise a clear error, and nothing is read.
func (f Files) ReadTrusted(path string, perm fs.FileMode) ([]byte, error) {
	full, err := f.resolve(path)
	if err != nil {
		return nil, err
	}
	file, err := os.OpenFile(full, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		return nil, fmt.Errorf("opening %s refused (a symbolic link is refused): %w", full, err)
	}
	defer file.Close()
	st, err := file.Stat()
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", full, err)
	}
	if !st.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", full)
	}
	if st.Mode().Perm() != perm {
		return nil, fmt.Errorf("%s has permissions %04o instead of %04o", full, st.Mode().Perm(), perm)
	}
	if sys, ok := st.Sys().(*syscall.Stat_t); ok {
		want := uint32(0)
		if f.Root != "" {
			want = uint32(os.Geteuid())
		}
		if sys.Uid != want {
			return nil, fmt.Errorf("%s is not owned by root (uid %d)", full, sys.Uid)
		}
		if sys.Nlink != 1 {
			return nil, fmt.Errorf("%s has several hard links", full)
		}
	}
	return io.ReadAll(file)
}

// TruncateOversize empties path (ftruncate to zero on the same inode: the
// process that opened it in append mode keeps writing) if it exceeds maxBytes,
// and returns the number of bytes removed (0: nothing was done).
// The file is opened without following symbolic links and without blocking on a
// FIFO; type, links, owner and size are checked on the open
// descriptor, never through the path. Without Root, owner is the expected uid; with Root
// (tests), it is the current user. A symbolic link, a file that
// is not regular, that has several hard links or that is owned by another
// uid is ignored without error. before, if it is not nil, is called once
// all the checks have passed, just before emptying; its error cancels the
// truncation. The returned size is reread after before.
func (f Files) TruncateOversize(path string, maxBytes int64, owner int, before func() error) (int64, error) {
	full, err := f.resolve(path)
	if err != nil {
		return 0, err
	}
	file, err := os.OpenFile(full, os.O_WRONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		if errors.Is(err, syscall.ELOOP) || errors.Is(err, syscall.ENXIO) || errors.Is(err, syscall.EISDIR) || errors.Is(err, fs.ErrNotExist) {
			return 0, nil
		}
		return 0, fmt.Errorf("opening %s: %w", full, err)
	}
	defer file.Close()
	st, err := file.Stat()
	if err != nil {
		return 0, fmt.Errorf("reading %s: %w", full, err)
	}
	if !st.Mode().IsRegular() {
		return 0, nil
	}
	if sys, ok := st.Sys().(*syscall.Stat_t); ok {
		want := uint32(owner)
		if f.Root != "" {
			want = uint32(os.Geteuid())
		}
		if sys.Uid != want || sys.Nlink != 1 {
			return 0, nil
		}
	}
	if st.Size() <= maxBytes {
		return 0, nil
	}
	if before != nil {
		if err := before(); err != nil {
			return 0, err
		}
		if st, err = file.Stat(); err != nil {
			return 0, fmt.Errorf("reading %s: %w", full, err)
		}
	}
	if err := file.Truncate(0); err != nil {
		return 0, fmt.Errorf("truncating %s: %w", full, err)
	}
	return st.Size(), nil
}

// KeepTail shortens path, if it exceeds maxBytes, to its last maxBytes at
// most, cut at a line boundary (the partial first line is dropped), and
// returns the number of bytes removed (0: nothing was done). The kept tail
// is copied to the start of the same file and the file is then cut to that
// length, on the same inode: a writer that opened it in append mode
// (O_APPEND) goes on at the new end. Bytes appended while the tail is copied
// are copied too; only those written between the last copy and the cut are
// lost. Same checks as TruncateOversize (no symbolic link, no FIFO, regular
// file, one link, owner), on the open descriptor; a file that fails them is
// ignored without error.
func (f Files) KeepTail(path string, maxBytes int64, owner int) (int64, error) {
	full, err := f.resolve(path)
	if err != nil {
		return 0, err
	}
	file, err := os.OpenFile(full, os.O_RDWR|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		if errors.Is(err, syscall.ELOOP) || errors.Is(err, syscall.ENXIO) || errors.Is(err, syscall.EISDIR) || errors.Is(err, fs.ErrNotExist) {
			return 0, nil
		}
		return 0, fmt.Errorf("opening %s: %w", full, err)
	}
	defer file.Close()
	st, err := file.Stat()
	if err != nil {
		return 0, fmt.Errorf("reading %s: %w", full, err)
	}
	if !st.Mode().IsRegular() {
		return 0, nil
	}
	if sys, ok := st.Sys().(*syscall.Stat_t); ok {
		want := uint32(owner)
		if f.Root != "" {
			want = uint32(os.Geteuid())
		}
		if sys.Uid != want || sys.Nlink != 1 {
			return 0, nil
		}
	}
	size := st.Size()
	if size <= maxBytes {
		return 0, nil
	}
	cut, err := lineStart(file, size-maxBytes, size)
	if err != nil {
		return 0, fmt.Errorf("reading %s: %w", full, err)
	}
	// Copy [cut, end) to [0, end-cut), then whatever was appended meanwhile
	// (a few rounds at most: the writer is a log copy, not a flood).
	buf := make([]byte, 1<<20)
	src, end := cut, size
	for round := 0; round < 4 && src < end; round++ {
		for src < end {
			n, err := file.ReadAt(buf[:min(int64(len(buf)), end-src)], src)
			if n > 0 {
				if _, werr := file.WriteAt(buf[:n], src-cut); werr != nil {
					return 0, fmt.Errorf("writing %s: %w", full, werr)
				}
				src += int64(n)
			}
			if err != nil {
				if errors.Is(err, io.EOF) {
					break
				}
				return 0, fmt.Errorf("reading %s: %w", full, err)
			}
		}
		if st, err := file.Stat(); err == nil {
			end = st.Size()
		}
	}
	keep := src - cut
	if end < src {
		// Emptied by someone else meanwhile (the console's collector empties
		// it after reading): what was copied is stale, follow that emptying.
		keep = 0
	}
	if err := file.Truncate(keep); err != nil {
		return 0, fmt.Errorf("truncating %s: %w", full, err)
	}
	return cut, nil
}

// lineStart returns the first line start at or after from (size if the
// rest is one unfinished line).
func lineStart(file *os.File, from, size int64) (int64, error) {
	if from == 0 {
		return 0, nil
	}
	buf := make([]byte, 64<<10)
	pos := from - 1 // the byte before from: a newline there means from starts a line
	for pos < size {
		n, err := file.ReadAt(buf[:min(int64(len(buf)), size-pos)], pos)
		if i := bytes.IndexByte(buf[:n], '\n'); i >= 0 {
			return pos + int64(i) + 1, nil
		}
		pos += int64(n)
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return 0, err
		}
	}
	return size, nil
}
