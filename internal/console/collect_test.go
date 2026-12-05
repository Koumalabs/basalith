package console

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRunWithRetry_RetriesUntilOpen(t *testing.T) {
	var buf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&buf, nil))
	var waits []time.Duration
	sleep := func(_ context.Context, d time.Duration) bool { waits = append(waits, d); return true }
	calls, ran, closed := 0, false, false
	open := func(context.Context) (func(context.Context), func(), error) {
		calls++
		if calls <= 7 {
			return nil, nil, errors.New("connection postgres://u:s3cret@127.0.0.1/db refused")
		}
		return func(context.Context) { ran = true }, func() { closed = true }, nil
	}
	err := runWithRetry(context.Background(), log, []string{"s3cret"}, time.Second, 30*time.Second, sleep, open)
	require.NoError(t, err)
	assert.Equal(t, 8, calls)
	assert.True(t, ran)
	assert.True(t, closed)
	s := time.Second
	assert.Equal(t, []time.Duration{s, 2 * s, 4 * s, 8 * s, 16 * s, 30 * s, 30 * s}, waits)
	assert.Equal(t, 7, bytes.Count(buf.Bytes(), []byte("\n")), "one line per failure")
	assert.NotContains(t, buf.String(), "s3cret")
}

func TestRunWithRetry_CancelledDuringWait(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	calls := 0
	sleep := func(ctx context.Context, _ time.Duration) bool { cancel(); <-ctx.Done(); return false }
	open := func(context.Context) (func(context.Context), func(), error) {
		calls++
		return nil, nil, errors.New("not ready")
	}
	err := runWithRetry(ctx, slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)), nil, time.Second, 30*time.Second, sleep, open)
	require.NoError(t, err)
	assert.Equal(t, 1, calls)
}
