// Package alerts stores the alert channels (Telegram, Discord) and
// sends messages through them. The Telegram token and the Discord webhook URL are
// secrets: they live in a file reserved to root and appear in
// no error, no log.
package alerts

import (
	"bytes"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/basalith/basalith/internal/config"
	"github.com/basalith/basalith/internal/system"
)

// ConfPath is the channels file (0600 root:root).
const ConfPath = "/etc/basalith/alerts.conf"

const (
	keyTelegramToken = "BASALITH_TELEGRAM_BOT_TOKEN"
	keyTelegramChat  = "BASALITH_TELEGRAM_CHAT_ID"
	keyDiscordHook   = "BASALITH_DISCORD_WEBHOOK_URL"
	keyAPIURL        = "BASALITH_ALERTS_API_URL"
)

// Channels groups the channels' configuration. APIURL, reserved for tests,
// replaces the scheme and host of both channels; it must point to loopback.
type Channels struct {
	TelegramToken, TelegramChat, DiscordWebhook, APIURL string
}

// LoadChannels reads ConfPath (permissions exactly 0600, owner root). A
// missing file gives the empty configuration. BASALITH_ALERTS_API_URL, read
// from the file only, is refused if its host is not a loopback
// address.
func LoadChannels(f system.Files) (Channels, error) {
	var c Channels
	data, err := f.ReadTrusted(ConfPath, 0o600)
	switch {
	case err == nil:
		vals, perr := config.ParseFile(bytes.NewReader(data))
		if perr != nil {
			return Channels{}, fmt.Errorf("reading %s: %w", ConfPath, perr)
		}
		c = Channels{
			TelegramToken:  vals[keyTelegramToken],
			TelegramChat:   vals[keyTelegramChat],
			DiscordWebhook: vals[keyDiscordHook],
			APIURL:         vals[keyAPIURL],
		}
	case errors.Is(err, os.ErrNotExist):
	default:
		return Channels{}, err
	}
	if c.APIURL != "" {
		if err := validateLoopbackURL(c.APIURL); err != nil {
			return Channels{}, err
		}
	}
	return c, nil
}

// SaveChannels writes ConfPath atomically (0600 root:root). Empty
// values are not written.
func SaveChannels(f system.Files, c Channels) error {
	vals := map[string]string{}
	for k, v := range map[string]string{
		keyTelegramToken: c.TelegramToken,
		keyTelegramChat:  c.TelegramChat,
		keyDiscordHook:   c.DiscordWebhook,
		keyAPIURL:        c.APIURL,
	} {
		if v != "" {
			vals[k] = v
		}
	}
	data, err := config.FormatFile(vals)
	if err != nil {
		return err
	}
	if err := f.MkdirAll(filepath.Dir(ConfPath), 0o755, "root", "root"); err != nil {
		return err
	}
	return f.Write(ConfPath, data, 0o600, "root", "root")
}

// Configured lists the usable channels, in the order "telegram", "discord".
func (c Channels) Configured() []string {
	var out []string
	if c.TelegramToken != "" && c.TelegramChat != "" {
		out = append(out, "telegram")
	}
	if c.DiscordWebhook != "" {
		out = append(out, "discord")
	}
	return out
}

// Secrets lists the values to mask in any displayed or logged text.
func (c Channels) Secrets() []string {
	var out []string
	for _, s := range []string{c.TelegramToken, c.DiscordWebhook} {
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}

// ConfSecrets reads the tokens of ConfPath for a masker, without checking
// anything about the file (permissions, API address): a token that is present must be
// masked even if LoadChannels refuses the file. Missing or unreadable: nothing.
func ConfSecrets(f system.Files) []string {
	data, err := f.Read(ConfPath)
	if err != nil {
		return nil
	}
	vals, err := config.ParseFile(bytes.NewReader(data))
	if err != nil {
		return nil
	}
	return Channels{TelegramToken: vals[keyTelegramToken], DiscordWebhook: vals[keyDiscordHook]}.Secrets()
}

// ValidateDiscordURL only accepts https://discord.com/api/webhooks/… or
// https://discordapp.com/api/webhooks/… (without credentials or port). The
// message never quotes the URL: it contains the webhook's secret.
func ValidateDiscordURL(raw string) error {
	bad := errors.New("the Discord webhook URL must start with https://discord.com/api/webhooks/ (or https://discordapp.com/api/webhooks/)")
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Opaque != "" {
		return bad
	}
	if u.Host != "discord.com" && u.Host != "discordapp.com" {
		return bad
	}
	if rest, ok := strings.CutPrefix(u.Path, "/api/webhooks/"); !ok || rest == "" {
		return bad
	}
	return nil
}

// validateLoopbackURL requires http(s)://<loopback>[:port] without credentials.
func validateLoopbackURL(raw string) error {
	bad := errors.New("BASALITH_ALERTS_API_URL must point to a loopback address (127.0.0.1, ::1 or localhost)")
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.Host == "" {
		return bad
	}
	h := u.Hostname()
	if h == "localhost" {
		return nil
	}
	if ip := net.ParseIP(h); ip != nil && ip.IsLoopback() {
		return nil
	}
	return bad
}
