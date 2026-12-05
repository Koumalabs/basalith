package alerts

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/hostcheck"
	"github.com/basalith/basalith/internal/install"
	"github.com/basalith/basalith/internal/store"
)

const (
	testToken   = "123456:ABC-tres-secret"
	testWebhook = "https://discord.com/api/webhooks/42/webhook-very-secret"
)

// fakeSender notes the texts received and returns err.
type fakeSender struct {
	name string
	err  error
	sent []string
}

func (s *fakeSender) Name() string { return s.name }
func (s *fakeSender) Send(_ context.Context, text string) error {
	if s.err != nil {
		return s.err
	}
	s.sent = append(s.sent, text)
	return nil
}

func diskDetect(now time.Time) DetectDeps {
	d := baseDeps(now)
	d.Health = func(context.Context, []string) []hostcheck.Result {
		return []hostcheck.Result{{ID: "disk", Title: "Disk", Status: hostcheck.Failed, Blocking: true,
			Detail: "8% free on /var/lib (more than 10% needed)", Fix: "Free some space."}}
	}
	return d
}

func TestCheck_SendFailureLogsNoSecret(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(srv.Close)
	ch := Channels{TelegramToken: testToken, TelegramChat: "-100", DiscordWebhook: testWebhook, APIURL: srv.URL}
	// A sender whose error copies the URL: the log masks it all the same.
	leaky := &fakeSender{name: "discord", err: fmt.Errorf("Post %q: connection refused", testWebhook+"?token="+testToken)}
	senders := []Sender{Senders(ch, nil)[0], leaky}

	f := testFiles(t)
	var log bytes.Buffer
	err := Check(context.Background(), CheckDeps{Files: f, Detect: diskDetect(t0), Channels: ch, Senders: senders,
		Host: testHost, Log: &log, Now: func() time.Time { return t0 }})
	require.NoError(t, err)
	out := log.String()
	assert.Contains(t, out, "alerts: send telegram failed: token or webhook refused (HTTP 401) (new attempt in 5 min)\n")
	assert.Contains(t, out, "alerts: send discord failed: ")
	assert.Contains(t, out, "(new attempt in 5 min)")
	assert.NotContains(t, out, testToken)
	assert.NotContains(t, out, testWebhook)
	assert.NotContains(t, out, "webhook-very-secret")

	st, err := LoadState(f)
	require.NoError(t, err)
	require.Contains(t, st.Entries, "disk", "the entry stays, to retry")
	assert.Empty(t, st.Entries["disk"].Sent)

	// The next check retries both channels.
	tg, dc := &fakeSender{name: "telegram"}, &fakeSender{name: "discord"}
	require.NoError(t, Check(context.Background(), CheckDeps{Files: f, Detect: diskDetect(t0.Add(5 * time.Minute)), Channels: ch,
		Senders: []Sender{tg, dc}, Host: testHost, Log: &log, Now: func() time.Time { return t0.Add(5 * time.Minute) }}))
	assert.Len(t, tg.sent, 1)
	assert.Len(t, dc.sent, 1)
}

func TestCheck_RedactsMessageText(t *testing.T) {
	d := baseDeps(t0)
	d.Health = func(context.Context, []string) []hostcheck.Result {
		return []hostcheck.Result{{ID: "disk", Title: "Disk", Status: hostcheck.Failed, Detail: "token " + testToken, Fix: "x"}}
	}
	tg := &fakeSender{name: "telegram"}
	var log bytes.Buffer
	require.NoError(t, Check(context.Background(), CheckDeps{Files: testFiles(t), Detect: d,
		Channels: Channels{TelegramToken: testToken, TelegramChat: "1"}, Senders: []Sender{tg},
		Host: testHost, Log: &log, Now: func() time.Time { return t0 }}))
	require.Len(t, tg.sent, 1)
	assert.NotContains(t, tg.sent[0], testToken)
	assert.NotContains(t, log.String(), testToken)
}

func TestCheck_RestartDoesNotResend(t *testing.T) {
	f := testFiles(t)
	run := func(now time.Time) (*fakeSender, *fakeSender) {
		tg, dc := &fakeSender{name: "telegram"}, &fakeSender{name: "discord"}
		require.NoError(t, Check(context.Background(), CheckDeps{Files: f, Detect: diskDetect(now),
			Senders: []Sender{tg, dc}, Host: testHost, Log: &bytes.Buffer{}, Now: func() time.Time { return now }}))
		return tg, dc
	}
	tg, dc := run(t0)
	assert.Len(t, tg.sent, 1)
	assert.Len(t, dc.sent, 1)
	assert.Contains(t, tg.sent[0], "Problem: Disk")

	// A new process (the next timer run) reads the state again: nothing goes out again.
	st, err := LoadState(f)
	require.NoError(t, err)
	require.NoError(t, SaveState(f, st))
	tg, dc = run(t0.Add(5 * time.Minute))
	assert.Empty(t, tg.sent)
	assert.Empty(t, dc.sent)

	fi, err := os.Stat(filepath.Join(f.Root, StatePath))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), fi.Mode().Perm())
}

func TestCheck_UnwritableStateSendsNothing(t *testing.T) {
	f := testFiles(t)
	// /var/lib/basalith is a file: the state cannot be written.
	require.NoError(t, os.MkdirAll(filepath.Join(f.Root, "/var/lib"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(f.Root, "/var/lib/basalith"), nil, 0o644))
	tg := &fakeSender{name: "telegram"}
	var log bytes.Buffer
	err := Check(context.Background(), CheckDeps{Files: f, Detect: diskDetect(t0), Senders: []Sender{tg},
		Host: testHost, Log: &log, Now: func() time.Time { return t0 }})
	require.Error(t, err)
	assert.Empty(t, tg.sent, "without a saved state, every check would resend everything")
}

func TestCheck_CorruptStateStartsOver(t *testing.T) {
	f := testFiles(t)
	require.NoError(t, os.MkdirAll(filepath.Join(f.Root, "/var/lib/basalith"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(f.Root, StatePath), []byte("{"), 0o600))
	tg := &fakeSender{name: "telegram"}
	var log bytes.Buffer
	require.NoError(t, Check(context.Background(), CheckDeps{Files: f, Detect: diskDetect(t0), Senders: []Sender{tg},
		Host: testHost, Log: &log, Now: func() time.Time { return t0 }}))
	assert.Len(t, tg.sent, 1)
	assert.Contains(t, log.String(), "unreadable")
	st, err := LoadState(f)
	require.NoError(t, err)
	assert.Contains(t, st.Entries, "disk")
}

func TestTest_EachChannel(t *testing.T) {
	ok, bad := &fakeSender{name: "telegram"}, &fakeSender{name: "discord", err: &SendError{"discord", "network unreachable"}}
	got := Test(context.Background(), []Sender{ok, bad}, testHost)
	require.Len(t, got, 2)
	assert.Equal(t, "telegram", got[0].Channel)
	assert.NoError(t, got[0].Err)
	assert.Equal(t, "discord", got[1].Channel)
	assert.Error(t, got[1].Err)
	assert.Equal(t, []string{"Basalith · db.exemple.com\nTest message: alerts reach you here."}, ok.sent)
}

func TestCheck_StateFileHasNoSecret(t *testing.T) {
	d := baseDeps(t0)
	d.Health = func(context.Context, []string) []hostcheck.Result {
		return []hostcheck.Result{{ID: "disk", Title: "Disk", Status: hostcheck.Failed,
			Detail: "token " + testToken + "; postgres://basalith:hunter2@127.0.0.1/basalith", Fix: "see " + testWebhook}}
	}
	f := testFiles(t)
	require.NoError(t, Check(context.Background(), CheckDeps{Files: f, Detect: d,
		Channels: Channels{TelegramToken: testToken, TelegramChat: "1", DiscordWebhook: testWebhook},
		Senders:  []Sender{&fakeSender{name: "telegram"}}, Host: testHost, Log: &bytes.Buffer{}, Now: func() time.Time { return t0 }}))
	raw, err := os.ReadFile(filepath.Join(f.Root, StatePath))
	require.NoError(t, err)
	for _, s := range []string{testToken, testWebhook, "hunter2", "postgres://"} {
		assert.NotContains(t, string(raw), s)
	}
}

func TestCheck_NoChannelSkipsEverything(t *testing.T) {
	d := baseDeps(t0)
	d.Health = func(context.Context, []string) []hostcheck.Result { t.Fatal("Health must not run"); return nil }
	d.Overview = func(context.Context) install.Overview {
		t.Fatal("Overview must not run")
		return install.Overview{}
	}
	d.Memory = func(context.Context, time.Time) ([]store.MemPoint, error) {
		t.Fatal("no Postgres")
		return nil, nil
	}
	d.Projects = func(context.Context) ([]string, error) { t.Fatal("no Postgres"); return nil, nil }
	f := testFiles(t)
	require.NoError(t, Check(context.Background(), CheckDeps{Files: f, Detect: d, Host: testHost, Log: &bytes.Buffer{}, Now: func() time.Time { return t0 }}))
	_, err := os.Stat(filepath.Join(f.Root, StatePath))
	assert.True(t, os.IsNotExist(err))
}

func TestLoadState_Version1(t *testing.T) {
	f := testFiles(t)
	require.NoError(t, os.MkdirAll(filepath.Join(f.Root, "/var/lib/basalith"), 0o755))
	v1 := `{"Version":1,"Entries":{"disk":{"Key":"disk","Title":"Disk","Detail":"d","Fix":"f","Stage":"","Repeat":86400000000000,"Event":false,"Since":"2026-11-13T10:00:00Z","Sent":{"telegram":"2026-11-13T10:00:00Z"},"Absent":0,"ResolvedSent":null}}}`
	require.NoError(t, os.WriteFile(filepath.Join(f.Root, StatePath), []byte(v1), 0o600))
	st, err := LoadState(f)
	require.NoError(t, err)
	require.Contains(t, st.Entries, "disk")
	assert.Equal(t, t0, st.Entries["disk"].Sent["telegram"])
	// Nothing goes out again: the previous state is carried over as is.
	_, msgs := Plan(st, []Problem{diskProblem()}, []string{"telegram"}, testHost, t0.Add(5*time.Minute))
	assert.Empty(t, msgs)
	require.NoError(t, SaveState(f, st))
	st, err = LoadState(f)
	require.NoError(t, err)
	assert.Equal(t, stateVersion, st.Version)
}

func TestCheck_LogsCappedMessage(t *testing.T) {
	f := testFiles(t)
	var log bytes.Buffer
	tg := &fakeSender{name: "telegram"}
	for i := 0; i < 288; i++ {
		now := t0.Add(time.Duration(i) * 5 * time.Minute)
		d := diskDetect(now)
		if i%14 != 0 {
			d = baseDeps(now)
		}
		require.NoError(t, Check(context.Background(), CheckDeps{Files: f, Detect: d,
			Channels: Channels{TelegramToken: testToken, TelegramChat: "1"}, Senders: []Sender{tg},
			Host: testHost, Log: &log, Now: func() time.Time { return now }}))
	}
	assert.Len(t, tg.sent, MaxPerDay)
	assert.Contains(t, log.String(), "alerts: disk: message held (cap of 4 per 24 h)\n")
	assert.NotContains(t, log.String(), testToken)
}

func TestLoadState_Version2(t *testing.T) {
	f := testFiles(t)
	require.NoError(t, os.MkdirAll(filepath.Join(f.Root, "/var/lib/basalith"), 0o755))
	v2 := `{"Version":2,"Entries":{"cert":{"Key":"cert","Title":"Certificat","Detail":"d","Fix":"f","Stage":"3d","Repeat":0,"Event":false,"Since":"2026-11-13T10:00:00Z","Sent":{"telegram":"2026-11-13T10:00:00Z"},"Absent":0,"ResolvedSent":null,"Flapping":true}},"Recent":{"disk":{"Key":"disk","Since":"2026-11-13T09:00:00Z","Sent":{"telegram":"2026-11-13T09:00:00Z"},"ResolvedSent":{"telegram":true},"ResolvedAt":"2026-11-13T09:40:00Z"}}}`
	require.NoError(t, os.WriteFile(filepath.Join(f.Root, StatePath), []byte(v2), 0o600))
	st, err := LoadState(f)
	require.NoError(t, err)
	assert.Equal(t, 2, st.Entries["cert"].Rank, "the stage already announced")
	assert.Equal(t, t0, st.Entries["cert"].LastSeen)
	// The stage already announced does not go out again; the disk, last seen
	// more than an hour before, is a new episode.
	_, msgs := Plan(st, []Problem{certProblem(Stage3Days), diskProblem()}, []string{"telegram"}, testHost, t0.Add(5*time.Minute))
	require.Len(t, msgs, 1)
	assert.Equal(t, Message{Channel: "telegram", Key: "disk", Kind: "problem", Text: msgs[0].Text}, msgs[0])
	// Came back within the hour of its last pass: reopened without a message.
	_, msgs = Plan(st, []Problem{diskProblem()}, []string{"telegram"}, testHost, t0.Add(-15*time.Minute))
	assert.Empty(t, msgs)
}

// M-3: two checks at the same time (the timer and one run by
// hand) would read the same state and send twice. The second waits for the
// first (state lock), then reads the state again: nothing is resent.
func TestCheck_StateLockSerializes(t *testing.T) {
	f := testFiles(t)
	require.NoError(t, os.MkdirAll(filepath.Join(f.Root, "/var/lib/basalith"), 0o755))
	held, err := f.OpenLock(StateLockPath, 0o600)
	require.NoError(t, err)
	require.NoError(t, syscall.Flock(int(held.Fd()), syscall.LOCK_EX|syscall.LOCK_NB))

	tg := &fakeSender{name: "telegram"}
	var log bytes.Buffer
	deps := CheckDeps{Files: f, Detect: diskDetect(t0), Senders: []Sender{tg},
		Host: testHost, Log: &log, Now: func() time.Time { return t0 }, StateLockWait: 50 * time.Millisecond}
	err = Check(context.Background(), deps)
	require.Error(t, err)
	assert.Equal(t, ErrCheckBusy, err)
	assert.Empty(t, tg.sent, "nothing is sent without the lock")

	// Released during the wait: the check goes through, only once.
	go func() { time.Sleep(100 * time.Millisecond); _ = held.Close() }()
	deps.StateLockWait = 5 * time.Second
	require.NoError(t, Check(context.Background(), deps))
	require.Len(t, tg.sent, 1)
	require.NoError(t, Check(context.Background(), deps))
	assert.Len(t, tg.sent, 1, "the state read under the lock: no duplicate")
}

func TestTest_OnlyChannel(t *testing.T) {
	tg, dc := &fakeSender{name: "telegram"}, &fakeSender{name: "discord"}
	got := Test(context.Background(), []Sender{tg, dc}, testHost, "discord")
	require.Len(t, got, 1)
	assert.Equal(t, "discord", got[0].Channel)
	assert.Empty(t, tg.sent)
	assert.Len(t, dc.sent, 1)
}
