package pgsetup_test

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/basalith/basalith/internal/pgsetup"
	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/system/systemtest"
)

const (
	pinA = "postgres:18.5@sha256:aaaa"
	pinB = "postgres:18.6@sha256:bbbb"
	pinC = "postgres:18.7@sha256:cccc"
)

// Basalith's former pins are removed, except the current one and the
// previous one (that of the replaced container, kept for a rollback), and
// never one a container uses, whoever's it is.
func TestPruneFormerImages(t *testing.T) {
	fk := systemtest.New(t).
		On("docker image inspect", ok("[]"), nil).
		On("docker ps", ok(""), nil).
		On("docker rmi", ok(""), nil)
	pgsetup.PruneFormerImages(context.Background(), fk, []string{pinA, pinB, pinC}, pinC, pinB)
	assert.Equal(t, []string{
		"docker image inspect " + pinA,
		"docker ps -a -q --filter ancestor=" + pinA,
		"docker rmi " + pinA,
	}, fk.Lines())
}

func TestPruneFormerImages_UsedByAnotherContainerIsKept(t *testing.T) {
	fk := systemtest.New(t).
		On("docker image inspect", ok("[]"), nil).
		On("docker ps", ok("c0ffee\n"), nil)
	pgsetup.PruneFormerImages(context.Background(), fk, []string{pinA, pinB, pinC}, pinC, pinB)
	for _, l := range fk.Lines() {
		assert.False(t, strings.HasPrefix(l, "docker rmi"), l)
	}
}

func TestPruneFormerImages_AbsentOrDockerErrorTouchesNothing(t *testing.T) {
	fk := systemtest.New(t).
		On("docker image inspect", system.Result{}, &system.ExitError{Code: 1, Stderr: "Error: No such image"})
	pgsetup.PruneFormerImages(context.Background(), fk, []string{pinA, pinB, pinC}, pinC, "")
	assert.Equal(t, []string{"docker image inspect " + pinA, "docker image inspect " + pinB}, fk.Lines())

	fk = systemtest.New(t).
		On("docker image inspect", ok("[]"), nil).
		On("docker ps", system.Result{}, &system.ExitError{Code: 1, Stderr: "Cannot connect"})
	pgsetup.PruneFormerImages(context.Background(), fk, []string{pinA, pinC}, pinC, "")
	for _, l := range fk.Lines() {
		assert.False(t, strings.HasPrefix(l, "docker rmi"), l)
	}
}

// Pins lists every image Basalith pinned, the current one last: a new pin is
// appended, so the former ones stay known and can be removed.
func TestPins_CurrentLastAllByDigest(t *testing.T) {
	assert.Equal(t, pgsetup.ImageDigest, pgsetup.Pins[len(pgsetup.Pins)-1])
	assert.Contains(t, pgsetup.Pins, "postgres:18.6@sha256:e3d24f6906d0760bf4da0dae872415391ededefad23fd471c47dc53b0ddf3c42")
	for _, p := range pgsetup.Pins {
		assert.Contains(t, p, "@sha256:", "a tag alone may be the user's")
	}
}

// An update that moves Postgres to a new image removes the former pins it no
// longer needs; the image of the replaced container stays.
func TestEnsure_NewImagePrunesFormerPins(t *testing.T) {
	fast(t)
	former := pgsetup.Pins[0]
	fk := systemtest.New(t).
		On("docker inspect", ok("running\n"), nil).
		On(imageInspect, ok("postgres:18.5@sha256:0000\n"), nil).
		On("docker image inspect", ok("[]"), nil).
		On("docker ps", ok(""), nil).
		On("docker rmi", ok(""), nil).
		On("docker stop", ok(""), nil).
		On("docker rm", ok(""), nil).
		On("docker run", ok("id"), nil).
		On("docker exec", ok("accepting"), nil)
	requireEnsure(t, context.Background(), fk, system.Files{Root: t.TempDir()}, tuning, pw, "fr-FR")
	lines := strings.Join(fk.Lines(), "\n")
	assert.Contains(t, lines, "docker rmi "+former)
	assert.NotContains(t, lines, "docker rmi "+pgsetup.ImageDigest)
	assert.NotContains(t, lines, "docker rmi postgres:18.5@sha256:0000", "the previous image stays for a rollback")
}

// Without a new image, nothing is pruned.
func TestEnsure_SameImagePrunesNothing(t *testing.T) {
	fast(t)
	fk := systemtest.New(t).
		On("docker inspect", ok("running\n"), nil).
		On(imageInspect, ok(pgsetup.ImageDigest+"\n"), nil).
		On("docker restart", ok(""), nil).
		On("docker exec", ok("accepting"), nil)
	requireEnsure(t, context.Background(), fk, system.Files{Root: t.TempDir()}, tuning, pw, "fr-FR")
	for _, l := range fk.Lines() {
		assert.False(t, strings.HasPrefix(l, "docker rmi") || strings.HasPrefix(l, "docker ps"), l)
	}
}
