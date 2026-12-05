package alerts

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

type recorded struct {
	method, path string
	body         map[string]string
}

func recorder(t *testing.T, status int) (*httptest.Server, func() []recorded) {
	t.Helper()
	var mu sync.Mutex
	var got []recorded
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		m := map[string]string{}
		_ = json.Unmarshal(b, &m)
		mu.Lock()
		got = append(got, recorded{r.Method, r.URL.Path, m})
		mu.Unlock()
		w.WriteHeader(status)
	}))
	t.Cleanup(srv.Close)
	return srv, func() []recorded {
		mu.Lock()
		defer mu.Unlock()
		return append([]recorded(nil), got...)
	}
}

func senderNamed(t *testing.T, c Channels, name string) Sender {
	t.Helper()
	for _, s := range Senders(c, nil) {
		if s.Name() == name {
			return s
		}
	}
	t.Fatalf("no sender %s", name)
	return nil
}

func TestTelegram_SendsJSON(t *testing.T) {
	srv, got := recorder(t, 200)
	s := senderNamed(t, Channels{TelegramToken: "123:tok", TelegramChat: "-42", APIURL: srv.URL}, "telegram")
	if err := s.Send(context.Background(), "hello é"); err != nil {
		t.Fatal(err)
	}
	r := got()
	if len(r) != 1 || r[0].method != "POST" || r[0].path != "/bot123:tok/sendMessage" ||
		r[0].body["chat_id"] != "-42" || r[0].body["text"] != "hello é" {
		t.Fatalf("%+v", r)
	}
}

func TestDiscord_SendsJSON(t *testing.T) {
	srv, got := recorder(t, 204)
	s := senderNamed(t, Channels{DiscordWebhook: "https://discord.com/api/webhooks/1/abc", APIURL: srv.URL}, "discord")
	if err := s.Send(context.Background(), "hello"); err != nil {
		t.Fatal(err)
	}
	r := got()
	if len(r) != 1 || r[0].method != "POST" || r[0].body["content"] != "hello" {
		t.Fatalf("%+v", r)
	}
}

func TestDiscord_APIURLOverride(t *testing.T) {
	srv, got := recorder(t, 204)
	// If the replacement failed, the dedicated client would target discord.com: the
	// test transport makes the test fail instead of going out on the Internet.
	cl := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != strings.TrimPrefix(srv.URL, "http://") {
			t.Errorf("request to %s", r.URL.Host)
		}
		return http.DefaultTransport.RoundTrip(r)
	})}
	c := Channels{DiscordWebhook: "https://discord.com/api/webhooks/1/abc", APIURL: srv.URL}
	var s Sender
	for _, x := range Senders(c, cl) {
		if x.Name() == "discord" {
			s = x
		}
	}
	if err := s.Send(context.Background(), "x"); err != nil {
		t.Fatal(err)
	}
	r := got()
	if len(r) != 1 || r[0].method != "POST" || r[0].path != "/api/webhooks/1/abc" {
		t.Fatalf("%+v", r)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func hangingServer(t *testing.T) *httptest.Server {
	t.Helper()
	done := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-done:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(func() { close(done); srv.Close() })
	return srv
}

func hiddenCases(t *testing.T, mk func(apiURL string) Sender, secrets ...string) {
	t.Helper()
	check := func(label, want string, err error) {
		t.Helper()
		if err == nil {
			t.Fatalf("%s: no error", label)
		}
		var se *SendError
		if !errors.As(err, &se) {
			t.Fatalf("%s: type %T", label, err)
		}
		for _, sec := range secrets {
			if strings.Contains(err.Error(), sec) || strings.Contains(se.Reason, sec) {
				t.Fatalf("%s: secret in %q", label, err.Error())
			}
		}
		if want != "" && se.Reason != want {
			t.Fatalf("%s: reason %q, wanted %q", label, se.Reason, want)
		}
	}
	closed := httptest.NewServer(http.NotFoundHandler())
	closedURL := closed.URL
	closed.Close()
	check("closed", "network unreachable", mk(closedURL).Send(context.Background(), "x"))

	for code, want := range map[int]string{
		401: "token or webhook refused (HTTP 401)", 403: "token or webhook refused (HTTP 403)",
		404: "token or webhook refused (HTTP 404)", 429: "too many messages (HTTP 429)",
		500: "HTTP 500", 302: "HTTP 302",
	} {
		srv, _ := recorder(t, code)
		check(want, want, mk(srv.URL).Send(context.Background(), "x"))
	}

	hang := hangingServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	check("timeout", "timeout exceeded", mk(hang.URL).Send(ctx, "x"))
}

func TestTelegram_ErrorHidesToken(t *testing.T) {
	tok := "987654:SECRET-TOKEN"
	hiddenCases(t, func(api string) Sender {
		return senderNamed(t, Channels{TelegramToken: tok, TelegramChat: "1", APIURL: api}, "telegram")
	}, tok, "SECRET-TOKEN")
}

func TestDiscord_ErrorHidesWebhook(t *testing.T) {
	wh := "https://discord.com/api/webhooks/777/SECRET-HOOK"
	hiddenCases(t, func(api string) Sender {
		return senderNamed(t, Channels{DiscordWebhook: wh, APIURL: api}, "discord")
	}, wh, "SECRET-HOOK", "777")
}

func TestSend_NoRedirect(t *testing.T) {
	var hits int
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits++ }))
	defer target.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/pris", http.StatusTemporaryRedirect)
	}))
	defer srv.Close()
	// Even a supplied client that follows redirects must not follow them.
	cl := &http.Client{}
	var s Sender
	for _, x := range Senders(Channels{TelegramToken: "1:t", TelegramChat: "1", APIURL: srv.URL}, cl) {
		s = x
	}
	if err := s.Send(context.Background(), "x"); err == nil {
		t.Fatal("redirect treated as a success")
	}
	if hits != 0 {
		t.Fatalf("redirect followed (%d)", hits)
	}
}

func TestSend_TimeoutBounded(t *testing.T) {
	prev := sendTimeout
	sendTimeout = 200 * time.Millisecond
	t.Cleanup(func() { sendTimeout = prev })
	hang := hangingServer(t)
	s := senderNamed(t, Channels{TelegramToken: "1:t", TelegramChat: "1", APIURL: hang.URL}, "telegram")
	start := time.Now()
	err := s.Send(context.Background(), "x")
	var se *SendError
	if !errors.As(err, &se) || se.Reason != "timeout exceeded" {
		t.Fatalf("error %v, wanted \"timeout exceeded\"", err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("took %s: the timeout is not applied", d)
	}
}

func TestSendTimeout_Default(t *testing.T) {
	if sendTimeout != 10*time.Second {
		t.Fatalf("default timeout %s, wanted 10s", sendTimeout)
	}
}

func TestSend_Truncates(t *testing.T) {
	srv, got := recorder(t, 200)
	long := strings.Repeat("é", 5000)
	c := Channels{TelegramToken: "1:t", TelegramChat: "1", DiscordWebhook: "https://discord.com/api/webhooks/1/a", APIURL: srv.URL}
	for _, s := range Senders(c, nil) {
		if err := s.Send(context.Background(), long); err != nil {
			t.Fatal(err)
		}
	}
	r := got()
	if len(r) != 2 {
		t.Fatalf("%d requests", len(r))
	}
	for _, x := range r {
		v := x.body["text"]
		max := 4096
		if x.body["content"] != "" {
			v, max = x.body["content"], 2000
		}
		if n := len([]rune(v)); n != max {
			t.Fatalf("%s: %d characters, wanted %d", x.path, n, max)
		}
	}
}

func TestSenders_OnlyConfigured(t *testing.T) {
	if n := len(Senders(Channels{}, nil)); n != 0 {
		t.Fatalf("%d", n)
	}
	if n := len(Senders(Channels{TelegramToken: "t"}, nil)); n != 0 {
		t.Fatalf("Telegram without a chat: %d", n)
	}
}
