// Package console serves the web interface and the console API, on
// local or private addresses only.
package console

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"path"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/basalith/basalith/internal/api"
)

// Handler routes /api/ to the API (already protected) and serves the interface for the
// rest, falling back to index.html for client-side routing.
func Handler(apiHandler http.Handler, assets fs.FS, allowedHosts []string) http.Handler {
	ui := api.Protect(spa(assets), allowedHosts)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			apiHandler.ServeHTTP(w, r)
			return
		}
		ui.ServeHTTP(w, r)
	})
}

func spa(assets fs.FS) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "Method not allowed.", http.StatusMethodNotAllowed)
			return
		}
		name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
		if name == "" {
			name = "index.html"
		}
		if name != "index.html" {
			if info, err := fs.Stat(assets, name); err == nil && !info.IsDir() {
				if strings.HasPrefix(name, "assets/") {
					w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
				}
				serveFile(w, r, assets, name)
				return
			}
			// A missing file (with an extension) is a real 404: a broken build
			// must show, not be hidden by index.html.
			if path.Ext(name) != "" || strings.HasPrefix(name, "assets/") {
				http.NotFound(w, r)
				return
			}
		}
		if _, err := fs.Stat(assets, "index.html"); err != nil {
			w.Header().Set("Cache-Control", "no-cache")
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			if r.Method != http.MethodHead {
				_, _ = io.WriteString(w, notBuiltPage)
			}
			return
		}
		serveIndex(w, r, assets)
	})
}

// serveIndex serves index.html with a fresh style nonce: the same text
// goes in the CSP header and in <meta name="csp-nonce">, which the interface reads
// for CodeMirror. The page is never cached, otherwise the nonce would be
// reused. 128 random bits per response.
func serveIndex(w http.ResponseWriter, r *http.Request, assets fs.FS) {
	page, err := fs.ReadFile(assets, "index.html")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		http.Error(w, "Internal error.", http.StatusInternalServerError)
		return
	}
	nonce := base64.StdEncoding.EncodeToString(raw)
	meta := []byte(`<meta name="csp-nonce" content="` + nonce + `">`)
	if i := bytes.Index(page, []byte("</head>")); i >= 0 {
		page = append(page[:i:i], append(meta, page[i:]...)...)
	} else {
		page = append(meta, page...)
	}
	h := w.Header()
	h.Set("Content-Security-Policy", api.CSPWithStyleNonce(nonce))
	h.Set("Cache-Control", "no-store")
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Content-Length", strconv.Itoa(len(page)))
	if r.Method != http.MethodHead {
		_, _ = w.Write(page)
	}
}

// notBuiltPage is served when dist/index.html is missing (interface not
// built). No inline style or script: the CSP refuses them.
const notBuiltPage = `<!doctype html>
<html lang="en">
<meta charset="utf-8">
<title>Basalith</title>
<h1>Console not built</h1>
<p>The console interface was not built. Run <code>make build</code>, then restart the console.</p>
</html>
`

func serveFile(w http.ResponseWriter, r *http.Request, assets fs.FS, name string) {
	f, err := assets.Open(name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	rs, ok := f.(interface {
		Read([]byte) (int, error)
		Seek(int64, int) (int64, error)
	})
	if !ok {
		http.Error(w, "File unreadable.", http.StatusInternalServerError)
		return
	}
	http.ServeContent(w, r, name, time.Time{}, rs)
}

// AllowedHosts: Host header values accepted for the listen addresses.
func AllowedHosts(listen, extra []string) []string {
	var out []string
	for _, a := range listen {
		out = append(out, a)
		h, p, err := net.SplitHostPort(a)
		if err != nil {
			continue
		}
		if h == "127.0.0.1" || h == "::1" {
			out = append(out, net.JoinHostPort("localhost", p))
		}
	}
	return append(out, extra...)
}

// The Tailscale IPv6 addresses (fd7a:115c:a1e0::/48) are deliberately not
// accepted in v1.
var tailscale = netip.MustParsePrefix("100.64.0.0/10")

// CheckListenAddr refuses any address that is neither loopback nor in
// 100.64.0.0/10 (Tailscale), unless allowPublic.
func CheckListenAddr(addr string, allowPublic bool) error {
	if allowPublic {
		return nil
	}
	refused := fmt.Errorf("The console must not listen on %s: it is never exposed to the Internet in v1.", addr)
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("invalid listen address %q: %w", addr, err)
	}
	if host == "localhost" {
		return nil
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return refused
	}
	ip = ip.Unmap()
	if ip.IsLoopback() || tailscale.Contains(ip) {
		return nil
	}
	return refused
}

// A Tailscale address is sometimes not up yet when the service
// starts: retry binding to it, then continue without it.
var (
	retryEvery = 5 * time.Second
	retryFor   = 2 * time.Minute
	listen     = func(ctx context.Context, addr string) (net.Listener, error) {
		var lc net.ListenConfig
		return lc.Listen(ctx, "tcp", addr)
	}
)

// Serve listens on all the addresses, after checking them all, and
// stops cleanly (10 s grace) when ctx is canceled. An address that
// does not exist yet (EADDRNOTAVAIL) is retried every 5 s for 2 min,
// then dropped with a message in the log; the other addresses
// serve without waiting. Any other listen error at open stops
// everything; during the retries, it only drops that address.
func Serve(ctx context.Context, addrs []string, h http.Handler, allowPublic bool) error {
	return serve(ctx, addrs, h, allowPublic, slog.Default())
}

func serve(ctx context.Context, addrs []string, h http.Handler, allowPublic bool, log *slog.Logger) error {
	if len(addrs) == 0 {
		return errors.New("no listen address")
	}
	for _, a := range addrs {
		if err := CheckListenAddr(a, allowPublic); err != nil {
			return err
		}
	}
	type bound struct {
		addr string
		l    net.Listener
	}
	var now []bound
	var late []string
	closeAll := func() {
		for _, b := range now {
			_ = b.l.Close()
		}
	}
	for _, a := range addrs {
		l, err := listen(ctx, a)
		switch {
		case err == nil:
			now = append(now, bound{a, l})
		case errors.Is(err, syscall.EADDRNOTAVAIL):
			late = append(late, a)
		default:
			closeAll()
			return err
		}
	}

	var (
		mu      sync.Mutex
		servers []*http.Server
		pending = len(late)
		serving = len(now)
		wg      sync.WaitGroup
	)
	errc := make(chan error, len(addrs))
	start := func(addr string, l net.Listener) {
		s := &http.Server{
			Handler:           h,
			ReadHeaderTimeout: 5 * time.Second,
			ReadTimeout:       30 * time.Second,
			WriteTimeout:      60 * time.Second,
			IdleTimeout:       120 * time.Second,
		}
		servers = append(servers, s)
		log.Info("Console at http://" + addr)
		go func() { errc <- s.Serve(l) }()
	}
	mu.Lock()
	for _, b := range now {
		start(b.addr, b.l)
	}
	mu.Unlock()

	rctx, stopRetries := context.WithCancel(ctx)
	// abandon records a lost address; with no address left
	// in service or waiting, Serve has nothing left to do.
	abandon := func(addr string, cause error) {
		log.Error("Listen address dropped: the console continues without it.", "addr", addr, "cause", cause.Error())
		mu.Lock()
		defer mu.Unlock()
		pending--
		if serving == 0 && pending == 0 {
			errc <- fmt.Errorf("no listen address could be opened (last: %s): %w", addr, cause)
		}
	}
	for _, a := range late {
		wg.Add(1)
		go func() {
			defer wg.Done()
			log.Warn("Listen address not available yet: new attempt every "+retryEvery.String()+".", "addr", a)
			deadline := time.Now().Add(retryFor)
			for {
				t := time.NewTimer(retryEvery)
				select {
				case <-rctx.Done():
					t.Stop()
					return
				case <-t.C:
				}
				l, err := listen(rctx, a)
				if err == nil {
					mu.Lock()
					pending--
					serving++
					start(a, l)
					mu.Unlock()
					return
				}
				if rctx.Err() != nil {
					return
				}
				if !errors.Is(err, syscall.EADDRNOTAVAIL) || !time.Now().Before(deadline) {
					abandon(a, err)
					return
				}
			}
		}()
	}

	var first error
	select {
	case <-ctx.Done():
	case err := <-errc:
		if !errors.Is(err, http.ErrServerClosed) {
			first = err
		}
	}
	stopRetries()
	wg.Wait()
	mu.Lock()
	list := append([]*http.Server(nil), servers...)
	mu.Unlock()
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	var swg sync.WaitGroup
	for _, s := range list {
		swg.Add(1)
		go func() { defer swg.Done(); _ = s.Shutdown(sctx) }()
	}
	swg.Wait()
	return first
}
