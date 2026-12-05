package poolsettings

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestDefaults_InBounds(t *testing.T) {
	d := Defaults()
	in := func(n int, b Bound) bool { return n >= b.Min && n <= b.Max }
	assert.True(t, in(d.PoolSize, Bounds.PoolSize))
	assert.True(t, in(d.Reserve, Bounds.Reserve))
	assert.True(t, in(d.MaxClients, Bounds.MaxClients))
	assert.True(t, in(d.MaxConnections, Bounds.MaxConnections))
	assert.True(t, slices.Contains(Modes, d.Mode))
}

func TestDiffers(t *testing.T) {
	d := Defaults()
	assert.False(t, d.PoolerDiffers(d))
	assert.False(t, d.MaxDiffers(d))
	for _, o := range []Values{{PoolSize: 11}, {Reserve: 6}, {Mode: "session"}, {MaxClients: 1}} {
		w := d
		if o.PoolSize != 0 {
			w.PoolSize = o.PoolSize
		}
		if o.Reserve != 0 {
			w.Reserve = o.Reserve
		}
		if o.Mode != "" {
			w.Mode = o.Mode
		}
		if o.MaxClients != 0 {
			w.MaxClients = o.MaxClients
		}
		assert.True(t, d.PoolerDiffers(w))
		assert.False(t, d.MaxDiffers(w))
	}
	w := d
	w.MaxConnections = 200
	assert.True(t, d.MaxDiffers(w))
	assert.False(t, d.PoolerDiffers(w))
}
