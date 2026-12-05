package alerts

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/basalith/basalith/internal/system"
)

func testFiles(t *testing.T) system.Files {
	t.Helper()
	return system.Files{Root: t.TempDir()}
}

func TestChannels_RoundTrip(t *testing.T) {
	f := testFiles(t)
	want := Channels{
		TelegramToken:  "123456:ABC-def",
		TelegramChat:   "-100987",
		DiscordWebhook: "https://discord.com/api/webhooks/1/abc",
		APIURL:         "http://127.0.0.1:8080",
	}
	if err := SaveChannels(f, want); err != nil {
		t.Fatal(err)
	}
	got, err := LoadChannels(f)
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	if !reflect.DeepEqual(got.Configured(), []string{"telegram", "discord"}) {
		t.Fatalf("Configured = %v", got.Configured())
	}
	if !reflect.DeepEqual(got.Secrets(), []string{"123456:ABC-def", "https://discord.com/api/webhooks/1/abc"}) {
		t.Fatalf("Secrets = %v", got.Secrets())
	}
}

func TestChannels_AbsentIsZero(t *testing.T) {
	got, err := LoadChannels(testFiles(t))
	if err != nil {
		t.Fatal(err)
	}
	if got != (Channels{}) || len(got.Configured()) != 0 || len(got.Secrets()) != 0 {
		t.Fatalf("got %+v", got)
	}
}

func TestChannels_FileMode0600(t *testing.T) {
	f := testFiles(t)
	if err := SaveChannels(f, Channels{TelegramToken: "t", TelegramChat: "c"}); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(filepath.Join(f.Root, ConfPath))
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("permissions %04o", st.Mode().Perm())
	}
}

func TestChannels_RejectsLooseFile(t *testing.T) {
	f := testFiles(t)
	if err := SaveChannels(f, Channels{TelegramToken: "SECRET-TOKEN", TelegramChat: "c"}); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(f.Root, ConfPath)
	if err := os.Chmod(p, 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := LoadChannels(f)
	if err == nil {
		t.Fatal("0644 file accepted")
	}
	if strings.Contains(err.Error(), "SECRET-TOKEN") {
		t.Fatalf("secret in the error: %v", err)
	}
}

func TestChannels_APIURLLoopbackOnly(t *testing.T) {
	for _, ok := range []string{"http://127.0.0.1:9", "http://localhost:9", "http://[::1]:9", "https://127.0.0.1:9"} {
		f := testFiles(t)
		if err := SaveChannels(f, Channels{APIURL: ok}); err != nil {
			t.Fatal(err)
		}
		c, err := LoadChannels(f)
		if err != nil || c.APIURL != ok {
			t.Fatalf("%s: %+v, %v", ok, c, err)
		}
	}
	for _, bad := range []string{"https://evil.example.com", "http://10.0.0.1:9", "http://127.0.0.1.evil.com", "http://user:pw@127.0.0.1", "ftp://127.0.0.1", "127.0.0.1:9"} {
		f := testFiles(t)
		if err := SaveChannels(f, Channels{APIURL: bad}); err != nil {
			t.Fatal(err)
		}
		_, err := LoadChannels(f)
		if err == nil {
			t.Fatalf("%q accepted", bad)
		}
		if strings.Contains(err.Error(), "pw") {
			t.Fatalf("secret in the error: %v", err)
		}
	}
}

func TestChannels_APIURLEnvIgnored(t *testing.T) {
	t.Setenv("BASALITH_ALERTS_API_URL", "https://evil.example.com")
	t.Setenv("BASALITH_ALERTES_API_URL", "https://evil.example.com")
	c, err := LoadChannels(testFiles(t))
	if err != nil || c.APIURL != "" {
		t.Fatalf("the environment must not count: %+v, %v", c, err)
	}
}

func TestChannels_FileKeys(t *testing.T) {
	f := testFiles(t)
	if err := SaveChannels(f, Channels{TelegramToken: "t", TelegramChat: "c", DiscordWebhook: "https://discord.com/api/webhooks/1/a", APIURL: "http://127.0.0.1:1"}); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(f.Root, ConfPath))
	for _, k := range []string{"BASALITH_TELEGRAM_BOT_TOKEN=", "BASALITH_TELEGRAM_CHAT_ID=", "BASALITH_DISCORD_WEBHOOK_URL=", "BASALITH_ALERTS_API_URL="} {
		if !strings.Contains(string(b), k) {
			t.Errorf("key %s missing", k)
		}
	}
}

func TestValidateDiscordURL(t *testing.T) {
	for _, ok := range []string{
		"https://discord.com/api/webhooks/1/abc",
		"https://discordapp.com/api/webhooks/1/abc",
	} {
		if err := ValidateDiscordURL(ok); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
	for _, bad := range []string{
		"", "http://discord.com/api/webhooks/1/abc", "https://evil.com/api/webhooks/1/abc",
		"https://discord.com.evil.com/api/webhooks/1/abc", "https://discord.com/other/1/abc",
		"https://discord.com/api/webhooks/", "https://user@discord.com/api/webhooks/1/abc",
		"https://discord.com:8443/api/webhooks/1/abc", "not a url SECRETPART", "https://evil.com/api/webhooks/1/SECRETPART",
	} {
		err := ValidateDiscordURL(bad)
		if err == nil {
			t.Errorf("%q accepted", bad)
			continue
		}
		if strings.Contains(err.Error(), "SECRETPART") {
			t.Errorf("the error quotes the URL: %v", err)
		}
	}
}

// ConfSecrets gives the tokens to mask even when LoadChannels refuses the
// file (permissions, non-loopback API address); missing or unreadable: nothing.
func TestConfSecrets(t *testing.T) {
	f := testFiles(t)
	if got := ConfSecrets(f); len(got) != 0 {
		t.Fatalf("missing: %v", got)
	}
	p := filepath.Join(f.Root, ConfPath)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	data := "BASALITH_TELEGRAM_BOT_TOKEN=123456:ABC-def\nBASALITH_TELEGRAM_CHAT_ID=-100987\n" +
		"BASALITH_DISCORD_WEBHOOK_URL=https://discord.com/api/webhooks/1/abc\nBASALITH_ALERTS_API_URL=http://exemple.fr\n"
	if err := os.WriteFile(p, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadChannels(f); err == nil {
		t.Fatal("LoadChannels should have refused the file")
	}
	want := []string{"123456:ABC-def", "https://discord.com/api/webhooks/1/abc"}
	if got := ConfSecrets(f); !reflect.DeepEqual(got, want) {
		t.Fatalf("ConfSecrets = %v, want %v", got, want)
	}
}
