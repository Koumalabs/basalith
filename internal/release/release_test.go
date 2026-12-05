package release

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/basalith/basalith/internal/release/releasetest"
)

func TestVerifySignature_Valid(t *testing.T) {
	k := releasetest.NewKey(t)
	blob := []byte("abc  basalith_linux_amd64\n")
	require.NoError(t, VerifySignature(blob, k.Sign(t, blob), k.Pub))
	// cosign writes a final line feed: tolerated.
	require.NoError(t, VerifySignature(blob, append(k.Sign(t, blob), '\n'), k.Pub))
}

func TestVerifySignature_Tampered(t *testing.T) {
	k := releasetest.NewKey(t)
	blob := []byte("abc  basalith_linux_amd64\n")
	sig := k.Sign(t, blob)
	blob[0] = 'x'
	err := VerifySignature(blob, sig, k.Pub)
	require.ErrorContains(t, err, "invalid signature")
}

func TestVerifySignature_WrongKey(t *testing.T) {
	k, other := releasetest.NewKey(t), releasetest.NewKey(t)
	blob := []byte("data")
	require.ErrorContains(t, VerifySignature(blob, k.Sign(t, blob), other.Pub), "invalid signature")
}

func TestVerifySignature_NotBase64(t *testing.T) {
	k := releasetest.NewKey(t)
	err := VerifySignature([]byte("data"), []byte("!!not base64!!"), k.Pub)
	require.ErrorContains(t, err, "base64")
}

func TestVerifySignature_BadKey(t *testing.T) {
	k := releasetest.NewKey(t)
	require.Error(t, VerifySignature([]byte("d"), k.Sign(t, []byte("d")), []byte("not a key")))
}

func TestChecksumFor(t *testing.T) {
	data := []byte("binary")
	sums := []byte(releasetest.SumLine([]byte("other"), "basalith_linux_arm64") + releasetest.SumLine(data, "basalith_linux_amd64"))
	got, err := ChecksumFor(sums, "basalith_linux_amd64")
	require.NoError(t, err)
	require.Equal(t, sha256.Sum256(data), got)
}

func TestChecksumFor_MissingName(t *testing.T) {
	_, err := ChecksumFor([]byte(releasetest.SumLine([]byte("a"), "x")), "basalith_linux_amd64")
	require.ErrorContains(t, err, "basalith_linux_amd64")
}

func TestChecksumFor_DuplicateName(t *testing.T) {
	sums := []byte(releasetest.SumLine([]byte("a"), "n") + releasetest.SumLine([]byte("b"), "n"))
	_, err := ChecksumFor(sums, "n")
	require.ErrorContains(t, err, "several")
}

func TestChecksumFor_BadHex(t *testing.T) {
	_, err := ChecksumFor([]byte("zz  n\n"), "n")
	require.Error(t, err)
}

func TestAssetName(t *testing.T) {
	n, err := AssetName("amd64")
	require.NoError(t, err)
	require.Equal(t, "basalith_linux_amd64", n)
	n, err = AssetName("arm64")
	require.NoError(t, err)
	require.Equal(t, "basalith_linux_arm64", n)
	_, err = AssetName("386")
	require.ErrorContains(t, err, "386")
}

func newRelease(t *testing.T, o releasetest.Opts) *releasetest.Release {
	t.Helper()
	return releasetest.New(t, o)
}

func fetcherOf(r *releasetest.Release) Fetcher {
	return Fetcher{BaseURL: r.URL, PubPEM: r.Key.Pub}
}

func TestFetch_Latest(t *testing.T) {
	r := newRelease(t, releasetest.Opts{})
	got, err := fetcherOf(r).Fetch(context.Background(), "", "amd64")
	require.NoError(t, err)
	require.Equal(t, r.Binary, got.Binary)
	require.Equal(t, "v1.2.3", got.Version)
	require.Equal(t, []string{
		"/latest/download/checksums.txt",
		"/latest/download/checksums.txt.sig",
		"/latest/download/version.txt",
		"/latest/download/basalith_linux_amd64",
	}, r.Paths())
}

func TestFetch_Version(t *testing.T) {
	r := newRelease(t, releasetest.Opts{})
	got, err := fetcherOf(r).Fetch(context.Background(), "1.2.3", "amd64")
	require.NoError(t, err)
	require.Equal(t, "v1.2.3", got.Version)
	require.Equal(t, "/download/v1.2.3/basalith_linux_amd64", r.Paths()[3])
	// A leading "v" is tolerated.
	r.ResetPaths()
	_, err = fetcherOf(r).Fetch(context.Background(), "v1.2.3", "amd64")
	require.NoError(t, err)
	require.Equal(t, "/download/v1.2.3/checksums.txt", r.Paths()[0])
}

func TestFetch_VersionMismatch(t *testing.T) {
	// An old version, properly signed, served in place of the requested one.
	r := newRelease(t, releasetest.Opts{Version: "v1.0.0"})
	got, err := fetcherOf(r).Fetch(context.Background(), "v1.2.3", "amd64")
	require.ErrorContains(t, err, "the served version (v1.0.0) does not match the requested version (v1.2.3)")
	require.Zero(t, got)
	require.Len(t, r.Paths(), 3, "the binary is not downloaded")
}

func TestFetch_InvalidRequestedVersion(t *testing.T) {
	r := newRelease(t, releasetest.Opts{})
	for _, v := range []string{"1.2.3/../x", "latest", "v1.2", "1.2.3-rc1", "v1.2.3\n", "../1.2.3"} {
		_, err := fetcherOf(r).Fetch(context.Background(), v, "amd64")
		require.ErrorContains(t, err, "invalid version number", v)
	}
	require.Empty(t, r.Paths(), "no request for an invalid version")
}

func TestFetch_VersionFileMissingFromChecksums(t *testing.T) {
	r := newRelease(t, releasetest.Opts{NoVersion: true})
	_, err := fetcherOf(r).Fetch(context.Background(), "", "amd64")
	require.ErrorContains(t, err, "version.txt")
}

func TestFetch_VersionFileSumMismatch(t *testing.T) {
	r := newRelease(t, releasetest.Opts{ServeVersion: "v0.0.1"})
	_, err := fetcherOf(r).Fetch(context.Background(), "", "amd64")
	require.ErrorContains(t, err, "incorrect checksum for version.txt")
}

func TestFetch_VersionFileMalformed(t *testing.T) {
	r := newRelease(t, releasetest.Opts{Version: "whatever"})
	_, err := fetcherOf(r).Fetch(context.Background(), "", "amd64")
	require.ErrorContains(t, err, "version.txt unreadable")
}

func TestCompareVersions(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want int
	}{
		{"v1.2.3", "v1.2.3", 0}, {"1.2.3", "v1.2.3", 0},
		{"v1.2.3", "v1.2.4", -1}, {"v1.3.0", "v1.2.9", 1},
		{"v2.0.0", "v1.99.99", 1}, {"v1.9.0", "v1.10.0", -1},
	} {
		got, err := CompareVersions(c.a, c.b)
		require.NoError(t, err)
		require.Equal(t, c.want, got, "%s ? %s", c.a, c.b)
	}
	_, err := CompareVersions("v1.2", "v1.2.3")
	require.ErrorContains(t, err, "invalid version number")
	_, err = CompareVersions("v1.2.3", "dev")
	require.Error(t, err)
}

func TestFetch_BinaryMismatch(t *testing.T) {
	r := newRelease(t, releasetest.Opts{ServeBinary: []byte("replaced binary")})
	got, err := fetcherOf(r).Fetch(context.Background(), "", "amd64")
	require.ErrorContains(t, err, "incorrect checksum")
	require.Zero(t, got)
}

func TestFetch_BadSignature(t *testing.T) {
	r := newRelease(t, releasetest.Opts{})
	f := fetcherOf(r)
	f.PubPEM = releasetest.NewKey(t).Pub
	got, err := f.Fetch(context.Background(), "", "amd64")
	require.ErrorContains(t, err, "invalid signature")
	require.Zero(t, got)
	require.Len(t, r.Paths(), 2, "neither version.txt nor the binary before the verification")
}

func TestFetch_UnsupportedArch(t *testing.T) {
	r := newRelease(t, releasetest.Opts{})
	_, err := fetcherOf(r).Fetch(context.Background(), "", "386")
	require.Error(t, err)
	require.Empty(t, r.Paths())
}

func TestFetch_SizeLimit(t *testing.T) {
	k := releasetest.NewKey(t)
	var written atomic.Int64
	chunk := make([]byte, 1<<20)
	big := sha256.Sum256(chunk) // sum without importance: the size fails first
	ver := []byte("v1.0.0\n")
	sums := []byte(hex.EncodeToString(big[:]) + "  basalith_linux_amd64\n" + releasetest.SumLine(ver, "version.txt"))
	sig := k.Sign(t, sums)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch {
		case strings.HasSuffix(req.URL.Path, "/checksums.txt"):
			w.Write(sums)
		case strings.HasSuffix(req.URL.Path, "/checksums.txt.sig"):
			w.Write(sig)
		case strings.HasSuffix(req.URL.Path, "/version.txt"):
			w.Write(ver)
		default:
			for i := 0; i < 400; i++ {
				if _, err := w.Write(chunk); err != nil {
					return
				}
				written.Add(1)
			}
		}
	}))
	defer srv.Close()
	f := Fetcher{BaseURL: srv.URL, Client: srv.Client(), PubPEM: k.Pub}
	got, err := f.Fetch(context.Background(), "", "amd64")
	require.ErrorContains(t, err, "too big")
	require.Zero(t, got)
	require.Less(t, written.Load(), int64(400), "the server was not read to the end")
}

func TestFetch_HTTPError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("X-Secret", "ultra-secret-token")
		http.NotFound(w, req)
	}))
	defer srv.Close()
	f := Fetcher{BaseURL: srv.URL, Client: srv.Client(), PubPEM: releasetest.NewKey(t).Pub}
	_, err := f.Fetch(context.Background(), "", "amd64")
	require.ErrorContains(t, err, srv.URL+"/latest/download/checksums.txt")
	require.ErrorContains(t, err, "404")
	require.NotContains(t, err.Error(), "ultra-secret-token")
	require.NotContains(t, fmt.Sprint(err), "X-Secret")
}

func TestEmbeddedPublicKey(t *testing.T) {
	// The embedded key must be a valid P-256 key.
	require.ErrorContains(t, VerifySignature(nil, []byte("AA=="), PublicKey), "invalid signature", "the key reads; only the signature is refused")
}

// Without a given client, a connection that no longer answers does not block "upgrade"
// (and its lock) until Ctrl-C: the default client has timeouts.
func TestFetch_DefaultClientHasTimeouts(t *testing.T) {
	require.Equal(t, 10*time.Minute, defaultClient.Timeout)
	tr, ok := defaultClient.Transport.(*http.Transport)
	require.True(t, ok)
	require.Equal(t, time.Minute, tr.ResponseHeaderTimeout)

	// Fetcher without Client: defaultClient is used (timeout shortened here).
	stall := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-stall }))
	defer srv.Close()
	defer close(stall)
	old := defaultClient
	defaultClient = &http.Client{Timeout: 200 * time.Millisecond}
	defer func() { defaultClient = old }()
	start := time.Now()
	_, err := Fetcher{BaseURL: srv.URL, PubPEM: releasetest.NewKey(t).Pub}.Fetch(context.Background(), "", "amd64")
	require.Error(t, err)
	require.Less(t, time.Since(start), 5*time.Second)
}
