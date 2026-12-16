package pgsetup

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"

	"github.com/basalith/basalith/internal/system"
)

const (
	// Image is the readable name of the image, for the tests that pull it by its tag.
	Image = "postgres:18.7"
	// ImageDigest is the image actually run: pinned by the digest of
	// the multi-architecture index (amd64 and arm64), never "latest".
	// Read with "docker buildx imagetools inspect postgres:18.7".
	ImageDigest = Image + "@sha256:e754b839f447639b7004895f4d8a4bfcb4e9dbe3a1bc035f27f646562a16fd61"
	// Container is the name of the Postgres container.
	Container = "basalith-postgres"

	ConfDir  = "/etc/basalith/postgres"
	ConfPath = ConfDir + "/basalith.conf"
	// DataDir is the folder mounted at /var/lib/postgresql. The Postgres image only
	// changes the owner of the data subfolder (18/docker), not
	// that of the mount point: so we do not touch an existing folder.
	// Created as 0711 root:root: the postgres process (non-root) must be able to
	// traverse it to reach 18/docker (0700, its own); its data is
	// readable by nobody else.
	DataDir = "/var/lib/basalith/postgres"

	envPath  = ConfDir + "/initdb.env"
	diskPath = "/var/lib/basalith"
)

// Postgres wait times; the tests shorten them.
var (
	readyTimeout  = 120 * time.Second
	readyInterval = time.Second
)

// Version returns the embedded Postgres version ("18.6"), taken from Image.
func Version() string { return strings.TrimPrefix(Image, "postgres:") }

var localeRe = regexp.MustCompile(`^[A-Za-z]{2,3}(-[A-Za-z0-9]{2,8})*$`)

// StartError reports that the container did not start. Cause and Fix are
// sentences ready to display; they never contain a secret or a line
// of raw log.
type StartError struct {
	Cause string
	Fix   string
}

func (e *StartError) Error() string { return e.Cause }

// RunArgs returns the "docker run" arguments of the Postgres container.
// PGPORT gives the port to the commands run by "docker exec" (psql,
// pg_dump, pg_isready): they go through the Unix socket, whose name depends on
// the port. With uid ImageUID the arguments are those of every earlier
// version (an update must not recreate the container); with any other uid,
// the container runs as uid:gid (--user), the owner of the data. That uid has
// no name in the image: PGUSER names the role for the commands run by
// "docker exec" (pg_isready, psql, pg_dump, pg_restore), which inherit the
// container's environment and cannot otherwise guess a user name.
func RunArgs(confPath, dataDir, envFile string, shmMB, port, uid, gid int) []string {
	args := []string{
		"run", "-d", "--name", Container, "--restart", "unless-stopped",
		"--network", "host",
		"--shm-size", strconv.Itoa(shmMB) + "m",
		"--env-file", envFile,
		"--env", "PGPORT=" + strconv.Itoa(port),
	}
	if uid != ImageUID {
		args = append(args, "--user", userSpec(uid, gid), "--env", "PGUSER=postgres")
	}
	return append(args,
		"-v", dataDir+":/var/lib/postgresql",
		"-v", confPath+":/etc/postgresql/basalith.conf:ro",
		ImageDigest, "-c", "config_file=/etc/postgresql/basalith.conf",
	)
}

// userSpec is the --user value, as docker inspect gives it back.
func userSpec(uid, gid int) string { return strconv.Itoa(uid) + ":" + strconv.Itoa(gid) }

// initdbEnv returns the content of the container's environment file.
// By default the image configures "trust" for 127.0.0.1: with --network
// host, any local user would be a Postgres superuser.
// --auth-host therefore forces scram-sha-256 on TCP; the Unix socket stays in
// trust, but it exists only inside the container (docker exec, hence root).
func initdbEnv(pw, locale string) []byte {
	return []byte("POSTGRES_PASSWORD=" + pw + "\n" +
		"POSTGRES_INITDB_ARGS=--locale-provider=icu --icu-locale=" + locale +
		" --auth-host=scram-sha-256 --auth-local=trust\n")
}

// runFailure marks a "docker run" error (as opposed to the system
// file system).
type runFailure struct{ error }

func (e runFailure) Unwrap() error { return e.error }

// Result describes what Ensure did with a container that was already there.
type Result struct {
	// Restarted: the running container was restarted to pick up
	// another basalith.conf.
	Restarted bool
	// Recreated: the container was running on another image or another port
	// (PGPORT); it was deleted then recreated on ImageDigest, with the
	// same data.
	Recreated bool
	// Changed: names of the basalith.conf settings whose value changed
	// (without the extension prefix: "track_utility"), sorted. Empty if the
	// file did not exist.
	Changed []string
	// Downtime: measured duration of the Postgres outage (from the stop or
	// restart of the container to "accepting connections"), when it was
	// restarted or recreated; zero otherwise.
	Downtime time.Duration
	// Paused: PgBouncer was paused during the restart or the recreation and
	// resumed afterwards: its clients waited instead of being refused.
	Paused bool
}

// pauseBlockedCause: the pause did not complete, Postgres was not touched.
const pauseBlockedCause = "Postgres was not restarted: transactions through PgBouncer did not finish within 30 s."

// Ensure writes the configuration, creates the container if it is missing, starts it
// if it is stopped, then waits for Postgres to accept connections. It is
// idempotent: a running container is restarted only if its configuration
// changed, and it is recreated (once, without touching the data) if it
// runs on another image than ImageDigest, another port than t.Port, or
// (uid other than ImageUID only) another user than t.UID:t.GID.
// It never does it twice.
//
// Before stopping or restarting Postgres, p (nil: none) pauses its clients;
// they are resumed once, on every way out, even when ctx is canceled. A
// pause that cannot be obtained leaves Postgres and its basalith.conf as
// they were.
//
// After a move to a new image, once the clients are resumed, Basalith's
// former images are removed (PruneFormerImages).
func Ensure(ctx context.Context, r system.Runner, f system.Files, t Tuning, superPassword, locale string, p Pauser) (Result, error) {
	h := &hold{p: p}
	res, err := ensureHeld(ctx, r, f, t, superPassword, locale, h)
	if err == nil && h.newImage {
		PruneFormerImages(ctx, r, Pins, ImageDigest, h.previous)
	}
	return res, err
}

// ensureHeld is Ensure without the pruning: it resumes the clients.
func ensureHeld(ctx context.Context, r system.Runner, f system.Files, t Tuning, superPassword, locale string, h *hold) (Result, error) {
	res, err := ensure(ctx, r, f, t, superPassword, locale, h)
	if h.resume == nil {
		return res, err
	}
	rerr := h.resume(context.WithoutCancel(ctx))
	switch {
	case rerr == nil:
		res.Paused = err == nil
		return res, err
	case err == nil:
		return res, &StartError{Cause: rerr.Error(), Fix: resumeFix}
	default:
		var se *StartError
		if errors.As(err, &se) {
			se.Fix += " " + rerr.Error() + ": " + resumeFix
			return res, err
		}
		return res, fmt.Errorf("%w (%s: %s)", err, rerr.Error(), resumeFix)
	}
}

const resumeFix = "Run: sudo docker restart " + poolerContainer + " (the applications wait until then)."

// hold keeps the resume function of a pause obtained by ensure, and the
// image of a container ensure replaced by one on a new image.
type hold struct {
	p      Pauser
	resume func(context.Context) error
	// newImage: the container moved to ImageDigest from previous.
	newImage bool
	previous string
}

// pause pauses the clients of Postgres, if there is a pauser.
func (h *hold) pause(ctx context.Context) error {
	if h.p == nil {
		return nil
	}
	resume, err := h.p.Pause(ctx)
	if err != nil {
		return err
	}
	h.resume = resume
	return nil
}

// pauseFailure: the clients could not be paused; nothing was stopped. A
// pause that could not be released is said first, even when interrupted:
// the applications wait until it is.
func pauseFailure(ctx context.Context, err error) error {
	msg := strings.TrimSuffix(err.Error(), ".")
	switch {
	case errors.Is(err, ErrStillPaused):
		return &StartError{Cause: "Postgres was not restarted, and PgBouncer is still paused.", Fix: msg + ". " + resumeFix}
	case ctx.Err() != nil:
		return ctx.Err()
	case errors.Is(err, ErrPauseBlocked):
		return &StartError{Cause: pauseBlockedCause, Fix: msg + ". Let them finish or end them, then run the update again."}
	default:
		return &StartError{
			Cause: "Postgres was not restarted: PgBouncer could not be paused.",
			Fix:   msg + ". Run the update again; if it fails the same way, read sudo docker logs " + poolerContainer + ".",
		}
	}
}

// poolerContainer: name of the PgBouncer container (poolersetup.Container,
// which this package cannot import).
const poolerContainer = "basalith-pgbouncer"

// pullImage downloads ImageDigest if it is not there yet, before anything
// is paused or stopped: the applications must not wait for a download.
func pullImage(ctx context.Context, r system.Runner) error {
	if _, err := docker(ctx, r, "image", "inspect", ImageDigest); err == nil {
		return nil
	} else if ctx.Err() != nil {
		return ctx.Err()
	}
	if _, err := docker(ctx, r, "pull", ImageDigest); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return &StartError{
			Cause: "The Postgres image " + ImageDigest + " could not be downloaded: Postgres was not touched.",
			Fix:   "Check that the server reaches Docker Hub (sudo docker pull " + ImageDigest + "), then run the update again.",
		}
	}
	return nil
}

func ensure(ctx context.Context, r system.Runner, f system.Files, t Tuning, superPassword, locale string, h *hold) (Result, error) {
	var res Result
	if !localeRe.MatchString(locale) {
		return res, fmt.Errorf("invalid language %q for Postgres", locale)
	}
	if t.Port < 1 || t.Port > 65535 {
		return res, fmt.Errorf("invalid Postgres port %d: it must be between 1 and 65535", t.Port)
	}
	if superPassword == "" || strings.ContainsAny(superPassword, "\r\n\x00") {
		return res, errors.New("Postgres password is empty or contains a line break")
	}
	// A file from an interrupted run must not survive.
	if err := f.Remove(envPath); err != nil {
		return res, fsFailure(ctx, r, err)
	}

	if err := f.MkdirAll(ConfDir, 0o755, "root", "root"); err != nil {
		return res, fsFailure(ctx, r, err)
	}
	conf := t.Conf()
	old, rerr := f.Read(ConfPath)
	// Only settings decide a restart: a header comment that changed (its
	// wording, its language) rewrites the file but does not restart Postgres.
	confChanged := rerr != nil || !bytes.Equal(settingsOnly(old), settingsOnly(conf))
	if rerr == nil {
		res.Changed = changedSettings(old, conf)
	}
	if err := f.Write(ConfPath, conf, 0o644, "root", "root"); err != nil {
		return res, fsFailure(ctx, r, err)
	}

	status, exists, err := inspect(ctx, r)
	if err != nil {
		return res, err
	}
	stale, newImage := false, false
	previous := "" // the image of the container replaced by a new one
	if exists {
		image, err := containerImage(ctx, r)
		if err != nil {
			return res, err
		}
		previous = image
		stale = image != ImageDigest
		newImage = stale
		if !stale {
			port, err := containerPort(ctx, r, superPassword)
			if err != nil {
				return res, err
			}
			stale = port != t.Port
		}
		// A server on ImageUID runs without --user, as with every earlier
		// version: nothing more is read. Another uid exists only on servers
		// installed by this version.
		if !stale && t.UID != ImageUID {
			user, err := containerUser(ctx, r)
			if err != nil {
				return res, err
			}
			stale = user != userSpec(t.UID, t.GID)
		}
	}
	var down time.Time // start of the outage (restart, recreation)
	switch {
	case stale:
		if newImage {
			if err := pullImage(ctx, r); err != nil {
				_ = restoreConf(f, old, rerr)
				return res, err
			}
		}
		// The requests wait from the PAUSE on: the clock starts before it.
		down = time.Now()
		if err := h.pause(ctx); err != nil {
			_ = restoreConf(f, old, rerr)
			return res, pauseFailure(ctx, err)
		}
		if err := remove(ctx, r); err != nil {
			_ = restoreConf(f, old, rerr)
			return res, diagnose(ctx, r, err)
		}
		if err := create(ctx, r, f, t, superPassword, locale); err != nil {
			var rf runFailure
			if errors.As(err, &rf) {
				return res, diagnose(ctx, r, rf.error)
			}
			return res, fsFailure(ctx, r, err)
		}
		res.Recreated = true
	case !exists:
		if err := create(ctx, r, f, t, superPassword, locale); err != nil {
			var rf runFailure
			if errors.As(err, &rf) {
				return res, diagnose(ctx, r, rf.error)
			}
			return res, fsFailure(ctx, r, err)
		}
	case status == "running":
		if confChanged {
			down = time.Now()
			if err := h.pause(ctx); err != nil {
				_ = restoreConf(f, old, rerr)
				return res, pauseFailure(ctx, err)
			}
			if _, err := docker(ctx, r, "restart", Container); err != nil {
				// The old configuration comes back: the next pass
				// will still see a change and restart the container.
				_ = restoreConf(f, old, rerr)
				return res, diagnose(ctx, r, err)
			}
			res.Restarted = true
		}
	case status == "paused":
		if _, err := docker(ctx, r, "unpause", Container); err != nil {
			return res, diagnose(ctx, r, err)
		}
	default:
		if _, err := docker(ctx, r, "start", Container); err != nil {
			return res, diagnose(ctx, r, err)
		}
	}

	if err := waitReady(ctx, r); err != nil {
		if ctx.Err() != nil {
			return res, ctx.Err()
		}
		// The log still talks about the failure: it is read before going
		// back.
		derr := diagnose(ctx, r, err)
		// Restarted for another file, Postgres does not answer: the old one
		// comes back and the container restarts once more, so as not to
		// stay on a file that prevents it from starting. Without an old
		// file, there is nothing to put back.
		if res.Restarted && rerr == nil {
			var note string
			if werr := restoreConf(f, old, rerr); werr != nil {
				note = " The old basalith.conf could not be put back: " + werr.Error() + "."
			} else if _, serr := docker(ctx, r, "restart", Container); serr != nil {
				note = " The old basalith.conf is back, but the Postgres restart failed (" +
					strings.TrimSuffix(serr.Error(), ".") + ")."
			} else {
				note = " The old basalith.conf is back and Postgres restarted."
			}
			var se *StartError
			if errors.As(derr, &se) {
				se.Fix += note
			}
		}
		return res, derr
	}
	if !down.IsZero() {
		res.Downtime = time.Since(down)
	}
	h.newImage, h.previous = newImage, previous
	return res, nil
}

// Pins lists every Postgres image Basalith has pinned, the current one
// (ImageDigest) last. When the pin changes, append the new one: never edit or
// remove an entry, or servers would keep the old image forever. Only
// references by digest: a tag alone may be the user's own image.
var Pins = []string{
	"postgres:18.6@sha256:e3d24f6906d0760bf4da0dae872415391ededefad23fd471c47dc53b0ddf3c42",
	ImageDigest,
}

// PruneFormerImages removes, best effort, the images of pins other than
// current and previous (that of the replaced container, kept for a
// rollback), the same rule as the PgBouncer images. An image that any
// container uses (Basalith's or not) stays; "docker rmi" without -f refuses it
// anyway. Removing a reference by digest only untags it when the user gave
// the same image a tag of their own: their image stays.
func PruneFormerImages(ctx context.Context, r system.Runner, pins []string, current, previous string) {
	for _, p := range pins {
		if p == current || p == previous {
			continue
		}
		if _, err := docker(ctx, r, "image", "inspect", p); err != nil {
			continue // absent, or Docker does not answer
		}
		res, err := docker(ctx, r, "ps", "-a", "-q", "--filter", "ancestor="+p)
		if err != nil || strings.TrimSpace(string(res.Stdout)) != "" {
			continue
		}
		_, _ = docker(ctx, r, "rmi", p)
	}
}

// remove stops then deletes the container. The data is in the mounted
// folder: it stays in place. "stop" lets Postgres shut down
// cleanly (the limit avoids waiting forever).
func remove(ctx context.Context, r system.Runner) error {
	if _, err := docker(ctx, r, "stop", "--time", "120", Container); err != nil {
		return err
	}
	_, err := docker(ctx, r, "rm", Container)
	return err
}

// containerImage returns the image the container was created with.
func containerImage(ctx context.Context, r system.Runner) (string, error) {
	res, err := docker(ctx, r, "inspect", "-f", "{{.Config.Image}}", Container)
	if err != nil {
		return "", fmt.Errorf("Docker is not responding: %w", err)
	}
	return strings.TrimSpace(string(res.Stdout)), nil
}

// containerUser returns the --user of the container ("" without one).
func containerUser(ctx context.Context, r system.Runner) (string, error) {
	res, err := docker(ctx, r, "inspect", "-f", "{{.Config.User}}", Container)
	if err != nil {
		return "", fmt.Errorf("Docker is not responding: %w", err)
	}
	return strings.TrimSpace(string(res.Stdout)), nil
}

// containerPort returns the port given to the container by PGPORT; without PGPORT
// (container of a previous version), that of the image. The environment
// also contains the superuser password: the output is neither
// logged nor copied into an error.
func containerPort(ctx context.Context, r system.Runner, superPassword string) (int, error) {
	res, err := r.Run(ctx, system.Cmd{
		Name:    "docker",
		Args:    []string{"inspect", "-f", "{{range .Config.Env}}{{println .}}{{end}}", Container},
		Secrets: []string{superPassword},
	})
	if err != nil {
		return 0, fmt.Errorf("Docker is not responding: %s", system.Redact(err.Error(), []string{superPassword}))
	}
	for _, l := range strings.Split(string(res.Stdout), "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(l), "PGPORT="); ok {
			n, err := strconv.Atoi(v)
			if err != nil {
				// Unreadable: the container is recreated with the right port.
				return 0, nil
			}
			return n, nil
		}
	}
	return defaultPort, nil
}

// settingsOnly returns conf without its comment lines (first non-blank
// character '#') and its blank lines. Two files with the same result give
// Postgres the same settings.
func settingsOnly(conf []byte) []byte {
	var out []byte
	for _, l := range bytes.Split(conf, []byte("\n")) {
		t := bytes.TrimSpace(l)
		if len(t) == 0 || t[0] == '#' {
			continue
		}
		out = append(out, l...)
		out = append(out, '\n')
	}
	return out
}

// changedSettings returns, sorted, the settings whose value differs between
// two basalith.conf files (added or removed included).
func changedSettings(old, cur []byte) []string {
	parse := func(b []byte) map[string]string {
		m := map[string]string{}
		for _, l := range strings.Split(string(b), "\n") {
			l = strings.TrimSpace(l)
			k, v, ok := strings.Cut(l, "=")
			if l == "" || strings.HasPrefix(l, "#") || !ok {
				continue
			}
			m[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
		return m
	}
	o, c := parse(old), parse(cur)
	set := map[string]bool{}
	for k, v := range c {
		if ov, ok := o[k]; !ok || ov != v {
			set[k] = true
		}
	}
	for k := range o {
		if _, ok := c[k]; !ok {
			set[k] = true
		}
	}
	var out []string
	for k := range set {
		out = append(out, k[strings.LastIndex(k, ".")+1:])
	}
	sort.Strings(out)
	return out
}

// restoreConf puts the old basalith.conf back (or removes it if it did not exist).
func restoreConf(f system.Files, old []byte, readErr error) error {
	if readErr != nil {
		return f.Remove(ConfPath)
	}
	return f.Write(ConfPath, old, 0o644, "root", "root")
}

func create(ctx context.Context, r system.Runner, f system.Files, t Tuning, pw, locale string) (err error) {
	if err := ensureDataDir(f, t.UID); err != nil {
		return err
	}
	// The file is deleted even in case of failure.
	defer func() {
		if rerr := f.Remove(envPath); rerr != nil && err == nil {
			err = rerr
		}
	}()
	if err := f.Write(envPath, initdbEnv(pw, locale), 0o600, "root", "root"); err != nil {
		return err
	}
	if _, err = r.Run(ctx, system.Cmd{
		Name:    "docker",
		Args:    RunArgs(ConfPath, DataDir, envPath, t.ShmMB, t.Port, t.UID, t.GID),
		Secrets: []string{pw},
	}); err != nil {
		return runFailure{err}
	}
	return nil
}

// ensureDataDir creates DataDir (0711 root:root) if it is missing. An
// existing folder keeps its owner; we only add the traverse
// permission if the others do not have it.
//
// With a uid other than ImageUID, the container does not start as root and
// cannot create the data folder (pgdataSub) in DataDir: it is created
// here, empty, 0700 and owned by basalith-postgres, under pgdataParent
// (0711 root:root, as the image makes it). An existing data folder (kept
// data) is not touched.
func ensureDataDir(f system.Files, uid int) error {
	st, err := os.Stat(filepath.Join(f.Root, DataDir))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if err := f.MkdirAll(DataDir, 0o711, "root", "root"); err != nil {
			return err
		}
	case err != nil:
		return fmt.Errorf("reading %s: %w", DataDir, err)
	case !st.IsDir():
		return fmt.Errorf("%s exists but is not a folder", DataDir)
	case st.Mode().Perm()&0o001 == 0:
		if err := f.MkdirAll(DataDir, 0o711, "", ""); err != nil {
			return err
		}
	}
	if uid == ImageUID {
		return nil
	}
	parent, data := DataDir+"/"+pgdataParent, DataDir+"/"+pgdataSub
	if _, err := os.Lstat(filepath.Join(f.Root, data)); err == nil {
		return nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("reading %s: %w", data, err)
	}
	if _, err := os.Lstat(filepath.Join(f.Root, parent)); errors.Is(err, fs.ErrNotExist) {
		if err := f.MkdirAll(parent, 0o711, "root", "root"); err != nil {
			return err
		}
	}
	return f.MkdirAll(data, 0o700, account, account)
}

// The data folder of the image (PGDATA=/var/lib/postgresql/18/docker), in
// DataDir; account owns it (units.PostgresAccount, which this package cannot
// import).
const (
	pgdataParent = "18"
	pgdataSub    = pgdataParent + "/docker"
	account      = "basalith-postgres"
)

// fsFailure handles a file system error: a full disk gives
// the same *StartError as a container that did not start for lack of space;
// any other error is returned as is, with its path and without a secret.
func fsFailure(ctx context.Context, r system.Runner, err error) error {
	if errors.Is(err, syscall.ENOSPC) {
		return diskFull(ctx, r)
	}
	return fmt.Errorf("preparing Postgres: %w", err)
}

func docker(ctx context.Context, r system.Runner, args ...string) (system.Result, error) {
	return r.Run(ctx, system.Cmd{Name: "docker", Args: args})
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

// waitReadyFor failures.
var (
	errStopped  = errors.New("the container stopped")
	errNotReady = errors.New("Postgres is not ready in time")
)

// waitReady polls pg_isready until it succeeds, at most readyTimeout.
// If the container stopped, it does not wait any longer.
func waitReady(ctx context.Context, r system.Runner) error {
	return waitReadyFor(ctx, r, readyTimeout)
}

// waitReadyFor is waitReady with another maximum wait.
func waitReadyFor(ctx context.Context, r system.Runner, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		_, err := docker(ctx, r, "exec", Container, "pg_isready", "-h", "127.0.0.1")
		if err == nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if st, ok, _ := inspect(ctx, r); ok && (st == "exited" || st == "dead" || st == "restarting") {
			return errStopped
		}
		if !time.Now().Add(readyInterval).Before(deadline) {
			return errNotReady
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(readyInterval):
		}
	}
}

// diagnose turns a start failure into a *StartError from the
// last lines of the container log.
func diagnose(ctx context.Context, r system.Runner, cause error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	res, _ := docker(ctx, r, "logs", "--tail", "30", Container)
	logs := string(res.Stdout) + "\n" + string(res.Stderr)
	// The "docker run" or "docker start" error may also contain it.
	var ee *system.ExitError
	if errors.As(cause, &ee) {
		logs += "\n" + ee.Stderr
	}
	if strings.Contains(strings.ToLower(logs), "no space left on device") {
		return diskFull(ctx, r)
	}
	fix := "Run \"sudo docker logs " + Container + "\", then look at \"sudo ls " + HostLogDir +
		"\" to see the cause."
	if entries := logTail(ctx, r); entries != "" {
		fix += lastErrors + entries
	}
	return &StartError{Cause: "The container did not start.", Fix: fix}
}

const lastErrors = " Last Postgres errors: "

// HostLogDir is the Postgres logs folder, seen from the host.
const HostLogDir = "/var/lib/basalith/postgres/18/docker/log"

const (
	logTailEntries = 10
	logTailMsgMax  = 200
)

// printable removes the control characters (C0, DEL, C1) and the text
// direction characters: a log message, which a project can write, is
// displayed in the installer's root terminal. Whitespace becomes
// spaces, which strings.Fields then tightens.
func printable(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case unicode.IsSpace(r):
			return ' '
		case unicode.IsControl(r), unicode.Is(unicode.Bidi_Control, r):
			return -1
		}
		return r
	}, s)
}

// logTail reads the end of the most recent jsonlog of the container, if it
// runs, and returns the severity and message of the last entries of
// level WARNING or higher (never detail, hint or statement). Empty if nothing.
func logTail(ctx context.Context, r system.Runner) string {
	if st, ok, _ := inspect(ctx, r); !ok || st != "running" {
		return ""
	}
	res, err := docker(ctx, r, "exec", Container, "sh", "-c",
		`f=$(ls -t /var/lib/postgresql/18/docker/log/*.json 2>/dev/null | head -n 1); [ -n "$f" ] && tail -c 65536 "$f"`)
	if err != nil {
		return ""
	}
	var out []string
	for _, line := range strings.Split(string(res.Stdout), "\n") {
		var e struct {
			Severity string `json:"error_severity"`
			Message  string `json:"message"`
		}
		if json.Unmarshal([]byte(line), &e) != nil {
			continue
		}
		switch e.Severity {
		case "WARNING", "ERROR", "FATAL", "PANIC":
		default:
			continue
		}
		m := strings.Join(strings.Fields(printable(e.Message)), " ")
		if len(m) > logTailMsgMax {
			m = strings.ToValidUTF8(m[:logTailMsgMax], "") + "…"
		}
		out = append(out, e.Severity+": "+m)
	}
	if len(out) > logTailEntries {
		out = out[len(out)-logTailEntries:]
	}
	return strings.Join(out, "; ")
}

func diskFull(ctx context.Context, r system.Runner) error {
	c := "The container did not start: the disk is full"
	if free, ok := freeGo(ctx, r); ok {
		c += " (" + free + " GB free)"
	}
	return &StartError{
		Cause: c + ".",
		Fix:   "Free at least 5 GB, for example: sudo journalctl --vacuum-size=200M for the whole system journal.",
	}
}

// freeGo reads the free space of /var/lib/basalith, in GB (1 GB = 2^30 bytes),
// one rounded decimal, decimal point.
func freeGo(ctx context.Context, r system.Runner) (string, bool) {
	res, err := r.Run(ctx, system.Cmd{Name: "df", Args: []string{"-B1", "--output=avail", diskPath}})
	if err != nil {
		return "", false
	}
	lines := strings.Fields(string(res.Stdout))
	if len(lines) == 0 {
		return "", false
	}
	n, err := strconv.ParseUint(lines[len(lines)-1], 10, 64)
	if err != nil {
		return "", false
	}
	v := math.Round(float64(n)/(1<<30)*10) / 10
	return strconv.FormatFloat(v, 'f', 1, 64), true
}
