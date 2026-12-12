package cachesetup_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/cachesetup"
	"github.com/basalith/basalith/internal/system"
)

func TestPins_CurrentLastAllByDigest(t *testing.T) {
	assert.Equal(t, cachesetup.Image, cachesetup.Pins[len(cachesetup.Pins)-1])
	for _, p := range cachesetup.Pins {
		assert.Contains(t, p, "@sha256:", "a tag alone may be the user's")
	}
}

// An update that moves Valkey to a new image removes Basalith's former pins,
// except the image of the replaced container and any image a container uses.
func TestEnsure_NewImagePrunesFormerPins(t *testing.T) {
	const (
		oldest   = "valkey/valkey:8.0.0@sha256:aaaa"
		used     = "valkey/valkey:8.1.0@sha256:bbbb"
		previous = "valkey/valkey:9.0.0@sha256:cccc"
	)
	t.Cleanup(cachesetup.SetPins([]string{oldest, used, previous, cachesetup.Image}))
	e := newEnv(t)
	_, err := e.ensure()
	require.NoError(t, err)
	existing(e, "running", previous)
	e.fake.On("docker ps", system.Result{}, nil).
		On("docker ps -a -q --filter ancestor="+used, system.Result{Stdout: []byte("c0ffee\n")}, nil).
		On("docker rmi", system.Result{}, nil)
	before := len(e.fake.Lines())
	_, err = e.ensure()
	require.NoError(t, err)
	var rmi []string
	for _, l := range e.fake.Lines()[before:] {
		if strings.HasPrefix(l, "docker rmi ") {
			rmi = append(rmi, strings.TrimPrefix(l, "docker rmi "))
		}
	}
	assert.Equal(t, []string{oldest}, rmi)
}

// Same image: nothing is pruned.
func TestEnsure_SameImagePrunesNothing(t *testing.T) {
	t.Cleanup(cachesetup.SetPins([]string{"valkey/valkey:8.0.0@sha256:aaaa", cachesetup.Image}))
	e := newEnv(t)
	_, err := e.ensure()
	require.NoError(t, err)
	existing(e, "running", cachesetup.Image)
	before := len(e.fake.Lines())
	_, err = e.ensure()
	require.NoError(t, err)
	for _, l := range e.fake.Lines()[before:] {
		assert.False(t, strings.HasPrefix(l, "docker rmi") || strings.HasPrefix(l, "docker ps"), l)
	}
}
