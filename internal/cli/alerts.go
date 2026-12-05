package cli

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/basalith/basalith/internal/alerts"
	"github.com/basalith/basalith/internal/config"
	"github.com/basalith/basalith/internal/modules"
	"github.com/basalith/basalith/internal/system"
	"github.com/basalith/basalith/internal/upgrade"
)

// AlertsService is what "basalith alerts" asks for: save or
// remove a channel, send a test message (on every channel, or on a
// single one), run a check (zero now: the real time).
type AlertsService interface {
	Configure(ctx context.Context, channel string, values []string) error
	Remove(ctx context.Context, channel string) error
	Test(ctx context.Context) []alerts.TestResult
	TestChannel(ctx context.Context, channel string) alerts.TestResult
	Verify(ctx context.Context, now time.Time) error
}

// ErrNoChannelLeft: Remove removed the channel, but the alerts module stays
// on with no channel at all. It is not a failure: the command says so.
var ErrNoChannelLeft = errors.New("No channel left: disable the module (sudo basalith module disable alerts) or set up a channel.")

var channelTitles = map[string]string{"telegram": "Telegram", "discord": "Discord"}

// valuePrompt: a value to enter; hidden: without echo on a terminal.
type valuePrompt struct {
	label  string
	hidden bool
}

var channelPrompts = map[string][]valuePrompt{
	"telegram": {{"Bot token for Telegram (given by @BotFather)", true}, {"Chat ID for Telegram", false}},
	"discord":  {{"Webhook URL for Discord", true}},
}

func newAlertsCommand(deps Deps) *cobra.Command {
	cmd := &cobra.Command{Use: "alerts", Short: "Set up and test the Telegram and Discord alerts"}
	open := func(sub string) (AlertsService, error) {
		if deps.IsRoot != nil && !deps.IsRoot() {
			return nil, &ExitError{Code: 1, Msg: rootMsg("alerts " + sub)}
		}
		if deps.Alerts == nil {
			return nil, &ExitError{Code: 1, Msg: "Error: alerts are not available"}
		}
		svc, err := deps.Alerts()
		if err != nil {
			return nil, &ExitError{Code: 1, Msg: "Error: " + err.Error()}
		}
		return svc, nil
	}
	// channelArg: a single argument, the channel; never a value.
	channelArg := func(_ *cobra.Command, args []string) error {
		if len(args) > 1 {
			return &ExitError{Code: 1, Msg: "Values are never given as arguments: the command asks for them (one per line on the standard input, without a terminal)."}
		}
		if len(args) == 0 || channelTitles[args[0]] == "" {
			return &ExitError{Code: 1, Msg: "Unknown channel: choose telegram or discord."}
		}
		return nil
	}

	configure := &cobra.Command{
		Use:   "configure <telegram|discord>",
		Short: "Save a channel (the token or URL is asked for, never given as an argument)",
		Args:  channelArg,
		RunE: func(cmd *cobra.Command, args []string) error {
			svc, err := open("configure")
			if err != nil {
				return err
			}
			unlock, err := takeLock(cmd.Context(), deps, cmd.OutOrStdout(), 0, false)
			if err != nil {
				return err
			}
			defer unlock()
			ch := args[0]
			values, err := readValues(cmd, channelPrompts[ch])
			if err != nil {
				return err
			}
			if err := svc.Configure(cmd.Context(), ch, values); err != nil {
				// The values entered without echo are secrets: never displayed.
				var secrets []string
				for i, p := range channelPrompts[ch] {
					if p.hidden && i < len(values) {
						secrets = append(secrets, values[i])
					}
				}
				return &ExitError{Code: 1, Msg: "Error: " + system.Redact(err.Error(), secrets)}
			}
			out := cmd.OutOrStdout()
			fmt.Fprintf(out, "Channel %s saved.\n", channelTitles[ch])
			fmt.Fprintln(out, "Try it: sudo basalith alerts test; if the alerts are not active yet: sudo basalith module enable alerts")
			return nil
		},
	}
	remove := &cobra.Command{
		Use:   "remove <telegram|discord>",
		Short: "Remove a channel",
		Args:  channelArg,
		RunE: func(cmd *cobra.Command, args []string) error {
			svc, err := open("remove")
			if err != nil {
				return err
			}
			unlock, err := takeLock(cmd.Context(), deps, cmd.OutOrStdout(), 0, false)
			if err != nil {
				return err
			}
			defer unlock()
			ch := args[0]
			err = svc.Remove(cmd.Context(), ch)
			if err != nil && !errors.Is(err, ErrNoChannelLeft) {
				return &ExitError{Code: 1, Msg: "Error: " + err.Error()}
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Channel %s removed.\n", channelTitles[ch])
			if err != nil {
				fmt.Fprintln(cmd.OutOrStdout(), ErrNoChannelLeft.Error())
			}
			return nil
		},
	}
	test := &cobra.Command{
		Use:   "test",
		Short: "Send a test message on every configured channel",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			svc, err := open("test")
			if err != nil {
				return err
			}
			results := svc.Test(cmd.Context())
			if len(results) == 1 && results[0].Channel == "" {
				return &ExitError{Code: 1, Msg: "Error: " + results[0].Err.Error()}
			}
			if len(results) == 0 {
				return &ExitError{Code: 1, Msg: "No alert channel is configured.\nRun \"sudo basalith alerts configure telegram\" (or discord), then try again."}
			}
			failed := 0
			out := cmd.OutOrStdout()
			for _, r := range results {
				title := channelTitles[r.Channel]
				if r.Err == nil {
					fmt.Fprintf(out, "✓ %s: test message sent\n", title)
					continue
				}
				failed++
				fmt.Fprintf(out, "✗ %s: %s\n", title, sendReason(r.Err))
			}
			if failed > 0 {
				return &ExitError{Code: 1}
			}
			return nil
		},
	}
	var at string
	verify := &cobra.Command{
		Use:    "check",
		Short:  "Check the installation and send the alerts that are due (timer)",
		Hidden: true,
		Args:   cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			var now time.Time
			if at != "" {
				t, err := time.Parse(time.RFC3339, at)
				if err != nil {
					return &ExitError{Code: 1, Msg: "--now must be an RFC 3339 date, for example 2026-11-13T10:05:00Z."}
				}
				now = t
			}
			svc, err := open("check")
			if err != nil {
				return err
			}
			// Another command (install, update, module...) holds the
			// common lock: its intended stops are not failures to
			// report. The check does not take the lock (it does not change
			// the machine): it only looks at whether it is held.
			if deps.UpgradeRunning != nil && deps.UpgradeRunning() {
				return skipped(lockRefusal(deps, cmd.OutOrStdout(), upgrade.ErrBusy, true))
			}
			if err := svc.Verify(cmd.Context(), now); err != nil {
				return &ExitError{Code: 1, Msg: "Error: " + err.Error()}
			}
			return nil
		},
	}
	verify.Flags().StringVar(&at, "now", "", "time of the check (RFC 3339, for tests)")
	request := &cobra.Command{
		Use:    "request",
		Short:  "Apply the requests left by the console (.path unit)",
		Hidden: true,
		Args:   cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			svc, err := open("request")
			if err != nil {
				return err
			}
			if deps.Requests == nil {
				return &ExitError{Code: 1, Msg: "Error: console requests are not available"}
			}
			d, err := deps.Requests()
			if err != nil {
				return &ExitError{Code: 1, Msg: "Error: " + err.Error()}
			}
			return runRequests(cmd, deps, svc, d)
		},
	}
	cmd.AddCommand(configure, remove, test, verify, request)
	return cmd
}

// sendReason: the reason for a send failure (SendError never copies the URL).
func sendReason(err error) string {
	var se *alerts.SendError
	if errors.As(err, &se) {
		return se.Reason
	}
	return err.Error()
}

// readValues reads the values of a channel: on a terminal, one question per
// value (without echo for a secret); otherwise one value per line of the
// standard input.
func readValues(cmd *cobra.Command, prompts []valuePrompt) ([]string, error) {
	in := cmd.InOrStdin()
	stderr := cmd.ErrOrStderr()
	var values []string
	if f, ok := in.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
		fd := int(f.Fd())
		state, err := term.GetState(fd)
		if err != nil {
			return nil, &ExitError{Code: 1, Msg: "Error: could not read the input"}
		}
		lines := bufio.NewReader(f)
		for _, p := range prompts {
			read := func() (string, error) {
				s, err := lines.ReadString('\n')
				if errors.Is(err, io.EOF) && s != "" {
					err = nil
				}
				return s, err
			}
			if p.hidden {
				read = func() (string, error) { b, err := term.ReadPassword(fd); return string(b), err }
			}
			v, err := ask(cmd.Context(), stderr, p.label+": ", read, func() { _ = term.Restore(fd, state) })
			if err != nil {
				return nil, err
			}
			values = append(values, v)
		}
		return values, nil
	}
	lines := bufio.NewReader(in)
	for _, p := range prompts {
		s, err := lines.ReadString('\n')
		if err != nil && !(errors.Is(err, io.EOF) && s != "") {
			return nil, &ExitError{Code: 1, Msg: "A value is missing on the standard input: " + strings.ToLower(p.label[:1]) + p.label[1:] + " (one value per line)."}
		}
		values = append(values, strings.TrimSpace(s))
	}
	return values, nil
}

// ask asks a question. The blocking read runs in a goroutine: if
// ctx is canceled (Ctrl-C), restore puts the terminal back in shape and the command
// stops with code 130.
func ask(ctx context.Context, stderr io.Writer, prompt string, read func() (string, error), restore func()) (string, error) {
	fmt.Fprint(stderr, prompt)
	type result struct {
		s   string
		err error
	}
	ch := make(chan result, 1)
	go func() {
		s, err := read()
		ch <- result{s, err}
	}()
	select {
	case <-ctx.Done():
		restore()
		fmt.Fprintln(stderr)
		return "", &ExitError{Code: 130, Msg: "Canceled: nothing was changed."}
	case r := <-ch:
		if r.err != nil {
			fmt.Fprintln(stderr)
			return "", &ExitError{Code: 1, Msg: "Error: could not read the input"}
		}
		return strings.TrimSpace(r.s), nil
	}
}

// AlertsChannels is the machine's AlertsService: it saves and
// tests the channels in Files; nil Client: the alerts one. Verify
// calls Check, wired to alerts.Check by cmd/basalith.
type AlertsChannels struct {
	Files  system.Files
	Client *http.Client
	Check  func(ctx context.Context, now time.Time) error
}

// Verify runs a check (Check).
func (a AlertsChannels) Verify(ctx context.Context, now time.Time) error {
	if a.Check == nil {
		return errors.New("check is not available")
	}
	return a.Check(ctx, now)
}

// Configure saves the channel in alerts.conf (the other values of the
// file are kept, BASALITH_ALERTS_API_URL included, which is never
// written from the input), then rewrites modules.json. No message quotes
// an entered value.
func (a AlertsChannels) Configure(_ context.Context, channel string, values []string) error {
	c, err := alerts.LoadChannels(a.Files)
	if err != nil {
		return err
	}
	switch channel {
	case "telegram":
		if len(values) != 2 {
			return errors.New("the bot token and the chat ID are required")
		}
		if err := alerts.ValidateTelegram(values[0], values[1]); err != nil {
			return err
		}
		c.TelegramToken, c.TelegramChat = values[0], values[1]
	case "discord":
		if len(values) != 1 {
			return errors.New("the webhook URL is required")
		}
		if err := alerts.ValidateDiscordURL(values[0]); err != nil {
			return err
		}
		c.DiscordWebhook = values[0]
	default:
		return errors.New("unknown channel: choose telegram or discord")
	}
	if err := alerts.SaveChannels(a.Files, c); err != nil {
		return errors.New(system.Redact(err.Error(), c.Secrets()))
	}
	_, err = a.rewriteView(c)
	return err
}

// Remove removes the channel from alerts.conf, then rewrites modules.json. It returns
// ErrNoChannelLeft if the alerts module stays on with no channel.
func (a AlertsChannels) Remove(_ context.Context, channel string) error {
	c, err := alerts.LoadChannels(a.Files)
	if err != nil {
		return err
	}
	switch channel {
	case "telegram":
		c.TelegramToken, c.TelegramChat = "", ""
	case "discord":
		c.DiscordWebhook = ""
	default:
		return errors.New("unknown channel: choose telegram or discord")
	}
	if err := alerts.SaveChannels(a.Files, c); err != nil {
		return errors.New(system.Redact(err.Error(), c.Secrets()))
	}
	on, err := a.rewriteView(c)
	if err != nil {
		return err
	}
	if on && len(c.Configured()) == 0 {
		return ErrNoChannelLeft
	}
	return nil
}

// rewriteView copies the channels of c into modules.json, so that "module
// list" and doctor see them without reading alerts.conf. Only the channels
// change: the module states stay those applied, even if
// basalith.conf was changed since without being applied, and the date of
// modules.json is kept so that "module list" still flags it.
// Before the install (basalith.conf missing), there is nothing to rewrite:
// the install will do it. It returns the applied state of the alerts module.
func (a AlertsChannels) rewriteView(c alerts.Channels) (bool, error) {
	raw, err := a.Files.Read(config.DefaultFile)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	fail := func(err error) (bool, error) {
		return false, fmt.Errorf("channel saved, but %s was not updated: %v", modules.ViewPath, err)
	}
	if err != nil {
		return fail(err)
	}
	if view, err := modules.ReadView(a.Files); err == nil && view.Modules != nil {
		vi, verr := a.Files.Lstat(modules.ViewPath)
		ci, cerr := a.Files.Lstat(config.DefaultFile)
		view.AlertChannels = c.Configured()
		if err := modules.WriteView(a.Files, view); err != nil {
			return fail(err)
		}
		if verr == nil && cerr == nil && ci.ModTime().After(vi.ModTime()) {
			if err := a.Files.SetModTime(modules.ViewPath, vi.ModTime()); err != nil {
				return fail(err)
			}
		}
		return view.Modules[modules.Alerts], nil
	}
	// No readable view: built from basalith.conf, like
	// the install.
	vals, err := config.ParseFile(bytes.NewReader(raw))
	if err != nil {
		return fail(err)
	}
	s, err := config.ParseSettings(vals)
	if err != nil {
		return fail(err)
	}
	if err := modules.WriteView(a.Files, s.View(c.Configured())); err != nil {
		return fail(err)
	}
	return s.Modules.On(modules.Alerts), nil
}

// Test sends a test message on every configured channel. An unreadable
// configuration gives a single result, without a channel. The reasons
// are masked with the channel secrets, on top of SendError.
func (a AlertsChannels) Test(ctx context.Context) []alerts.TestResult { return a.test(ctx) }

// TestChannel sends a test message on this channel only. A channel that is
// not configured or an unreadable configuration: the error, without sending.
func (a AlertsChannels) TestChannel(ctx context.Context, channel string) alerts.TestResult {
	results := a.test(ctx, channel)
	switch {
	case len(results) == 1 && results[0].Channel == "":
		return alerts.TestResult{Channel: channel, Err: results[0].Err}
	case len(results) == 0:
		return alerts.TestResult{Channel: channel, Err: fmt.Errorf("%s is not configured: save it first", channelTitles[channel])}
	}
	return results[0]
}

// test sends the test message (only: on these channels only).
func (a AlertsChannels) test(ctx context.Context, only ...string) []alerts.TestResult {
	c, err := alerts.LoadChannels(a.Files)
	if err != nil {
		return []alerts.TestResult{{Err: err}}
	}
	host := "this server"
	if raw, err := a.Files.Read(config.DefaultFile); err == nil {
		if vals, err := config.ParseFile(bytes.NewReader(raw)); err == nil {
			if s, err := config.ParseSettings(vals); err == nil && s.PublicHost != "" {
				host = s.PublicHost
			}
		}
	}
	results := alerts.Test(ctx, alerts.Senders(c, a.Client), host, only...)
	for i, r := range results {
		if r.Err != nil {
			results[i].Err = &alerts.SendError{Channel: r.Channel, Reason: system.Redact(sendReason(r.Err), c.Secrets())}
		}
	}
	return results
}
