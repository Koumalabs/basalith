package alerts

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// SendTimeout bounds each send.
const SendTimeout = 10 * time.Second

// sendTimeout is the timeout applied; tests shorten it.
var sendTimeout = SendTimeout

const (
	telegramMax = 4096
	discordMax  = 2000
	telegramAPI = "https://api.telegram.org"
)

// Sender sends a message on a channel.
type Sender interface {
	Name() string
	Send(ctx context.Context, text string) error
}

// SendError describes a send failure. Reason is built from the type of
// the error and the HTTP code, never from err.Error(): the net/http error
// carries the full URL, hence the token or the webhook.
type SendError struct{ Channel, Reason string }

func (e *SendError) Error() string {
	return fmt.Sprintf("alert %s: %s", e.Channel, e.Reason)
}

// Senders returns one sender per configured channel. The client returned is always
// a copy that follows no redirect (a redirect would carry the
// secret to another host or in clear) and whose timeout is bounded; nil
// client gives a dedicated client.
func Senders(c Channels, client *http.Client) []Sender {
	cl := &http.Client{}
	if client != nil {
		cp := *client
		cl = &cp
	}
	cl.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	if cl.Timeout <= 0 || cl.Timeout > sendTimeout {
		cl.Timeout = sendTimeout
	}
	var out []Sender
	for _, n := range c.Configured() {
		switch n {
		case "telegram":
			out = append(out, telegram{c, cl})
		case "discord":
			out = append(out, discord{c, cl})
		}
	}
	return out
}

type telegram struct {
	c  Channels
	cl *http.Client
}

func (telegram) Name() string { return "telegram" }

func (t telegram) Send(ctx context.Context, text string) error {
	base := telegramAPI
	if t.c.APIURL != "" {
		base = strings.TrimRight(t.c.APIURL, "/")
	}
	body := map[string]string{"chat_id": t.c.TelegramChat, "text": truncate(text, telegramMax)}
	return post(ctx, t.cl, "telegram", base+"/bot"+url.PathEscape(t.c.TelegramToken)+"/sendMessage", body)
}

type discord struct {
	c  Channels
	cl *http.Client
}

func (discord) Name() string { return "discord" }

func (d discord) Send(ctx context.Context, text string) error {
	// The saved webhook is always validated, even when APIURL rewrites the target.
	if err := ValidateDiscordURL(d.c.DiscordWebhook); err != nil {
		return &SendError{"discord", "invalid webhook"}
	}
	target := d.c.DiscordWebhook
	if d.c.APIURL != "" {
		wh, err := url.Parse(d.c.DiscordWebhook)
		if err != nil {
			return &SendError{"discord", "invalid webhook"}
		}
		target = strings.TrimRight(d.c.APIURL, "/") + wh.EscapedPath()
	}
	return post(ctx, d.cl, "discord", target, map[string]string{"content": truncate(text, discordMax)})
}

func truncate(s string, max int) string {
	if r := []rune(s); len(r) > max {
		return string(r[:max])
	}
	return s
}

func post(ctx context.Context, cl *http.Client, channel, target string, body map[string]string) error {
	payload, err := json.Marshal(body)
	if err != nil {
		return &SendError{channel, "message unreadable"}
	}
	ctx, cancel := context.WithTimeout(ctx, sendTimeout)
	defer cancel()
	// No net/http error is copied: it would contain the URL.
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(payload))
	if err != nil {
		return &SendError{channel, "invalid request"}
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := cl.Do(req)
	if err != nil {
		var ne net.Error
		if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &ne) && ne.Timeout()) {
			return &SendError{channel, "timeout exceeded"}
		}
		return &SendError{channel, "network unreachable"}
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}
	switch resp.StatusCode {
	case 401, 403, 404:
		return &SendError{channel, fmt.Sprintf("token or webhook refused (HTTP %d)", resp.StatusCode)}
	case 429:
		return &SendError{channel, "too many messages (HTTP 429)"}
	}
	return &SendError{channel, fmt.Sprintf("HTTP %d", resp.StatusCode)}
}
