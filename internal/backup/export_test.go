package backup

import (
	"io"
	"os"
)

// WithWrap replaces the dump writer (simulates a full disk).
func (d Dumper) WithWrap(f func(io.Writer) io.Writer) Dumper {
	d.wrap = f
	return d
}

// CheckLockFile exposes the lock file check.
func CheckLockFile(st os.FileInfo, enforceOwner bool) error { return checkLockFile(st, enforceOwner) }

// Reader exposes reading a backup through its descriptor.
func (b Backup) Reader() (io.Reader, int64, error) { return b.reader() }

// OwnerAllowed exposes the check of a dump's owner.
func OwnerAllowed(fileUID, euid int) bool { return ownerAllowed(fileUID, euid) }
