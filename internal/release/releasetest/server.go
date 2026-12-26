// Package releasetest provides a fake signed-version server for
// tests: same files as the real versions (signed checksums.txt,
// version.txt, release.json, components.json, binary), requested paths counted.
package releasetest

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
)

// KeyPair is a disposable signing key pair (ECDSA P-256).
type KeyPair struct {
	Priv *ecdsa.PrivateKey
	Pub  []byte // PEM "PUBLIC KEY"
}

// NewKey creates a key pair for a test.
func NewKey(t testing.TB) KeyPair {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKIXPublicKey(&priv.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	return KeyPair{priv, pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})}
}

// Sign imitates `cosign sign-blob --key`: ECDSA ASN.1 over SHA-256, in base64.
func (k KeyPair) Sign(t testing.TB, blob []byte) []byte {
	t.Helper()
	h := sha256.Sum256(blob)
	sig, err := ecdsa.SignASN1(rand.Reader, k.Priv, h[:])
	if err != nil {
		t.Fatal(err)
	}
	return []byte(base64.StdEncoding.EncodeToString(sig))
}

// SumLine writes a line of checksums.txt ("<sha256>  <name>").
func SumLine(data []byte, name string) string {
	h := sha256.Sum256(data)
	return hex.EncodeToString(h[:]) + "  " + name + "\n"
}

// Opts sets the served version; empty fields give a healthy version.
type Opts struct {
	Version        string // signed content of version.txt; "v1.2.3" by default
	Manifest       string // signed content of release.json; a valid manifest of Version by default
	NoManifest     bool   // release.json missing from checksums.txt (and from the server)
	Binary         []byte // signed binary; "binary content" by default
	TamperManifest bool   // release.json served different from the signed one
	// Components is the signed content of components.json; empty: the version
	// does not have it, like those up to v0.2.0.
	Components       string
	TamperComponents bool // components.json served different from the signed one

	ServeBinary  []byte // served binary, if it differs from the signed binary
	ServeVersion string // served version.txt, if it differs from the signed one
	NoVersion    bool   // version.txt missing from checksums.txt
}

// Release is a version served by a fake server.
type Release struct {
	Key    KeyPair
	Binary []byte // signed binary
	URL    string // base of the versions (without a final "/")

	mu     sync.Mutex
	paths  []string
	agents []string
}

// Paths returns the paths requested from the server, in order.
func (r *Release) Paths() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.paths)
}

// UserAgents returns the User-Agent header of each request received, in order.
func (r *Release) UserAgents() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.agents)
}

// ResetPaths forgets the paths already requested.
func (r *Release) ResetPaths() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.paths = nil
}

// DefaultManifest is the healthy release.json of a version.
func DefaultManifest(version string) string {
	return `{"version":"` + version + `","securitySince":"","postgres":"17.5","pgbouncer":"1.24.1","summary":"Security fixes."}`
}

// New starts a fake version server, stopped at the end of the test.
func New(t testing.TB, o Opts) *Release {
	t.Helper()
	r := &Release{Key: NewKey(t), Binary: o.Binary}
	if r.Binary == nil {
		r.Binary = []byte("binary content")
	}
	serveBin := o.ServeBinary
	if serveBin == nil {
		serveBin = r.Binary
	}
	if o.Version == "" {
		o.Version = "v1.2.3"
	}
	if o.Manifest == "" {
		o.Manifest = DefaultManifest(o.Version)
	}
	signedVer := []byte(o.Version + "\n")
	servedVer := signedVer
	if o.ServeVersion != "" {
		servedVer = []byte(o.ServeVersion + "\n")
	}
	signedMan := []byte(o.Manifest)
	servedMan := signedMan
	if o.TamperManifest {
		servedMan = []byte(strings.Replace(o.Manifest, `"summary":"`, `"summary":"X`, 1))
		if string(servedMan) == o.Manifest {
			servedMan = append([]byte(" "), signedMan...)
		}
	}

	sums := SumLine(r.Binary, "basalith_linux_amd64")
	if !o.NoVersion {
		sums += SumLine(signedVer, "version.txt")
	}
	if !o.NoManifest {
		sums += SumLine(signedMan, "release.json")
	}
	servedComp := []byte(o.Components)
	if o.Components != "" {
		sums += SumLine(servedComp, "components.json")
	}
	if o.TamperComponents {
		servedComp = append([]byte(" "), servedComp...)
	}
	sumsB := []byte(sums)
	sig := r.Key.Sign(t, sumsB)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		r.mu.Lock()
		r.paths = append(r.paths, req.URL.Path)
		r.agents = append(r.agents, req.UserAgent())
		r.mu.Unlock()
		switch {
		case strings.HasSuffix(req.URL.Path, "/checksums.txt"):
			w.Write(sumsB)
		case strings.HasSuffix(req.URL.Path, "/checksums.txt.sig"):
			w.Write(sig)
		case strings.HasSuffix(req.URL.Path, "/version.txt"):
			w.Write(servedVer)
		case strings.HasSuffix(req.URL.Path, "/release.json") && !o.NoManifest:
			w.Write(servedMan)
		case strings.HasSuffix(req.URL.Path, "/components.json") && o.Components != "":
			w.Write(servedComp)
		case strings.HasSuffix(req.URL.Path, "/basalith_linux_amd64"):
			w.Write(serveBin)
		default:
			http.NotFound(w, req)
		}
	}))
	t.Cleanup(srv.Close)
	r.URL = srv.URL
	return r
}

// Server starts a fake server and returns its address and the public key (PEM)
// that verifies its signatures. To count the requested paths, use New.
func Server(t testing.TB, o Opts) (baseURL string, pubPEM []byte) {
	t.Helper()
	r := New(t, o)
	return r.URL, r.Key.Pub
}
