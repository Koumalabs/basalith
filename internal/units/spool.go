package units

import (
	"context"
	"io/fs"
	"os"
	"path"
	"strings"
	"syscall"

	"github.com/basalith/basalith/internal/system"
)

// spoolRoot: the parent of AlertsDropDir, PoolDropDir, DomainDropDir and
// UpdatesDropDir, 0755 root:root.
const spoolRoot = "/run/basalith"

// SpoolPaths: one console request folder. Temp, a direct child
// of /run/basalith, receives its temporary files; Requests, a direct child
// of Temp, the ready requests, watched by a .path unit.
type SpoolPaths struct {
	Temp, Requests string
}

// The request folders: alerts, pool, domain and updates, same permissions, same tmpfiles
// rule (SpoolTmpfiles), same check (OpenSpoolAt).
var (
	AlertsSpool  = SpoolPaths{Temp: AlertsDropDir, Requests: AlertsSpoolDir}
	PoolSpool    = SpoolPaths{Temp: PoolDropDir, Requests: PoolSpoolDir}
	DomainSpool  = SpoolPaths{Temp: DomainDropDir, Requests: DomainSpoolDir}
	UpdatesSpool = SpoolPaths{Temp: UpdatesDropDir, Requests: UpdatesSpoolDir}
)

// spools: all the request folders, for EnsureSpool.
var spools = []SpoolPaths{AlertsSpool, PoolSpool, DomainSpool, UpdatesSpool}

// valid says whether the paths really are /run/basalith/<name>/<name>: OpenSpoolAt
// descends by base names, which must therefore be the ones it announces.
func (p SpoolPaths) valid() bool {
	child := func(dir, parent string) bool {
		b := path.Base(dir)
		return path.Clean(dir) == dir && path.Dir(dir) == parent && b != "." && b != ".." && b != "/"
	}
	return child(p.Temp, spoolRoot) && child(p.Requests, p.Temp)
}

// SpoolIDs: expected owners of the request folders.
type SpoolIDs struct {
	Root      uint32 // owner of the three folders
	RootGroup uint32 // group of /run/basalith
	Group     uint32 // group of the request folders (basalith)
}

// SpoolOwners returns the expected owners: root, and the group
// basalith. Under Files.Root (tests), the effective user and group.
func SpoolOwners(f system.Files) (SpoolIDs, error) {
	if f.Root != "" {
		return SpoolIDs{uint32(os.Geteuid()), uint32(os.Getegid()), uint32(os.Getegid())}, nil
	}
	_, gid, err := system.LookupIDs("", userConsole)
	if err != nil {
		return SpoolIDs{}, err
	}
	return SpoolIDs{0, 0, uint32(gid)}, nil
}

// SpoolError: a request folder that was refused. Reason is a fixed sentence
// that cites only the known paths; Path is the refused one (a fixed path,
// empty when none is in question).
type SpoolError struct{ Reason, Path string }

func (e *SpoolError) Error() string { return e.Reason }

// Spool: the request folders, opened without following links and
// verified; everything goes through their descriptors.
type Spool struct {
	root     *system.Dir
	Temp     *system.Dir // SpoolPaths.Temp
	Requests *system.Dir // SpoolPaths.Requests
}

// Close closes the three folders.
func (s *Spool) Close() {
	for _, d := range []*system.Dir{s.Requests, s.Temp, s.root} {
		if d != nil {
			_ = d.Close()
		}
	}
}

const (
	spoolDirMode = fs.ModeDir | 0o755
	dropDirMode  = fs.ModeDir | fs.ModeSticky | 0o730
)

// OpenSpool opens the alerts request folder (OpenSpoolAt with
// AlertsSpool).
func OpenSpool(f system.Files, ids SpoolIDs) (*Spool, error) {
	return OpenSpoolAt(f, ids, AlertsSpool)
}

// OpenSpoolAt opens /run/basalith, p.Temp then p.Requests, each through the
// descriptor of the previous one, without following links, and checks on the folder
// once open: as root, 0755 root:root for the first, 1730 root:basalith for
// the other two. Otherwise *SpoolError, nothing is touched: a link or a
// folder placed by the console never leads root elsewhere. Paths that
// are not /run/basalith/<name>/<name> are refused without opening anything.
func OpenSpoolAt(f system.Files, ids SpoolIDs, p SpoolPaths) (*Spool, error) {
	s := &Spool{}
	fail := func(at, reason string) (*Spool, error) {
		s.Close()
		return nil, &SpoolError{Reason: at + reason, Path: at}
	}
	if !p.valid() {
		s.Close()
		return nil, &SpoolError{Reason: "unknown request folder: it must be a subfolder of " + spoolRoot}
	}
	var err error
	if s.root, err = f.OpenDir(spoolRoot); err != nil {
		return fail(spoolRoot, " is missing or is not a folder (link?)")
	}
	if !conforming(s.root, ids.Root, ids.RootGroup, spoolDirMode) {
		return fail(spoolRoot, " is not a 0755 folder owned by root")
	}
	if s.Temp, err = s.root.OpenDir(path.Base(p.Temp)); err != nil {
		return fail(p.Temp, " is missing or is not a folder (link?)")
	}
	if !conforming(s.Temp, ids.Root, ids.Group, dropDirMode) {
		return fail(p.Temp, " is not a 1730 root:basalith folder")
	}
	if s.Requests, err = s.Temp.OpenDir(path.Base(p.Requests)); err != nil {
		return fail(p.Requests, " is missing or is not a folder (link?)")
	}
	if !conforming(s.Requests, ids.Root, ids.Group, dropDirMode) {
		return fail(p.Requests, " is not a 1730 root:basalith folder")
	}
	return s, nil
}

func conforming(d *system.Dir, uid, gid uint32, mode fs.FileMode) bool {
	u, g, m, err := d.Stat()
	if err != nil {
		return false
	}
	const kept = fs.ModeType | fs.ModePerm | fs.ModeSticky | fs.ModeSetuid | fs.ModeSetgid
	return u == uid && g == gid && m&kept == mode
}

// EnsureSpool writes SpoolTmpfilesPath (0644 root:root) then creates the
// folders right away, without waiting for the next boot, passing only this file to
// systemd-tmpfiles (the other rules are not
// replayed). Before that, whatever occupies /run/basalith or one of the request
// folders (spools: alerts, pool and domain) without being a root folder (link,
// file, folder of another account) is deleted without following links, so
// that tmpfiles recreates it; the permissions of a root folder, tmpfiles resets. The basalith group
// must exist (EnsureUsers).
func EnsureSpool(ctx context.Context, r system.Runner, f system.Files) error {
	const again = "run sudo basalith install again."
	ids, err := SpoolOwners(f)
	if err != nil {
		return &Error{Cause: "The basalith group cannot be found: " + err.Error(),
			Fix: "Check that the account exists (getent group basalith), then " + again}
	}
	paths := []string{spoolRoot}
	var reqs []string
	for _, sp := range spools {
		paths = append(paths, sp.Temp, sp.Requests)
		reqs = append(reqs, sp.Requests)
	}
	for _, p := range paths {
		fi, err := f.Lstat(p)
		if err != nil {
			continue
		}
		if st, ok := fi.Sys().(*syscall.Stat_t); ok && fi.Mode().IsDir() && st.Uid == ids.Root {
			continue
		}
		if err := f.RemoveAll(p); err != nil {
			return &Error{Cause: "Could not remove " + p + ", which is not owned by root: " + err.Error(),
				Fix: "Look at \"ls -ld " + p + "\", move it aside (sudo mv -T " + p + " " + p + ".old), then " + again}
		}
	}
	if err := f.MkdirAll(path.Dir(SpoolTmpfilesPath), 0o755, "root", "root"); err != nil {
		return &Error{Cause: "Could not prepare " + path.Dir(SpoolTmpfilesPath) + ": " + err.Error(),
			Fix: "Check the disk space (df -h /etc), then " + again}
	}
	if err := f.Write(SpoolTmpfilesPath, SpoolTmpfiles(), 0o644, "root", "root"); err != nil {
		return &Error{Cause: "Could not write " + SpoolTmpfilesPath + ": " + err.Error(),
			Fix: "Check the disk space (df -h /etc), then " + again}
	}
	if _, err := r.Run(ctx, system.Cmd{Name: "systemd-tmpfiles", Args: []string{"--create", SpoolTmpfilesPath}}); err != nil {
		return &Error{Cause: "The folders " + strings.Join(reqs, " and ") + " could not be created.",
			Fix: "Run \"sudo systemd-tmpfiles --create " + SpoolTmpfilesPath + "\" to see the error, then " + again}
	}
	return nil
}
