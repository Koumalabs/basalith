package api

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/hostcheck"
	"github.com/basalith/basalith/internal/install"
	"github.com/basalith/basalith/internal/system"
)

const (
	domainRoute = "/api/v1/server/domain"
	domainCheck = "/api/v1/server/domain/check"
	dIP         = "203.0.113.10"
	dDomain     = "vps-prod.exemple.fr"
)

type dFakes struct {
	mu      sync.Mutex
	active  bool
	probes  int
	checks  []string // domain|ip
	result  hostcheck.Result
	ifaces  []net.Addr
	ifErr   error
	ifCalls int
}

func (f *dFakes) serviceActive(context.Context) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.probes++
	return f.active
}

func (f *dFakes) check(_ context.Context, domain, ip string) hostcheck.Result {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.checks = append(f.checks, domain+"|"+ip)
	return f.result
}

func (f *dFakes) interfaces() ([]net.Addr, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ifCalls++
	return f.ifaces, f.ifErr
}

type dEnv struct {
	*pEnv
	files system.Files
	root  string
	clock *fakeClock
	fakes *dFakes
	src   *DomainSource
}

func ipNet(s string) net.Addr { return &net.IPNet{IP: net.ParseIP(s), Mask: net.CIDRMask(24, 32)} }

func newDEnv(t *testing.T, host string, certModuleOn bool) *dEnv {
	t.Helper()
	e := newPEnv(t)
	root := t.TempDir()
	for _, d := range []string{install.DomainSpoolDir, filepath.Dir(install.DomainResultPath)} {
		require.NoError(t, os.MkdirAll(filepath.Join(root, d), 0o755))
	}
	files := system.Files{Root: root}
	clock := &fakeClock{t: time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)}
	fakes := &dFakes{active: true, result: hostcheck.Result{ID: "dns", Status: hostcheck.OK, Detail: dDomain + " → " + dIP},
		ifaces: []net.Addr{ipNet("10.0.0.5"), ipNet(dIP), &net.IPNet{IP: net.ParseIP("2001:db8::10"), Mask: net.CIDRMask(64, 128)}}}
	notAfter := time.Date(2036, 12, 1, 0, 0, 0, 0, time.UTC)
	e.srv.d.CertStatus = func(context.Context) CertInfo { return CertInfo{Mode: "selfsigned", NotAfter: &notAfter} }
	mode := "provided"
	if certModuleOn {
		mode = "letsencrypt"
		if net.ParseIP(host) != nil {
			mode = "selfsigned"
		}
	}
	src := &DomainSource{Files: files, Now: clock.now, Host: host, CertModuleOn: certModuleOn, CertMode: mode,
		ServiceActive: fakes.serviceActive, Check: fakes.check, Interfaces: fakes.interfaces, Log: e.srv.log}
	e.srv.d.Domain = src
	e.h = e.srv.handler()
	return &dEnv{pEnv: e, files: files, root: root, clock: clock, fakes: fakes, src: src}
}

type dView struct {
	Mode    string `json:"mode"`
	Host    string `json:"host"`
	CanAdd  bool   `json:"canAdd"`
	Records []struct {
		Type  string `json:"type"`
		Value string `json:"value"`
	} `json:"records"`
	Certificate *CertInfo             `json:"certificate"`
	PinnedNote  string                `json:"pinnedNote"`
	Last        *install.DomainResult `json:"last"`
	Pending     *string               `json:"pending"`
}

func (e *dEnv) get(t *testing.T) dView {
	t.Helper()
	w := e.call("GET", domainRoute, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var v dView
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &v))
	return v
}

func TestDomain_AbsentWithoutSource(t *testing.T) {
	e := newPEnv(t)
	assert.Equal(t, http.StatusNotFound, e.call("GET", domainRoute, "").Code)
	assert.Equal(t, http.StatusNotFound, e.call("POST", domainRoute, `{"domain":"x.fr"}`).Code)
}

// In IP mode: the records to create (A, and AAAA for the public IPv6 of an
// interface), the warning for pinned applications.
func TestDomain_GetIPMode(t *testing.T) {
	e := newDEnv(t, dIP, true)
	v := e.get(t)
	assert.Equal(t, "selfsigned", v.Mode)
	assert.Equal(t, dIP, v.Host)
	assert.True(t, v.CanAdd)
	require.Len(t, v.Records, 2)
	assert.Equal(t, "A", v.Records[0].Type)
	assert.Equal(t, dIP, v.Records[0].Value)
	assert.Equal(t, "AAAA", v.Records[1].Type)
	assert.Equal(t, "2001:db8::10", v.Records[1].Value)
	assert.Equal(t, install.MsgPinnedAppsStop, v.PinnedNote)
	require.NotNil(t, v.Certificate)
	assert.Nil(t, v.Last)
	assert.Nil(t, v.Pending)
	assert.Zero(t, e.fakes.probes, "no systemctl without a running result")

	// No public IPv6, or interfaces unreadable: the A record only.
	e = newDEnv(t, dIP, true)
	e.fakes.ifaces = []net.Addr{ipNet(dIP), &net.IPNet{IP: net.ParseIP("fe80::1"), Mask: net.CIDRMask(64, 128)}}
	assert.Len(t, e.get(t).Records, 1)
	e.fakes.ifErr = errors.New("netlink refused")
	assert.Len(t, e.get(t).Records, 1)
}

// An IPv6 server: AAAA first is its own address; A, a public IPv4 of an
// interface if there is one.
func TestDomain_GetIPv6Server(t *testing.T) {
	e := newDEnv(t, "2001:db8::10", true)
	e.fakes.ifaces = []net.Addr{&net.IPNet{IP: net.ParseIP("2001:db8::10"), Mask: net.CIDRMask(64, 128)}}
	v := e.get(t)
	require.Len(t, v.Records, 1)
	assert.Equal(t, "AAAA", v.Records[0].Type)
	assert.Equal(t, "2001:db8::10", v.Records[0].Value)
}

// Outside IP mode: read only, no record.
func TestDomain_GetWithDomain(t *testing.T) {
	e := newDEnv(t, dDomain, true)
	e.srv.d.CertMode = "letsencrypt"
	e.src.CertMode = "letsencrypt"
	v := e.get(t)
	assert.False(t, v.CanAdd)
	assert.Equal(t, dDomain, v.Host)
	assert.Empty(t, v.Records)
	assert.Zero(t, e.fakes.ifCalls)
}

// The DNS check runs CheckDomainDNS against the stored IP; the arrow of
// the installer's text is replaced (no Unicode pictogram in the console).
func TestDomain_Check(t *testing.T) {
	e := newDEnv(t, dIP, true)
	w := e.call("POST", domainCheck, `{"domain":" VPS-Prod.exemple.fr. "}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, []string{dDomain + "|" + dIP}, e.fakes.checks)
	assert.JSONEq(t, `{"ok":true,"detail":"vps-prod.exemple.fr points to 203.0.113.10","fix":""}`, w.Body.String())

	e.fakes.result = hostcheck.Result{ID: "dns", Status: hostcheck.Failed, Detail: "no A record for vps-prod.exemple.fr",
		Fix: "Point the A record of vps-prod.exemple.fr to 203.0.113.10, then check again."}
	w = e.call("POST", domainCheck, `{"domain":"vps-prod.exemple.fr"}`)
	require.Equal(t, http.StatusOK, w.Code)
	assert.JSONEq(t, `{"ok":false,"detail":"no A record for vps-prod.exemple.fr","fix":"Point the A record of vps-prod.exemple.fr to 203.0.113.10, then check again."}`, w.Body.String())

	for _, body := range []string{`{"domain":"203.0.113.10"}`, `{"domain":""}`, `{"domain":"x.fr","extra":1}`, `not json`} {
		w = e.call("POST", domainCheck, body)
		assert.Equal(t, http.StatusBadRequest, w.Code, body)
	}
	assert.Len(t, e.fakes.checks, 2)
}

// The CSRF token is required, as for any unsafe method.
func TestDomain_CSRF(t *testing.T) {
	e := newDEnv(t, dIP, true)
	r := newReq("POST", domainRoute, `{"domain":"vps-prod.exemple.fr"}`)
	r.AddCookie(e.cookie)
	assert.Equal(t, http.StatusForbidden, e.do(r).Code)
	r = newReq("POST", domainCheck, `{"domain":"vps-prod.exemple.fr"}`)
	r.AddCookie(e.cookie)
	assert.Equal(t, http.StatusForbidden, e.do(r).Code)
}

func TestDomain_PostDropsRequest(t *testing.T) {
	e := newDEnv(t, dIP, true)
	w := e.call("POST", domainRoute, `{"domain":"VPS-Prod.exemple.fr"}`)
	require.Equal(t, http.StatusAccepted, w.Code, w.Body.String())
	var got struct {
		ID string `json:"id"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
	assert.Regexp(t, regexp.MustCompile(`^[0-9a-f]{32}$`), got.ID)

	full := filepath.Join(e.root, install.DomainSpoolDir, got.ID+".json")
	fi, err := os.Lstat(full)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), fi.Mode().Perm())
	data, err := os.ReadFile(full)
	require.NoError(t, err)
	req, err := install.ParseDomainRequest(data, e.clock.now())
	require.NoError(t, err, "accepted by root")
	assert.Equal(t, got.ID, req.ID)
	assert.Equal(t, dDomain, req.Domain)

	v := e.get(t)
	require.NotNil(t, v.Pending)
	assert.Equal(t, got.ID, *v.Pending)

	// One at a time.
	w = e.call("POST", domainRoute, `{"domain":"vps-prod.exemple.fr"}`)
	assert.Equal(t, http.StatusConflict, w.Code)
	assert.Contains(t, w.Body.String(), "request_pending")
}

// Outside IP mode: 409 with the messages of "domain set".
func TestDomain_PostRefusedOutsideIPMode(t *testing.T) {
	e := newDEnv(t, dDomain, true)
	w := e.call("POST", domainRoute, `{"domain":"autre.exemple.fr"}`)
	require.Equal(t, http.StatusConflict, w.Code)
	assert.Contains(t, w.Body.String(), `"domain_refused"`)
	assert.Contains(t, w.Body.String(), "This server already has a domain (vps-prod.exemple.fr). Changing it is not supported.")
	w = e.call("POST", domainCheck, `{"domain":"autre.exemple.fr"}`)
	assert.Equal(t, http.StatusConflict, w.Code)

	e = newDEnv(t, dIP, false)
	w = e.call("POST", domainRoute, `{"domain":"vps-prod.exemple.fr"}`)
	require.Equal(t, http.StatusConflict, w.Code)
	assert.Contains(t, w.Body.String(), "The certificate module is off: your certificate is managed outside Basalith.")
	ents, err := os.ReadDir(filepath.Join(e.root, install.DomainSpoolDir))
	require.NoError(t, err)
	assert.Empty(t, ents, "nothing dropped")
}

func TestDomain_PostInvalid(t *testing.T) {
	e := newDEnv(t, dIP, true)
	for _, body := range []string{`{"domain":"203.0.113.10"}`, `{"domain":"localhost"}`, `{}`, `{"domain":"x.fr","acme":"http://evil"}`, strings.Repeat("x", 5000)} {
		w := e.call("POST", domainRoute, body)
		assert.Equal(t, http.StatusBadRequest, w.Code, body)
	}
}

// "pending" while the service is active (systemctl probe); a running result
// whose service stopped is interrupted.
func TestDomain_GetRunning(t *testing.T) {
	e := newDEnv(t, dIP, true)
	r := install.DomainResult{ID: strings.Repeat("c", 32), State: install.DomainRunning, Domain: dDomain,
		Started: e.clock.now().Add(-time.Minute), At: e.clock.now().Add(-time.Minute)}
	require.NoError(t, install.WriteDomainResult(e.files, r))
	v := e.get(t)
	require.NotNil(t, v.Last)
	assert.Equal(t, install.DomainRunning, v.Last.State)
	assert.Equal(t, 1, e.fakes.probes)

	// Busy: a new request is refused.
	w := e.call("POST", domainRoute, `{"domain":"vps-prod.exemple.fr"}`)
	assert.Equal(t, http.StatusConflict, w.Code)

	e.fakes.active = false
	v = e.get(t)
	assert.Equal(t, install.DomainInterrupted, v.Last.State)
}

// A final result: shown as is, no systemctl; a result file that cannot be
// read is logged, never its content.
func TestDomain_GetResult(t *testing.T) {
	e := newDEnv(t, dIP, true)
	r := install.DomainResult{ID: strings.Repeat("c", 32), State: install.DomainFailed, Domain: dDomain,
		Cause: "The DNS record of vps-prod.exemple.fr is not ready.", Fix: "Point the A record.", Started: e.clock.now(), At: e.clock.now()}
	require.NoError(t, install.WriteDomainResult(e.files, r))
	v := e.get(t)
	require.NotNil(t, v.Last)
	assert.Equal(t, install.DomainFailed, v.Last.State)
	assert.Equal(t, "Point the A record.", v.Last.Fix)
	assert.Zero(t, e.fakes.probes)

	require.NoError(t, os.WriteFile(filepath.Join(e.root, install.DomainResultPath), []byte("{not json"), 0o640))
	assert.Nil(t, e.get(t).Last)
	assert.Contains(t, e.log.String(), "domain_result")
	assert.NotContains(t, e.log.String(), "not json")
}
