package console

import (
	"encoding/base64"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/config"
)

func testHandler() http.Handler {
	api := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte("api"))
	})
	assets := fstest.MapFS{
		"index.html":  {Data: []byte("<p>spa</p>")},
		"assets/x.js": {Data: []byte("console.log(1)")},
	}
	return Handler(api, assets, []string{"127.0.0.1:7400"})
}

func get(h http.Handler, method, path, host string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, nil)
	r.Host = host
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestHandler_SPAFallback(t *testing.T) {
	h := testHandler()
	const host = "127.0.0.1:7400"

	w := get(h, "GET", "/projects/pilote", host)
	assert.Equal(t, 200, w.Code)
	assert.Contains(t, w.Body.String(), "<p>spa</p>")
	assert.Equal(t, "no-store", w.Header().Get("Cache-Control"))

	w = get(h, "GET", "/assets/x.js", host)
	assert.Equal(t, 200, w.Code)
	assert.Equal(t, "console.log(1)", w.Body.String())
	assert.Equal(t, "public, max-age=31536000, immutable", w.Header().Get("Cache-Control"))

	w = get(h, "GET", "/api/v1/unknown", host)
	assert.Equal(t, 404, w.Code)
	assert.Equal(t, "api", w.Body.String())

	w = get(h, "GET", "/assets/absent", host)
	assert.Equal(t, 404, w.Code)
	w = get(h, "GET", "/assets/absent.js", host)
	assert.Equal(t, 404, w.Code)
	assert.NotContains(t, w.Body.String(), "spa")

	w = get(h, "POST", "/projects/pilote", host)
	assert.Equal(t, 405, w.Code)

	w = get(h, "HEAD", "/projects/pilote", host)
	assert.Equal(t, 200, w.Code)
}

func TestHandler_HostCheckOnUI(t *testing.T) {
	w := get(testHandler(), "GET", "/", "evil.example")
	assert.Equal(t, 421, w.Code)
	assert.Equal(t, "nosniff", w.Header().Get("X-Content-Type-Options"))
	w = get(testHandler(), "GET", "/", "127.0.0.1:7400")
	assert.Equal(t, 200, w.Code)
	assert.Equal(t, "nosniff", w.Header().Get("X-Content-Type-Options"))
}

func TestCheckListenAddr(t *testing.T) {
	for _, a := range []string{"0.0.0.0:7400", "[::]:7400", "203.0.113.10:7400", "example.com:7400", ":7400", "nonsense", "0:7400", "127.1:7400", "[::ffff:203.0.113.10]:7400"} {
		err := CheckListenAddr(a, false)
		require.Error(t, err, a)
		if a != "nonsense" {
			assert.Contains(t, err.Error(), "The console must not listen on "+a+": it is never exposed to the Internet in v1.")
		}
		assert.NoError(t, CheckListenAddr(a, true), a)
	}
	for _, a := range []string{"127.0.0.1:7400", "127.0.0.1:0", "[::1]:7400", "100.64.0.10:0", "100.127.255.254:7400", "localhost:7400"} {
		assert.NoError(t, CheckListenAddr(a, false), a)
	}
	assert.Error(t, CheckListenAddr("100.128.0.1:7400", false))
}

func TestAllowedHosts(t *testing.T) {
	got := AllowedHosts([]string{"127.0.0.1:7400", "[::1]:7401", "100.64.0.10:7400"}, []string{"c.ts.net"})
	assert.ElementsMatch(t, []string{"127.0.0.1:7400", "localhost:7400", "[::1]:7401", "localhost:7401", "100.64.0.10:7400", "c.ts.net"}, got)
}

func TestServe_RefusesPublicBeforeListening(t *testing.T) {
	err := Serve(t.Context(), []string{"127.0.0.1:0", "0.0.0.0:7400"}, http.NotFoundHandler(), false)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "0.0.0.0:7400")
}

func TestHandler_FallbackWithoutIndex(t *testing.T) {
	api := http.NotFoundHandler()
	const host = "127.0.0.1:7400"

	// Interface not built: dist only holds .gitkeep.
	h := Handler(api, fstest.MapFS{".gitkeep": {}}, []string{host})
	for _, p := range []string{"/", "/projects/pilote", "/index.html"} {
		w := get(h, "GET", p, host)
		assert.Equal(t, 200, w.Code, p)
		assert.Contains(t, w.Body.String(), "make build", p)
		assert.Contains(t, w.Body.String(), "was not built", p)
		assert.Contains(t, w.Body.String(), `<html lang="en">`, p)
		assert.Contains(t, w.Body.String(), "<h1>Console not built</h1>", p)
		assert.NotContains(t, w.Body.String(), "<script", p)
		assert.NotContains(t, w.Body.String(), "style", p)
		assert.Equal(t, "no-cache", w.Header().Get("Cache-Control"), p)
		assert.Equal(t, "text/html; charset=utf-8", w.Header().Get("Content-Type"), p)
	}

	// Interface built: index.html is served.
	h = Handler(api, fstest.MapFS{".gitkeep": {}, "index.html": {Data: []byte("<p>spa</p>")}}, []string{host})
	w := get(h, "GET", "/", host)
	assert.Equal(t, 200, w.Code)
	assert.Contains(t, w.Body.String(), "<p>spa</p>")
}

func TestHandler_ConsoleHostsWithoutPort(t *testing.T) {
	assets := fstest.MapFS{"index.html": {Data: []byte("<p>spa</p>")}}
	hosts := AllowedHosts([]string{"127.0.0.1:7400"}, []string{"console.tail.ts.net", "c.ts.net:7400"})
	h := Handler(http.NotFoundHandler(), assets, hosts)
	for host, want := range map[string]int{
		"console.tail.ts.net:7400": 200,
		"evil.example:7400":        421,
		"localhost:8400":           200,
		"c.ts.net:7400":            200,
		"c.ts.net:7401":            421,
	} {
		assert.Equal(t, want, get(h, "GET", "/", host).Code, host)
	}
}

var nonceMeta = regexp.MustCompile(`<meta name="csp-nonce" content="([^"]+)">`)
var styleNonce = regexp.MustCompile(`style-src 'self' 'nonce-([^']+)';`)

func TestIndex_StyleNonce(t *testing.T) {
	const host = "127.0.0.1:7400"
	assets := fstest.MapFS{
		"index.html":  {Data: []byte("<html><head><title>x</title></head><body></body></html>")},
		"assets/x.js": {Data: []byte("1")},
	}
	h := Handler(http.NotFoundHandler(), assets, []string{host})
	seen := map[string]bool{}
	for _, p := range []string{"/", "/projects/pilote/sql", "/index.html", "/"} {
		w := get(h, "GET", p, host)
		require.Equal(t, 200, w.Code, p)
		m := nonceMeta.FindStringSubmatch(w.Body.String())
		require.NotNil(t, m, p)
		hm := styleNonce.FindStringSubmatch(w.Header().Get("Content-Security-Policy"))
		require.NotNil(t, hm, p)
		assert.Equal(t, m[1], hm[1], "meta and header carry the same nonce")
		raw, err := base64.StdEncoding.DecodeString(m[1])
		require.NoError(t, err)
		assert.GreaterOrEqual(t, len(raw), 16)
		assert.False(t, seen[m[1]], "nonce reused")
		seen[m[1]] = true
		assert.NotContains(t, w.Header().Get("Content-Security-Policy"), "unsafe-inline")
		assert.Equal(t, "no-store", w.Header().Get("Cache-Control"))
		assert.Contains(t, w.Body.String(), "<title>x</title>")
		assert.Contains(t, w.Header().Get("Content-Security-Policy"), "default-src 'self'; img-src 'self' data:;")
		assert.Contains(t, w.Header().Get("Content-Security-Policy"), "frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
	}
	assert.Len(t, seen, 4)

	// Static files keep the original CSP, without a nonce.
	w := get(h, "GET", "/assets/x.js", host)
	assert.Equal(t, "default-src 'self'; img-src 'self' data:; style-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'",
		w.Header().Get("Content-Security-Policy"))
	assert.Equal(t, "public, max-age=31536000, immutable", w.Header().Get("Cache-Control"))
}

// Without BASALITH_EXPLORER_PASSWORD, the console refuses to start before
// opening the engine, saying what to do.
func TestRun_RequiresExplorerPassword(t *testing.T) {
	cfg := config.Config{ConsoleListen: []string{"127.0.0.1:0"}, AdminDSN: "postgres://x@127.0.0.1:1/postgres"}
	err := Run(t.Context(), cfg, false, slog.New(slog.NewTextHandler(io.Discard, nil)))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "BASALITH_EXPLORER_PASSWORD")
	assert.Contains(t, err.Error(), "basalith install")
}
