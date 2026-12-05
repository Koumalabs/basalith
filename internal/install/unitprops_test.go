package install

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/basalith/basalith/internal/system/systemtest"
)

// systemd does not guarantee the order of properties in a block: only the
// blocks (separated by an empty line) delimit the units. An NRestarts
// placed before Id must not be assigned to the previous unit.
func TestUnitProps_BlocksNotPropertyOrder(t *testing.T) {
	fake := systemtest.New(t)
	fake.On("systemctl show -p "+unitShowProps+" a.service b.timer c.service", out(
		"NRestarts=3\nId=a.service\nActiveState=active\nSubState=running\nInvocationID=inv-a\n"+
			"\n"+
			"Id=b.timer\nActiveState=active\nSubState=waiting\nInvocationID=inv-b\n"+
			"\n"+
			"NRestarts=0\nInvocationID=inv-c\nId=c.service\nActiveState=active\nSubState=running\n"), nil)
	d := HealthDeps{Runner: fake}
	got := d.unitProps(context.Background(), []string{"a.service", "b.timer", "c.service"})
	assert.Equal(t, "3", got["a.service"]["NRestarts"])
	assert.Equal(t, "inv-a", got["a.service"]["InvocationID"])
	_, hasRestarts := got["b.timer"]["NRestarts"]
	assert.False(t, hasRestarts, "a timer has no NRestarts: nothing must be assigned to it")
	assert.Equal(t, "0", got["c.service"]["NRestarts"])
	assert.Equal(t, "inv-c", got["c.service"]["InvocationID"])
}
