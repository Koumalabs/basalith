package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/basalith/basalith/internal/hostcheck"
	"github.com/basalith/basalith/internal/install"
	"github.com/basalith/basalith/internal/system"
)

const (
	codeDomainInvalid = "invalid_domain"
	codeDomainRefused = "domain_refused"

	// domainPendingFor: a request with no result after this delay was never
	// picked up (root discards a request older than DomainMaxRequestAge).
	domainPendingFor = install.DomainMaxRequestAge + 15*time.Second

	msgDomainInvalid = "Give the full domain name, for example db.example.com."
)

// DNSRecord: a record the owner creates at their DNS provider.
type DNSRecord struct {
	Type  string `json:"type"`
	Value string `json:"value"`
}

// DomainView: what GET /api/v1/server/domain returns. Records only when a
// domain can be added (IP mode). Last: the last result (state "interrupted"
// when it will never finish); Pending: the request dropped by this console
// and not picked up yet.
type DomainView struct {
	Mode        string                `json:"mode"`
	Host        string                `json:"host"`
	CanAdd      bool                  `json:"canAdd"`
	Records     []DNSRecord           `json:"records"`
	Certificate *CertInfo             `json:"certificate"`
	PinnedNote  string                `json:"pinnedNote"`
	Last        *install.DomainResult `json:"last"`
	Pending     *string               `json:"pending"`
}

// DomainCheck: the result of the DNS check, with the console's texts.
type DomainCheck struct {
	OK     bool   `json:"ok"`
	Detail string `json:"detail"`
	Fix    string `json:"fix"`
}

var errDomainPending = errors.New("request_pending")

// DomainSource: the Domain page. The configuration as the console read it
// at startup (AddDomain restarts it), the result file (read as basalith),
// the state of the request service, the DNS check (unprivileged), and the
// drop in install.DomainTempDir then DomainSpoolDir.
type DomainSource struct {
	Files system.Files
	Now   func() time.Time
	// Host: BASALITH_PUBLIC_HOST; CertModuleOn: the certificate module;
	// CertMode: config.Config.CertMode.
	Host         string
	CertModuleOn bool
	CertMode     string
	// ServiceActive: basalith-domain-request.service is active (or its
	// state is unknown). Called only for a "running" result; nil: active.
	ServiceActive func(ctx context.Context) bool
	// Check: install.CheckDomainDNS on the machine.
	Check func(ctx context.Context, domain, ip string) hostcheck.Result
	// Interfaces: net.InterfaceAddrs on the machine; nil: none.
	Interfaces func() ([]net.Addr, error)
	Log        *slog.Logger

	mu        sync.Mutex
	pendingID string
	pendingAt time.Time
}

func (s *DomainSource) log() *slog.Logger {
	if s.Log == nil {
		return slog.New(slog.DiscardHandler)
	}
	return s.Log
}

// refusal: why a domain cannot be added (nil in IP mode).
func (s *DomainSource) refusal() *install.StepError {
	return install.DomainRefusal(s.CertModuleOn, s.Host, "")
}

// records: A and AAAA to create. The stored address, and the public address
// of the other family on an interface if there is one (the root service
// accepts a record of the other family only if it is an address of this
// server).
func (s *DomainSource) records() []DNSRecord {
	ip := net.ParseIP(s.Host)
	if ip == nil {
		return []DNSRecord{}
	}
	v4 := ip.To4() != nil
	var other net.IP
	if s.Interfaces != nil {
		if addrs, err := s.Interfaces(); err != nil {
			s.log().Warn("domain: interfaces unreadable", "step", "domain_interfaces", "cause", err.Error())
		} else {
			for _, a := range hostcheck.PublicIPs(addrs) {
				if (a.To4() != nil) != v4 {
					other = a
					break
				}
			}
		}
	}
	own := DNSRecord{Type: "A", Value: ip.String()}
	if !v4 {
		own.Type = "AAAA"
	}
	out := []DNSRecord{own}
	if other != nil {
		if v4 {
			out = append(out, DNSRecord{Type: "AAAA", Value: other.String()})
		} else {
			out = append([]DNSRecord{{Type: "A", Value: other.String()}}, out...)
		}
	}
	return out
}

func (s *DomainSource) readResult() *install.DomainResult {
	res, ok, err := install.ReadDomainResult(s.Files)
	if err != nil {
		s.log().Error("domain: result unreadable", "step", "domain_result", "cause", fileCause(err))
		return nil
	}
	if !ok {
		return nil
	}
	return &res
}

// status: the result to show and whether a request is waiting or running.
// Call under mu.
func (s *DomainSource) status(ctx context.Context, res *install.DomainResult, now time.Time) (*install.DomainResult, bool) {
	var shown *install.DomainResult
	if res != nil {
		r := *res
		if r.State == install.DomainRunning {
			active := true
			if !r.Interrupted(now, true) && s.ServiceActive != nil {
				active = s.ServiceActive(ctx)
			}
			if r.Interrupted(now, active) {
				r.State = install.DomainInterrupted
			}
		}
		shown = &r
	}
	if s.pendingID != "" {
		if shown != nil && shown.ID == s.pendingID {
			if shown.State != install.DomainRunning {
				s.pendingID, s.pendingAt = "", time.Time{}
			}
		} else if now.Sub(s.pendingAt) >= domainPendingFor {
			s.pendingID, s.pendingAt = "", time.Time{}
		}
	}
	busy := s.pendingID != "" || (shown != nil && shown.State == install.DomainRunning)
	return shown, busy
}

// View reads the state of the page.
func (s *DomainSource) View(ctx context.Context) DomainView {
	v := DomainView{Mode: s.CertMode, Host: s.Host, Records: []DNSRecord{}, PinnedNote: install.MsgPinnedAppsStop}
	if s.refusal() == nil {
		v.CanAdd = true
		v.Records = s.records()
	}
	res := s.readResult()
	s.mu.Lock()
	defer s.mu.Unlock()
	v.Last, _ = s.status(ctx, res, s.Now())
	if s.pendingID != "" {
		id := s.pendingID
		v.Pending = &id
	}
	return v
}

// Submit drops a request for domain (normalized and valid). Only one at a
// time.
func (s *DomainSource) Submit(ctx context.Context, domain string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.Now().UTC()
	if _, busy := s.status(ctx, s.readResult(), now); busy {
		return "", errDomainPending
	}
	id, err := newRequestID()
	if err != nil {
		return "", err
	}
	data, err := json.Marshal(install.DomainRequest{ID: id, At: now, Domain: domain})
	if err != nil {
		return "", err
	}
	// The same read as root: what it refuses would never be processed.
	if _, err := install.ParseDomainRequest(data, now); err != nil {
		return "", err
	}
	if err := depositRequest(s.Files, install.DomainTempDir, install.DomainSpoolDir, id, data); err != nil {
		s.log().Error("domain: drop failed", "step", "domain_write", "cause", fileCause(err))
		return "", err
	}
	s.pendingID, s.pendingAt = id, now
	return id, nil
}

func (s *server) registerDomain(mux *http.ServeMux) {
	if s.d.Domain == nil {
		return
	}
	mux.HandleFunc("GET /api/v1/server/domain", s.getDomain)
	mux.HandleFunc("POST /api/v1/server/domain", s.postDomain)
	mux.HandleFunc("POST /api/v1/server/domain/check", s.checkDomain)
}

func (s *server) getDomain(w http.ResponseWriter, r *http.Request) {
	v := s.d.Domain.View(r.Context())
	if s.d.CertStatus != nil {
		c := s.d.CertStatus(r.Context())
		v.Certificate = &c
	}
	writeJSON(w, http.StatusOK, v)
}

// readDomain reads {"domain": "..."} strictly (4 KB at most, unknown fields
// refused) and returns the domain normalized; false: 400 already written.
func readDomain(w http.ResponseWriter, r *http.Request) (string, bool) {
	r.Body = http.MaxBytesReader(w, r.Body, install.DomainMaxRequestSize)
	var in struct {
		Domain string `json:"domain"`
	}
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	err := dec.Decode(&in)
	if err == nil {
		if _, tail := dec.Token(); !errors.Is(tail, io.EOF) {
			err = errors.New("extra text")
		}
	}
	d := install.NormalizeDomain(in.Domain)
	if err != nil || !install.ValidDomain(d) {
		writeError(w, http.StatusBadRequest, codeDomainInvalid, msgDomainInvalid)
		return "", false
	}
	return d, true
}

// domainRefused writes the refusal of a server that cannot get a domain
// from the console: 409, with the messages of "basalith domain set".
func (s *server) domainRefused(w http.ResponseWriter) bool {
	se := s.d.Domain.refusal()
	if se == nil {
		return false
	}
	writeError(w, http.StatusConflict, codeDomainRefused, se.Cause+" "+se.Fix)
	return true
}

// checkDomain runs the DNS check (unprivileged) against the stored address.
// The installer's arrow becomes words: the console shows no Unicode
// pictogram.
func (s *server) checkDomain(w http.ResponseWriter, r *http.Request) {
	d, ok := readDomain(w, r)
	if !ok || s.domainRefused(w) {
		return
	}
	res := s.d.Domain.Check(r.Context(), d, s.d.Domain.Host)
	out := DomainCheck{OK: res.Status == hostcheck.OK, Detail: strings.ReplaceAll(res.Detail, " → ", " points to "), Fix: res.Fix}
	writeJSON(w, http.StatusOK, out)
}

func (s *server) postDomain(w http.ResponseWriter, r *http.Request) {
	d, ok := readDomain(w, r)
	if !ok || s.domainRefused(w) {
		return
	}
	id, err := s.d.Domain.Submit(r.Context(), d)
	switch {
	case err == nil:
		writeJSON(w, http.StatusAccepted, map[string]string{"id": id})
	case errors.Is(err, errDomainPending):
		writeError(w, http.StatusConflict, codePoolPending, "A request is already in progress: wait for its result.")
	default:
		writeInternal(w, r, s.log, "domain", err)
	}
}
