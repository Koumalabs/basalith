package engine

import (
	"sync"
	"time"
)

// OutageEvent: what an observation of OutageLog asks to log.
type OutageEvent int

const (
	OutageNone  OutageEvent = iota // nothing to say
	OutageDown                     // went from reachable to unreachable
	OutageStill                    // still unreachable, every has elapsed since the last line
	OutageUp                       // reachable again
)

// OutageLog spaces out the log lines of an outage read on every request
// (the pool page reads every 10 s): one line when it goes
// unreachable, then at most one per every period while it lasts, and one
// on return. Safe for concurrent use.
type OutageLog struct {
	every time.Duration
	now   func() time.Time

	mu   sync.Mutex
	down bool
	last time.Time
}

// NewOutageLog: now nil means time.Now.
func NewOutageLog(every time.Duration, now func() time.Time) *OutageLog {
	if now == nil {
		now = time.Now
	}
	return &OutageLog{every: every, now: now}
}

// Observe records a reading (ok: the source answered).
func (o *OutageLog) Observe(ok bool) OutageEvent {
	o.mu.Lock()
	defer o.mu.Unlock()
	t := o.now()
	switch {
	case ok && o.down:
		o.down = false
		return OutageUp
	case ok:
		return OutageNone
	case !o.down:
		o.down, o.last = true, t
		return OutageDown
	case t.Sub(o.last) >= o.every:
		o.last = t
		return OutageStill
	}
	return OutageNone
}
