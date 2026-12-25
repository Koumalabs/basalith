package cachesetup

import (
	"context"
	"time"
)

func SetTiming(timeout, interval time.Duration) (restore func()) {
	t, i, l := readyTimeout, readyInterval, loadTimeout
	readyTimeout, readyInterval, loadTimeout = timeout, interval, timeout
	return func() { readyTimeout, readyInterval, loadTimeout = t, i, l }
}

const (
	KeysDir  = keysDir
	KeysPart = keysPart
)

func SetLoadTimeout(d time.Duration) (restore func()) {
	l := loadTimeout
	loadTimeout = d
	return func() { loadTimeout = l }
}

func SetLookup(fn func(user, group string) (int, int, error)) (restore func()) {
	old := lookupFn
	lookupFn = func(owner, group string) (int, int, error) {
		if owner == "" {
			return -1, 992, nil
		}
		return fn(owner, group)
	}
	return func() { lookupFn = old }
}

func SetDial(fn func(ctx context.Context, socket, pw string) (Admin, error)) (restore func()) {
	old := dialFn
	dialFn = fn
	return func() { dialFn = old }
}

func SetBootstrap(fn func(ctx context.Context, socket, pw string) error) (restore func()) {
	old := bootstrapFn
	bootstrapFn = fn
	return func() { bootstrapFn = old }
}

func SetPins(p []string) (restore func()) {
	old := Pins
	Pins = p
	return func() { Pins = old }
}
