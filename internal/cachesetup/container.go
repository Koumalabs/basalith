package cachesetup

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/basalith/basalith/internal/cache"
	"github.com/basalith/basalith/internal/pgsetup"
	"github.com/basalith/basalith/internal/system"
)

// StartError is pgsetup's: the interface handles a single type of container
// start failure.
type StartError = pgsetup.StartError

// Wait for the socket; the tests shorten it.
var (
	readyTimeout  = 30 * time.Second
	readyInterval = 500 * time.Millisecond
)

// Admin is the connection to Valkey the installer needs.
type Admin interface {
	CheckSafe(ctx context.Context) error
	Repair(ctx context.Context, adminPassword string) error
	// OnlyPassword takes any other password away from basalith-admin.
	OnlyPassword(ctx context.Context, adminPassword string) error
	// UpdateRules brings the accesses of a former version to today's rule.
	UpdateRules(ctx context.Context) error
	// Setting is CONFIG GET of one setting.
	Setting(ctx context.Context, key string) (string, error)
	// SetConfig is CONFIG SET of one setting.
	SetConfig(ctx context.Context, key, val string) error
	Size(ctx context.Context) (keys, bytes int64, err error)
	PauseWrites(ctx context.Context, d time.Duration) error
	ResumeWrites(ctx context.Context) error
	Close()
}

// Replaced in the tests.
var (
	dialFn      = func(ctx context.Context, socket, pw string) (Admin, error) { return cache.Dial(ctx, socket, pw) }
	bootstrapFn = cache.RepairBootstrap
	lookupFn    = system.LookupIDs
)

// RunArgs returns the "docker run" arguments of the container. The network is
// the host's and no port is published: only the host firewall counts. It runs
// as uid:gid (basalith-valkey and the basalith group, which the socket takes
// from the process) with keyGID added, the group that reads the TLS key.
func RunArgs(uid, gid, keyGID int) []string {
	return []string{
		"run", "-d", "--name", Container, "--restart", "unless-stopped",
		"--network", "host",
		"--log-driver", "journald",
		"--user", strconv.Itoa(uid) + ":" + strconv.Itoa(gid),
		"--group-add", strconv.Itoa(keyGID),
		"-v", ConfDir + ":" + ConfDir + ":ro",
		"-v", TLSDir + ":" + TLSDir + ":ro",
		"-v", ACLDir + ":" + ACLDir,
		"-v", SocketDir + ":" + SocketDir,
		Image, "valkey-server", ConfPath,
	}
}

// Result is what Ensure did.
type Result struct {
	// Changed: Valkey was created, recreated, restarted or started.
	Changed bool
	// Tuned: settings were applied to the running Valkey, without a restart.
	Tuned bool
	// Keys: what became of the keys of a Valkey that ran and had some,
	// KeysKept or KeysEmptied; empty otherwise. Why: the reason of
	// KeysEmptied, without a final period.
	Keys, Why string
	// Downtime: how long a Valkey that ran did not answer.
	Downtime time.Duration
}

// Ensure writes valkey.conf, writes the ACL file only if it is missing, pulls
// the image, creates or starts the container, then waits for the socket and
// checks what keeps databases apart (cache.CheckSafe), repairing the default
// user and basalith-admin if the ACL file lost them, and brings the accesses
// of a former version to the rule of today. It is idempotent.
//
// A container on another image is recreated; one that runs with another port
// is restarted. Both keep the keys (saveKeys), or say why they could not. The
// memory and the number of clients are applied without a restart.
//
// The system account, the group of the console and the group of the TLS key
// must exist (units.EnsureUsers), and so must the folders (units.EnsureLayout
// and its tmpfiles rule).
func Ensure(ctx context.Context, r system.Runner, f system.Files, c Config, adminPassword string) (res Result, err error) {
	if err := c.Validate(); err != nil {
		return res, err
	}
	uid, gid, keyGID, err := lookup()
	if err != nil {
		return res, err
	}

	conf := c.Conf()
	if err := f.MkdirAll(ConfDir, 0o755, "root", "root"); err != nil {
		return res, fsFailure(err)
	}
	if err := f.Write(ConfPath, conf, 0o644, "root", "root"); err != nil {
		return res, fsFailure(err)
	}
	if err := f.MkdirAll(ACLDir, 0o700, User, User); err != nil {
		return res, fsFailure(err)
	}
	// A copy left by a run that was cut short: Valkey would load keys of
	// another day.
	if err := eraseKeys(f); err != nil {
		return res, fsFailure(err)
	}
	defer func() {
		if eerr := eraseKeys(f); eerr != nil && err == nil {
			err = fsFailure(eerr)
		}
	}()
	// The ACL file belongs to Valkey once it exists: it holds the accesses.
	// Lstat, never a read: a link or a FIFO must be neither followed nor opened.
	// A missing one is written once the Valkey that knew the deleted accesses is
	// stopped, not before: a run cut in between must find it missing again.
	newACL := false
	if st, err := f.Lstat(ACLFile); errors.Is(err, fs.ErrNotExist) {
		newACL = true
	} else if err != nil {
		return res, fsFailure(err)
	} else if !st.Mode().IsRegular() {
		return res, &StartError{
			Cause: ACLFile + " is not a regular file (symbolic link or special file): Basalith did not create it that way and refuses to open it.",
			Fix:   "Look at what put it there (ls -l " + ACLFile + "), move it aside (sudo mv -T " + ACLFile + " " + ACLFile + ".old), then run sudo basalith install again, which recreates it.",
		}
	}

	if err := pull(ctx, r); err != nil {
		return res, err
	}

	status, exists, err := inspect(ctx, r)
	if err != nil {
		return res, err
	}
	image := Image
	if exists {
		if image, err = containerImage(ctx, r); err != nil {
			return res, err
		}
	}
	// writeACL is called with Valkey stopped.
	writeACL := func() error {
		if !newACL {
			return nil
		}
		if err := f.Write(ACLFile, InitialACL(adminPassword), 0o600, User, User); err != nil {
			return &fileError{fsFailure(err)}
		}
		return nil
	}
	run := func() error {
		if err := writeACL(); err != nil {
			return err
		}
		_, err := docker(ctx, r, RunArgs(uid, gid, keyGID)...)
		return err
	}
	restart := func() error {
		if newACL {
			if _, err := docker(ctx, r, "stop", Container); err != nil {
				return err
			}
			if err := writeACL(); err != nil {
				return err
			}
		}
		_, err := docker(ctx, r, "restart", Container)
		return err
	}
	if status == "paused" {
		if _, err := docker(ctx, r, "unpause", Container); err != nil {
			return res, diagnose(ctx, r, c.Port, err)
		}
		status, res.Changed = "running", true
	}
	// The accesses the keys belonged to are gone with the ACL file: a new
	// access with an old name must not read them.
	keep := func() saved {
		if newACL {
			return lostKeys("its accesses had been deleted")
		}
		return saveKeys(ctx, r, f, adminPassword)
	}
	var a Admin // to the Valkey that runs in the end
	switch {
	case !exists:
		err, res.Changed = run(), true
	case image != Image:
		replace := func() error {
			if err := remove(ctx, r); err != nil {
				return err
			}
			return run()
		}
		if status == "running" {
			if a, err = relaunch(ctx, r, f, c.Port, adminPassword, keep(), &res, replace); err != nil {
				return res, err
			}
		} else {
			err, res.Changed = replace(), true
		}
	case status != "running":
		if err = writeACL(); err == nil {
			_, err = docker(ctx, r, "start", Container)
		}
		res.Changed = true
	case newACL:
		// A running Valkey keeps the ACL it loaded: a first ACL file written
		// now (users.acl deleted to reset a lost admin password) reaches it
		// only through a restart. Without it, the old ACL keeps answering
		// WRONGPASS, and its next ACL SAVE would overwrite the new file.
		if a, err = relaunch(ctx, r, f, c.Port, adminPassword, keep(), &res, restart); err != nil {
			return res, err
		}
	}
	if err != nil {
		return res, diagnose(ctx, r, c.Port, err)
	}
	if a == nil {
		if a, err = waitReady(ctx, r, c.Port, adminPassword); err != nil {
			return res, err
		}
	}
	// What Valkey runs with is decided on its live settings, never on a
	// comparison of the file: a run stopped after writing valkey.conf and
	// before the restart would leave the old settings for good.
	stale, err := staleSettings(ctx, a, c)
	if err != nil {
		a.Close()
		return res, err
	}
	if len(stale) > 0 && !tune(ctx, a, stale) {
		a.Close()
		if a, err = relaunch(ctx, r, f, c.Port, adminPassword, keep(), &res, restart); err != nil {
			return res, err
		}
	} else if len(stale) > 0 {
		res.Tuned = true
	}
	defer a.Close()
	if err := ensureSafe(ctx, a, adminPassword); err != nil {
		return res, err
	}
	// A change of password that was killed leaves the old one accepted, from the
	// Internet too.
	if err := a.OnlyPassword(ctx, adminPassword); err != nil {
		if ctx.Err() != nil {
			return res, ctx.Err()
		}
		return res, &StartError{
			Cause: "Valkey is running but a former password of its administrator may still work: " + system.Redact(err.Error(), []string{adminPassword}) + ".",
			Fix:   "Check the disk space (df -h " + ACLDir + ") and \"sudo docker logs " + Container + "\", then run sudo basalith install again.",
		}
	}
	if err := a.UpdateRules(ctx); err != nil {
		if ctx.Err() != nil {
			return res, ctx.Err()
		}
		return res, &StartError{
			Cause: "Valkey is running but the rules of its accesses could not be updated: " + err.Error() + ".",
			Fix:   "Check the disk space (df -h " + ACLDir + ") and \"sudo docker logs " + Container + "\", then run sudo basalith install again.",
		}
	}
	if image != Image {
		// Basalith's former images, keeping the replaced one for a rollback.
		pgsetup.PruneFormerImages(ctx, r, Pins, Image, image)
	}
	return res, nil
}

// relaunch runs stopStart, which stops the running Valkey and starts it again,
// loads its keys (s, from saveKeys) and returns a connection to the new one.
// Its errors are those of a Valkey that no longer starts, and say if its keys
// were lost: a rollback starts it again, empty. Otherwise, keys that cannot be
// kept are only said in res.
func relaunch(ctx context.Context, r system.Runner, f system.Files, port int, adminPassword string, s saved, res *Result, stopStart func() error) (_ Admin, err error) {
	defer s.close()
	if err := ctx.Err(); err != nil {
		s.resume()
		return nil, err
	}
	defer func() {
		if err != nil {
			err = s.failed(ctx, r, err)
		}
	}()
	from := time.Now()
	if err := stopStart(); err != nil {
		s.resume()
		return nil, diagnose(ctx, r, port, err)
	}
	res.Changed = true
	if s.ok && !waitLoaded(ctx, r, adminPassword) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		s.ok, s.why = false, "Valkey could not load the copy of its keys"
		if err := eraseKeys(f); err != nil {
			return nil, fsFailure(err)
		}
		if _, err := docker(ctx, r, "restart", Container); err != nil {
			return nil, diagnose(ctx, r, port, err)
		}
	}
	a, err := waitReady(ctx, r, port, adminPassword)
	if err != nil {
		return nil, err
	}
	res.Downtime += time.Since(from)
	if s.ok {
		if n, _, err := a.Size(ctx); err != nil || n == 0 {
			s.ok, s.why = false, "Valkey found no key in the copy"
		}
	}
	switch {
	case s.why != "":
		res.Keys, res.Why = KeysEmptied, s.why
	case s.ok && res.Keys == "":
		res.Keys = KeysKept
	}
	return a, nil
}

// setting is a line of valkey.conf that Valkey can be asked for.
type setting struct {
	key, val string
	live     bool // CONFIG SET is enough
}

// staleSettings returns the live settings that differ from c.
func staleSettings(ctx context.Context, a Admin, c Config) ([]setting, error) {
	var stale []setting
	for _, w := range []setting{
		{"tls-port", strconv.Itoa(c.Port), false},
		{"maxmemory", strconv.FormatInt(c.MaxMemory, 10), true},
		{"maxclients", strconv.Itoa(c.MaxClients), true},
		{"tls-cert-file", c.CertFile, false},
		{"tls-key-file", c.KeyFile, false},
	} {
		got, err := a.Setting(ctx, w.key)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, &StartError{
				Cause: "Valkey runs but its setting " + w.key + " cannot be read: " + err.Error() + ".",
				Fix:   "Run \"sudo docker logs " + Container + "\", then run sudo basalith install again.",
			}
		}
		if got != w.val {
			stale = append(stale, w)
		}
	}
	return stale, nil
}

// tune applies settings to the running Valkey; false if one of them needs a
// restart, or was refused.
func tune(ctx context.Context, a Admin, settings []setting) bool {
	if slices.ContainsFunc(settings, func(s setting) bool { return !s.live }) {
		return false
	}
	for _, s := range settings {
		if a.SetConfig(ctx, s.key, s.val) != nil {
			return false
		}
	}
	return true
}

// lookup returns the uid of basalith-valkey, the gid of the console group
// and the gid of the TLS key group. Root is refused: Valkey must never run
// as root, and an unknown account gives uid 0 nowhere else.
func lookup() (uid, gid, keyGID int, err error) {
	if uid, gid, err = lookupFn(User, "basalith"); err != nil {
		return 0, 0, 0, accountError(err)
	}
	if _, keyGID, err = lookupFn("", "basalith-pgbouncer"); err != nil {
		return 0, 0, 0, accountError(err)
	}
	if uid <= 0 || gid <= 0 || keyGID <= 0 {
		return 0, 0, 0, &StartError{
			Cause: "Valkey would run as root: the IDs of " + User + " and of the groups basalith and basalith-pgbouncer must be strictly positive.",
			Fix:   "Run \"id " + User + "\" and \"getent group basalith basalith-pgbouncer\" to see which one is 0, fix it, then run sudo basalith install again.",
		}
	}
	return uid, gid, keyGID, nil
}

func accountError(err error) error {
	return &StartError{
		Cause: "The system account " + User + " or the groups basalith and basalith-pgbouncer cannot be found: " + err.Error(),
		Fix:   "Run \"id " + User + "\" and \"getent group basalith basalith-pgbouncer\", then run sudo basalith install again, which creates them.",
	}
}

// ensureSafe checks the safety settings and repairs once what the ACL file
// should hold. The error never contains the password.
func ensureSafe(ctx context.Context, a Admin, adminPassword string) error {
	err := a.CheckSafe(ctx)
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if cache.IsACLProblem(err) {
		if rerr := a.Repair(ctx, adminPassword); rerr != nil {
			return &StartError{
				Cause: "The Valkey ACL file is not safe (" + err.Error() + ") and could not be repaired: " + system.Redact(rerr.Error(), []string{adminPassword}),
				Fix:   "Run \"sudo docker logs " + Container + "\" to see the cause, then run sudo basalith install again.",
			}
		}
		if err = a.CheckSafe(ctx); err == nil {
			return nil
		}
	}
	return &StartError{
		Cause: "Valkey is running but is not safe to share: " + err.Error() + ".",
		Fix:   "Check " + ConfPath + " and " + ACLFile + ", run \"sudo docker logs " + Container + "\", then run sudo basalith install again.",
	}
}

// waitReady dials the socket as basalith-admin every 500 ms, for at most 30 s.
// An answer that refuses the password means Valkey runs without our admin
// (the ACL file lost it): the default user is then the only way in, and it is
// used once to set the admin up.
func waitReady(ctx context.Context, r system.Runner, port int, adminPassword string) (Admin, error) {
	deadline := time.Now().Add(readyTimeout)
	bootstrapped := false
	for {
		a, err := dialFn(ctx, Socket, adminPassword)
		if err == nil {
			return a, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if isAuthError(err) {
			if bootstrapped {
				return nil, passwordError()
			}
			bootstrapped = true
			if berr := bootstrapFn(ctx, Socket, adminPassword); berr != nil {
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				return nil, passwordError()
			}
			continue
		}
		if st, ok, _ := inspect(ctx, r); ok && (st == "exited" || st == "dead" || st == "restarting") {
			return nil, diagnose(ctx, r, port, errors.New("the container stopped"))
		}
		if !time.Now().Add(readyInterval).Before(deadline) {
			return nil, diagnose(ctx, r, port, errors.New("Valkey does not answer in time"))
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(readyInterval):
		}
	}
}

func passwordError() error {
	return &StartError{
		Cause: "Valkey refuses the password of basalith-admin: the ACL file holds another one.",
		Fix:   "Put back the old BASALITH_VALKEY_ADMIN_PASSWORD in /etc/basalith/basalith.conf, or, if the cache may be emptied, delete " + ACLFile + " and run sudo basalith install again.",
	}
}

// IsAuthError says whether Valkey answered, and refused the password.
func IsAuthError(err error) bool { return err != nil && isAuthError(err) }

func isAuthError(err error) bool {
	m := strings.ToLower(err.Error())
	return strings.Contains(m, "wrongpass") || strings.Contains(m, "noauth") || strings.Contains(m, "invalid username-password")
}

// pull downloads the image unless it is already there (it is pinned by digest).
func pull(ctx context.Context, r system.Runner) error {
	if _, err := docker(ctx, r, "image", "inspect", Image); err == nil {
		return nil
	} else if ctx.Err() != nil {
		return ctx.Err()
	}
	if _, err := docker(ctx, r, "pull", Image); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return &StartError{
			Cause: "The Valkey image could not be downloaded.",
			Fix:   "Check that the server reaches the Docker registry (sudo docker pull " + Image + "), then run sudo basalith install again.",
		}
	}
	return nil
}

// Remove deletes the container (its files are host mounts, nothing is lost
// there). A missing container is not an error.
func Remove(ctx context.Context, r system.Runner) error {
	_, err := docker(ctx, r, "rm", "-f", Container)
	var ee *system.ExitError
	if errors.As(err, &ee) && strings.Contains(strings.ToLower(ee.Stderr), "no such container") {
		return nil
	}
	return err
}

// fsFailure handles a file system error: a full disk gives a *StartError.
func fsFailure(err error) error {
	if errors.Is(err, syscall.ENOSPC) {
		return &StartError{
			Cause: "Valkey could not be configured: the disk is full.",
			Fix:   "Free some space, for example: sudo journalctl --vacuum-size=200M for the whole system journal.",
		}
	}
	return fmt.Errorf("preparing Valkey: %w", err)
}

func docker(ctx context.Context, r system.Runner, args ...string) (system.Result, error) {
	return r.Run(ctx, system.Cmd{Name: "docker", Args: args})
}

func remove(ctx context.Context, r system.Runner) error {
	if _, err := docker(ctx, r, "stop", Container); err != nil {
		return err
	}
	_, err := docker(ctx, r, "rm", Container)
	return err
}

func containerImage(ctx context.Context, r system.Runner) (string, error) {
	res, err := docker(ctx, r, "inspect", "-f", "{{.Config.Image}}", Container)
	if err != nil {
		return "", fmt.Errorf("Docker is not responding: %w", err)
	}
	return strings.TrimSpace(string(res.Stdout)), nil
}

// inspect returns the state of the container. Only "No such object" means it
// does not exist; any other error (docker stopped, not found) is passed up.
func inspect(ctx context.Context, r system.Runner) (status string, exists bool, err error) {
	res, err := docker(ctx, r, "inspect", "-f", "{{.State.Status}}", Container)
	if err != nil {
		var ee *system.ExitError
		if errors.As(err, &ee) {
			m := strings.ToLower(ee.Stderr)
			if strings.Contains(m, "no such object") || strings.Contains(m, "no such container") {
				return "", false, nil
			}
		}
		return "", false, fmt.Errorf("Docker is not responding: %w", err)
	}
	return strings.TrimSpace(string(res.Stdout)), true, nil
}

// fileError is a failure of the files, already explained (fsFailure), among the
// errors of docker commands: diagnose must not look for it in the logs.
type fileError struct{ err error }

func (e *fileError) Error() string { return e.err.Error() }

// diagnose turns a start failure into a *StartError. The last log lines only
// classify the cause: they are never copied as is.
func diagnose(ctx context.Context, r system.Runner, port int, cause error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var fe *fileError
	if errors.As(cause, &fe) {
		return fe.err
	}
	res, _ := docker(ctx, r, "logs", "--tail", "30", Container)
	logs := string(res.Stdout) + "\n" + string(res.Stderr)
	var ee *system.ExitError
	if errors.As(cause, &ee) {
		logs += "\n" + ee.Stderr
	}
	logs = strings.ToLower(logs)
	logsFix := "Run \"sudo docker logs " + Container + "\" to see the cause."
	switch {
	case strings.Contains(logs, "no space left on device"):
		return &StartError{
			Cause: "The container did not start: the disk is full.",
			Fix:   "Free some space, for example: sudo journalctl --vacuum-size=200M for the whole system journal.",
		}
	case strings.Contains(logs, "address already in use") || strings.Contains(logs, "port is already allocated"):
		p := strconv.Itoa(port)
		return &StartError{
			Cause: "Port " + p + " is already used by another program.",
			Fix:   "Run \"sudo ss -ltnp | grep :" + p + "\" to find it. To keep it, choose another port for the cache (BASALITH_CACHE_PORT in /etc/basalith/basalith.conf), then run sudo basalith install again.",
		}
	case strings.Contains(logs, "tls") && (strings.Contains(logs, "permission denied") || strings.Contains(logs, "could not load") || strings.Contains(logs, "error loading")):
		return &StartError{
			Cause: "Valkey could not read the TLS certificate or its key.",
			Fix:   "Check that " + CertFile + " and " + KeyFile + " exist and are readable by the basalith-pgbouncer group. " + logsFix,
		}
	case strings.Contains(logs, "permission denied"):
		return &StartError{
			Cause: "Valkey does not have permission on its configuration, its ACL file or its socket folder.",
			Fix:   "Check the permissions of " + ConfDir + ", " + ACLDir + " and " + SocketDir + ". " + logsFix,
		}
	}
	return &StartError{Cause: "The container did not start or does not answer.", Fix: logsFix}
}
