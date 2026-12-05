package poolersetup

import (
	"context"
	"time"
)

// SetReadyTiming shortens the port wait; the returned function restores the values.
func SetReadyTiming(timeout, interval time.Duration) (restore func()) {
	ot, oi := readyTimeout, readyInterval
	readyTimeout, readyInterval = timeout, interval
	return func() { readyTimeout, readyInterval = ot, oi }
}

// SetReload replaces sending RELOAD; the returned function restores the original.
func SetReload(fn func(ctx context.Context, adminDSN string) error) (restore func()) {
	o := reloadFn
	reloadFn = fn
	return func() { reloadFn = o }
}

var FSFailure = fsFailure

// SetTLSCheck replaces the TLS check; the returned function restores the original.
func SetTLSCheck(fn func(ctx context.Context, port int) error) (restore func()) {
	o := tlsCheckFn
	tlsCheckFn = fn
	return func() { tlsCheckFn = o }
}

var CheckTLS = checkTLS
var ListenPortOf = listenPortOf

// SetShowConfig replaces SHOW CONFIG; the returned function restores the original.
func SetShowConfig(fn func(ctx context.Context, adminDSN string) (map[string]string, error)) (restore func()) {
	o := showConfigFn
	showConfigFn = fn
	return func() { showConfigFn = o }
}

// Validate exposes Config.validate to the tests.
func (c Config) Validate() error { return c.validate() }

// ImageShape: the docker format compared by sameImage.
const ImageShape = imageShape

// SetPauseAt replaces the console pause used by Pauser.
func SetPauseAt(fn func(ctx context.Context, adminDSN string) (func(context.Context) error, error)) (restore func()) {
	old := pauseAtFn
	pauseAtFn = fn
	return func() { pauseAtFn = old }
}

// SetPauseTimeout shortens the pause limit.
func SetPauseTimeout(d time.Duration) (restore func()) {
	old := pauseTimeout
	pauseTimeout = d
	return func() { pauseTimeout = old }
}

// SetResume replaces sending RESUME after RELOAD.
func SetResume(fn func(ctx context.Context, adminDSN string) error) (restore func()) {
	old := resumeFn
	resumeFn = fn
	return func() { resumeFn = old }
}
