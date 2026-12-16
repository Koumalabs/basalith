package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/basalith/basalith/internal/install"
)

// Screen 2: the 9 steps (mockup 7), the failure (mockup 8) or the cancellation.

type stepStatus int

const (
	stepPending stepStatus = iota
	stepRunning
	stepDone
	stepFailed
)

type stepRow struct {
	status  stepStatus
	detail  string
	elapsed time.Duration
}

type failure struct {
	step  int
	title string
	err   *install.StepError
}

// progressState is the state of the install.
type progressState struct {
	steps   []stepRow
	current int // step in progress (0: none)
	started time.Time
	detail  string
	done    int // steps finished, including those already done

	failure      *failure
	finishedSeen bool
	runDone      bool
	sum          install.Summary
	err          error

	cancelRun context.CancelFunc
	runner    *worker

	showLog bool
	log     []string
}

func (p *progressState) cancel() {
	if p.cancelRun != nil {
		p.cancelRun()
	}
}

// wait waits for the end of Run if it was started.
func (p *progressState) wait() { p.runner.wait() }

// Step labels, from mockup 7, in the order of
// install.StepTitles.
var (
	pendingLabels = []string{
		"Docker",
		"Firewall",
		"TLS certificate",
		"Postgres 18",
		"Pooler (TLS, transaction mode + migrations access) and copy of its log",
		"Protection against password guessing",
		"Nightly backups and monitoring",
		"Console + administrator account",
		"Cache (Valkey, if the module is on)",
	}
	// shortLabels name a step that failed, was canceled or was already done.
	shortLabels = []string{
		"Docker",
		"Firewall",
		"TLS certificate",
		"Postgres 18",
		"Pooler and its log copy",
		"Protection against password guessing",
		"Backups and monitoring",
		"Console and administrator account",
		"Cache",
	}
	// donePrefixes come before the detail of a finished step (empty: the detail
	// already starts with the name of the step).
	donePrefixes = []string{
		"",
		"Firewall: ",
		"TLS certificate ",
		"",
		"Pooler: ",
		"Protection against password guessing: ",
		"Backups ",
		"",
		"Cache: ",
	}
)

const barWidth = 30

func stepCount() int { return len(pendingLabels) }

func (m Model) runningLabel(n int) string {
	if n == 4 {
		l := "Postgres 18: starting and tuning"
		if m.cfg.ramGo != "" {
			l += " for " + m.cfg.ramGo + " GB of memory"
		}
		return l
	}
	return pendingLabels[n-1]
}

func label(table []string, n int) string {
	if n >= 1 && n <= len(table) {
		return table[n-1]
	}
	return install.PrepTitle
}

// startInstall starts Run: the blocking checks have all succeeded.
func (m Model) startInstall() (tea.Model, tea.Cmd) {
	if m.prep.blocked() {
		return m, nil // never install on a blocking check that failed
	}
	m.prep.stop()
	in := m.inputs(true)
	// The model does not keep the password: only Run receives it.
	m.input.password.Reset()
	m.input.confirm.Reset()

	m.phase = phaseInstall
	m.prog.steps = make([]stepRow, stepCount())
	ctx, cancel := context.WithCancel(m.ctx)
	m.prog.cancelRun = cancel
	w := newWorker()
	m.prog.runner = w
	svc := m.cfg.svc
	return m, func() tea.Msg {
		if !w.begin() {
			return nil
		}
		defer w.end()
		sum, err := svc.Run(ctx, in)
		return runMsg{sum, err}
	}
}

// onEvent applies an installer event.
func (m Model) onEvent(e install.Event) Model {
	if e.Kind == install.CheckUpdated {
		return m.onCheck(e)
	}
	if m.phase != phaseInstall && m.phase != phaseCancelling {
		return m
	}
	p := &m.prog
	n := e.Step
	valid := n >= 1 && n <= len(p.steps)
	switch e.Kind {
	case install.StepStarted:
		if valid {
			p.steps[n-1].status = stepRunning
			p.current, p.started, p.detail = n, m.cfg.now(), ""
		}
	case install.StepDetail:
		if n == p.current {
			p.detail = e.Detail
		}
	case install.StepDone:
		if valid {
			p.steps[n-1] = stepRow{status: stepDone, detail: e.Detail, elapsed: e.Elapsed}
			p.done++
		}
		if n == p.current {
			p.current, p.detail = 0, ""
		}
	case install.StepFailed:
		p.failure = &failure{step: n, title: e.Title, err: e.Err}
		if valid {
			p.steps[n-1].status = stepFailed
		}
	case install.Finished:
		p.finishedSeen = true
	}
	return m
}

func (m Model) updateProgress(msg tea.Msg) (tea.Model, tea.Cmd) {
	p := &m.prog
	switch msg := msg.(type) {
	case runMsg:
		p.runDone, p.sum, p.err = true, msg.sum, msg.err
		return m.finish()
	case logMsg:
		p.log = msg.lines
	case logTickMsg:
		if p.showLog && m.cfg.animate {
			return m, tea.Batch(m.readLog(), logTick())
		}
	case tea.KeyPressMsg:
		switch msg.String() {
		case "ctrl+c":
			if m.phase == phaseCancelling {
				m.phase = phaseForced
				return m, tea.Quit
			}
			return m.interrupt()
		case "l":
			p.showLog = !p.showLog
			if p.showLog {
				cmd := m.readLog()
				if m.cfg.animate {
					cmd = tea.Batch(cmd, logTick())
				}
				return m, cmd
			}
		}
	}
	return m, nil
}

func (m Model) readLog() tea.Cmd {
	read := m.cfg.readLog
	return func() tea.Msg { return logMsg{read()} }
}

func logTick() tea.Cmd {
	return tea.Tick(time.Second, func(time.Time) tea.Msg { return logTickMsg{} })
}

// finish moves to the final screen once Run has finished and its last
// events are received (they can arrive after the result of Run).
func (m Model) finish() (Model, tea.Cmd) {
	p := &m.prog
	if !p.runDone || (m.phase != phaseInstall && m.phase != phaseCancelling) {
		return m, nil
	}
	var se *install.StepError
	switch {
	case p.err == nil:
		if !p.finishedSeen && m.cfg.events != nil {
			return m, nil
		}
		m.phase = phaseDone
	case m.phase == phaseCancelling || errors.Is(p.err, context.Canceled) || errors.Is(p.err, context.DeadlineExceeded):
		m.phase = phaseCancelled
	case errors.As(p.err, &se):
		if p.failure == nil {
			if m.cfg.events != nil {
				return m, nil // the StepFailed event is coming
			}
			p.failure = &failure{step: p.current, title: label(shortLabels, p.current), err: se}
		}
		m.phase = phaseFailed
	default:
		p.failure = &failure{step: p.current, err: &install.StepError{Cause: sentence(p.err.Error()), Log: install.LogPath}}
		m.phase = phaseFailed
	}
	return m, tea.Quit
}

// durationLabel writes "38 s" or "2 min 41 s", like the text mode.
func durationLabel(d time.Duration) string {
	s := int(d / time.Second)
	if s < 60 {
		return fmt.Sprintf("%d s", s)
	}
	if s%60 == 0 {
		return fmt.Sprintf("%d min", s/60)
	}
	return fmt.Sprintf("%d min %d s", s/60, s%60)
}

// clock writes the elapsed time of the step in progress: "0:14".
func clock(d time.Duration) string {
	s := int(d / time.Second)
	return fmt.Sprintf("%d:%02d", s/60, s%60)
}

// durationCol is the column where the durations end.
func (m Model) durationCol() int { return m.width - 10 }

// timed returns "sym label ……… duration", the duration aligned to the right.
func (m Model) timed(sym, lbl, dur string, styleLabel func(string) string) string {
	col := m.durationCol()
	lbl = truncate(lbl, col-4-2-width(dur))
	line := "  " + sym + " " + styleLabel(lbl)
	if dur == "" {
		return line
	}
	return padTo(line, col-width(dur)) + m.cfg.styles.dim.Render(dur)
}

func (m Model) doneLine(n int, r stepRow) string {
	st := m.cfg.styles
	sym := st.ok.Render("✓")
	plain := func(s string) string { return s }
	if r.detail == install.DetailAlreadyDone {
		return m.timed(sym, label(shortLabels, n)+": already done", "", plain)
	}
	lbl := donePrefixes[n-1] + r.detail
	if donePrefixes[n-1] == "" {
		lbl = capitalize(r.detail)
	}
	return m.timed(sym, lbl, durationLabel(r.elapsed), plain)
}

// stepLines returns the steps; cancelled marks the interrupted step.
func (m Model) stepLines(cancelled bool) []string {
	st := m.cfg.styles
	p := m.prog
	var lines []string
	for i, r := range p.steps {
		n := i + 1
		switch {
		case r.status == stepDone:
			lines = append(lines, m.doneLine(n, r))
		case r.status == stepRunning && cancelled:
			lines = append(lines, "  "+st.dim.Render("–")+" "+label(shortLabels, n)+": canceled")
		case r.status == stepRunning:
			lines = append(lines, m.timed(m.frame(), m.runningLabel(n), clock(m.cfg.now().Sub(p.started)), func(s string) string { return st.bold.Render(s) }))
			if p.detail != "" {
				lines = append(lines, "      "+st.dim.Render(truncate("│ "+p.detail, m.width-8)))
			}
		default:
			lines = append(lines, "  "+st.dim.Render("○")+" "+pendingLabels[i])
		}
	}
	return lines
}

func (m Model) viewProgress() string {
	st := m.cfg.styles
	p := m.prog
	cancelled := m.phase == phaseCancelling || m.phase == phaseCancelled
	lines := append([]string{m.header("step 2/3 · install"), ""}, m.stepLines(cancelled)...)
	lines = append(lines, "")
	switch m.phase {
	case phaseCancelling:
		return strings.Join(append(lines, "  "+st.running.Render("Canceling…")), "\n")
	case phaseCancelled:
		return strings.Join(append(lines, m.wrapStyled(
			"Canceled: run \"sudo basalith install\" again to resume; the steps already done will not be redone.",
			"  ", "  ", st.running)...), "\n")
	}

	n := p.done
	if p.current > 0 {
		n++
	}
	total := len(p.steps)
	filled := 0
	if total > 0 {
		filled = barWidth * n / total
	}
	key := "[l] show the detailed log"
	if p.showLog {
		key = "[l] hide the log"
	}
	lines = append(lines, "  "+st.ok.Render(strings.Repeat("█", filled))+st.dim.Render(strings.Repeat("░", barWidth-filled))+
		fmt.Sprintf("  %d/%d   ", n, total)+st.dim.Render(key))
	if p.showLog {
		lines = append(lines, "", "  "+st.bold.Render("Detailed log")+"  "+st.dim.Render(install.LogPath))
		for _, l := range p.log {
			lines = append(lines, "    "+st.dim.Render(cut(l, m.width-4)))
		}
	}
	return strings.Join(lines, "\n")
}

func (m Model) viewFailed() string {
	st := m.cfg.styles
	p := m.prog
	lines := []string{m.header("step 2/3 · install"), ""}
	for i, r := range p.steps {
		if r.status == stepDone {
			lines = append(lines, m.doneLine(i+1, r))
		}
	}
	f := p.failure
	if f == nil {
		f = &failure{}
	}
	lines = append(lines, "  "+st.failed.Render("✗")+" "+st.bold.Render(label(shortLabels, f.step)))
	se := f.err
	if se == nil {
		se = &install.StepError{}
	}
	if se.Cause != "" {
		lines = append(lines, m.wrapStyled(se.Cause, "      ", "      ", st.failed)...)
	}
	if se.Fix != "" {
		lines = append(lines, m.wrapStyled("→ "+se.Fix, "      ", "        ", st.running)...)
	}
	log := se.Log
	if log == "" {
		log = install.LogPath
	}
	lines = append(lines, "      "+st.dim.Render("Full log: "+log), "")
	lines = append(lines, m.wrapStyled(install.RelaunchLine(p.done), "  ", "  ", st.dim)...)
	return strings.Join(lines, "\n")
}

// msgForced is displayed after a second Ctrl-C during the cancellation.
const msgForced = "Forced stop: the step in progress may be incomplete. Run \"sudo basalith install\" again."

func (m Model) viewForced() string {
	st := m.cfg.styles
	lines := append([]string{m.header("step 2/3 · install"), ""}, m.stepLines(true)...)
	lines = append(lines, "")
	return strings.Join(append(lines, m.wrapStyled(msgForced, "  ", "  ", st.running)...), "\n")
}
