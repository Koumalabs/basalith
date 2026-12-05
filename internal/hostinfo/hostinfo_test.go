package hostinfo

import (
	"context"
	"testing"

	"github.com/shirou/gopsutil/v4/cpu"
	"github.com/stretchr/testify/require"
)

func inRange(t *testing.T, name string, v float64) {
	t.Helper()
	require.GreaterOrEqual(t, v, 0.0, name)
	require.LessOrEqual(t, v, 100.0, name)
}

func TestSampler(t *testing.T) {
	s := NewSampler("/")
	ctx := context.Background()

	first, err := s.Snapshot(ctx)
	require.NoError(t, err)
	require.Nil(t, first.CPUPercent, "the first call has no previous sample: no measurement, not 0")
	inRange(t, "mem", first.MemPercent)
	inRange(t, "disk", first.DiskPercent)

	second, err := s.Snapshot(ctx)
	require.NoError(t, err)
	require.NotNil(t, second.CPUPercent)
	inRange(t, "cpu", *second.CPUPercent)
	inRange(t, "mem", second.MemPercent)
	inRange(t, "disk", second.DiskPercent)
}

func TestSampler_MissingDiskPathFallsBackToRoot(t *testing.T) {
	s := NewSampler("/path/that/does/not/exist")
	snap, err := s.Snapshot(context.Background())
	require.NoError(t, err)
	inRange(t, "disk", snap.DiskPercent)
}

func TestSampler_Concurrent(t *testing.T) {
	s := NewSampler("/")
	done := make(chan error, 8)
	for range 8 {
		go func() { _, err := s.Snapshot(context.Background()); done <- err }()
	}
	for range 8 {
		require.NoError(t, <-done)
	}
}

func TestPercent(t *testing.T) {
	zero := cpu.TimesStat{}
	// Guest time is already included in user: it does not count twice.
	require.InDelta(t, 50.0, percent(zero, cpu.TimesStat{User: 100, Guest: 50, Idle: 100}, 7), 1e-9)
	require.Zero(t, percent(zero, cpu.TimesStat{Idle: 100}, 7))
	require.Equal(t, 7.0, percent(zero, zero, 7))
	require.Equal(t, 7.0, percent(cpu.TimesStat{User: 10}, cpu.TimesStat{User: 5}, 7))
	require.Equal(t, 100.0, percent(zero, cpu.TimesStat{User: 100}, 0))
	// Counter that goes backwards on the busy part: bounded to 0.
	require.Zero(t, percent(cpu.TimesStat{User: 100}, cpu.TimesStat{User: 50, Idle: 100}, 7))
}
