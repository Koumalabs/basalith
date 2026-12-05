package system

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// Dir is a folder opened without following links (O_DIRECTORY|O_NOFOLLOW):
// everything done in it goes through its descriptor (openat, fstatat,
// unlinkat), never through its path. A link slipped in place of the folder
// or of one of its entries is never followed.
type Dir struct {
	f *os.File
}

// maxRemoveDepth bounds the depth that Dir.RemoveAll descends.
const maxRemoveDepth = 32

// OpenDir opens path (under Root) without following links: a symbolic link or
// anything other than a folder is refused.
func (f Files) OpenDir(path string) (*Dir, error) {
	full, err := f.resolve(path)
	if err != nil {
		return nil, err
	}
	fd, err := unix.Open(full, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Errorf("opening folder %s: %w", full, err)
	}
	return &Dir{f: os.NewFile(uintptr(fd), full)}, nil
}

func (d *Dir) fd() int { return int(d.f.Fd()) }

// Close closes the folder.
func (d *Dir) Close() error { return d.f.Close() }

// Stat returns the owner, group and mode of the open folder.
func (d *Dir) Stat() (uid, gid uint32, mode fs.FileMode, err error) {
	fi, err := d.f.Stat()
	if err != nil {
		return 0, 0, 0, err
	}
	var st unix.Stat_t
	if err := unix.Fstat(d.fd(), &st); err != nil {
		return 0, 0, 0, err
	}
	return st.Uid, st.Gid, fi.Mode(), nil
}

// validName refuses a name that would leave the folder.
func validName(name string) error {
	if name == "" || name == "." || name == ".." || strings.ContainsRune(name, '/') {
		return fmt.Errorf("entry name refused: %q", name)
	}
	return nil
}

// OpenDir opens the subfolder name, without following links.
func (d *Dir) OpenDir(name string) (*Dir, error) {
	if err := validName(name); err != nil {
		return nil, err
	}
	fd, err := unix.Openat(d.fd(), name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Errorf("opening folder %s: %w", name, err)
	}
	return &Dir{f: os.NewFile(uintptr(fd), d.f.Name()+"/"+name)}, nil
}

// Names lists the entries of the folder, reread at each call.
func (d *Dir) Names() ([]string, error) {
	fd, err := unix.Openat(d.fd(), ".", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), d.f.Name())
	defer f.Close()
	return f.Readdirnames(-1)
}

// Lstat returns the information of the entry name, without following links.
func (d *Dir) Lstat(name string) (unix.Stat_t, error) {
	var st unix.Stat_t
	if err := validName(name); err != nil {
		return st, err
	}
	err := unix.Fstatat(d.fd(), name, &st, unix.AT_SYMLINK_NOFOLLOW)
	return st, err
}

// Open opens the entry name for reading, without following links and without blocking
// (a named pipe does not hold the caller); the caller must check the
// type with Stat on the returned file.
func (d *Dir) Open(name string) (*os.File, error) {
	if err := validName(name); err != nil {
		return nil, err
	}
	fd, err := unix.Openat(d.fd(), name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), d.f.Name()+"/"+name), nil
}

// RemoveAll deletes the entry name: a link is deleted itself, a
// folder is emptied through its descriptor then removed (maxRemoveDepth levels at
// most). Missing: nothing.
func (d *Dir) RemoveAll(name string) error {
	return d.removeAll(name, 0)
}

func (d *Dir) removeAll(name string, depth int) error {
	st, err := d.Lstat(name)
	if errors.Is(err, unix.ENOENT) {
		return nil
	}
	if err != nil {
		return err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFDIR {
		if err := unix.Unlinkat(d.fd(), name, 0); err != nil && !errors.Is(err, unix.ENOENT) {
			return err
		}
		return nil
	}
	if depth >= maxRemoveDepth {
		return fmt.Errorf("folder too deep (more than %d levels)", maxRemoveDepth)
	}
	sub, err := d.OpenDir(name)
	if err != nil {
		return err
	}
	names, err := sub.Names()
	if err == nil {
		for _, n := range names {
			if err = sub.removeAll(n, depth+1); err != nil {
				break
			}
		}
	}
	_ = sub.Close()
	if err != nil {
		return err
	}
	if err := unix.Unlinkat(d.fd(), name, unix.AT_REMOVEDIR); err != nil && !errors.Is(err, unix.ENOENT) {
		return err
	}
	return nil
}

// ModTime returns the modification time of the entry name, without following links.
func (d *Dir) ModTime(name string) (time.Time, error) {
	st, err := d.Lstat(name)
	if err != nil {
		return time.Time{}, err
	}
	return time.Unix(st.Mtim.Unix()), nil
}
