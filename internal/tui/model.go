// Package tui is the full-screen interface of "basalith install": the
// input, the checks, the 9 steps, then the summary (mockups 6
// to 9). The model is pure (Update and View); Run wires it to a terminal.
package tui

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"charm.land/bubbles/v2/spinner"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/basalith/basalith/internal/hostcheck"
	"github.com/basalith/basalith/internal/install"
	"github.com/basalith/basalith/internal/modules"
)

// Errors returned by Run; the screen has already explained everything.
var (
	// ErrAborted: the user quit before the install; nothing was
	// changed.
	ErrAborted = errors.New("install abandoned before it started")
	// ErrCancelled: Ctrl-C during the install.
	ErrCancelled = errors.New("install canceled")
	// ErrFailed: a step failed.
	ErrFailed = errors.New("install failed")
)

// service is what the interface asks of the installer (*install.Installer).
type service interface {
	Checks(ctx context.Context, in install.Inputs) []hostcheck.Result
	Recheck(ctx context.Context, in install.Inputs, prev []hostcheck.Result) []hostcheck.Result
	Run(ctx context.Context, in install.Inputs) (install.Summary, error)
	// Preview says the settings that the choices change in basalith.conf.
	Preview(in install.Inputs) (install.Preview, error)
	// KeepCandidates lists the ports that stay open when the table starts
	// filtering: a list of checked boxes.
	KeepCandidates(ctx context.Context, in install.Inputs) ([]install.Keep, error)
	// Reserved lists the programs listening on the Postgres or console
	// port (reported, closed without a question) and the ports published
	// by Docker.
	Reserved(ctx context.Context, in install.Inputs) ([]install.Reserved, error)
}

// config is what the model needs; Run fills it in, and so do the tests.
type config struct {
	svc service
	// events are the installer's events (nil: none).
	events <-chan install.Event
	// defaults: options and choices kept from an install that was started.
	defaults install.Inputs
	// modules: the modules checked at the start, those of the merged settings
	// (basalith.conf and options); done: the number of steps done.
	modules modules.Set
	done    int
	// askTailscale: the question is asked (Tailscale detected, no option).
	askTailscale bool
	// tsDefault is the default answer: the choice kept on resume,
	// otherwise yes.
	tsDefault bool
	tsIP      string
	// askReboot: the automatic restart question is asked (new install,
	// no option), once the updates module is checked.
	askReboot bool
	// publicIP is the address displayed in the DNS instruction.
	publicIP string
	// detectedIP prefills the IP field (install.Installer.DetectedIP:
	// public first, otherwise private); otherIPs are the other private
	// addresses of this server, named in the hint.
	detectedIP string
	otherIPs   []string
	// ramGo is the memory Postgres is sized from, displayed during the
	// Postgres step ("7.8").
	ramGo string
	// probe listens on the pooler port (install.PoolerProbe). local: the
	// server is installed on a private address, a connection from the local
	// network or VPN counts; otherwise only one from the Internet.
	probe func(ctx context.Context, port int, local bool) (net.IP, error)
	// readLog returns the last lines of the log.
	readLog func() []string
	now     func() time.Time
	styles  styles
	spinner spinner.Spinner
	// animate runs the spinner and refreshes the log; false in
	// the tests, where no command is waiting.
	animate bool
}

type phase int

const (
	phaseInput phase = iota
	phaseChecks
	phaseInstall
	phaseCancelling
	phaseCancelled
	phaseFailed
	phaseDone
	phaseAborted
	// phaseForced: second Ctrl-C during the cancellation; we quit without
	// waiting for the end of Run.
	phaseForced
)

// Model is the state of the interface.
type Model struct {
	cfg   config
	ctx   context.Context
	width int
	phase phase
	spin  spinner.Model

	input inputState
	prep  prepState
	prog  progressState
}

// Messages internes.
type (
	checksMsg struct{ results []hostcheck.Result }
	probeMsg  struct {
		ip  net.IP
		err error
	}
	eventMsg install.Event
	runMsg   struct {
		sum install.Summary
		err error
	}
	logMsg     struct{ lines []string }
	logTickMsg struct{}
	ctxDoneMsg struct{}
)

const defaultWidth = 80

func newModel(ctx context.Context, cfg config) Model {
	if cfg.now == nil {
		cfg.now = time.Now
	}
	if cfg.readLog == nil {
		cfg.readLog = func() []string { return nil }
	}
	if len(cfg.spinner.Frames) == 0 {
		cfg.spinner = spinner.MiniDot
	}
	m := Model{cfg: cfg, ctx: ctx, width: defaultWidth, spin: spinner.New(spinner.WithSpinner(cfg.spinner))}
	m.input = newInputState(cfg)
	return m
}

// Init starts the cursor, the spinner and the reading of the events.
func (m Model) Init() tea.Cmd {
	var cmds []tea.Cmd
	if m.cfg.animate {
		cmds = append(cmds, m.spin.Tick, textinput.Blink)
	}
	if m.cfg.events != nil {
		cmds = append(cmds, waitEvent(m.cfg.events))
	}
	return tea.Batch(cmds...)
}

func waitEvent(ch <-chan install.Event) tea.Cmd {
	return func() tea.Msg {
		e, ok := <-ch
		if !ok {
			return nil
		}
		return eventMsg(e)
	}
}

// Update handles a message.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = min(max(msg.Width, 60), 100)
		return m, nil
	case spinner.TickMsg:
		var cmd tea.Cmd
		m.spin, cmd = m.spin.Update(msg)
		return m, cmd
	case eventMsg:
		m = m.onEvent(install.Event(msg))
		var cmd tea.Cmd
		if m.cfg.events != nil {
			cmd = waitEvent(m.cfg.events)
		}
		m, fin := m.finish()
		return m, tea.Batch(cmd, fin)
	case ctxDoneMsg:
		return m.interrupt()
	}

	switch m.phase {
	case phaseInput:
		return m.updateInput(msg)
	case phaseChecks:
		return m.updateChecks(msg)
	case phaseInstall, phaseCancelling:
		return m.updateProgress(msg)
	}
	return m, nil
}

// interrupt: Ctrl-C, or the canceled context (SIGTERM). Before the install,
// we quit without touching anything; during it, we cancel and wait for Run to end.
func (m Model) interrupt() (tea.Model, tea.Cmd) {
	switch m.phase {
	case phaseInput, phaseChecks:
		m.prep.stop()
		m.phase = phaseAborted
		return m, tea.Quit
	case phaseInstall:
		m.prog.cancel()
		m.phase = phaseCancelling
	}
	return m, nil
}

// View returns the current screen, full screen.
func (m Model) View() tea.View {
	v := tea.NewView(m.render())
	v.AltScreen = true
	v.Cursor = m.inputCursor()
	return v
}

func (m Model) render() string {
	switch m.phase {
	case phaseInput:
		return m.viewInput()
	case phaseChecks:
		return m.viewChecks()
	case phaseFailed:
		return m.viewFailed()
	case phaseDone:
		return m.viewDone()
	case phaseAborted:
		return ""
	case phaseForced:
		return m.viewForced()
	}
	return m.viewProgress()
}

// header: the title on the left, the step on the right, over the whole width.
func (m Model) header(right string) string {
	s := m.cfg.styles
	left := "basalith · install"
	return s.bold.Render(left) + strings.Repeat(" ", max(1, m.width-width(left)-width(right))) + s.dim.Render(right)
}

// frame is the spinner image (frozen in the tests).
func (m Model) frame() string { return m.cfg.styles.running.Render(m.spin.View()) }

// Run starts the interface on the terminal. defaults comes from the options;
// tailscale is nil without an option, otherwise the choice of --tailscale or
// --no-tailscale. The final screen (done, failure or cancellation) stays displayed
// after leaving the full screen.
func Run(ctx context.Context, inst *install.Installer, defaults install.Inputs, tailscale *bool) error {
	cfg, err := prepareConfig(ctx, inst, defaults, tailscale)
	if err != nil {
		return err
	}
	return runModel(ctx, newModel(ctx, cfg), stdout, nil, programOptions...)
}

// A check did not return within prepWaitTimeout. The
// checks change nothing; the install, if it started, does.
const (
	msgPrepStuck         = "A check did not stop in time: nothing was changed."
	msgPrepStuckAfterRun = "A check did not stop in time."
)

// prepWaitTimeout bounds the wait for the checks at exit: lego does not
// take a context to read the ACME directory. The tests shorten it.
var prepWaitTimeout = 10 * time.Second

// Replaced by the tests: the output of the final screen and the program
// options (full-screen input and output).
var (
	stdout         io.Writer = os.Stdout
	programOptions []tea.ProgramOption
)

// runModel runs the program, waits for the goroutines still
// running (checks, pooler listener, Run), then prints the final screen.
// onStart, if given, receives the started program (tests).
func runModel(ctx context.Context, m Model, out io.Writer, onStart func(*tea.Program), opts ...tea.ProgramOption) error {
	p := tea.NewProgram(m, append([]tea.ProgramOption{tea.WithoutSignalHandler()}, opts...)...)
	stop := context.AfterFunc(ctx, func() { p.Send(ctxDoneMsg{}) })
	defer stop()
	if onStart != nil {
		go onStart(p)
	}
	final, err := p.Run()
	fm, ok := final.(Model)
	if !ok {
		return err
	}
	// The checks and the pooler listener are canceled then waited for:
	// the port 80 test thus removes its temporary directory. Run too,
	// except after a forced stop. The wait for the checks is bounded.
	fm.prep.stop()
	if !fm.prep.waitWithin(prepWaitTimeout) {
		msg := msgPrepStuck
		if fm.prog.runner != nil {
			msg = msgPrepStuckAfterRun
		}
		_, _ = fmt.Fprintln(out, msg)
	}
	fm.prog.cancel()
	if fm.phase != phaseForced {
		fm.prog.wait()
	}
	if err != nil {
		return err
	}

	switch fm.phase {
	case phaseAborted:
		return ErrAborted
	case phaseDone, phaseFailed, phaseCancelled, phaseForced:
		_, _ = lipgloss.Fprintln(out, fm.render())
	}
	switch fm.phase {
	case phaseDone:
		return nil
	case phaseFailed:
		return ErrFailed
	}
	return ErrCancelled
}

// worker tracks a goroutine started by a command: wait waits for it if it
// started, and keeps it from starting otherwise (the program may end
// before having started a command).
type worker struct {
	mu                 sync.Mutex
	started, abandoned bool
	done               chan struct{}
}

func newWorker() *worker { return &worker{done: make(chan struct{})} }

// begin says whether the goroutine can work; if so, it calls end at the
// end.
func (w *worker) begin() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.abandoned {
		return false
	}
	w.started = true
	return true
}

func (w *worker) end() { close(w.done) }

func (w *worker) wait() {
	if w == nil {
		return
	}
	w.mu.Lock()
	if !w.started {
		w.abandoned = true
		w.mu.Unlock()
		return
	}
	w.mu.Unlock()
	<-w.done
}

// prepareConfig reads the install that was started and Tailscale, and wires the
// installer's events to the interface.
func prepareConfig(ctx context.Context, inst *install.Installer, defaults install.Inputs, tailscale *bool) (config, error) {
	events := make(chan install.Event)
	inst.Events = events

	saved, done, err := inst.Saved()
	if err != nil {
		return config{}, err
	}
	in := withSaved(defaults, saved)
	if err := validPort(in.PoolerPort); err != nil {
		return config{}, err
	}

	tsIP, _, tsOK := inst.Tailscale(ctx)
	cfg := config{svc: inst, events: events, tsIP: tsIP, now: time.Now, animate: true}
	switch {
	case tailscale != nil && *tailscale && !tsOK:
		return config{}, errors.New("Tailscale is not running on this server: run \"sudo tailscale up\", or run again without --tailscale")
	case tailscale != nil:
		in.UseTailscale = *tailscale
	default:
		in.UseTailscale = false
		cfg.askTailscale = tsOK
		// Resume: the choice kept, like the text mode; otherwise yes.
		cfg.tsDefault = done == 0 || saved.UseTailscale
	}
	cfg.done = done
	// Automatic restarts: asked on a new install without an option; a
	// re-install keeps the value of basalith.conf.
	cfg.askReboot = in.AutoReboot == nil && done == 0
	cfg.modules = startModules(inst, &in)
	cfg.defaults = in
	cfg.ramGo, _ = inst.RAMGo()
	cfg.publicIP = publicIP(inst.Host)
	cfg.detectedIP = inst.DetectedIP()
	for _, ip := range inst.Host.PrivateIPs() {
		if s := ip.String(); s != cfg.detectedIP {
			cfg.otherIPs = append(cfg.otherIPs, s)
		}
	}
	cfg.probe = func(ctx context.Context, port int, local bool) (net.IP, error) {
		var accept func(net.IP) bool
		if local {
			accept = hostcheck.IsReachableIP
		}
		return install.PoolerProbe(ctx, port, accept)
	}
	logPath := filepath.Join(inst.Files.Root, install.LogPath)
	cfg.readLog = func() []string { return tail(logPath, logLines) }
	cfg.styles = newStyles(os.Getenv("NO_COLOR") == "")
	return cfg, nil
}

// startModules returns the modules checked at the start: those of the merged
// settings, and completes in with the provided certificate of the file. An
// invalid file: the defaults minus the --without options; the error will be said
// once the modules are validated.
func startModules(inst *install.Installer, in *install.Inputs) modules.Set {
	p, err := inst.Preview(*in)
	if err != nil || p.Settings.Modules == nil {
		set := modules.Defaults()
		for _, n := range in.With {
			set[n] = true
		}
		for _, n := range in.Without {
			set[n] = false
		}
		return set
	}
	if in.CertFile == "" {
		in.CertFile = p.Settings.TLSCertFile
	}
	if in.KeyFile == "" {
		in.KeyFile = p.Settings.TLSKeyFile
	}
	return p.Settings.Modules
}

// withSaved completes the options with the choices read from basalith.conf,
// like the text mode. The pooler port not given (0) is the one of the file,
// otherwise the default one: the interface displays it.
func withSaved(in, saved install.Inputs) install.Inputs {
	if in.Domain == "" && in.IP == "" {
		in.Domain = saved.Domain
	}
	if in.Email == "" {
		in.Email = saved.Email
		in.AdminEmail = saved.AdminEmail
	}
	if in.PoolerPort == 0 {
		in.PoolerPort = saved.PoolerPort
	}
	if in.PoolerPort == 0 {
		in.PoolerPort = install.DefaultPoolerPort
	}
	return in
}

// validPort refuses an invalid pooler port before opening the interface (it
// comes from an option or the file, not from the input). Ports that
// conflict with each other are refused by the installer (merged settings).
func validPort(port int) error {
	err := install.Inputs{Domain: "db.example.com", Email: "a@example.com",
		AdminPassword: strings.Repeat("x", 12), PoolerPort: port}.Validate()
	return err
}

// publicIP is the server's public IPv4 for the DNS instruction.
func publicIP(h hostcheck.Host) string {
	ifaces := h.Interfaces
	if ifaces == nil {
		ifaces = net.InterfaceAddrs
	}
	if addrs, err := ifaces(); err == nil {
		for _, ip := range hostcheck.PublicIPs(addrs) {
			if ip.To4() != nil {
				return ip.String()
			}
		}
	}
	return "<public IP of your server>"
}

// logLines is the number of log lines displayed by [l].
const logLines = 20

// tail returns the last n lines of the file (64 KiB read at most).
func tail(path string, n int) []string {
	f, err := os.Open(path)
	if err != nil {
		return []string{fmt.Sprintf("(log unreadable: %v)", err)}
	}
	defer f.Close()
	const maxRead = 64 << 10
	if st, err := f.Stat(); err == nil && st.Size() > maxRead {
		_, _ = f.Seek(-maxRead, io.SeekEnd)
	}
	var lines []string
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64<<10), maxRead)
	for sc.Scan() {
		lines = append(lines, sc.Text())
	}
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return lines
}
