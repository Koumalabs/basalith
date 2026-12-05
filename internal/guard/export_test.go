package guard

import (
	"testing"
	"time"
)

// SetPoll sets the interval and the timeout of the jail wait for the duration of the test.
func SetPoll(t *testing.T, interval, timeout time.Duration) {
	oi, ot := pollInterval, pollTimeout
	pollInterval, pollTimeout = interval, timeout
	t.Cleanup(func() { pollInterval, pollTimeout = oi, ot })
}
