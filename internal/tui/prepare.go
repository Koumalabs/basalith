package tui

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"net"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/basalith/basalith/internal/auth"
	bconfig "github.com/basalith/basalith/internal/config"
	"github.com/basalith/basalith/internal/firewall"
	"github.com/basalith/basalith/internal/hostcheck"
	"github.com/basalith/basalith/internal/install"
	"github.com/basalith/basalith/internal/modules"
)

// Screen 1: the input, then the instructions and the checks (mockup 6).

type field int

// The fields, in the order of the input. Tailscale is asked only if it
// is detected, the automatic restarts only on a new install with the updates
// module checked, the certificate only without the certificate module, the password
// only if install.NeedsPassword asks for it.
const (
	fieldDomain field = iota
	fieldIP
	fieldEmail
	fieldTailscale
	fieldModules
	fieldReboot
	fieldCert
	fieldKey
	fieldPassword
	fieldConfirm
	// fieldNone: the input is finished, no field is active anymore.
	fieldNone
)

const minPasswordRunes = auth.MinPasswordRunes

// Input messages; the password ones are those of "basalith admin
// create".
const (
	msgTooShort = "Password too short: 12 characters minimum."
	msgMismatch = "The two passwords do not match."
	msgNoCert   = "Give the path of the full certificate."
	msgNoKey    = "Give the path of the key."
	// msgAlerts: alerts need a channel, set up after
	// the install.
	msgAlerts = "Set up a channel first: sudo basalith alerts configure telegram, then sudo basalith module enable alerts"
	// msgAlertsOn: alerts that are already on (resume) cannot be unchecked
	// here either.
	msgAlertsOn = "Alerts are on: to turn them off, sudo basalith module disable alerts"
	// msgNotAbsolute, msgKeyNotAbsolute: like basalith.conf, the paths
	// of the certificate and its key are absolute; one example per field.
	msgNotAbsolute    = "Give an absolute path, for example /etc/letsencrypt/live/db.example.com/fullchain.pem."
	msgKeyNotAbsolute = "Give an absolute path, for example /etc/letsencrypt/live/db.example.com/privkey.pem."
	// msgCertRefused: Preview refuses the provided certificate (and accepts the
	// same choices without it).
	msgCertRefused = "This certificate is not accepted: check the two paths."
)

// The automatic restart question, asked after the modules.
const (
	rebootQuestion = "Restart the server by itself at night when Ubuntu asks for it?"
	rebootHint     = "No: Basalith tells you when Ubuntu asks for a restart, and you choose the time. To change it later: sudo basalith updates auto-reboot on"
)

// inputState is the input. The password lives only in the two fields,
// cleared when the install starts; it is never displayed.
type inputState struct {
	field                                           field
	domain, ip, email, cert, key, password, confirm textinput.Model
	useTailscale                                    bool
	// autoReboot: the answer to the automatic restart question.
	autoReboot bool
	// modules says which modules are checked; cursor is the chosen line
	// in the list (order of modules.All).
	modules modules.Set
	cursor  int
	// preview: Preview of the choices, made once the modules (and the
	// certificate) are validated; needPassword: install.NeedsPassword on its
	// settings.
	preview      install.Preview
	needPassword bool
	// err is an input error; notice, an information (alerts).
	err, notice string
	// postgresPort is the answer to the question asked when the Postgres
	// port is taken (checks screen); portErr, its refusal.
	postgresPort textinput.Model
	portErr      string
}

func newInputState(cfg config) inputState {
	text := func(value, placeholder string) textinput.Model {
		ti := textinput.New()
		ti.Prompt = ""
		// The real terminal cursor (View.Cursor): no ANSI sequence
		// in the text, and nothing but the chosen style (NO_COLOR).
		ti.SetVirtualCursor(false)
		state := textinput.StyleState{Placeholder: cfg.styles.dim}
		ti.SetStyles(textinput.Styles{Focused: state, Blurred: state,
			Cursor: textinput.CursorStyle{Shape: tea.CursorBar, Blink: true}})
		ti.Placeholder = placeholder
		ti.CharLimit = 253
		ti.SetValue(value)
		return ti
	}
	path := func(value, placeholder string) textinput.Model {
		ti := text("", placeholder)
		ti.CharLimit = 4096
		ti.SetValue(value)
		return ti
	}
	secret := func() textinput.Model {
		ti := text("", "")
		ti.EchoMode = textinput.EchoPassword
		ti.EchoCharacter = '•'
		ti.CharLimit = 256
		return ti
	}
	set := maps.Clone(cfg.modules)
	if set == nil {
		set = modules.Defaults()
	}
	// A saved IP-mode host or an --ip fills the IP field; with none, the one
	// detected on this server.
	domain, ip := cfg.defaults.Domain, cfg.defaults.IP
	if install.IsIPHost(domain) {
		domain, ip = "", domain
	}
	if ip == "" && domain == "" && net.ParseIP(cfg.detectedIP) != nil {
		ip = cfg.detectedIP
	}
	s := inputState{
		domain:       text(domain, "db.example.com"),
		ip:           text(ip, "203.0.113.5"),
		email:        text(cfg.defaults.Email, "you@example.com"),
		cert:         path(cfg.defaults.CertFile, "/etc/letsencrypt/live/db.example.com/fullchain.pem"),
		key:          path(cfg.defaults.KeyFile, "/etc/letsencrypt/live/db.example.com/privkey.pem"),
		password:     secret(),
		confirm:      secret(),
		postgresPort: text("", ""),
		modules:      set,
	}
	s.postgresPort.CharLimit = 5
	s.domain.Focus()
	return s
}

// textField is the input field of f; nil for Tailscale, the modules and
// fieldNone.
func (s *inputState) textField(f field) *textinput.Model {
	switch f {
	case fieldDomain:
		return &s.domain
	case fieldIP:
		return &s.ip
	case fieldEmail:
		return &s.email
	case fieldCert:
		return &s.cert
	case fieldKey:
		return &s.key
	case fieldPassword:
		return &s.password
	case fieldConfirm:
		return &s.confirm
	}
	return nil
}

func (s *inputState) current() *textinput.Model { return s.textField(s.field) }

func (s *inputState) focus(f field) tea.Cmd {
	if c := s.current(); c != nil {
		c.Blur()
	}
	s.field = f
	if c := s.current(); c != nil {
		return c.Focus()
	}
	return nil
}

// inputs returns the choices entered; the password only if withPassword.
// Each module that the list allows to change is given: checked in With
// (turns it back on if it is off in basalith.conf), unchecked in Without.
func (m Model) inputs(withPassword bool) install.Inputs {
	s := m.input
	in := m.cfg.defaults
	in.Domain = strings.TrimSpace(s.domain.Value())
	in.IP = ""
	if in.Domain == "" {
		in.IP = strings.TrimSpace(s.ip.Value())
	}
	in.Email = strings.TrimSpace(s.email.Value())
	if in.Email != strings.TrimSpace(m.cfg.defaults.Email) {
		// New email: the administrator account follows it.
		in.AdminEmail = ""
	}
	in.With, in.Without = nil, nil
	for _, n := range modules.All() {
		switch {
		case n == modules.Alerts:
			// Not in the list: only what the options say about it.
			if slices.Contains(m.cfg.defaults.Without, n) {
				in.Without = append(in.Without, n)
			}
		case s.modules.On(n):
			in.With = append(in.With, n)
		default:
			in.Without = append(in.Without, n)
		}
	}
	if !s.modules.On(modules.Certificate) {
		in.CertFile = strings.TrimSpace(s.cert.Value())
		in.KeyFile = strings.TrimSpace(s.key.Value())
	}
	in.AdminPassword = ""
	if withPassword {
		in.AdminPassword = s.password.Value()
	}
	if m.cfg.askTailscale {
		in.UseTailscale = s.useTailscale
	}
	if m.asksReboot() {
		v := s.autoReboot
		in.AutoReboot = &v
	}
	// Like the text mode: the unchecked ports are closed, the installer
	// keeps the others.
	in.ClosePorts = m.prep.closePorts()
	return in
}

// validate checks the fields entered so far with install.Inputs.Validate;
// the fields to come receive a valid value.
func (m Model) validate() error {
	in := m.inputs(false)
	if m.input.field == fieldDomain || m.input.field == fieldIP {
		in.Email, in.AdminEmail = "you@example.com", ""
	}
	in.AdminPassword = strings.Repeat("x", minPasswordRunes)
	return in.Validate()
}

func (m Model) updateInput(msg tea.Msg) (tea.Model, tea.Cmd) {
	s := &m.input
	key, isKey := msg.(tea.KeyPressMsg)
	if isKey && key.String() == "ctrl+c" {
		return m.interrupt()
	}
	switch s.field {
	case fieldTailscale:
		if !isKey {
			return m, nil
		}
		switch key.String() {
		case "enter":
			s.useTailscale = m.cfg.tsDefault
		case "y", "Y":
			s.useTailscale = true
		case "n", "N":
			s.useTailscale = false
		default:
			return m, nil
		}
		return m.advance(fieldTailscale)
	case fieldReboot:
		if !isKey {
			return m, nil
		}
		switch key.String() {
		case "enter", "n", "N":
			s.autoReboot = false
		case "y", "Y":
			s.autoReboot = true
		default:
			return m, nil
		}
		return m.advance(fieldReboot)
	case fieldModules:
		if !isKey {
			return m, nil
		}
		return m.updateModules(key)
	}
	if isKey && key.String() == "enter" {
		return m.submit()
	}
	c := s.current()
	if c == nil {
		return m, nil
	}
	var cmd tea.Cmd
	*c, cmd = c.Update(msg)
	if isKey {
		s.err = ""
	}
	return m, cmd
}

// updateModules: ↑/↓ chooses a line, Space checks or unchecks it,
// Enter validates the list. Alerts cannot be checked here: they need
// a channel first.
func (m Model) updateModules(key tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	s := &m.input
	s.err, s.notice = "", ""
	all := modules.All()
	switch key.String() {
	case "up", "k":
		s.cursor = max(s.cursor-1, 0)
	case "down", "j":
		s.cursor = min(s.cursor+1, len(all)-1)
	case "space", " ":
		n := all[s.cursor]
		if n == modules.Alerts {
			s.notice = msgAlerts
			if s.modules.On(n) {
				s.notice = msgAlertsOn
			}
			return m, nil
		}
		// A copy: the model stays a value.
		s.modules = maps.Clone(s.modules)
		s.modules[n] = !s.modules[n]
	case "enter":
		return m.advance(fieldModules)
	}
	return m, nil
}

// submit validates the current field and moves to the next one.
func (m Model) submit() (tea.Model, tea.Cmd) {
	s := &m.input
	s.err = ""
	switch s.field {
	case fieldDomain, fieldIP, fieldEmail:
		if s.field == fieldIP && strings.TrimSpace(s.ip.Value()) == "" && net.ParseIP(m.cfg.detectedIP) == nil {
			s.err = install.MsgNoPublicIP
			return m, nil
		}
		if err := m.validate(); err != nil {
			s.err = sentence(err.Error())
			return m, nil
		}
	case fieldCert, fieldKey:
		v := strings.TrimSpace(s.current().Value())
		switch {
		case v == "" && s.field == fieldCert:
			s.err = msgNoCert
		case v == "":
			s.err = msgNoKey
		case !filepath.IsAbs(v) && s.field == fieldCert:
			s.err = msgNotAbsolute
		case !filepath.IsAbs(v):
			s.err = msgKeyNotAbsolute
		}
		if s.err != "" {
			return m, nil
		}
	case fieldPassword:
		if utf8.RuneCountInString(s.password.Value()) < minPasswordRunes {
			s.err = msgTooShort
			s.password.Reset()
			return m, nil
		}
		return m, s.focus(fieldConfirm)
	case fieldConfirm:
		if s.confirm.Value() != s.password.Value() {
			s.err = msgMismatch
			s.password.Reset()
			s.confirm.Reset()
			return m, s.focus(fieldPassword)
		}
		return m.startChecks()
	}
	return m.advance(s.field)
}

// advance moves to the field that follows from. Once the modules (and the
// provided certificate) are validated, Preview says whether the password is needed: it is
// asked only to create the console account.
func (m Model) advance(from field) (tea.Model, tea.Cmd) {
	s := &m.input
	switch {
	case from == fieldDomain && strings.TrimSpace(s.domain.Value()) == "":
		return m, s.focus(fieldIP)
	case from == fieldDomain, from == fieldIP:
		return m, s.focus(fieldEmail)
	case from == fieldEmail && m.cfg.askTailscale:
		return m, s.focus(fieldTailscale)
	case from < fieldModules:
		return m, s.focus(fieldModules)
	case from == fieldModules && m.asksReboot():
		return m, s.focus(fieldReboot)
	case (from == fieldModules || from == fieldReboot) && !s.modules.On(modules.Certificate):
		return m, s.focus(fieldCert)
	case from == fieldCert:
		return m, s.focus(fieldKey)
	}
	in := m.inputs(false)
	p, err := m.cfg.svc.Preview(in)
	if err != nil && !s.modules.On(modules.Certificate) && m.certRefused(in) {
		// The certificate alone is the problem: we go back to its path.
		s.err = msgCertRefused
		return m, s.focus(fieldCert)
	}
	if err != nil {
		s.err = errText(err)
		return m, nil
	}
	s.preview = p
	s.needPassword = install.NeedsPassword(p.Settings, m.cfg.done)
	if s.needPassword {
		return m, s.focus(fieldPassword)
	}
	return m.startChecks()
}

// asksReboot says whether the automatic restart question is asked: new
// install, no option, and the updates module checked (off, it restarts
// nothing).
func (m Model) asksReboot() bool {
	return m.cfg.askReboot && m.input.modules.On(modules.Updates)
}

// certRefused says whether Preview accepts the same choices without the provided
// certificate (certificate module on): then it is the certificate that Preview refuses, not
// basalith.conf.
func (m Model) certRefused(in install.Inputs) bool {
	in.Without = slices.DeleteFunc(slices.Clone(in.Without), func(n modules.Name) bool { return n == modules.Certificate })
	in.With = append(slices.Clone(in.With), modules.Certificate)
	in.CertFile, in.KeyFile = "", ""
	_, err := m.cfg.svc.Preview(in)
	return err == nil
}

// errText writes an installer error: the cause, then the action.
func errText(err error) string {
	var se *install.StepError
	if errors.As(err, &se) {
		return strings.TrimSpace(se.Cause + " " + se.Fix)
	}
	return sentence(err.Error())
}

// capitalize puts a capital letter at the start.
func capitalize(s string) string {
	if s == "" {
		return s
	}
	r := []rune(s)
	return strings.ToUpper(string(r[0])) + string(r[1:])
}

// sentence puts a capital letter and a final period.
func sentence(s string) string {
	if s == "" {
		return s
	}
	s = capitalize(s)
	if !strings.HasSuffix(s, ".") {
		s += "."
	}
	return s
}

// ipHint is the hint under the IP field: who reaches the server with the
// address typed, and the other addresses of this server.
func (m Model) ipHint() string {
	h := "Detected on this server. Behind NAT (AWS, GCP, floating IP), type the public IP address instead."
	if isPrivateIP(m.input.ip.Value()) {
		h = "Private address: only machines on the same local network or VPN reach the server. Behind NAT (AWS, GCP, floating IP), type the public IP address instead."
	}
	if len(m.cfg.otherIPs) > 0 {
		h += " Other addresses of this server: " + strings.Join(m.cfg.otherIPs, ", ") + "."
	}
	return h
}

// isPrivateIP says whether s is a private address (local network, VPN).
func isPrivateIP(s string) bool {
	ip := net.ParseIP(strings.Trim(strings.TrimSpace(s), "[]"))
	return hostcheck.IsReachableIP(ip) && !hostcheck.IsPublicIP(ip)
}

var inputLabels = map[field]string{
	fieldDomain:   "Domain name",
	fieldIP:       "IP address",
	fieldEmail:    "Email",
	fieldCert:     "Full certificate (fullchain.pem)",
	fieldKey:      "Key (privkey.pem)",
	fieldPassword: "Password",
	fieldConfirm:  "Confirmation",
}

var inputHints = map[field]string{
	fieldDomain:   "Optional. With a domain, applications can verify this server. Without one, connections are encrypted with a certificate made by this server, and you can add a domain later from the console.",
	fieldEmail:    "For Let's Encrypt and the console administrator account.",
	fieldModules:  "What Basalith installs and manages. Uncheck what you take care of yourself.",
	fieldCert:     "Path of the domain's certificate, chain included.",
	fieldKey:      "Path of the private key of this certificate.",
	fieldPassword: "Password of the console administrator account: 12 characters at least.",
	fieldConfirm:  "Type the password again.",
}

// shown says whether the field f is displayed, once reached.
func (m Model) shown(f field) bool {
	s := m.input
	switch f {
	case fieldIP:
		return strings.TrimSpace(s.domain.Value()) == ""
	case fieldTailscale:
		return m.cfg.askTailscale
	case fieldReboot:
		return m.asksReboot()
	case fieldCert, fieldKey:
		return !s.modules.On(modules.Certificate)
	case fieldPassword, fieldConfirm:
		return s.needPassword
	}
	return true
}

func (m Model) viewInput() string {
	lines, _ := m.inputLines()
	return strings.Join(lines, "\n")
}

// inputLines returns the input screen and the place of the terminal cursor in
// the current field (nil: no active text field).
func (m Model) inputLines() ([]string, *tea.Cursor) {
	s := m.input
	st := m.cfg.styles
	lines := []string{m.header("step 1/3 · preparation"), ""}
	var cursor *tea.Cursor
	for f := fieldDomain; f <= s.field && f < fieldNone; f++ {
		if !m.shown(f) {
			continue
		}
		switch f {
		case fieldTailscale:
			if f == s.field {
				continue // the question is asked further down
			}
			answer := "no"
			if s.useTailscale {
				answer = "yes"
			}
			lines = append(lines, padTo("  "+st.bold.Render("Tailscale"), inputColumn)+answer)
		case fieldReboot:
			if f == s.field {
				continue // the question is asked further down
			}
			answer := "no"
			if s.autoReboot {
				answer = "yes"
			}
			label := "  " + st.bold.Render("Automatic restart")
			lines = append(lines, padTo(label, max(inputColumn, width(label)+1))+answer)
		case fieldModules:
			lines = append(lines, "  "+st.bold.Render("Modules"))
			lines = append(lines, m.moduleLines(f == s.field)...)
		default:
			label := "  " + st.bold.Render(inputLabels[f])
			col := max(inputColumn, width(label)+1)
			ti := s.textField(f)
			var value string
			switch {
			case f == s.field && ti.Value() == "" && ti.Placeholder != "":
				// Without a width, textinput shows only the first letter of
				// its placeholder, which reads as a typed character: the whole
				// example, dimmed, with the terminal cursor before it.
				value = st.dim.Render(ti.Placeholder)
				if c := ti.Cursor(); c != nil {
					c.X += col
					c.Y = len(lines)
					cursor = c
				}
			case f == s.field:
				value = ti.View()
				if c := ti.Cursor(); c != nil {
					c.X += col
					c.Y = len(lines)
					cursor = c
				}
			case f == fieldPassword || f == fieldConfirm:
				value = "••••••••••••" // fixed length: nothing is said about the password
			default:
				value = ti.Value()
			}
			lines = append(lines, padTo(label, col)+value)
		}
	}
	lines = append(lines, "")
	switch {
	case s.err != "":
		lines = append(lines, m.wrapStyled(s.err, "  ", "  ", st.failed)...)
	case s.notice != "":
		lines = append(lines, m.wrapStyled(s.notice, "  ", "  ", st.running)...)
	case s.field == fieldTailscale:
		choice := "[y/N]"
		if m.cfg.tsDefault {
			choice = "[Y/n]"
		}
		lines = append(lines, m.wrapStyled(fmt.Sprintf("Also make the console reachable over Tailscale (%s)? %s", m.cfg.tsIP, choice), "  ", "  ", lipgloss.NewStyle())...)
	case s.field == fieldReboot:
		lines = append(lines, m.wrapStyled(rebootQuestion+" [y/N]", "  ", "  ", lipgloss.NewStyle())...)
		lines = append(lines, m.wrapStyled(rebootHint, "  ", "  ", st.dim)...)
	case s.field == fieldIP:
		lines = append(lines, m.wrapStyled(m.ipHint(), "  ", "  ", st.dim)...)
	case inputHints[s.field] != "":
		lines = append(lines, m.wrapStyled(inputHints[s.field], "  ", "  ", st.dim)...)
	}
	keys := "[Enter] confirm   [Ctrl-C] quit"
	switch s.field {
	case fieldTailscale, fieldReboot:
		keys = "[y] yes   [n] no   [Ctrl-C] quit"
	case fieldModules:
		keys = "[↑/↓] choose   [Space] check   [Enter] confirm   [Ctrl-C] quit"
	}
	lines = append(lines, "", "  "+st.dim.Render(keys))
	return lines, cursor
}

// moduleIndent is the indent of the continuation lines of the module list,
// under the module name.
const moduleIndent = "        "

// moduleLines returns the module list: "[x] name  what it does", and under
// an unchecked module, what the user takes care of. The texts are
// those of modules.Describe.
func (m Model) moduleLines(active bool) []string {
	s := m.input
	st := m.cfg.styles
	var lines []string
	for i, n := range modules.All() {
		info := modules.DescribeAt(n, s.preview.Settings.UpdatesHour)
		on := s.modules.On(n)
		mark := "[ ]"
		if on {
			mark = "[x]"
		}
		first := "    "
		if active && i == s.cursor {
			first = "  › "
		}
		lines = append(lines, wrap(info.WhenOn, m.width, first+mark+" "+string(n)+"  ", moduleIndent)...)
		if !on && info.UserMustDo != modules.NothingToDo {
			lines = append(lines, m.wrapStyled(info.UserMustDo, moduleIndent, moduleIndent, st.dim)...)
		}
	}
	return lines
}

// inputCursor places the terminal cursor in the field being typed in.
func (m Model) inputCursor() *tea.Cursor {
	switch m.phase {
	case phaseInput:
		_, c := m.inputLines()
		return c
	case phaseChecks:
		_, c := m.checksLines()
		return c
	}
	return nil
}

// inputColumn is the column of the entered values (at least: a longer
// label shifts its own).
const inputColumn = 18

// wrapStyled breaks text to the screen width and applies st to the text,
// not to the prefixes.
func (m Model) wrapStyled(text, first, rest string, st lipgloss.Style) []string {
	lines := wrap(text, m.width, first, rest)
	for i, l := range lines {
		p := rest
		if i == 0 {
			p = first
		}
		lines[i] = p + st.Render(strings.TrimPrefix(l, p))
	}
	return lines
}

// prepState is the state of the checks.
type prepState struct {
	results []hostcheck.Result
	// checking: Checks or Recheck is running; rechecking says which lines
	// (nil: all).
	checking   bool
	rechecking map[int]bool
	cancel     context.CancelFunc
	checker    *worker

	probing, probeTried, poolerOK bool
	poolerDetail                  string
	cancelProbe                   context.CancelFunc
	prober                        *worker
	skipping                      bool
	// probeStarted: start of the listening in progress; probeTimedOut: the
	// last listening lasted poolerProbeTimeout without a connection.
	probeStarted  time.Time
	probeTimedOut bool
	// listenFailed: the port could not be listened on (PgBouncer already
	// holds it on a reinstall or a resume): Enter continues.
	listenFailed bool

	// The ports that stay open (firewall module), once the checks and the
	// pooler have passed: fetching during Reserved and KeepCandidates,
	// asking while the list is shown, keepErr if the search failed. closing:
	// the unchecked ports (Inputs.ClosePorts); keepCursor: the line chosen.
	fetching, asking bool
	keepErr          string
	keep             []install.Keep
	reserved         []install.Reserved
	closing          map[firewall.PortProto]bool
	keepCursor       int
}

// closePorts returns the unchecked ports, in the order of the list.
func (p prepState) closePorts() []firewall.PortProto {
	var out []firewall.PortProto
	for _, k := range p.keep {
		if p.closing[k.PortProto] {
			out = append(out, k.PortProto)
		}
	}
	return out
}

// wait waits for the end of the checks and of the listening that were started.
func (p *prepState) wait() {
	p.checker.wait()
	p.prober.wait()
}

// waitWithin waits like wait, at most d. False: a goroutine is still
// running (a check that ignores its context); it is abandoned.
func (p *prepState) waitWithin(d time.Duration) bool {
	done := make(chan struct{})
	go func() {
		p.wait()
		close(done)
	}()
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-done:
		return true
	case <-t.C:
		return false
	}
}

// stop stops the checks and the listening on the pooler port.
func (p *prepState) stop() {
	if p.cancel != nil {
		p.cancel()
	}
	if p.cancelProbe != nil {
		p.cancelProbe()
	}
}

// Indices of the checks returned by install.Checks.
const (
	checkCount  = 6
	checkPort80 = 4
	checkPooler = 5
)

// checkColumn is the column of the details: the longest title ("Ports and
// Postgres", "Provided certificate") and a space.
const checkColumn = 22

// checkTitles are the titles of install.Checks, shown before the
// results; no. 5 is install.TitleProvidedCert without the
// certificate module.
var checkTitles = [checkCount]string{"System", "Ports and Postgres", "Docker", "DNS", "Port 80", "Pooler port"}

// checkDNS is the index of the DNS check, which is the Address check without
// a domain.
const checkDNS = 3

// checkTitle is the title of check i before its result.
func (m Model) checkTitle(i int) string {
	if i == checkPort80 && !m.input.modules.On(modules.Certificate) {
		return install.TitleProvidedCert
	}
	if i == checkDNS && strings.TrimSpace(m.input.domain.Value()) == "" {
		return "Address"
	}
	return checkTitles[i]
}

func (m Model) startChecks() (tea.Model, tea.Cmd) {
	m.input.focus(fieldNone)
	m.phase = phaseChecks
	m.prep.results = make([]hostcheck.Result, checkCount)
	m.prep.checking = true
	ctx, cancel := context.WithCancel(m.ctx)
	m.prep.cancel = cancel
	svc, in := m.cfg.svc, m.inputs(false)
	return m, m.prep.track(func() tea.Msg { return checksMsg{svc.Checks(ctx, in)} })
}

// blocked says whether a blocking check has not (yet) succeeded.
// passed says whether a check lets the installation go on: done, or skipped
// because not needed (Port 80 without a domain).
func passed(r hostcheck.Result) bool {
	return r.Status == hostcheck.OK || r.Status == hostcheck.Skipped
}

func (p prepState) blocked() bool {
	if len(p.results) != checkCount {
		return true
	}
	for i, r := range p.results {
		if i != checkPooler && !passed(r) {
			return true
		}
		if r.Blocking && !passed(r) {
			return true
		}
	}
	return false
}

// poolerVisible: the pooler port check is shown (and started)
// only once the blocking checks have passed, as port 80 waits
// for the DNS.
func (p prepState) poolerVisible() bool { return !p.checking && !p.blocked() }

func (m Model) updateChecks(msg tea.Msg) (tea.Model, tea.Cmd) {
	p := &m.prep
	switch msg := msg.(type) {
	case checksMsg:
		p.checking, p.rechecking = false, nil
		p.results = append([]hostcheck.Result(nil), msg.results...)
		if p.poolerOK && len(p.results) == checkCount {
			p.results[checkPooler].Status = hostcheck.OK
			p.results[checkPooler].Detail = p.poolerDetail
		}
		if m.askingPort() {
			m.input.portErr = ""
			m.input.postgresPort.Reset()
			return m, m.input.postgresPort.Focus()
		}
		m.input.postgresPort.Blur()
		if !p.blocked() && !p.probeTried {
			return m.startProbe()
		}
		return m, nil
	case probeMsg:
		p.probing = false
		switch {
		case msg.err == nil:
			p.poolerOK = true
			p.poolerDetail = "connection received from " + msg.ip.String()
			p.results[checkPooler].Status = hostcheck.OK
			p.results[checkPooler].Detail = p.poolerDetail
			return m.beforeInstall()
		case p.skipping:
			return m.beforeInstall()
		case errors.Is(msg.err, context.DeadlineExceeded):
			// Time elapsed: the check stays non-blocking; [Enter]
			// listens again, [p] skips.
			p.probeTimedOut = true
			p.results[checkPooler].Detail = fmt.Sprintf("no connection received in %s: check %d/tcp at your hosting provider (non-blocking)",
				durationLabel(poolerProbeTimeout), m.cfg.defaults.PoolerPort)
			return m, nil
		}
		// Listening failed (PgBouncer already holds the port on a reinstall
		// or a resume): a connection would reach PgBouncer, not this check.
		p.listenFailed = true
		in := m.inputs(false)
		p.results[checkPooler].Detail = fmt.Sprintf("port %d is already in use (Basalith's pooler on a reinstall): if nc -vz %s %d succeeds from your computer, press Enter",
			m.cfg.defaults.PoolerPort, cmp.Or(in.Domain, in.IP, m.cfg.detectedIP), m.cfg.defaults.PoolerPort)
		return m, nil
	case keepMsg:
		p.fetching = false
		if msg.err != nil {
			p.keepErr = errText(msg.err)
			return m, nil
		}
		p.keep, p.reserved, p.closing, p.keepCursor = msg.keep, msg.reserved, nil, 0
		if len(p.keep)+len(p.reserved) == 0 {
			return m.startInstall()
		}
		p.asking = true
		return m, nil
	case tea.KeyPressMsg:
		if p.fetching || p.asking || p.keepErr != "" {
			return m.updateKeep(msg)
		}
		if m.askingPort() {
			return m.updatePort(msg)
		}
		switch msg.String() {
		case "ctrl+c", "q":
			return m.interrupt()
		case "enter":
			if !p.checking && !p.blocked() && p.listenFailed && !p.poolerOK {
				return m.beforeInstall()
			}
			if !p.checking && !p.blocked() && p.probeTimedOut && !p.probing && !p.poolerOK {
				return m.startProbe()
			}
			if p.checking || !p.blocked() {
				return m, nil
			}
			return m.recheck()
		case "p":
			if !p.poolerVisible() || p.poolerOK || p.skipping {
				return m, nil
			}
			if p.probing {
				p.skipping = true
				p.cancelProbe()
				return m, nil
			}
			return m.beforeInstall()
		}
	}
	return m, nil
}

// askingPort says whether the Postgres port is taken and another one is
// asked: the checks are done and the conflicts check says so.
func (m Model) askingPort() bool {
	return !m.prep.checking && install.PostgresPortTaken(m.prep.results) != nil
}

// updatePort: the answer to the Postgres port question is typed; Enter takes
// it (empty: the suggested port) once the settings accept it, then the
// failed checks run again with it.
func (m Model) updatePort(key tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	s := &m.input
	switch key.String() {
	case "ctrl+c", "q":
		return m.interrupt()
	case "enter":
		taken := install.PostgresPortTaken(m.prep.results)
		port, err := install.ParsePostgresPort(s.postgresPort.Value(), taken.Free)
		if err != nil {
			s.portErr = err.Error()
			return m, nil
		}
		in := m.inputs(false)
		in.PostgresPort = port
		p, err := m.cfg.svc.Preview(in)
		if err != nil {
			s.portErr = errText(err)
			return m, nil
		}
		s.portErr, s.preview = "", p
		s.postgresPort.Blur()
		m.cfg.defaults.PostgresPort = port
		return m.recheck()
	}
	var cmd tea.Cmd
	s.postgresPort, cmd = s.postgresPort.Update(key)
	s.portErr = ""
	return m, cmd
}

// keepMsg is the result of Reserved and KeepCandidates.
type keepMsg struct {
	keep     []install.Keep
	reserved []install.Reserved
	err      error
}

// beforeInstall: with the firewall module, the ports that stay open when
// the table starts filtering are first looked up, then shown as a list of
// checked boxes; otherwise the install starts.
func (m Model) beforeInstall() (tea.Model, tea.Cmd) {
	if m.prep.blocked() {
		return m, nil
	}
	if !m.input.modules.On(modules.Firewall) {
		return m.startInstall()
	}
	return m.fetchKeep()
}

// fetchKeep stops the pooler listening and looks up the ports to keep and
// the reserved ones (read only).
func (m Model) fetchKeep() (tea.Model, tea.Cmd) {
	p := &m.prep
	p.stop()
	p.fetching, p.asking, p.keepErr = true, false, ""
	ctx, cancel := context.WithCancel(m.ctx)
	p.cancel = cancel
	svc, in := m.cfg.svc, m.inputs(false)
	return m, p.track(func() tea.Msg {
		reserved, err := svc.Reserved(ctx, in)
		if err != nil {
			return keepMsg{err: err}
		}
		keep, err := svc.KeepCandidates(ctx, in)
		return keepMsg{keep: keep, reserved: reserved, err: err}
	})
}

// updateKeep: ↑/↓ chooses a port, Space unchecks it (closed) or checks it
// again, Enter continues; the reserved ports are only reported. A failed
// search is run again with Enter.
func (m Model) updateKeep(key tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	p := &m.prep
	k := key.String()
	switch {
	case k == "ctrl+c" || k == "q":
		return m.interrupt()
	case p.fetching:
		return m, nil
	case p.keepErr != "":
		if k == "enter" {
			return m.fetchKeep()
		}
		return m, nil
	}
	switch k {
	case "up", "k":
		p.keepCursor = max(p.keepCursor-1, 0)
	case "down", "j":
		p.keepCursor = min(p.keepCursor+1, max(len(p.keep)-1, 0))
	case "space", " ":
		if len(p.keep) == 0 {
			return m, nil
		}
		// A copy: the model stays a value.
		p.closing = maps.Clone(p.closing)
		if p.closing == nil {
			p.closing = map[firewall.PortProto]bool{}
		}
		pp := p.keep[p.keepCursor].PortProto
		p.closing[pp] = !p.closing[pp]
	case "enter":
		return m.startInstall()
	}
	return m, nil
}

// recheck runs again only the checks that did not succeed.
func (m Model) recheck() (tea.Model, tea.Cmd) {
	p := &m.prep
	p.rechecking = map[int]bool{}
	for i, r := range p.results {
		if i != checkPooler && !passed(r) {
			p.rechecking[i] = true
		}
	}
	p.checking = true
	ctx, cancel := context.WithCancel(m.ctx)
	p.cancel = cancel
	svc, in := m.cfg.svc, m.inputs(false)
	prev := append([]hostcheck.Result(nil), p.results...)
	return m, p.track(func() tea.Msg { return checksMsg{svc.Recheck(ctx, in, prev)} })
}

// track follows the checks goroutine (only one at a time: Enter
// is taken into account only once the previous one has finished).
func (p *prepState) track(f func() tea.Msg) tea.Cmd {
	w := newWorker()
	p.checker = w
	return func() tea.Msg {
		if !w.begin() {
			return nil
		}
		defer w.end()
		return f()
	}
}

// poolerProbeTimeout bounds the listening on the pooler port: without a connection within
// this delay, it stops and says so (the check is not blocking).
const poolerProbeTimeout = 2 * time.Minute

func (m Model) startProbe() (tea.Model, tea.Cmd) {
	p := &m.prep
	p.probeTried = true
	if m.cfg.probe == nil {
		return m, nil
	}
	ctx, cancel := context.WithTimeout(m.ctx, poolerProbeTimeout)
	p.cancelProbe = cancel
	p.probing, p.probeTimedOut, p.listenFailed, p.probeStarted = true, false, false, m.cfg.now()
	in := m.inputs(false)
	probe, port, local := m.cfg.probe, m.cfg.defaults.PoolerPort, in.Domain == "" && isPrivateIP(cmp.Or(in.IP, m.cfg.detectedIP))
	w := newWorker()
	p.prober = w
	return m, func() tea.Msg {
		if !w.begin() {
			return nil
		}
		defer w.end()
		ip, err := probe(ctx, port, local)
		return probeMsg{ip, err}
	}
}

// onCheck updates a line as the CheckUpdated events come.
func (m Model) onCheck(e install.Event) Model {
	n := e.Step - 1
	if m.phase != phaseChecks || n < 0 || n >= len(m.prep.results) {
		return m
	}
	r := hostcheck.Result{Title: e.Title, Detail: e.Detail, Status: hostcheck.OK}
	if e.Err != nil {
		r.Status, r.Fix, r.Blocking = hostcheck.Failed, e.Err.Fix, true
	}
	m.prep.results[n] = r
	delete(m.prep.rechecking, n)
	return m
}

func (m Model) viewChecks() string {
	lines, _ := m.checksLines()
	return strings.Join(lines, "\n")
}

// checksLines returns the checks screen and the place of the terminal cursor
// in the Postgres port field (nil: no question).
func (m Model) checksLines() ([]string, *tea.Cursor) {
	var cursor *tea.Cursor
	st := m.cfg.styles
	p := m.prep
	in := m.inputs(false)
	port := strconv.Itoa(in.PoolerPort)
	lines := []string{
		m.header("step 1/3 · preparation"),
		"",
		"  Before starting anything, do these 3 things:",
		"",
	}
	if in.Domain != "" {
		lines = append(lines, "  1. Create a DNS record  "+st.bold.Render("A  "+in.Domain+" → "+m.cfg.publicIP))
		lines = append(lines, m.wrapStyled("At Cloudflare: gray cloud (DNS only), otherwise the pooler will not work.", "     ", "     ", st.dim)...)
	} else {
		ip := cmp.Or(in.IP, m.cfg.detectedIP)
		lines = append(lines, "  1. No DNS record needed: applications connect to "+st.bold.Render(ip))
		note := "Behind a NAT, check that this address reaches this server."
		if isPrivateIP(ip) {
			note = "Private address: only machines on the same local network or VPN can connect."
		}
		lines = append(lines, m.wrapStyled(note, "     ", "     ", st.dim)...)
	}
	lines = append(lines, "  2. In your hosting provider's firewall, open:")
	type opening struct{ port, why string }
	var openings []opening
	// Without a domain the certificate is self-signed: port 80 only matters
	// once a certificate is requested later (console or domain set).
	if m.input.modules.On(modules.Certificate) && in.Domain != "" {
		openings = append(openings, opening{"80/tcp", "Let's Encrypt certificate (creation and renewal, leave it open)"})
	}
	openings = append(openings, opening{port + "/tcp", "Postgres connections from your applications"})
	if m.input.modules.On(modules.Cache) {
		cache := cmp.Or(m.input.preview.Settings.CachePort, bconfig.DefaultSettings().CachePort)
		host := cmp.Or(in.Domain, in.IP, m.cfg.detectedIP)
		openings = append(openings, opening{strconv.Itoa(cache) + "/tcp",
			"cache connections from your applications (TLS); check it from your computer: nc -vz " + host + " " + strconv.Itoa(cache)})
	}
	for _, o := range openings {
		lines = append(lines, m.wrapStyled(o.why, padTo("       "+st.bold.Render(o.port), 17), strings.Repeat(" ", 17), st.dim)...)
	}
	lines = append(lines, "  3. Keep a backup access (your hosting provider's console) just in case.", "")
	// Like the text mode: the settings changed, then the warnings.
	if pv := m.input.preview; len(pv.Changes)+len(pv.Warnings) > 0 {
		for _, c := range pv.Changes {
			lines = append(lines, m.wrapStyled(install.ChangeLine(c), "  ", "  ", st.dim)...)
		}
		for _, w := range pv.Warnings {
			lines = append(lines, m.wrapStyled(w, "  ", "  ", st.running)...)
		}
		lines = append(lines, "")
	}
	lines = append(lines, "  "+st.bold.Render("Checks"))
	for i := range checkCount {
		if i == checkPooler && !p.poolerVisible() {
			continue
		}
		lines = append(lines, m.checkLines(i)...)
	}
	keys := "[Enter] check again   [q] quit"
	if p.poolerVisible() && !p.poolerOK {
		keys = "[Enter] check again   [p] skip   [q] quit"
		if p.probeTimedOut && !p.probing {
			keys = "[Enter] listen again   [p] skip   [q] quit"
		}
		if p.listenFailed {
			keys = "[Enter] continue   [q] quit"
		}
	}
	if p.probing && p.poolerVisible() {
		wait := fmt.Sprintf("Waiting for a connection: %s, %s at most",
			clock(m.cfg.now().Sub(p.probeStarted)), durationLabel(poolerProbeTimeout))
		lines = append(lines, m.wrapStyled(wait, strings.Repeat(" ", checkColumn), strings.Repeat(" ", checkColumn), st.dim)...)
	}
	switch {
	case m.askingPort():
		taken := install.PostgresPortTaken(p.results)
		lines = append(lines, "")
		lines = append(lines, m.wrapStyled(hostcheck.PostgresPortQuestion(*taken), "  ", "  ", lipgloss.NewStyle())...)
		const prompt = "  › "
		if c := m.input.postgresPort.Cursor(); c != nil {
			c.X += width(prompt)
			c.Y = len(lines)
			cursor = c
		}
		lines = append(lines, prompt+m.input.postgresPort.View())
		if m.input.portErr != "" {
			lines = append(lines, m.wrapStyled(m.input.portErr, "  ", "  ", st.failed)...)
		}
		keys = "[Enter] use this port   [q] quit"
	case p.fetching:
		lines = append(lines, "", "  "+m.frame()+" Ports listening publicly")
		keys = "[q] quit"
	case p.keepErr != "":
		lines = append(lines, "")
		lines = append(lines, m.wrapStyled(p.keepErr, "  ", "  ", st.failed)...)
		keys = "[Enter] try again   [q] quit"
	case p.asking:
		lines = append(lines, "")
		for _, r := range p.reserved {
			lines = append(lines, m.wrapStyled(install.ReservedNotice(r), "  ", "  ", st.dim)...)
		}
		keys = "[Enter] continue   [q] quit"
		if len(p.keep) > 0 {
			if len(p.reserved) > 0 {
				lines = append(lines, "")
			}
			lines = append(lines, m.keepLines()...)
			keys = "[↑/↓] choose   [Space] keep or close   [Enter] continue   [q] quit"
		}
	}
	lines = append(lines, "", "  "+st.dim.Render(keys))
	return lines, cursor
}

// keepLines returns the list of ports that stay open: "[x] 443/tcp  nginx",
// unchecked "[ ]" for a port to close.
func (m Model) keepLines() []string {
	p := m.prep
	st := m.cfg.styles
	lines := []string{"  These ports stay open (uncheck a port to close it):"}
	width := 0
	for _, k := range p.keep {
		width = max(width, len(k.String()))
	}
	for i, k := range p.keep {
		mark := "[x]"
		if p.closing[k.PortProto] {
			mark = "[ ]"
		}
		first := "    "
		if i == p.keepCursor {
			first = "  › "
		}
		line := first + mark + " " + k.String()
		if k.Program != "" {
			line = padTo(line, 8+width+2) + st.dim.Render(k.Program)
		}
		lines = append(lines, line)
	}
	return lines
}

// checkLines returns a check: symbol, title, detail, then the action
// under a failure.
func (m Model) checkLines(i int) []string {
	st := m.cfg.styles
	p := m.prep
	r := p.results[i]
	title := r.Title
	if title == "" {
		title = m.checkTitle(i)
	}
	running := (p.checking && (p.rechecking == nil || p.rechecking[i])) || (i == checkPooler && p.probing)
	sym, detailStyle := st.dim.Render("○"), lipgloss.NewStyle()
	switch {
	case running:
		sym = m.frame()
	case r.Status == hostcheck.OK:
		sym = st.ok.Render("✓")
	case r.Status == hostcheck.Failed:
		sym, detailStyle = st.failed.Render("✗"), st.failed
	case r.Status == hostcheck.Skipped:
		sym = st.dim.Render("–")
	}
	head := padTo("  "+sym+" "+title, checkColumn)
	if r.Detail == "" {
		return []string{strings.TrimRight(head, " ")}
	}
	lines := m.wrapStyled(r.Detail, head, strings.Repeat(" ", checkColumn), detailStyle)
	if r.Status == hostcheck.Failed && !running {
		fix := r.Fix
		if r.PostgresPortTaken != nil && m.askingPort() {
			// The question below replaces the option to add.
			fix = strings.TrimSpace(strings.Replace(fix, hostcheck.PostgresPortFix(r.PostgresPortTaken.Free), "", 1))
		}
		if fix != "" {
			lines = append(lines, m.wrapStyled("→ "+fix, strings.Repeat(" ", checkColumn), strings.Repeat(" ", checkColumn+2), st.running)...)
		}
		if i == checkPort80 && r.ID != "provided-cert" {
			lines = append(lines, m.wrapStyled("Real test: Let's Encrypt (test environment) tried to reach the server.",
				strings.Repeat(" ", checkColumn+2), strings.Repeat(" ", checkColumn+2), st.dim)...)
		}
	}
	return lines
}
