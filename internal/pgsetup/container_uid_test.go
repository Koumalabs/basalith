package pgsetup_test

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/pgsetup"
	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/system/systemtest"
)

// The arguments of every server installed so far (uid 999): an update must
// not change one byte of them, or the container would be recreated.
func TestRunArgs_UID999IsTodaysGolden(t *testing.T) {
	golden := []string{
		"run", "-d", "--name", "basalith-postgres", "--restart", "unless-stopped",
		"--network", "host",
		"--shm-size", "256m",
		"--env-file", "/e",
		"--env", "PGPORT=5432",
		"-v", "/d:/var/lib/postgresql",
		"-v", "/c:/etc/postgresql/basalith.conf:ro",
		pgsetup.ImageDigest, "-c", "config_file=/etc/postgresql/basalith.conf",
	}
	assert.Equal(t, golden, pgsetup.RunArgs("/c", "/d", "/e", 256, 5432, 999, 999))
	// The gid of basalith-postgres is often not 999 (useradd picks it): it
	// changes nothing either.
	assert.Equal(t, golden, pgsetup.RunArgs("/c", "/d", "/e", 256, 5432, 999, 985))
}

func TestRunArgs_OtherUIDRunsAsThatUser(t *testing.T) {
	args := pgsetup.RunArgs("/c", "/d", "/e", 256, 5432, 998, 998)
	i := slices.Index(args, "--user")
	require.Positive(t, i, "%v", args)
	assert.Equal(t, "998:998", args[i+1])
	assert.Less(t, i, slices.Index(args, pgsetup.ImageDigest), "the option comes before the image")
	// docker exec runs as 998, a uid without a name in the image: the
	// client tools need PGUSER to know which role to use.
	assert.Contains(t, strings.Join(args, " "), "--env PGUSER=postgres ")
	assert.Less(t, slices.Index(args, "PGUSER=postgres"), slices.Index(args, pgsetup.ImageDigest))
}

const userInspect = "docker inspect -f {{.Config.User}} " + pgsetup.Container

func customTuning() pgsetup.Tuning {
	tu := tuning
	tu.UID, tu.GID = 998, 998
	return tu
}

func TestTune_DefaultUID999(t *testing.T) {
	tu := pgsetup.Tune(2<<30, 100)
	assert.Equal(t, [2]int{999, 999}, [2]int{tu.UID, tu.GID})
}

// New install where uid 999 is held by another account: the container runs as
// basalith-postgres, and its data folder is ready for a non-root initdb.
func TestEnsure_CreatesWithUserWhenUIDIsNot999(t *testing.T) {
	fast(t)
	root := t.TempDir()
	fk := systemtest.New(t).
		On("docker inspect", system.Result{ExitCode: 1}, exit1()).
		On("docker run", ok("id"), nil).
		On("docker exec", ok("accepting"), nil)
	requireEnsure(t, context.Background(), fk, system.Files{Root: root}, customTuning(), pw, "fr-FR")
	var run string
	for _, l := range fk.Lines() {
		if strings.HasPrefix(l, "docker run") {
			run = l
		}
	}
	assert.Contains(t, run, "--user 998:998 ")
	st, err := os.Stat(filepath.Join(root, pgsetup.DataDir, "18/docker"))
	require.NoError(t, err, "the container cannot create its data folder without root")
	assert.Equal(t, os.FileMode(0o700), st.Mode().Perm())
	st, err = os.Stat(filepath.Join(root, pgsetup.DataDir, "18"))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o711), st.Mode().Perm())
}

// Uid 999: nothing new is prepared, the image does it as before.
func TestEnsure_UID999LeavesDataSubfolderToTheImage(t *testing.T) {
	fast(t)
	root := t.TempDir()
	fk := systemtest.New(t).
		On("docker inspect", system.Result{ExitCode: 1}, exit1()).
		On("docker run", ok("id"), nil).
		On("docker exec", ok("accepting"), nil)
	requireEnsure(t, context.Background(), fk, system.Files{Root: root}, tuning, pw, "fr-FR")
	_, err := os.Stat(filepath.Join(root, pgsetup.DataDir, "18"))
	assert.True(t, os.IsNotExist(err))
	assert.NotContains(t, strings.Join(fk.Lines(), "\n"), "--user")
}

// A server on uid 999 runs exactly the commands it ran before: the user of
// the container is not even read.
func TestEnsure_UID999DoesNotReadContainerUser(t *testing.T) {
	fast(t)
	fk := systemtest.New(t).
		On("docker inspect", ok("running\n"), nil).
		On(imageInspect, ok(pgsetup.ImageDigest+"\n"), nil).
		On(envInspect, ok("PGPORT=5432\n"), nil).
		On("docker restart", ok(""), nil). // new basalith.conf in an empty root
		On("docker exec", ok("accepting"), nil)
	res := requireEnsure(t, context.Background(), fk, system.Files{Root: t.TempDir()}, tuning, pw, "fr-FR")
	assert.False(t, res.Recreated)
	assert.Zero(t, countPrefix(fk.Lines(), userInspect))
}

func TestEnsure_RecreatesWhenUserDiffers(t *testing.T) {
	fast(t)
	for name, user := range map[string]string{"no user": "\n", "other user": "997:997\n"} {
		t.Run(name, func(t *testing.T) {
			fk := systemtest.New(t).
				On("docker inspect", ok("running\n"), nil).
				On(imageInspect, ok(pgsetup.ImageDigest+"\n"), nil).
				On(envInspect, ok("PGPORT=5432\n"), nil).
				On(userInspect, ok(user), nil).
				On("docker stop", ok(""), nil).
				On("docker rm", ok(""), nil).
				On("docker run", ok("id"), nil).
				On("docker exec", ok("accepting"), nil)
			res := requireEnsure(t, context.Background(), fk, system.Files{Root: t.TempDir()}, customTuning(), pw, "fr-FR")
			assert.True(t, res.Recreated)
			assert.Equal(t, 1, countPrefix(fk.Lines(), "docker run"))
			for _, l := range fk.Lines() {
				if strings.HasPrefix(l, "docker run") {
					assert.Contains(t, l, "--user 998:998 ")
				}
			}
		})
	}
}

func TestEnsure_SameUserNoRecreate(t *testing.T) {
	fast(t)
	fk := systemtest.New(t).
		On("docker inspect", ok("running\n"), nil).
		On(imageInspect, ok(pgsetup.ImageDigest+"\n"), nil).
		On(envInspect, ok("PGPORT=5432\n"), nil).
		On(userInspect, ok("998:998\n"), nil).
		On("docker restart", ok(""), nil). // new basalith.conf in an empty root
		On("docker exec", ok("accepting"), nil)
	res := requireEnsure(t, context.Background(), fk, system.Files{Root: t.TempDir()}, customTuning(), pw, "fr-FR")
	assert.False(t, res.Recreated)
	assert.Zero(t, countPrefix(fk.Lines(), "docker run"))
}
