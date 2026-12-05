// Package hostinfo measures the load of the machine that hosts Basalith.
package hostinfo

import (
	"context"
	"fmt"
	"os"
	"sync"

	"github.com/shirou/gopsutil/v4/cpu"
	"github.com/shirou/gopsutil/v4/disk"
	"github.com/shirou/gopsutil/v4/mem"
)

// Snapshot: processor, memory and disk usage, in percent.
// CPUPercent is nil until there have been two samples.
type Snapshot struct {
	CPUPercent              *float64
	MemPercent, DiskPercent float64
}

// Sampler measures the machine. It is safe for concurrent use.
type Sampler struct {
	diskPath string

	mu      sync.Mutex
	prev    *cpu.TimesStat
	lastCPU float64
}

// NewSampler creates a sampler that measures the disk holding diskPath.
// If diskPath does not exist at the time of Snapshot, the root "/" is measured.
func NewSampler(diskPath string) *Sampler {
	return &Sampler{diskPath: diskPath}
}

// Snapshot returns the current measurements. The CPU is computed by difference with
// the previous call: the first call leaves it nil (not measured), without waiting.
func (s *Sampler) Snapshot(ctx context.Context) (Snapshot, error) {
	cpuPct, err := s.cpuPercent(ctx)
	if err != nil {
		return Snapshot{}, err
	}
	vm, err := mem.VirtualMemoryWithContext(ctx)
	if err != nil {
		return Snapshot{}, fmt.Errorf("measuring the memory: %w", err)
	}
	path := s.diskPath
	if _, err := os.Stat(path); err != nil {
		path = "/"
	}
	du, err := disk.UsageWithContext(ctx, path)
	if err != nil {
		return Snapshot{}, fmt.Errorf("measuring the disk: %w", err)
	}
	return Snapshot{
		CPUPercent:  cpuPct,
		MemPercent:  clamp(vm.UsedPercent),
		DiskPercent: clamp(du.UsedPercent),
	}, nil
}

func (s *Sampler) cpuPercent(ctx context.Context) (*float64, error) {
	times, err := cpu.TimesWithContext(ctx, false)
	if err != nil {
		return nil, fmt.Errorf("measuring the processor: %w", err)
	}
	if len(times) == 0 {
		return nil, fmt.Errorf("measuring the processor: no measurement")
	}
	cur := times[0]

	s.mu.Lock()
	defer s.mu.Unlock()
	prev := s.prev
	s.prev = &cur
	if prev == nil {
		return nil, nil
	}
	s.lastCPU = percent(*prev, cur, s.lastCPU)
	v := s.lastCPU
	return &v, nil
}

// percent: share of busy time between two samples, in percent; last if
// the total time has not advanced.
func percent(prev, cur cpu.TimesStat, last float64) float64 {
	totalDelta := total(cur) - total(prev)
	if totalDelta <= 0 {
		return last
	}
	return clamp((busy(cur) - busy(prev)) / totalDelta * 100)
}

// total: Guest and GuestNice are not added, because User and Nice already
// include them (/proc/stat on Linux).
func total(t cpu.TimesStat) float64 {
	return t.User + t.System + t.Idle + t.Nice + t.Iowait + t.Irq +
		t.Softirq + t.Steal
}

// busy: everything except idle and I/O wait time.
func busy(t cpu.TimesStat) float64 {
	return total(t) - t.Idle - t.Iowait
}

func clamp(v float64) float64 {
	return min(100, max(0, v))
}
