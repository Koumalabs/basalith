package inventory_test

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/basalith/basalith/internal/cachesetup"
	"github.com/basalith/basalith/internal/inventory"
	"github.com/basalith/basalith/internal/modules"
)

func TestCollect_CacheContainerOnlyWithModule(t *testing.T) {
	h := newHost(t)
	s := inventory.Collect(context.Background(), baseDeps(h))
	for _, sv := range s.Services {
		assert.NotEqual(t, cachesetup.Container, sv.ID, "module off: Valkey is not listed")
	}
	for _, l := range h.Calls() {
		assert.NotContains(t, l, cachesetup.Container)
	}

	h = newHost(t)
	h.inspectOut += "/basalith-valkey running 0 2026-11-10T08:00:02Z\n"
	d := baseDeps(h)
	d.ModuleSet = modules.Defaults()
	d.ModuleSet[modules.Cache] = true
	s = inventory.Collect(context.Background(), d)
	v := service(t, s, cachesetup.Container)
	assert.Equal(t, "container", v.Kind)
	assert.Equal(t, "Cache (Valkey)", v.Label)
	assert.Equal(t, string(modules.Cache), v.Module)
	assert.True(t, v.Present)
	assert.Equal(t, "running", v.Active)
	var inspected bool
	for _, l := range h.Calls() {
		if strings.HasPrefix(l, "docker inspect") {
			inspected = strings.HasSuffix(l, "basalith-postgres basalith-pgbouncer basalith-valkey")
		}
	}
	assert.True(t, inspected, "one docker inspect for the three containers")
}
