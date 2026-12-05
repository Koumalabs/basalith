package engine

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestOutageLog_SpacesWarnings(t *testing.T) {
	now := time.Date(2026, 11, 17, 10, 0, 0, 0, time.UTC)
	o := NewOutageLog(5*time.Minute, func() time.Time { return now })
	step := func(d time.Duration, ok bool) OutageEvent { now = now.Add(d); return o.Observe(ok) }

	assert.Equal(t, OutageNone, step(0, true), "reachable: nothing")
	assert.Equal(t, OutageDown, step(10*time.Second, false), "went unreachable")
	assert.Equal(t, OutageNone, step(10*time.Second, false))
	assert.Equal(t, OutageNone, step(4*time.Minute, false))
	assert.Equal(t, OutageStill, step(50*time.Second, false), "5 min after the first line")
	assert.Equal(t, OutageNone, step(10*time.Second, false))
	assert.Equal(t, OutageUp, step(10*time.Second, true), "retour")
	assert.Equal(t, OutageNone, step(10*time.Second, true))
	assert.Equal(t, OutageDown, step(10*time.Second, false), "new outage: reported right away")
}
