package cachesetup

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/basalith/basalith/internal/cache"
	"github.com/basalith/basalith/internal/system"
)

// KeysFile is the copy of the keys while Valkey is replaced or restarted: the
// values of the apps, in clear, for a few seconds. 0600 in ACLDir (0700,
// basalith-valkey), erased in every case: by the command that made it, or at
// boot (units.SpoolTmpfiles) if the server lost power in between. valkey.conf
// names it, so Valkey loads it when it starts, if it is there.
const (
	keysName = "cache-keys.rdb"
	KeysFile = ACLDir + "/" + keysName
	// keysPart is the copy being written. Only Basalith renames it to
	// KeysFile, once it is whole: a server that loses power halfway would
	// otherwise find half a copy, and Valkey would refuse to start. It has a
	// folder of its own, because a docker exec that is cut short leaves the
	// copy running in the container: with the folder gone, it writes nowhere.
	KeysDir  = ACLDir + "/cache-keys.tmp"
	keysPart = KeysDir + "/" + keysName
)

// What became of the keys of a Valkey that had to restart (Result.Keys).
const (
	KeysKept    = "kept"
	KeysEmptied = "emptied"
)

// Limits of the copy; the tests shorten the last one.
const (
	copySeconds = 30
	// writesPaused leaves time to stop Valkey after the longest copy: a write
	// accepted after the copy would be lost.
	writesPaused = 45 * time.Second
	// spareDisk is what must stay free besides the copy.
	spareDisk = 1 << 30
)

// loadTimeout: past it, Valkey starts empty. An empty cache is better than no
// cache.
var loadTimeout = 15 * time.Second

// copyScript is what the running container runs.
var copyScript = fmt.Sprintf("umask 077; timeout %d valkey-cli -s %s --user %s --rdb %s && sync %s",
	copySeconds, Socket, cache.AdminUser, keysPart, keysPart)

// saved is what saveKeys did.
type saved struct {
	ok  bool   // KeysFile holds every key
	why string // the keys will be lost, and why; empty with ok, or when there was none
	// resume lets the clients write again, if Valkey is not stopped after all;
	// close ends the connection. Both can always be called.
	resume, close func()
}

func nothing() {}

// lostKeys is a Valkey that will start empty.
func lostKeys(format string, args ...any) saved {
	return saved{why: fmt.Sprintf(format, args...), resume: nothing, close: nothing}
}

// saveKeys copies the keys of the running Valkey to KeysFile. The reads go on;
// the writes wait, until Valkey stops if the copy is good, otherwise until
// saveKeys returns. It never fails: the cache must not block an update.
func saveKeys(ctx context.Context, r system.Runner, f system.Files, adminPassword string) saved {
	dctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	a, err := dialFn(dctx, Socket, adminPassword)
	if err != nil {
		if isAuthError(err) {
			return lostKeys("Valkey refused the password of %s", cache.AdminUser)
		}
		return lostKeys("Valkey did not answer before its restart")
	}
	keys, size, err := a.Size(dctx)
	if err != nil {
		a.Close()
		return lostKeys("Valkey did not answer before its restart")
	}
	if keys == 0 {
		a.Close()
		return saved{resume: nothing, close: nothing}
	}
	free, err := freeBytes(ctx, r, ACLDir)
	if err != nil {
		a.Close()
		return lostKeys("the free disk space could not be read")
	}
	if need := size + spareDisk; free < need {
		a.Close()
		return lostKeys("not enough free disk space to copy its keys (%d MiB free, %d MiB needed)", free>>20, need>>20)
	}
	// Valkey waits 5 s before a copy, in case another one is asked for: not
	// while the writes wait. A refusal only makes the copy longer.
	_ = a.SetConfig(dctx, "repl-diskless-sync-delay", "0")
	if err := a.PauseWrites(dctx, writesPaused); err != nil {
		a.Close()
		return lostKeys("its writes could not be paused")
	}
	resume := func() {
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_ = a.ResumeWrites(rctx) // otherwise they resume by themselves (writesPaused)
	}
	if err := f.MkdirAll(KeysDir, 0o700, User, User); err != nil {
		resume()
		a.Close()
		return lostKeys("its keys could not be copied")
	}
	cctx, ccancel := context.WithTimeout(ctx, (copySeconds+5)*time.Second)
	defer ccancel()
	_, err = r.Run(cctx, system.Cmd{Name: "docker",
		// The password goes through the environment: an argument shows in ps.
		Args:    []string{"exec", "-e", "VALKEYCLI_AUTH", Container, "sh", "-c", copyScript},
		Env:     []string{"VALKEYCLI_AUTH=" + adminPassword},
		Secrets: []string{adminPassword}})
	if err != nil {
		resume()
		a.Close()
		var ee *system.ExitError
		if cctx.Err() != nil || errors.As(err, &ee) && ee.Code == 124 {
			return lostKeys("copying its keys took more than %d s", copySeconds)
		}
		return lostKeys("its keys could not be copied")
	}
	if err := f.Rename(keysPart, KeysFile); err != nil {
		resume()
		a.Close()
		return lostKeys("its keys could not be copied")
	}
	return saved{ok: true, resume: resume, close: a.Close}
}

// failed is err, the failure of a Valkey that had to restart, and says that the
// keys are gone if they are: it held some, and it no longer runs.
func (s saved) failed(ctx context.Context, r system.Runner, err error) error {
	if !s.ok && s.why == "" || ctx.Err() != nil {
		return err
	}
	if st, ok, ierr := inspect(ctx, r); ierr != nil || ok && st == "running" {
		return err
	}
	var se *StartError
	if !errors.As(err, &se) {
		return fmt.Errorf("%w; the cache was emptied: Valkey did not start again", err)
	}
	return &StartError{Cause: se.Cause + " The cache was emptied: Valkey did not start again.", Fix: se.Fix}
}

// waitLoaded waits for a Valkey that starts with KeysFile: false when it
// stopped (a copy made by a newer version, or damaged) or has not loaded it
// after loadTimeout.
func waitLoaded(ctx context.Context, r system.Runner, adminPassword string) bool {
	deadline := time.Now().Add(loadTimeout)
	for {
		a, err := dialFn(ctx, Socket, adminPassword)
		if err == nil {
			a.Close()
			return true
		}
		if isAuthError(err) {
			return true // it answers; waitReady repairs the account
		}
		if st, ok, _ := inspect(ctx, r); ok && (st == "exited" || st == "dead" || st == "restarting") {
			return false
		}
		if ctx.Err() != nil || !time.Now().Add(readyInterval).Before(deadline) {
			return false
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(readyInterval):
		}
	}
}

// eraseKeys deletes the copy, whole or not. RemoveAll: the folder belongs to
// Valkey, and nothing it could put there must stop an update.
func eraseKeys(f system.Files) error {
	return errors.Join(f.RemoveAll(KeysFile), f.RemoveAll(KeysDir))
}

// freeBytes is the free space of the disk that holds path.
func freeBytes(ctx context.Context, r system.Runner, path string) (int64, error) {
	res, err := r.Run(ctx, system.Cmd{Name: "df", Args: []string{"-B1", "--output=avail", path}})
	if err != nil {
		return 0, err
	}
	lines := strings.Fields(string(res.Stdout))
	if len(lines) == 0 {
		return 0, errors.New("df answered nothing")
	}
	return strconv.ParseInt(lines[len(lines)-1], 10, 64)
}
