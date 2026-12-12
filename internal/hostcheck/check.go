// Package hostcheck gathers the checks that run before the install.
// They are read-only: none of them changes the machine.
package hostcheck

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net"
	"regexp"
	"runtime"
	"strconv"
	"time"

	"github.com/shirou/gopsutil/v4/cpu"
	"github.com/shirou/gopsutil/v4/disk"
	"github.com/shirou/gopsutil/v4/mem"

	"github.com/basalith/basalith/internal/system"
)

// Status is the state of a check.
type Status int

const (
	Pending Status = iota
	OK
	Failed
	Skipped
)

func (s Status) String() string {
	switch s {
	case OK:
		return "ok"
	case Failed:
		return "failed"
	case Skipped:
		return "skipped"
	default:
		return "pending"
	}
}

// Result is the result of a check. Detail is the displayed line;
// Fix is the action to take, with the command if possible.
type Result struct {
	ID, Title, Detail, Fix string
	Status                 Status
	Blocking               bool
	// Failures names the failing items (unit, container, database...), as
	// precisely as the check knows how; empty: it does not name them.
	Failures []string
	// Absent: those of Failures that are not installed yet (missing
	// unit file). The reconcile step will install them.
	Absent []string
	// FailureDetails: the message of each item of Failures, in the same
	// order (empty: only Detail exists).
	FailureDetails []string
	// NewChecks: those of Failures that a previous binary did not check (another
	// program on the port of a module). After an update, they are
	// not a regression: the update shows them as a remark, with
	// NewCheckFixes (same order). doctor blocks on them like on the others.
	NewChecks     []string
	NewCheckFixes []string
	// Instances identifies the services found stable ("unit=InvocationID/
	// NRestarts"): two equal readings say that none restarted in the meantime.
	Instances []string
	// CertNotAfter: the end of validity of the certificate presented at the
	// TLS handshake ("tls" result; zero: unknown). Alerts
	// prefer it to the copy on disk, which PgBouncer may not serve.
	CertNotAfter time.Time
	// PostgresPortTaken: Basalith's Postgres port is held by another
	// program ("conflicts" result); the installer asks for another port.
	PostgresPortTaken *TakenPort
}

// Resolver resolves names (net.Resolver fits).
type Resolver interface {
	LookupIP(ctx context.Context, network, host string) ([]net.IP, error)
}

// Host gathers what the checks need. The optional fields
// have a default value for production; the tests replace them.
type Host struct {
	Runner system.Runner
	Files  system.Files
	// Resolver is net.DefaultResolver when it is nil.
	Resolver Resolver
	// Interfaces is net.InterfaceAddrs when it is nil.
	Interfaces func() ([]net.Addr, error)
	// Links returns the interfaces that are up and their addresses
	// (net.Interfaces when it is nil; Interfaces as one unnamed interface
	// when only that one is given).
	Links func() ([]Link, error)
	// Routes returns the IPv4 routing table in the /proc/net/route format
	// (that file when it is nil).
	Routes func() string
	// Resources returns cores, total RAM, free disk under /var/lib and
	// architecture. When it is nil, the machine is measured (gopsutil).
	Resources func() (cores int, ramBytes, freeDiskBytes uint64, arch string, err error)
	// MemAvailable returns the memory available to new programs
	// (MemAvailable of /proc/meminfo). When it is nil, the machine is
	// measured (gopsutil).
	MemAvailable func() (uint64, error)
}

func (h Host) resolver() Resolver {
	if h.Resolver != nil {
		return h.Resolver
	}
	return net.DefaultResolver
}

func (h Host) interfaces() ([]net.Addr, error) {
	if h.Interfaces != nil {
		return h.Interfaces()
	}
	return net.InterfaceAddrs()
}

func (h Host) resources() (int, uint64, uint64, string, error) {
	if h.Resources != nil {
		return h.Resources()
	}
	return defaultResources()
}

func defaultResources() (int, uint64, uint64, string, error) {
	cores, err := cpu.Counts(true)
	if err != nil {
		return 0, 0, 0, "", fmt.Errorf("counting the cores: %w", err)
	}
	vm, err := mem.VirtualMemory()
	if err != nil {
		return 0, 0, 0, "", fmt.Errorf("measuring the RAM: %w", err)
	}
	du, err := disk.Usage("/var/lib")
	if err != nil {
		if du, err = disk.Usage("/"); err != nil {
			return 0, 0, 0, "", fmt.Errorf("measuring the disk: %w", err)
		}
	}
	return cores, vm.Total, du.Free, runtime.GOARCH, nil
}

func ok(id, title, detail string) Result {
	return Result{ID: id, Title: title, Detail: detail, Status: OK}
}

func fail(id, title, detail, fix string) Result {
	return Result{ID: id, Title: title, Detail: detail, Fix: fix, Status: Failed, Blocking: true}
}

const gib = 1 << 30

// formatGo writes a size in GB the en-US way: one decimal below 10,
// decimal point (7.8; 76).
func formatGo(b uint64) string {
	v := math.Round(float64(b)/gib*10) / 10
	if v < 10 {
		return fmt.Sprintf("%.1f", v)
	}
	return fmt.Sprintf("%.0f", v)
}

// Timeouts: each command and each DNS resolution has its own, so that a
// check never stays hung.
var (
	cmdTimeout = 10 * time.Second
	dnsTimeout = 8 * time.Second
)

// timeoutError reports that a command did not answer in time.
type timeoutError struct {
	name    string
	timeout time.Duration
}

func (e *timeoutError) Error() string {
	return fmt.Sprintf("%s is not responding (%d s)", e.name, int(e.timeout.Seconds()))
}

// run runs a command with its own timeout. An overrun gives a
// *timeoutError.
func run(ctx context.Context, r system.Runner, name string, args ...string) (system.Result, error) {
	cctx, cancel := context.WithTimeout(ctx, cmdTimeout)
	defer cancel()
	res, err := r.Run(cctx, system.Cmd{Name: name, Args: args})
	if err != nil && ctx.Err() == nil && cctx.Err() == context.DeadlineExceeded {
		return res, &timeoutError{name: name, timeout: cmdTimeout}
	}
	return res, err
}

func asTimeout(err error) (*timeoutError, bool) {
	var te *timeoutError
	if errors.As(err, &te) {
		return te, true
	}
	return nil, false
}

func timeoutFail(id, title string, te *timeoutError) Result {
	return fail(id, title, te.Error(), "Check that the server is not overloaded, then press Enter.")
}

// formatGoFloor truncates to one decimal instead of rounding: a failure
// message must never display the threshold value.
func formatGoFloor(b uint64) string {
	v := math.Floor(float64(b)/gib*10) / 10
	if v < 10 {
		return fmt.Sprintf("%.1f", v)
	}
	return fmt.Sprintf("%.0f", v)
}

var safeName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.@-]*$`)

// display returns a displayable name: as is if it is safe, quoted otherwise.
func display(name string) string {
	if safeName.MatchString(name) {
		return name
	}
	return strconv.Quote(name)
}
