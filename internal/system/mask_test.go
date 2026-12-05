package system

import (
	"encoding/base64"
	"net/url"
	"strings"
	"testing"
)

func TestMask_ExactAndEncoded(t *testing.T) {
	const secret = "p@ss/w0rd+x"
	m := NewMasker([]string{secret})
	forms := []string{
		secret,
		url.QueryEscape(secret),
		url.PathEscape(secret),
		base64.StdEncoding.EncodeToString([]byte(secret)),
	}
	for _, f := range forms {
		got := m.Mask("before " + f + " after")
		if strings.Contains(got, f) {
			t.Errorf("form %q remains: %q", f, got)
		}
		if !strings.Contains(got, "***") {
			t.Errorf("no *** for %q: %q", f, got)
		}
	}
}

func TestMask_IgnoresShortAndEmpty(t *testing.T) {
	m := NewMasker([]string{"", "abc"})
	if got := m.Mask("abc abc"); got != "abc abc" {
		t.Errorf("short secret masked: %q", got)
	}
}

func TestMask_DSN(t *testing.T) {
	m := NewMasker(nil)
	for _, scheme := range []string{"postgres", "postgresql"} {
		in := "dsn " + scheme + "://app:s3cret@db:5432/x?sslmode=disable"
		want := "dsn postgresql://***@db:5432/x?sslmode=disable"
		if got := m.Mask(in); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}

func TestMask_Keywords(t *testing.T) {
	m := NewMasker(nil)
	for _, in := range []string{
		"password=abc", "PASSWORD 'abc'", "Password: abc",
		"secret=abc", "token=abc", "x?a=1&token=abc&b=2",
	} {
		got := m.Mask(in)
		if strings.Contains(got, "abc") {
			t.Errorf("%q → %q still contains abc", in, got)
		}
		if !strings.Contains(got, "***") {
			t.Errorf("%q → %q without ***", in, got)
		}
	}
	if got := m.Mask("x?token=abc&b=2"); got != "x?token=***&b=2" {
		t.Errorf("the end of the value is not respected: %q", got)
	}
}

func TestMask_LeavesOrdinaryText(t *testing.T) {
	m := NewMasker([]string{"s3cret-value"})
	in := "connection accepted on 6432"
	if got := m.Mask(in); got != in {
		t.Errorf("text modified: %q", got)
	}
}

func TestMaskDBLog(t *testing.T) {
	m := NewMasker(nil)
	for _, p := range []string{"DETAIL:", "STATEMENT:", "CONTEXT:",
		"2026-11-14 10:00:00.000 UTC [12] DETAIL:", "2026-11-14T10:00:00Z STATEMENT:"} {
		if _, keep := m.MaskDBLog(p + "  Key (email)=(a@b.c) already exists."); keep {
			t.Errorf("%q: line kept", p)
		}
	}

	line, keep := m.MaskDBLog(`ERROR:  duplicate key value violates unique constraint "u" Key (email)=(a@b.c)`)
	if !keep || strings.Contains(line, "a@b.c") || !strings.Contains(line, "Key (email)=(…)") {
		t.Errorf("key not emptied: %q keep=%v", line, keep)
	}

	line, keep = m.MaskDBLog("LOG:  statement: select 'secret-value'")
	if !keep || strings.Contains(line, "secret-value") || !strings.Contains(line, "'…'") {
		t.Errorf("literal not emptied: %q keep=%v", line, keep)
	}

	line, _ = m.MaskDBLog("LOG:  x ''  y 'it''s'")
	if strings.Count(line, "'…'") != 2 {
		t.Errorf("empty or escaped literals: %q", line)
	}
}

func TestMask_KeywordQuotedValues(t *testing.T) {
	m := NewMasker(nil)
	cases := map[string]string{
		`password='my secret pass'`:        "my",
		`PASSWORD 'it''s'`:                 "it",
		`password='a\'b c'`:                "b c",
		`password="a \"b\" c"`:             "b",
		`{"password":"abc12345"}`:          "abc12345",
		`{"password": "a b"}`:              "a b",
		`secret_key=zzz999`:                "zzz999",
		`access_token: zzz999`:             "zzz999",
		`api_key=zzz999 api-key=yyy888`:    "yyy888",
		`apikey=zzz999 passwd=qqq pwd=rrr`: "rrr",
		`CREATE ROLE x PASSWORD $$zz yy$$`: "yy",
		`PASSWORD $tag$zz yy$tag$ after`:   "yy",
		`password='unterminated rest`:      "rest",
		`passwd=qqq pwd=rrr`:               "qqq",
	}
	for in, leak := range cases {
		got := m.Mask(in)
		if strings.Contains(got, leak) || !strings.Contains(got, "***") {
			t.Errorf("%q → %q (leak %q)", in, got, leak)
		}
	}
	if got := m.Mask("the token expires tomorrow"); got != "the token expires tomorrow" {
		t.Errorf("ordinary text modified: %q", got)
	}
}

func TestMask_URLUserinfo(t *testing.T) {
	m := NewMasker(nil)
	cases := map[string]string{
		"postgres://u:p@ss@db/x":        "postgresql://***@db/x",
		"postgresql://u:p@ss@db/x":      "postgresql://***@db/x",
		"redis://:topsecret@cache:6379": "redis://***@cache:6379",
		"https://u:pw@ex.org/a@b":       "https://***@ex.org/a@b",
	}
	for in, want := range cases {
		if got := m.Mask(in); got != want {
			t.Errorf("%q → %q, want %q", in, got, want)
		}
	}
}

func TestMaskDBLog_DropAndPayloads(t *testing.T) {
	m := NewMasker(nil)
	for _, in := range []string{
		"2026-11-14 ERROR: x DETAIL: Key (a)=(b)",
		"LOG: foo STATEMENT: select 1",
		"foo CONTEXT: bar",
	} {
		if _, keep := m.MaskDBLog(in); keep {
			t.Errorf("%q kept", in)
		}
	}
	line, keep := m.MaskDBLog("ERROR: null value Failing row contains (1, secret-row, x).")
	if !keep || strings.Contains(line, "secret-row") || !strings.Contains(line, "Failing row contains (…)") {
		t.Errorf("Failing row: %q", line)
	}
	line, _ = m.MaskDBLog("LOG: duration: 1 ms parameters: $1 = 'zz', $2 = 'yy'")
	if strings.Contains(line, "zz") || strings.Contains(line, "$1") || !strings.Contains(line, "parameters: …") {
		t.Errorf("parameters: %q", line)
	}
}

func TestMaskDBLog_ContinuationAndUnterminated(t *testing.T) {
	m := NewMasker(nil)
	for _, in := range []string{"\tselect secret", "  rest of the query"} {
		if _, keep := m.MaskDBLog(in); keep {
			t.Errorf("continuation line %q kept", in)
		}
	}
	line, keep := m.MaskDBLog("LOG: statement: select 'abc def")
	if !keep || strings.Contains(line, "abc") || !strings.HasSuffix(line, "'…") {
		t.Errorf("unterminated literal: %q", line)
	}
}

func TestMaskDBLog_KeyValueWithParen(t *testing.T) {
	m := NewMasker(nil)
	line, _ := m.MaskDBLog("ERROR: Key (email)=(a)b@c.d) already exists.")
	if strings.Contains(line, "b@c.d") || !strings.Contains(line, "Key (email)=(…)") {
		t.Errorf("parenthesis in the value: %q", line)
	}
}

func TestMask_SecretVariants(t *testing.T) {
	const secret = "p@ss/w0rd+x"
	m := NewMasker([]string{"  " + secret + "\n"})
	forms := []string{
		strings.ToLower(url.QueryEscape(secret)),
		strings.ToLower(url.PathEscape(secret)),
		base64.URLEncoding.EncodeToString([]byte(secret)),
		base64.RawStdEncoding.EncodeToString([]byte(secret)),
		base64.RawURLEncoding.EncodeToString([]byte(secret)),
		secret,
	}
	for _, f := range forms {
		if got := m.Mask("a " + f + " b"); strings.Contains(got, f) {
			t.Errorf("form %q remains: %q", f, got)
		}
	}
}

func TestMaskDBLog_KeyOnExpression(t *testing.T) {
	m := NewMasker(nil)
	for _, in := range []string{
		"ERROR: Key (lower(email::text))=(a@b.c) already exists.",
		`{"message":"x","detail":"Key (lower(email))=(a@b.c) already exists."}`,
	} {
		line, keep := m.MaskDBLog(in)
		if !keep || strings.Contains(line, "a@b.c") || !strings.Contains(line, "=(…)") {
			t.Errorf("%q → %q", in, line)
		}
	}
}

func TestMask_SQLStringPrefixes(t *testing.T) {
	m := NewMasker(nil)
	for _, in := range []string{`PASSWORD E'abc'`, `PASSWORD U&'abc'`, `password=E'abc'`} {
		if got := m.Mask(in); strings.Contains(got, "abc") || strings.Contains(got, "'") {
			t.Errorf("%q → %q", in, got)
		}
	}
}

func TestMask_DollarQuoting(t *testing.T) {
	m := NewMasker(nil)
	if got := m.Mask("PASSWORD $a$x$b$leak$a$"); strings.Contains(got, "leak") || strings.Contains(got, "x") {
		t.Errorf("different tags: %q", got)
	}
	if got := m.Mask("PASSWORD $$never closed"); strings.Contains(got, "never") || strings.Contains(got, "closed") {
		t.Errorf("not closed: %q", got)
	}
	if got := m.Mask("PASSWORD $t$zz$t$ after"); !strings.HasSuffix(got, "after") || strings.Contains(got, "zz") {
		t.Errorf("closed: %q", got)
	}
}
