// Package uninstall removes Basalith from the machine: units, containers,
// images, firewall rules, fail2ban, configuration, accounts and binary.
// The data (Postgres 18 and the backups) are kept or deleted
// as the user chooses. Docker stays installed (decision 4).
package uninstall

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os/exec"
	"path"
	"slices"
	"strings"

	"github.com/basalith/basalith/internal/cachesetup"
	"github.com/basalith/basalith/internal/config"
	"github.com/basalith/basalith/internal/firewall"
	"github.com/basalith/basalith/internal/guard"
	"github.com/basalith/basalith/internal/hostcheck"
	"github.com/basalith/basalith/internal/install"
	"github.com/basalith/basalith/internal/modules"
	"github.com/basalith/basalith/internal/pgsetup"
	"github.com/basalith/basalith/internal/poolersetup"
	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/units"
	"github.com/basalith/basalith/internal/upgrade"
)

const (
	dataRoot = "/var/lib/basalith"
	// backupsDefault is the backups folder when basalith.conf says nothing.
	backupsDefault = dataRoot + "/backups"
	// pgData is the folder of major version 18, under pgsetup.DataDir.
	pgData = pgsetup.DataDir + "/18"
	// poolerLogState is the StateDirectory= of the basalith-pooler-log unit:
	// /var/lib/basalith-pooler-log, outside /var/lib/basalith.
	poolerLogState = "/var/lib/" + units.PoolerStateDir
	confDir        = "/etc/basalith"
	// confirmWord replaces the domain when the installation state has none.
	confirmWord = "uninstall"
)

// Deps groups what the command needs from the machine.
type Deps struct {
	Runner system.Runner
	Files  system.Files
	Out    io.Writer
	In     io.Reader
	// Interactive: the input is a terminal, questions can be asked.
	Interactive bool
	// Lock takes the update lock (upgrade.FileLock); nil: none.
	Lock func() (func(), error)
	// SSHPorts finds the SSH ports (nil, nil: not found); nil:
	// hostcheck.FindSSHPorts, where the guess [22] counts as not found.
	SSHPorts func(ctx context.Context) ([]int, error)
}

// Options are the flags of "basalith uninstall".
type Options struct {
	KeepData, DeleteData bool
	// Yes skips typing the domain.
	Yes bool
}

// Run uninstalls. An error on one item does not stop the following ones: they
// are all listed at the end in the returned error.
func Run(ctx context.Context, d Deps, o Options) error {
	in := bufio.NewReader(d.In)
	keep, err := chooseData(d, o, in)
	if err != nil {
		return err
	}
	if !o.Yes {
		if !d.Interactive {
			return errors.New("without a terminal, add --yes to confirm the uninstall")
		}
		if err := confirm(d, in); err != nil {
			return err
		}
	}

	release := func() {}
	if d.Lock != nil {
		// No uninstall during an update (nor the reverse). Only an absent
		// folder (nothing is installed, so no lock is possible)
		// does not prevent uninstalling; any other error refuses.
		rel, err := d.Lock()
		switch {
		case errors.Is(err, upgrade.ErrBusy):
			return fmt.Errorf("an update is in progress: wait for it to finish, then run the uninstall again (%w)", err)
		case errors.Is(err, fs.ErrNotExist):
		case err != nil:
			return fmt.Errorf("update lock unusable, nothing was removed: %w", err)
		default:
			release = rel
		}
	}
	released := false
	defer func() {
		if !released {
			release()
		}
	}()

	conf := readConf(d.Files)
	// Before any removal: the Basalith folders and their real path.
	// Before any removal: the certificate and the key, then the
	// Basalith folders and their real path.
	user := userKept(d.Files, conf)
	u := &run{Deps: d, conf: conf, backups: backupDir(conf), user: user, roots: planRoots(d.Files, user),
		installed: readInstalled(d.Files)}
	u.backupsReal = realOf(d.Files, u.backups)
	// Read only, before any removal (dpkg-query runs while the binary is
	// still there).
	u.packagesLeft = packagesLeft(ctx, d.Runner, d.Files, u.installed)
	// The data as before any removal: without --keep-data, those that
	// remain on an untracked target are named at the end.
	u.before = []keptPath{resolveKept(d.Files, pgData, "Postgres 18", false)}
	if u.backupsInData() {
		u.before = append(u.before, resolveKept(d.Files, u.backups, "The backups", false))
	}
	fmt.Fprintln(d.Out, "Uninstalling Basalith")
	if keep {
		// Before any removal: without this copy, the passwords of the kept
		// database would be lost with /etc/basalith.
		if err := u.keepConf(); err != nil {
			return err
		}
	}
	// The paths kept by --keep-data, read after the copy of the
	// configuration (it is one) and before any removal.
	if keep {
		u.data = []keptPath{
			resolveKept(d.Files, pgData, "the kept Postgres data", false),
			resolveKept(d.Files, install.ConfKeptPath, "the kept configuration", false),
			resolveKept(d.Files, u.backups, "the kept backups folder", false),
			// The cache users (password hashes only).
			resolveKept(d.Files, cachesetup.ACLDir, "the kept cache users", false),
		}
	}
	// The lock file stays as long as the lock is held.
	u.held = []keptPath{resolveKept(d.Files, upgrade.LockPath, "the lock file", false)}

	u.units(ctx)
	u.containers(ctx, keep)
	u.images(ctx)
	u.firewall(ctx)
	u.fail2ban(ctx)
	u.config()
	var kept []string
	if keep {
		kept = u.dataKept()
	} else {
		u.step("Data", func() (bool, error) { return u.clearData() })
	}
	locked := u.users(ctx, keep)
	// The binary last: nothing must be left to do without it.
	u.step(firewall.BinaryPath, func() (bool, error) { return u.removeTree(firewall.BinaryPath) })

	// Lock released, we finally remove its file (and, without --keep-data, the
	// data folder).
	release()
	released = true
	u.held = nil
	report := func(p string, err error) {
		if errors.As(err, new(keptError)) || errors.As(err, new(rootLinkError)) {
			return // already said at the "Data" step or in the remarks
		}
		if err != nil {
			u.fail(p, err)
		}
	}
	if keep && u.roots[dataRoot].walk {
		// The lock files belong to Basalith, even when stored under the
		// backups folder: only the user's files keep them. So does the
		// folder of the old pending cache deletes. Unless the backups
		// cover the data root, clearData removed the last two already.
		report(upgrade.LockPath, u.removeOwn(upgrade.LockPath))
		report(units.CacheLockPath, u.removeOwn(units.CacheLockPath))
		report(units.ObsoleteCachePendingDir, u.removeOwnDir(units.ObsoleteCachePendingDir))
	} else {
		_, err := u.removeTree(dataRoot)
		report(upgrade.LockPath, err)
	}

	u.summary(keep, kept, locked)
	if len(u.errs) > 0 {
		return fmt.Errorf("the uninstall is incomplete (%d error(s)):\n  - %s",
			len(u.errs), strings.Join(u.errs, "\n  - "))
	}
	return nil
}

// readConf reads basalith.conf before /etc/basalith is removed; unreadable
// or absent: no value.
func readConf(f system.Files) map[string]string {
	raw, err := f.Read(config.DefaultFile)
	if err != nil {
		return nil
	}
	vals, err := config.ParseFile(bytes.NewReader(raw))
	if err != nil {
		return nil
	}
	return vals
}

// The uninstall relies on a single protection model:
//   - the kept paths (keptPath) are read before any removal, under their
//     given name and under their real path;
//   - the four Basalith folders (managedRoots) are classified before any
//     removal (planRoots): walked, or links of which only the link is handled;
//   - each walked entry (Lstat, never through a link) and each
//     removal go through decide.

// keptPath: a path that the uninstall never touches.
type keptPath struct {
	logical string // as given, cleaned
	real    string // links resolved; logical if it does not exist
	exists  bool
	why     string // what it is, for the messages
	user    bool   // certificate or key of the user
	// via: the real location (linkLoc) of each link the resolution of
	// logical goes through. Removing one of them would break the given path.
	via []string
}

func resolveKept(f system.Files, p, why string, user bool) keptPath {
	k := keptPath{logical: p, real: realOf(f, p), why: why, user: user, via: linkHops(f, p)}
	_, err := f.Lstat(p)
	k.exists = err == nil
	return k
}

// linkHops follows the resolution of p link by link and returns the real location
// of each link crossed (at most 40, like the kernel).
func linkHops(f system.Files, p string) []string {
	var out []string
	cur := p
	for range 40 {
		next, hop, ok := firstLink(f, cur)
		if !ok {
			break
		}
		out = append(out, hop)
		cur = next
	}
	return out
}

// firstLink finds the first link on path p: returns p with this link
// replaced by its target, and the real location of the link.
func firstLink(f system.Files, p string) (next, hop string, ok bool) {
	parts := strings.Split(strings.TrimPrefix(p, "/"), "/")
	for i := range parts {
		pre := "/" + strings.Join(parts[:i+1], "/")
		fi, err := f.Lstat(pre)
		if err != nil {
			return "", "", false
		}
		if fi.Mode()&fs.ModeSymlink == 0 {
			continue
		}
		target, err := f.LinkTarget(pre)
		if err != nil {
			return "", "", false
		}
		dir, err := f.EvalSymlinks(path.Dir(pre))
		if err != nil {
			return "", "", false
		}
		return path.Join(target, strings.Join(parts[i+1:], "/")), path.Join(dir, path.Base(pre)), true
	}
	return "", "", false
}

// realOf returns the real path of p, or p itself if it does not resolve.
func realOf(f system.Files, p string) string {
	if real, err := f.EvalSymlinks(p); err == nil {
		return real
	}
	return p
}

// userKept: the certificate and key provided by the user. They are
// never touched, even when stored under a folder that the uninstall removes.
func userKept(f system.Files, conf map[string]string) []keptPath {
	var out []keptPath
	for _, k := range []string{config.KeyTLSCertFile, config.KeyTLSKeyFile} {
		if p := userPath(conf, k); p != "" {
			out = append(out, resolveKept(f, p, "the path of your certificate or key", true))
		}
	}
	return out
}

// verdict: what the uninstall does with an entry.
type verdict int

const (
	removeIt verdict = iota // removed: a link as a link, the rest whole
	keepIt                  // left as it is
	descend                 // folder that contains a kept path: walked
)

// decide is the only removal rule. p is the path walked (described
// without following a link), loc its real location (for a link: the link
// itself, its resolved folder), link says whether p is a link.
//   - p is a kept path or under one: kept;
//   - a link is removed as a link, unless a kept path goes through it
//     (its given name, or a hop of its resolution: via);
//   - a folder that contains a kept path, or a link it goes
//     through, is walked;
//   - the rest is removed.
//
// Also returns the kept path that decided.
func decide(p, loc string, link bool, kept []keptPath) (verdict, keptPath) {
	for _, k := range kept {
		if within(k.real, loc) || within(k.logical, p) {
			return keepIt, k
		}
	}
	for _, k := range kept {
		switch {
		case link:
			if k.exists && (within(p, k.logical) || slices.Contains(k.via, loc)) {
				return keepIt, k
			}
		case within(loc, k.real) || within(p, k.logical) ||
			slices.ContainsFunc(k.via, func(v string) bool { return within(loc, v) }):
			return descend, k
		}
	}
	return removeIt, keptPath{}
}

// location returns the real location of p described by fi: p resolved, or, for
// a link, the link under its resolved folder.
func (u *run) location(p string, fi fs.FileInfo) (string, error) {
	if fi.Mode()&fs.ModeSymlink == 0 {
		return u.Files.EvalSymlinks(p)
	}
	dir, err := u.Files.EvalSymlinks(path.Dir(p))
	if err != nil {
		return "", err
	}
	return path.Join(dir, path.Base(p)), nil
}

// managedRoots are the folders that the uninstall walks or removes.
var managedRoots = []string{confDir, "/var/log/basalith", dataRoot, poolerLogState}

// systemDirs: a link target equal to one of them, or a parent of one
// of them, is never walked.
var systemDirs = []string{"/etc", "/var", "/usr", "/srv", "/home", "/root", "/opt", "/mnt", "/media",
	"/var/lib", "/var/log", "/boot", "/bin", "/sbin", "/lib"}

// within says whether child is parent or under parent (cleaned absolute paths).
func within(parent, child string) bool {
	return child == parent || parent == "/" || strings.HasPrefix(child, parent+"/")
}

// dedicated says whether the target of a Basalith folder that is a link is
// reserved for it: neither /, nor a system folder or one of its parents, and its
// name contains "basalith".
func dedicated(target string) bool {
	if target == "/" || !strings.Contains(path.Base(target), "basalith") {
		return false
	}
	return !slices.ContainsFunc(systemDirs, func(d string) bool { return within(target, d) })
}

// rootReason: why a Basalith folder that is a link is not
// walked.
type rootReason int

const (
	reasonNone     rootReason = iota
	reasonShared              // target not reserved (dedicated), or broken link
	reasonUser                // the target contains the certificate or the key
	reasonSame                // same real path as another folder
	reasonInside              // under the real path of another folder
	reasonContains            // contains the real path of another folder
)

// root: a folder of managedRoots, classified before any removal.
type root struct {
	path   string
	real   string // real path; path if it is absent or a broken link
	link   bool
	target string // target of the link, for the messages
	// walk: walked. True except for a link that has a reason (reason) not to
	// be: then only the link is handled, nothing under it.
	walk   bool
	reason rootReason
	other  string // the other folder, for reasonSame, Inside and Contains
}

// planRoots classifies the four folders, user being the certificate and the key.
// To be read before any removal.
func planRoots(f system.Files, user []keptPath) map[string]root {
	out := map[string]root{}
	for _, p := range managedRoots {
		r := root{path: p, real: realOf(f, p), walk: true}
		if fi, err := f.Lstat(p); err == nil && fi.Mode()&fs.ModeSymlink != 0 {
			r.link = true
			target, err := f.EvalSymlinks(p)
			switch {
			case err != nil:
				// Broken link: nothing to walk; we name the written target.
				r.reason = reasonShared
				if r.target, err = f.Readlink(p); err != nil {
					r.target = "?"
				}
			case !dedicated(target):
				r.target, r.reason = target, reasonShared
			default:
				r.target = target
			}
		}
		out[p] = r
	}
	for _, p := range managedRoots {
		r := out[p]
		if !r.link || r.reason != reasonNone {
			continue
		}
		for _, o := range managedRoots {
			if reason := overlap(r.real, out[o].real); o != p && reason != reasonNone {
				r.reason, r.other = reason, o
				break
			}
		}
		// A target that contains the certificate or the key belongs to the user:
		// its other files are never deleted there.
		if r.reason == reasonNone && slices.ContainsFunc(user, func(k keptPath) bool { return within(r.real, k.real) }) {
			r.reason = reasonUser
		}
		out[p] = r
	}
	for p, r := range out {
		r.walk = !r.link || r.reason == reasonNone
		out[p] = r
	}
	return out
}

// rootOf returns the Basalith folder under which p is.
func (u *run) rootOf(p string) (root, bool) {
	for _, name := range managedRoots {
		if within(name, p) {
			return u.roots[name], true
		}
	}
	return root{}, false
}

// rootLinkError: a Basalith folder is a link of which only the link is
// handled; nothing is deleted under it. kept: the link is kept too.
type rootLinkError struct {
	r    root
	kept bool
}

func (e rootLinkError) Error() string { return e.r.path + " is a link to " + e.r.target }

// overlap places the real path real against that of another folder.
func overlap(real, other string) rootReason {
	switch {
	case other == real:
		return reasonSame
	case within(other, real):
		return reasonInside
	case within(real, other):
		return reasonContains
	}
	return reasonNone
}

// noteRoot says it once at the end.
func (u *run) noteRoot(r root, kept bool) {
	n := r.path + " is a link to " + r.target
	switch r.reason {
	case reasonUser:
		n += ", which contains your certificate or key"
	case reasonSame:
		n += ", another Basalith folder"
	case reasonInside:
		n += ", under " + r.other + ", another Basalith folder"
	case reasonContains:
		n += ", which also contains " + r.other
	}
	// Under another walked folder, what is under the link is handled
	// by that folder.
	walkedElsewhere := (r.reason == reasonSame || r.reason == reasonInside) && u.roots[r.other].walk
	switch {
	case kept && walkedElsewhere:
		n += ": kept, with your data."
	case kept:
		n += ": kept, with your data. Nothing else was deleted there."
	case walkedElsewhere:
		n += ": only the link was removed."
	default:
		n += ": nothing was deleted there. Delete what belongs to Basalith yourself."
	}
	if !slices.Contains(u.notes, n) {
		u.notes = append(u.notes, n)
	}
}

// userCert: the certificate provided by the user when the
// certificate module is disabled, empty otherwise.
func userCert(conf map[string]string) string {
	if conf[modules.Certificate.Key()] != "off" {
		return ""
	}
	return userPath(conf, config.KeyTLSCertFile)
}

func userPath(conf map[string]string, key string) string {
	if p := strings.TrimSpace(conf[key]); path.IsAbs(p) {
		return path.Clean(p)
	}
	return ""
}

// backupDir reads BASALITH_BACKUP_DIR in basalith.conf (the default folder
// otherwise).
func backupDir(vals map[string]string) string {
	if strings.TrimSpace(vals["BASALITH_BACKUP_DIR"]) == "" {
		return backupsDefault
	}
	dir := path.Clean(strings.TrimSpace(vals["BASALITH_BACKUP_DIR"]))
	if !path.IsAbs(dir) {
		return backupsDefault
	}
	return dir
}

// keepConf copies basalith.conf next to the kept data (0600 root, atomic
// write), only when Postgres data exist: without them, the
// copy would attach to nothing. Without data or basalith.conf, we say so, without
// failing.
func (u *run) keepConf() error {
	if !u.exists(pgData) {
		fmt.Fprintf(u.Out, "  No Postgres 18 data: configuration not kept.\n")
		return nil
	}
	raw, err := u.Files.Read(config.DefaultFile)
	if errors.Is(err, fs.ErrNotExist) {
		fmt.Fprintf(u.Out, "  %s absent: configuration not kept.\n", config.DefaultFile)
		return nil
	}
	if err != nil {
		return fmt.Errorf("reading %s: %w (nothing was removed)", config.DefaultFile, err)
	}
	if err := u.Files.Write(install.ConfKeptPath, raw, 0o600, "root", "root"); err != nil {
		return fmt.Errorf("copying the configuration to %s: %w (nothing was removed)", install.ConfKeptPath, err)
	}
	return nil
}

// chooseData returns true to keep the data. Without a terminal, one of the two
// flags is required; on a terminal, we ask.
func chooseData(d Deps, o Options, in *bufio.Reader) (bool, error) {
	switch {
	case o.KeepData && o.DeleteData:
		return false, errors.New("--keep-data and --delete-data exclude each other: choose only one")
	case o.KeepData:
		return true, nil
	case o.DeleteData:
		return false, nil
	case !d.Interactive:
		return false, errors.New("choose what happens to the data: --keep-data (keeps Postgres and the backups) or --delete-data (deletes everything)")
	}
	fmt.Fprint(d.Out, "What should happen to the data (Postgres databases and backups)? Type \"keep\" or \"delete\": ")
	switch strings.ToLower(readLine(in)) {
	case "keep":
		return true, nil
	case "delete":
		return false, nil
	}
	return false, errors.New("choice not recognized: nothing was removed")
}

// confirm asks to type the domain of the installation, read from
// basalith.conf (or from the state of an earlier version), otherwise
// "uninstall".
func confirm(d Deps, in *bufio.Reader) error {
	want := confirmWord
	if raw, err := d.Files.Read(config.DefaultFile); err == nil {
		if vals, err := config.ParseFile(bytes.NewReader(raw)); err == nil && vals[config.KeyPublicHost] != "" {
			want = vals[config.KeyPublicHost]
		}
	}
	if want == confirmWord {
		if st, err := install.Load(d.Files, install.StatePath); err == nil && st.Inputs != nil && st.Inputs.Domain != "" {
			want = st.Inputs.Domain
		}
	}
	fmt.Fprintf(d.Out, "To confirm, type %s: ", want)
	if !strings.EqualFold(readLine(in), want) {
		return errors.New("confirmation does not match: nothing was removed")
	}
	return nil
}

func readLine(in *bufio.Reader) string {
	s, _ := in.ReadString('\n')
	return strings.TrimSpace(s)
}

type run struct {
	Deps
	errs        []string
	backups     string            // backups folder (basalith.conf)
	backupsReal string            // its real path, read before any removal
	notes       []string          // lines added at the end of the message
	conf        map[string]string // basalith.conf, read before its removal
	// installed: what the install state says Basalith installed, read
	// before /var/lib/basalith is removed; nil: unknown (earlier version).
	installed *install.Installed
	roots     map[string]root // the Basalith folders (planRoots)
	// The kept paths: user, the certificate and key of the user;
	// data, what --keep-data keeps; held, the lock file as long as
	// the lock is held.
	user, data, held []keptPath
	// before: Postgres and the backups under /var/lib/basalith, read
	// before any removal.
	before []keptPath
	// packagesLeft: the "Left on this server" lines of the packages and of
	// the Docker apt source and key, read before any removal (packagesLeft).
	packagesLeft []string
}

// kept returns all the kept paths at this moment.
func (u *run) kept() []keptPath {
	return slices.Concat(u.user, u.data, u.held)
}

// backupsInData: the backups folder is under /var/lib/basalith, is
// this folder, or is a parent of it, by its given name or by its real path.
func (u *run) backupsInData() bool {
	d := u.roots[dataRoot].real
	return within(dataRoot, u.backups) || within(u.backups, dataRoot) ||
		within(d, u.backupsReal) || within(u.backupsReal, d)
}

// backupsCoverData: the backups folder is /var/lib/basalith or one of
// its parents: with --keep-data, all of /var/lib/basalith is therefore kept.
func (u *run) backupsCoverData() bool {
	return within(u.backups, dataRoot) || within(u.backupsReal, u.roots[dataRoot].real)
}

const absent = "absent, nothing to remove"

// say writes a line of the report.
func (u *run) say(what, status string) { fmt.Fprintf(u.Out, "  %s: %s\n", what, status) }

// fail notes the error for the end and shows it right away.
func (u *run) fail(what string, err error) {
	msg := what + ": " + system.Redact(err.Error(), nil)
	u.errs = append(u.errs, msg)
	u.say(what, "error")
}

// step runs a removal: (present, error).
func (u *run) step(what string, f func() (bool, error)) {
	present, err := f()
	var kept keptError
	var link rootLinkError
	switch {
	case errors.Is(err, errImagesKept):
	case errors.As(err, &link) && link.kept:
		u.say(what, "kept: "+link.Error())
	case errors.As(err, &link):
		u.say(what, "not touched: "+link.Error())
	case errors.As(err, &kept):
		u.say(what, "kept: "+kept.Error())
		if kept.by.user {
			u.notes = append(u.notes, fmt.Sprintf("%s was not removed: %s. Remove it yourself if you want to.", kept.path, kept.Error()))
		}
	case err != nil:
		u.fail(what, err)
	case !present:
		u.say(what, absent)
	default:
		u.say(what, "removed")
	}
}

func (u *run) exists(path string) bool {
	_, err := u.Files.Lstat(path)
	return err == nil
}

// keptError: a Basalith path kept, because a kept path (by)
// designates or contains it, or, contains, because it contains by: the
// rest of it is then removed.
type keptError struct {
	path     string
	by       keptPath
	contains bool
}

func (e keptError) Error() string {
	if e.contains {
		return fmt.Sprintf("it contains %s (%s); the rest of it was removed", e.by.why, e.by.logical)
	}
	return fmt.Sprintf("%s (%s) designates it or contains it", e.by.why, e.by.logical)
}

// removeTree removes p, according to decide and the paths kept at this moment.
// Under a Basalith folder of which only the link is handled, nothing is
// touched; that folder itself is handled by rootLink.
func (u *run) removeTree(p string) (bool, error) {
	kept := u.kept()
	if r, ok := u.rootOf(p); ok && !r.walk {
		if p == r.path {
			return u.rootLink(r, kept)
		}
		return false, rootLinkError{r: r}
	}
	if r, ok := u.roots[p]; ok && r.link {
		// Link to a reserved target: the target is walked, then the
		// link goes if it no longer leads to anything kept.
		return u.clearRoot(r, kept, true)
	}
	fi, err := u.Files.Lstat(p)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	loc, err := u.location(p, fi)
	if err != nil {
		return false, err
	}
	link := fi.Mode()&fs.ModeSymlink != 0
	switch v, k := decide(p, loc, link, kept); {
	case v == keepIt || (v == descend && !fi.IsDir()):
		return true, keptError{path: p, by: k}
	case v == descend:
		if _, err := u.removeChildren(p, kept); err != nil {
			return true, err
		}
		return true, keptError{path: p, by: k, contains: true}
	case link:
		return true, u.Files.Remove(p)
	default:
		return true, u.Files.RemoveAll(p)
	}
}

// clearData removes the content of /var/lib/basalith except the kept paths.
// The folder itself stays (it holds the lock file).
func (u *run) clearData() (bool, error) {
	r := u.roots[dataRoot]
	if !r.walk {
		return false, rootLinkError{r: r}
	}
	return u.clearRoot(r, u.kept(), false)
}

// clearRoot walks the Basalith folder r (followed if it is a link to
// a reserved target; never what it contains). self: r itself goes
// too when nothing kept remains in it (a link as a link, its target emptied).
func (u *run) clearRoot(r root, kept []keptPath, self bool) (bool, error) {
	if _, err := u.Files.Lstat(r.path); errors.Is(err, fs.ErrNotExist) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	v, k := decide(r.path, r.real, false, kept)
	if v == keepIt {
		return true, keptError{path: r.path, by: k}
	}
	removed, err := u.removeChildren(r.path, kept)
	switch {
	case !self || err != nil:
		return removed, err
	case v == removeIt:
		return true, u.Files.Remove(r.path)
	}
	// The link stays: it leads to what is kept.
	return true, keptError{path: r.path, by: k, contains: true}
}

// rootLink handles the Basalith folder r of which only the link counts: the
// link goes, unless a kept path goes through it; nothing under it is
// deleted. The end says it.
func (u *run) rootLink(r root, kept []keptPath) (bool, error) {
	fi, err := u.Files.Lstat(r.path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	loc, err := u.location(r.path, fi)
	if err != nil {
		return false, err
	}
	if v, k := decide(r.path, loc, true, kept); v != removeIt {
		if !within(r.path, k.logical) {
			// The link is under a kept path (it is merely located there).
			return true, keptError{path: r.path, by: k}
		}
		u.noteRoot(r, true)
		return true, rootLinkError{r: r, kept: true}
	}
	u.noteRoot(r, false)
	return true, u.Files.Remove(r.path)
}

// removeOwn removes the Basalith file p, which only the files of
// the user can keep.
func (u *run) removeOwn(p string) error {
	fi, err := u.Files.Lstat(p)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	loc, err := u.location(p, fi)
	if err != nil {
		return err
	}
	if v, k := decide(p, loc, fi.Mode()&fs.ModeSymlink != 0, u.user); v != removeIt {
		return keptError{path: p, by: k}
	}
	return u.Files.Remove(p)
}

// removeOwnDir removes a Basalith folder of plain entries, entry by entry
// (removeOwn), then the folder itself; absent, nothing to do.
func (u *run) removeOwnDir(dir string) error {
	fi, err := u.Files.Lstat(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if fi.IsDir() {
		names, err := u.Files.ReadDir(dir)
		if err != nil {
			return err
		}
		for _, n := range names {
			if err := u.removeOwn(dir + "/" + n); err != nil {
				return err
			}
		}
	}
	return u.removeOwn(dir)
}

// removeChildren removes what the folder dir contains, entry by entry
// (removeEntry). Returns true if there was something to remove.
func (u *run) removeChildren(dir string, kept []keptPath) (bool, error) {
	names, err := u.Files.ReadDir(dir)
	if err != nil {
		return false, err
	}
	var errs []error
	removed := false
	for _, n := range names {
		r, err := u.removeEntry(dir+"/"+n, kept)
		removed = removed || r
		errs = append(errs, err)
	}
	return removed, errors.Join(errs...)
}

// removeEntry removes p according to decide: described by Lstat, never followed if it
// is a link; a folder that contains a kept path is walked.
func (u *run) removeEntry(p string, kept []keptPath) (bool, error) {
	fi, err := u.Files.Lstat(p)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	loc, err := u.location(p, fi)
	if err != nil {
		return false, err
	}
	link := fi.Mode()&fs.ModeSymlink != 0
	switch v, _ := decide(p, loc, link, kept); {
	case v == keepIt, v == descend && !fi.IsDir():
		return false, nil
	case v == descend:
		return u.removeChildren(p, kept)
	case link:
		return true, u.Files.Remove(p)
	default:
		return true, u.Files.RemoveAll(p)
	}
}

// 1. The units: the console, the timers, the pooler log, the firewall.
func (u *run) units(ctx context.Context) {
	var present []string
	for _, n := range units.Names() {
		if u.exists(units.UnitDir + "/" + n) {
			present = append(present, n)
		} else {
			u.say(n, absent)
		}
	}
	if len(present) == 0 {
		return
	}
	if err := units.Remove(ctx, u.Runner, u.Files); err != nil {
		u.fail("systemd units", err)
		return
	}
	for _, n := range present {
		u.say(n, "removed")
	}
}

// 2. The containers: Valkey first, then PgBouncer, then Postgres (stopped
// cleanly when the data is kept; Valkey keeps nothing in memory worth saving).
func (u *run) containers(ctx context.Context, keep bool) {
	for _, c := range []string{cachesetup.Container, poolersetup.Container, pgsetup.Container} {
		u.step("Container "+c, func() (bool, error) {
			if _, err := u.docker(ctx, "inspect", "-f", "{{.State.Status}}", c); err != nil {
				if dockerAbsent(err) {
					return false, nil
				}
				return false, err
			}
			if keep && c != cachesetup.Container {
				// Clean stop: Postgres has time to finish its writes.
				if _, err := u.docker(ctx, "stop", "-t", "60", c); err != nil {
					return true, err
				}
			}
			_, err := u.docker(ctx, "rm", "-f", c)
			return true, err
		})
	}
}

// 3. The basalith/pgbouncer:* images, the pinned Postgres image and the
// pinned Valkey image.
func (u *run) images(ctx context.Context) {
	u.step("Images "+poolersetup.ImageRepo, func() (bool, error) {
		res, err := u.docker(ctx, "image", "ls", "--format", "{{.Repository}}:{{.Tag}}", poolersetup.ImageRepo)
		if err != nil {
			if dockerAbsent(err) {
				return false, nil
			}
			return false, err
		}
		var errs []error
		found, removed := false, 0
		for _, img := range strings.Fields(string(res.Stdout)) {
			if !strings.HasPrefix(img, poolersetup.ImageRepo+":") || strings.HasSuffix(img, ":<none>") {
				continue
			}
			found = true
			switch kept, err := u.removeImage(ctx, img, img); {
			case err != nil:
				errs = append(errs, fmt.Errorf("%s: %w", img, err))
			case !kept:
				removed++
			}
		}
		if found && removed == 0 && len(errs) == 0 {
			return true, errImagesKept
		}
		return found, errors.Join(errs...)
	})
	u.step("Image "+pgsetup.Image, func() (bool, error) {
		if _, err := u.docker(ctx, "image", "inspect", pgsetup.ImageDigest); err != nil {
			if dockerAbsent(err) {
				return false, nil
			}
			return false, err
		}
		kept, err := u.removeImage(ctx, pgsetup.ImageDigest, pgsetup.Image)
		if err == nil && kept {
			err = errImagesKept
		}
		return true, err
	})
	valkey, _, _ := strings.Cut(cachesetup.Image, "@")
	u.step("Image "+valkey, func() (bool, error) {
		if _, err := u.docker(ctx, "image", "inspect", cachesetup.Image); err != nil {
			if dockerAbsent(err) {
				return false, nil
			}
			return false, err
		}
		kept, err := u.removeImage(ctx, cachesetup.Image, valkey)
		if err == nil && kept {
			err = errImagesKept
		}
		return true, err
	})
}

// removeImage removes the image ref. If a container that is not Basalith's
// uses it (normal case: the user has other containers), the image is
// kept, a line says so, and it is not an error. The foreign container
// is never touched. name: the displayed name.
func (u *run) removeImage(ctx context.Context, ref, name string) (kept bool, err error) {
	// The Basalith containers are already removed: those that remain belong to
	// others. The refusal of `docker rmi` covers a container created in the meantime.
	if res, err := u.docker(ctx, "ps", "-a", "-q", "--filter", "ancestor="+ref); err == nil && strings.TrimSpace(string(res.Stdout)) != "" {
		u.imageKept(name)
		return true, nil
	}
	_, err = u.docker(ctx, "rmi", ref)
	var ee *system.ExitError
	if errors.As(err, &ee) && strings.Contains(strings.ToLower(ee.Stderr), "image is being used by") {
		u.imageKept(name)
		return true, nil
	}
	return false, err
}

// errImagesKept: all the images of the step are kept; the line
// "image … kept" already said it, step adds nothing (and nothing of an error).
var errImagesKept = errors.New("images kept")

func (u *run) imageKept(name string) {
	fmt.Fprintf(u.Out, "  image %s kept: another container uses it\n", name)
}

func (u *run) docker(ctx context.Context, args ...string) (system.Result, error) {
	return u.Runner.Run(ctx, system.Cmd{Name: "docker", Args: args})
}

// dockerAbsent: docker is not installed, or the object does not exist. A stopped
// daemon is not "absent": we do not conclude that there is nothing to remove.
func dockerAbsent(err error) bool {
	if errors.Is(err, exec.ErrNotFound) {
		return true
	}
	var ee *system.ExitError
	if errors.As(err, &ee) {
		m := strings.ToLower(ee.Stderr)
		return strings.Contains(m, "no such")
	}
	return false
}

// 4. The firewall rules, depending on the mode (UFW or nftables).
func (u *run) firewall(ctx context.Context) {
	mode, modeErr := firewall.Mode(ctx, u.Runner)
	ufw := modeErr == nil && mode == "ufw"
	present := u.exists(firewall.NftPath) || u.exists(firewall.SpecPath) || (ufw && u.exists(confDir))
	var got firewall.Removed
	u.step("Firewall rules", func() (bool, error) {
		// With UFW, a "basalith" rule on an SSH port stays (sshd may have
		// been moved to a port of the list). SSH ports not found:
		// Remove touches no UFW rule.
		var ssh []int
		if ufw {
			ssh = u.sshPorts(ctx)
		}
		var err error
		got, err = firewall.Remove(ctx, u.Runner, u.Files, ssh)
		present = present || len(got.UFWRules) > 0 || got.UFWSkipped
		return present, err
	})
	if !present {
		return
	}
	if got.Mode == "ufw" {
		if got.UFWSkipped {
			u.notes = append(u.notes, "The SSH ports could not be found: no UFW rule was removed, so as not to risk cutting SSH. "+
				"Remove the rules commented \"# basalith\" yourself: sudo ufw status numbered, then sudo ufw delete <number>, from the highest number to the lowest.")
			return
		}
		// Only the rules commented "basalith" are removed: those of
		// the user's stay.
		if len(got.UFWRules) > 0 {
			u.notes = append(u.notes, "Basalith UFW rules removed: "+strings.Join(got.UFWRules, ", ")+
				". Your own UFW rules were not touched.")
		}
		return
	}
	u.notes = append(u.notes, "Basalith no longer filters incoming traffic: the machine no longer has a firewall. "+
		"To put one back, install ufw (sudo apt-get install ufw, then sudo ufw allow <SSH port>/tcp and sudo ufw enable).")
}

// sshPorts returns the SSH ports, or nothing if they are not found or only guessed.
func (u *run) sshPorts(ctx context.Context) []int {
	find := u.SSHPorts
	if find == nil {
		find = func(ctx context.Context) ([]int, error) {
			ports, found, err := hostcheck.FindSSHPorts(ctx, u.Runner, u.Files)
			if !found {
				return nil, err
			}
			return ports, err
		}
	}
	ports, err := find(ctx)
	if err != nil {
		return nil
	}
	return ports
}

// 5. The fail2ban jail and filter.
func (u *run) fail2ban(ctx context.Context) {
	u.step("fail2ban jail and filter", func() (bool, error) {
		present := u.exists(guard.JailPath) || u.exists(guard.FilterPath)
		return present, guard.Remove(ctx, u.Runner, u.Files)
	})
}

// 6. Configuration, logs, old binary, update state, and the
// console requests folder with its tmpfiles rule (without it, it
// would come back at startup; the units that use it are already gone).
func (u *run) config() {
	for _, p := range []string{confDir, "/var/log/basalith", upgrade.PreviousPath, upgrade.StatePath, poolerLogState,
		units.SpoolTmpfilesPath, path.Dir(units.AlertsDropDir)} {
		u.step(p, func() (bool, error) { return u.removeTree(p) })
	}
}

// 7 (--keep-data). Keeps postgres/18, the backups, the copy of the
// configuration and the cache users (u.data), deletes the rest of
// /var/lib/basalith. Returns the kept paths, with their size.
func (u *run) dataKept() []string {
	show := []string{pgData, install.ConfKeptPath, cachesetup.ACLDir}
	switch {
	case u.backupsCoverData():
		// The backups folder is /var/lib/basalith (or a parent):
		// everything is kept, nothing is removed.
		show = []string{dataRoot}
	case u.backupsInData():
		show = append(show, u.backups)
	}
	if !slices.Contains(show, dataRoot) {
		u.step("Data outside Postgres 18 and the backups", func() (bool, error) { return u.clearData() })
	}
	var kept []string
	for _, p := range show {
		if !u.exists(p) {
			continue
		}
		size, err := u.Files.Size(p)
		if err != nil {
			kept = append(kept, p)
			continue
		}
		kept = append(kept, fmt.Sprintf("%s (%s)", p, humanSize(size)))
	}
	if !u.backupsInData() && u.exists(u.backups) {
		kept = append(kept, u.backups+" (outside "+dataRoot+", not touched)")
	}
	return kept
}

// 8. The system accounts, after the files. With --keep-data, those that
// own the kept files stay (locked, without a shell): deleting
// them would free their uid and gid. Returns their description.
func (u *run) users(ctx context.Context, keep bool) []string {
	var keepNames []string
	if keep {
		keepNames = units.KeptAccounts()
	}
	var present []string
	for _, name := range units.Accounts() {
		if _, err := u.Runner.Run(ctx, system.Cmd{Name: "id", Args: []string{"-u", name}}); err == nil && !slices.Contains(keepNames, name) {
			present = append(present, name)
		}
	}
	var locked []string
	if len(keepNames) > 0 {
		var err error
		if locked, err = units.LockUsers(ctx, u.Runner, keepNames...); err != nil {
			u.fail("Kept accounts", err)
		}
	}
	if len(present) == 0 {
		u.say("System accounts", absent)
		return locked
	}
	if err := units.RemoveUsers(ctx, u.Runner, keepNames...); err != nil {
		u.fail("System accounts", err)
		return locked
	}
	u.say("System accounts", "removed ("+strings.Join(present, ", ")+")")
	return locked
}

func (u *run) summary(keep bool, kept, locked []string) {
	fmt.Fprintln(u.Out)
	if len(u.errs) == 0 {
		fmt.Fprintln(u.Out, "Basalith is uninstalled.")
	}
	for _, n := range u.notes {
		fmt.Fprintln(u.Out, n)
	}
	// What stays on the server, one line each.
	var left []string
	if keep && len(kept) > 0 {
		left = append(left, "Data kept, with its configuration: "+strings.Join(kept, ", ")+
			". sudo basalith install will pick them up as they are.")
	}
	if len(locked) > 0 {
		left = append(left, "Accounts kept, locked and without a shell (they own the kept files): "+strings.Join(locked, ", "))
	}
	if !keep {
		left = append(left, u.leftovers()...)
	}
	if !keep && !u.backupsInData() && u.exists(u.backups) {
		left = append(left, fmt.Sprintf("Backups left in place, outside %s: %s", dataRoot, u.backups))
	}
	if cert := userCert(u.conf); cert != "" {
		left = append(left, fmt.Sprintf("Your certificate (%s) was not touched.", cert))
	}
	left = append(left, dockerAdvice(u.installed))
	left = append(left, u.packagesLeft...)
	fmt.Fprintln(u.Out, "Left on this server:")
	for _, l := range left {
		fmt.Fprintln(u.Out, "  "+l)
	}
}

// dockerAdvice names a removal command only for the Docker packages
// Basalith recorded installing: a Docker already there, or one it cannot
// know about (state from an earlier version, or Installed created by
// something other than step 1: DockerChecked false), is never offered
// for removal.
func dockerAdvice(in *install.Installed) string {
	switch {
	case in == nil || !in.DockerChecked:
		return "Docker stays installed. If you installed it only for Basalith, you can remove it with your package manager."
	case len(in.DockerPackages) == 0:
		return "Docker was already there before Basalith: left as is."
	}
	return "Basalith installed Docker. To remove it: sudo apt-get purge " + strings.Join(in.DockerPackages, " ")
}

// readInstalled reads Installed from the install state; unreadable or
// absent: nil (unknown).
func readInstalled(f system.Files) *install.Installed {
	st, err := install.Load(f, install.StatePath)
	if err != nil {
		return nil
	}
	return st.Installed
}

// packagesLeft returns the lines for the Docker apt source and key and for
// the fail2ban packages. Nothing here is removed: the source and key while
// Docker stays (Basalith never removes Docker), the packages because the
// user may use them. A removal command is given only for the packages
// Basalith recorded installing; the others are named, without a command,
// only when nothing says they were already there (state from an earlier
// version) and dpkg lists them as installed.
func packagesLeft(ctx context.Context, r system.Runner, f system.Files, in *install.Installed) []string {
	var lines []string
	// The source and key: Basalith's when recorded, maybe Basalith's when
	// unknown; the user's when step 1 knew and did not write them.
	unknownDocker := in == nil || !in.DockerChecked
	var names, paths []string
	for _, it := range []struct {
		name, path string
		mine       bool
	}{
		{"source", units.DockerSourcePath, in != nil && in.DockerSource},
		{"key", units.DockerKeyPath, in != nil && in.DockerKey},
	} {
		if (it.mine || unknownDocker) && exists(f, it.path) {
			names, paths = append(names, it.name), append(paths, it.path)
		}
	}
	switch len(names) {
	case 2:
		lines = append(lines, "Docker apt source and key ("+strings.Join(paths, ", ")+"): kept: Docker needs them for its updates.")
	case 1:
		lines = append(lines, "Docker apt "+names[0]+" ("+paths[0]+"): kept: Docker needs it for its updates.")
	}

	var recorded []string
	if in != nil {
		recorded = in.Packages
	}
	if len(recorded) > 0 {
		lines = append(lines, strings.Join(recorded, ", ")+": installed by Basalith. To remove: sudo apt-get purge "+strings.Join(recorded, " "))
	}
	if in != nil && in.PackagesChecked {
		return lines // the others were already there: the user's
	}
	var others []string
	for _, p := range guard.Packages() {
		if !slices.Contains(recorded, p) {
			others = append(others, p)
		}
	}
	if present := installedPackages(ctx, r, others); len(present) > 0 {
		lines = append(lines, strings.Join(present, ", ")+": left installed. Basalith cannot tell whether it installed them.")
	}
	return lines
}

// installedPackages returns those of pkgs that dpkg lists as installed
// ("ii"). dpkg-query exits 1 when one is unknown and prints the others: its
// output is read whatever the exit code.
func installedPackages(ctx context.Context, r system.Runner, pkgs []string) []string {
	if len(pkgs) == 0 {
		return nil
	}
	res, _ := r.Run(ctx, system.Cmd{Name: "dpkg-query", Args: append([]string{"-W", "-f=${Package} ${db:Status-Abbrev}\n"}, pkgs...)})
	there := map[string]bool{}
	for _, l := range strings.Split(string(res.Stdout), "\n") {
		if fields := strings.Fields(l); len(fields) >= 2 && fields[1] == "ii" {
			there[fields[0]] = true
		}
	}
	var out []string
	for _, p := range pkgs {
		if there[p] {
			out = append(out, p)
		}
	}
	return out
}

func exists(f system.Files, p string) bool {
	_, err := f.Lstat(p)
	return err == nil
}

// leftovers (without --keep-data) names the Postgres data and backups left on
// the target of a link not followed: neither gone, nor kept for the user.
func (u *run) leftovers() []string {
	var lines []string
	for _, b := range u.before {
		if !b.exists || !u.exists(b.real) {
			continue
		}
		if v, _ := decide(b.logical, b.real, false, u.user); v != removeIt {
			continue // kept for the certificate: already said
		}
		if b.logical == pgData {
			lines = append(lines, fmt.Sprintf("%s (%s) stays under %s (link not followed): delete it yourself if you no longer want it.", b.why, b.logical, b.real))
		} else {
			lines = append(lines, fmt.Sprintf("%s (%s) stay under %s (link not followed): delete them yourself if you no longer want them.", b.why, b.logical, b.real))
		}
	}
	return lines
}

func humanSize(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d o", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cio", float64(n)/float64(div), "KMGT"[exp])
}
