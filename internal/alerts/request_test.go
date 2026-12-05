package alerts

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const goodID = "0123456789abcdef0123456789abcdef"

var tReq = time.Date(2026, 11, 16, 12, 0, 0, 0, time.UTC)

func req(t *testing.T, at time.Time, extra string) []byte {
	t.Helper()
	ts, _ := json.Marshal(at)
	return []byte(`{"id":"` + goodID + `","at":` + string(ts) + extra + `}`)
}

func TestParseRequest(t *testing.T) {
	const secret = "SECRETVALUE"
	hook := `"https://discord.com/api/webhooks/1/` + secret + `"`
	ok := []struct {
		name  string
		extra string
		want  Action
	}{
		{"configure discord", `,"action":"configure","channel":"discord","values":[` + hook + `]`, ActConfigure},
		{"configure telegram + watch", `,"action":"configure","channel":"telegram","values":["1:a","-1"],"watch":true`, ActConfigure},
		{"remove", `,"action":"remove","channel":"discord","watch":false`, ActRemove},
		{"remove without watch", `,"action":"remove","channel":"telegram"`, ActRemove},
		{"test", `,"action":"test","channel":"discord"`, ActTest},
		{"watch", `,"action":"watch","watch":true`, ActWatch},
	}
	for _, c := range ok {
		t.Run(c.name, func(t *testing.T) {
			r, err := ParseRequest(req(t, tReq.Add(-2*time.Second), c.extra), tReq)
			if err != nil {
				t.Fatal(err)
			}
			if r.Action != c.want || r.ID != goodID {
				t.Fatalf("got %+v", r)
			}
		})
	}

	bad := []struct {
		name string
		raw  []byte
	}{
		{"unknown field", req(t, tReq, `,"action":"test","channel":"discord","zzz":1`)},
		{"too big", req(t, tReq, `,"action":"test","channel":"discord","values":["`+strings.Repeat("a", MaxRequestSize)+`"]`)},
		{"text after", append(req(t, tReq, `,"action":"test","channel":"discord"`), []byte(` x`)...)},
		{"two objects", append(req(t, tReq, `,"action":"test","channel":"discord"`), req(t, tReq, `,"action":"test","channel":"discord"`)...)},
		{"non-hex ID", []byte(`{"id":"` + strings.Repeat("z", 32) + `","at":"2026-11-16T12:00:00Z","action":"test","channel":"discord"}`)},
		{"short ID", []byte(`{"id":"abc","at":"2026-11-16T12:00:00Z","action":"test","channel":"discord"}`)},
		{"46 s", req(t, tReq.Add(-46*time.Second), `,"action":"test","channel":"discord"`)},
		{"future +10 s", req(t, tReq.Add(10*time.Second), `,"action":"test","channel":"discord"`)},
		{"null at", []byte(`{"id":"` + goodID + `","action":"test","channel":"discord"}`)},
		{"slack channel", req(t, tReq, `,"action":"test","channel":"slack"`)},
		{"missing channel", req(t, tReq, `,"action":"test"`)},
		{"unknown action", req(t, tReq, `,"action":"destroy","channel":"discord"`)},
		{"discord 2 values", req(t, tReq, `,"action":"configure","channel":"discord","values":["a","b"]`)},
		{"telegram 1 value", req(t, tReq, `,"action":"configure","channel":"telegram","values":["a"]`)},
		{"configure without values", req(t, tReq, `,"action":"configure","channel":"discord"`)},
		{"values with test", req(t, tReq, `,"action":"test","channel":"discord","values":["a"]`)},
		{"test with watch", req(t, tReq, `,"action":"test","channel":"discord","watch":true`)},
		{"watching without watch", req(t, tReq, `,"action":"watch"`)},
		{"watching with channel", req(t, tReq, `,"action":"watch","channel":"discord","watch":true`)},
		{"not json", []byte(`not json ` + secret)},
		{"empty", nil},
	}
	for _, c := range bad {
		t.Run(c.name, func(t *testing.T) {
			_, err := ParseRequest(c.raw, tReq)
			if err == nil {
				t.Fatal("refusal expected")
			}
			for _, leak := range []string{secret, "zzz", "slack", "destroy", "not json"} {
				if strings.Contains(err.Error(), leak) {
					t.Fatalf("the message quotes a value received: %q", err)
				}
			}
		})
	}
}

func TestParseRequest_AgeBounds(t *testing.T) {
	for _, d := range []time.Duration{-MaxRequestAge, 5 * time.Second} {
		if _, err := ParseRequest(req(t, tReq.Add(d), `,"action":"test","channel":"discord"`), tReq); err != nil {
			t.Fatalf("%v: %v", d, err)
		}
	}
}

func TestNormalizeValues(t *testing.T) {
	got, err := NormalizeValues("discord", []string{"  https://discord.com/api/webhooks/1/abc\n"})
	if err != nil || len(got) != 1 || got[0] != "https://discord.com/api/webhooks/1/abc" {
		t.Fatalf("got %q, %v", got, err)
	}
	if _, err := NormalizeValues("discord", []string{"https://discord.com/api/webhooks/1/abc\nX"}); err == nil {
		t.Fatal("control character accepted")
	}
	_, err = NormalizeValues("discord", []string{`"https://discord.com/api/webhooks/1/abc"`})
	if err == nil || !strings.Contains(err.Error(), "without quotation marks") || strings.Contains(err.Error(), "abc") {
		t.Fatalf("quotation marks: %v", err)
	}
	if _, err := NormalizeValues("discord", []string{"http://evil.example/x"}); err == nil {
		t.Fatal("refused URL expected")
	}
	tg, err := NormalizeValues("telegram", []string{" 123456:ABC-def\n", "@moncanal "})
	if err != nil || tg[0] != "123456:ABC-def" || tg[1] != "@moncanal" {
		t.Fatalf("telegram: %q, %v", tg, err)
	}
	for _, v := range [][]string{{"token", "-1"}, {"1:a", "abc"}, {"1:a"}, {"1:a", "-1", "x"}} {
		if _, err := NormalizeValues("telegram", v); err == nil {
			t.Fatalf("%q accepted", v)
		}
	}
	if _, err := NormalizeValues("slack", []string{"x"}); err == nil {
		t.Fatal("unknown channel accepted")
	}
}

func TestResult_RoundTrip(t *testing.T) {
	f := testFiles(t)
	if r, err := ReadResult(f); err != nil || r.Last != nil || r.Tests != nil {
		t.Fatalf("missing: %+v, %v", r, err)
	}
	if err := os.MkdirAll(filepath.Join(f.Root, filepath.Dir(ResultPath)), 0o755); err != nil {
		t.Fatal(err)
	}
	long := strings.Repeat("é", 400)
	want := Result{
		Last:  &Outcome{ID: goodID, Action: ActTest, Channel: "discord", OK: true, Message: long, At: tReq},
		Tests: map[string]Outcome{"discord": {ID: goodID, Action: ActTest, Channel: "discord", Message: "ok", At: tReq}},
	}
	if err := WriteResult(f, want); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(filepath.Join(f.Root, ResultPath))
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o640 {
		t.Fatalf("permissions %04o", st.Mode().Perm())
	}
	got, err := ReadResult(f)
	if err != nil {
		t.Fatal(err)
	}
	if n := len([]rune(got.Last.Message)); n != 300 {
		t.Fatalf("message of %d characters", n)
	}
	if got.Tests["discord"].Message != "ok" || !got.Last.At.Equal(tReq) {
		t.Fatalf("got %+v", got)
	}
	if len([]rune(want.Last.Message)) != 400 {
		t.Fatal("WriteResult modified the argument")
	}
}

func TestReadResult_Refuses(t *testing.T) {
	f := testFiles(t)
	p := filepath.Join(f.Root, ResultPath)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(strings.Repeat(" ", 64*1024+1)), 0o640); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadResult(f); err == nil {
		t.Fatal("file too big accepted")
	}
	os.Remove(p)
	if err := os.Symlink("/etc/passwd", p); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadResult(f); err == nil {
		t.Fatal("symbolic link accepted")
	}
	os.Remove(p)
	if err := os.WriteFile(p, []byte("{not json"), 0o640); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadResult(f); err == nil {
		t.Fatal("invalid JSON accepted")
	}
}

func TestWriteResult_Redacts(t *testing.T) {
	f := testFiles(t)
	if err := os.MkdirAll(filepath.Join(f.Root, filepath.Dir(ResultPath)), 0o755); err != nil {
		t.Fatal(err)
	}
	const confHook = "https://discord.com/api/webhooks/1/FROMCONF"
	const reqHook = "https://discord.com/api/webhooks/2/FROMREQUEST"
	if err := SaveChannels(f, Channels{DiscordWebhook: confHook}); err != nil {
		t.Fatal(err)
	}
	r := Result{
		Last:  &Outcome{ID: goodID, Action: ActConfigure, Message: "refusal of " + reqHook + " and " + confHook, At: tReq},
		Tests: map[string]Outcome{"discord": {ID: goodID, Message: confHook + strings.Repeat("x", 500), At: tReq}},
	}
	if err := WriteResult(f, r, reqHook); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(f.Root, ResultPath))
	if err != nil {
		t.Fatal(err)
	}
	for _, leak := range []string{"FROMCONF", "FROMREQUEST"} {
		if strings.Contains(string(data), leak) {
			t.Fatalf("secret %s written to disk", leak)
		}
	}
	got, err := ReadResult(f)
	if err != nil || len([]rune(got.Tests["discord"].Message)) > 300 {
		t.Fatalf("%v", err)
	}
}
