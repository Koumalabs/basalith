package alerts

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/basalith/basalith/internal/system"
)

const (
	// TempDir (tmpfs, 1730 root:basalith): the console writes its request there
	// in a temporary file starting with ".", not watched, then renames it into
	// SpoolDir (same file system: atomic rename).
	TempDir = "/run/basalith/alerts"
	// SpoolDir (under TempDir, 1730 root:basalith): the requests that are ready,
	// watched by basalith-alerts-request.path (DirectoryNotEmpty).
	// Everything in it is read or deleted on each pass, so that
	// the unit does not restart the service endlessly.
	SpoolDir = TempDir + "/requests"
	// ResultPath is the result of the last request (0640 root:basalith).
	ResultPath = "/var/lib/basalith/alerts-result.json"
	// MaxRequestSize caps a request, in bytes.
	MaxRequestSize = 4096
	// MaxRequestAge: an older request is ignored and deleted.
	MaxRequestAge = 45 * time.Second

	maxRequestFuture = 5 * time.Second
	maxResultSize    = 64 << 10
	maxMessageRunes  = 300
)

// Action is what the console asks for.
type Action string

const (
	ActConfigure Action = "configure"
	ActRemove    Action = "remove"
	ActTest      Action = "test"
	ActWatch     Action = "watch"
)

// Request is a request left by the console. It carries secrets
// (Values): never display or log it.
type Request struct {
	ID     string    `json:"id"`
	At     time.Time `json:"at"`
	Action Action    `json:"action"`
	// Channel: telegram or discord; missing for "watch".
	Channel string   `json:"channel,omitempty"`
	Values  []string `json:"values,omitempty"`
	Watch   *bool    `json:"watch,omitempty"`
}

var (
	requestID     = regexp.MustCompile(`^[0-9a-f]{32}$`)
	telegramToken = regexp.MustCompile(`^[0-9]+:[A-Za-z0-9_-]+$`)
	telegramChat  = regexp.MustCompile(`^(-?[0-9]+|@[A-Za-z0-9_]{5,})$`)
)

func validChannel(ch string) bool { return ch == "telegram" || ch == "discord" }

func wantedValues(ch string) int {
	if ch == "telegram" {
		return 2
	}
	return 1
}

// ParseRequest reads a request strictly. No error message
// repeats the content received. The values are not validated here: see
// NormalizeValues.
func ParseRequest(raw []byte, now time.Time) (Request, error) {
	if len(raw) > MaxRequestSize {
		return Request{}, errors.New("request too big (over 4 KiB)")
	}
	bad := errors.New("request unreadable: invalid JSON, unknown field or extra text")
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var r Request
	if err := dec.Decode(&r); err != nil {
		return Request{}, bad
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return Request{}, bad
	}
	if !requestID.MatchString(r.ID) {
		return Request{}, errors.New("invalid request ID (32 hexadecimal characters expected)")
	}
	if r.At.IsZero() {
		return Request{}, errors.New("request date missing")
	}
	if age := now.Sub(r.At); age > MaxRequestAge {
		return Request{}, errors.New("request too old (over 45 seconds)")
	} else if age < -maxRequestFuture {
		return Request{}, errors.New("request dated in the future")
	}
	switch r.Action {
	case ActConfigure, ActRemove, ActTest, ActWatch:
	default:
		return Request{}, errors.New("unknown action")
	}
	if r.Action == ActWatch {
		if r.Channel != "" {
			return Request{}, errors.New("watching does not target a channel")
		}
	} else if !validChannel(r.Channel) {
		return Request{}, errors.New("unknown channel: telegram or discord expected")
	}
	if r.Action == ActConfigure {
		if len(r.Values) != wantedValues(r.Channel) {
			return Request{}, errors.New("wrong number of values for this channel")
		}
	} else if len(r.Values) != 0 {
		return Request{}, errors.New("this action takes no values")
	}
	switch {
	case r.Action == ActWatch && r.Watch == nil:
		return Request{}, errors.New("watching must say whether it is turned on or off")
	case r.Action == ActTest && r.Watch != nil:
		return Request{}, errors.New("a test takes no watch setting")
	}
	return r, nil
}

// NormalizeValues trims spaces and line breaks at the ends, refuses any
// remaining control character, then applies the channel's rules. The
// messages never quote a value.
func NormalizeValues(ch string, vals []string) ([]string, error) {
	if !validChannel(ch) {
		return nil, errors.New("unknown channel: choose telegram or discord")
	}
	if len(vals) != wantedValues(ch) {
		if ch == "telegram" {
			return nil, errors.New("the bot token and the chat ID are required")
		}
		return nil, errors.New("the webhook URL is required")
	}
	out := make([]string, len(vals))
	for i, v := range vals {
		v = strings.TrimSpace(v)
		if strings.IndexFunc(v, unicode.IsControl) >= 0 {
			return nil, errors.New("the value contains a control character (line break, tab…): paste it on a single line")
		}
		if strings.ContainsAny(v, "\"'«»“”‘’`") {
			return nil, errors.New("the value contains quotation marks: paste it without quotation marks")
		}
		out[i] = v
	}
	if ch == "discord" {
		if err := ValidateDiscordURL(out[0]); err != nil {
			return nil, err
		}
		return out, nil
	}
	if err := ValidateTelegram(out[0], out[1]); err != nil {
		return nil, err
	}
	return out, nil
}

// ValidateTelegram is the single copy of the rules for the token and chat
// of Telegram. The message never quotes the values.
func ValidateTelegram(token, chat string) error {
	if !telegramToken.MatchString(token) {
		return errors.New("the Telegram token must look like 123456789:AAH… (the one @BotFather gives you)")
	}
	if !telegramChat.MatchString(chat) {
		return errors.New("the Telegram chat ID must be a number (for example -1001234567890) or a channel name (@mychannel)")
	}
	return nil
}

// Outcome is the result of a request. Message is masked by WriteResult
// (system.Redact) and never contains a value that was typed in.
type Outcome struct {
	ID      string    `json:"id"`
	Action  Action    `json:"action"`
	Channel string    `json:"channel,omitempty"`
	OK      bool      `json:"ok"`
	Message string    `json:"message"`
	At      time.Time `json:"at"`
}

// Result: the result of the last request and the last test of each
// channel.
type Result struct {
	Last  *Outcome           `json:"last,omitempty"`
	Tests map[string]Outcome `json:"tests,omitempty"`
}

// ReadResult reads ResultPath (regular file, 64 KiB at most). Missing:
// an empty Result, no error.
func ReadResult(f system.Files) (Result, error) {
	fi, err := f.Lstat(ResultPath)
	if errors.Is(err, fs.ErrNotExist) {
		return Result{}, nil
	}
	if err != nil {
		return Result{}, err
	}
	if !fi.Mode().IsRegular() {
		return Result{}, errors.New("the alerts result file is not a regular file")
	}
	if fi.Size() > maxResultSize {
		return Result{}, errors.New("the alerts result file is too big (over 64 KiB)")
	}
	data, err := f.Read(ResultPath)
	if errors.Is(err, fs.ErrNotExist) {
		return Result{}, nil
	}
	if err != nil {
		return Result{}, err
	}
	if len(data) > maxResultSize {
		return Result{}, errors.New("the alerts result file is too big (over 64 KiB)")
	}
	var r Result
	if err := json.Unmarshal(data, &r); err != nil {
		return Result{}, errors.New("the alerts result file is unreadable")
	}
	if !r.english() {
		// Unknown actions (an older binary wrote French actions): it
		// reads as missing.
		return Result{}, nil
	}
	return r, nil
}

// english: every action of the result is an English action (or empty).
func (r Result) english() bool {
	known := func(a Action) bool {
		switch a {
		case "", ActConfigure, ActRemove, ActTest, ActWatch:
			return true
		}
		return false
	}
	if r.Last != nil && !known(r.Last.Action) {
		return false
	}
	for _, o := range r.Tests {
		if !known(o.Action) {
			return false
		}
	}
	return true
}

// WriteResult writes ResultPath atomically (0640 root:basalith: the
// console reads it). Each Message is first masked (system.Redact with the
// secrets of alerts.conf and extra, for example the request's values),
// then cut to 300 characters; r is not modified.
func WriteResult(f system.Files, r Result, extra ...string) error {
	secrets := append(ConfSecrets(f), extra...)
	capMessage := func(o Outcome) Outcome {
		o.Message = system.Redact(o.Message, secrets)
		if rs := []rune(o.Message); len(rs) > maxMessageRunes {
			o.Message = string(rs[:maxMessageRunes])
		}
		return o
	}
	out := Result{}
	if r.Last != nil {
		o := capMessage(*r.Last)
		out.Last = &o
	}
	if len(r.Tests) > 0 {
		out.Tests = make(map[string]Outcome, len(r.Tests))
		for k, o := range r.Tests {
			out.Tests[k] = capMessage(o)
		}
	}
	data, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return err
	}
	return f.Write(ResultPath, append(data, '\n'), 0o640, "root", "basalith")
}
