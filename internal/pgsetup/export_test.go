package pgsetup

import "time"

// SetReadyTiming shortens the Postgres wait; the returned function restores the values.
func SetReadyTiming(timeout, interval time.Duration) (restore func()) {
	ot, oi := readyTimeout, readyInterval
	readyTimeout, readyInterval = timeout, interval
	return func() { readyTimeout, readyInterval = ot, oi }
}

var (
	InitdbEnv = initdbEnv
	FSFailure = fsFailure
)

// ReadyTiming returns the current wait times.
func ReadyTiming() (timeout, interval time.Duration) { return readyTimeout, readyInterval }

// SetMaxReadyTimeout shortens the SetMaxConnections wait; the returned function restores the value.
func SetMaxReadyTimeout(d time.Duration) (restore func()) {
	o := maxReadyTimeout
	maxReadyTimeout = d
	return func() { maxReadyTimeout = o }
}

// MaxReadyTimeout returns the current SetMaxConnections timeout.
func MaxReadyTimeout() time.Duration { return maxReadyTimeout }

var ConfIs = confIs
